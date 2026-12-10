package assets

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/pagination"

	"github.com/go-sql-driver/mysql"
)

type Service struct {
	repository *Repository
	encryptor  *secretEncryptor
	// logFormatVerifier 由 logcollect 注入（见 log_format_verify.go）：认证的"取样例 + 跑 ES"部分。
	// 未注入时只有 waiver 依据可用。
	logFormatVerifier LogFormatVerifier
	logFormatStart    sync.Once
	// logConfigChecker 由 logcollect 注入（见 log_config_consistency.go）：影响最终采集配置的
	// 服务、模板与实例写入都在事务提交前渲染校验，避免不自洽配置落库。
	logConfigChecker LogConfigConsistencyChecker
	// logGlobPreviewer 由 logcollect 注入（见 log_glob_preview.go）：按需把日志路径里的
	// 通配展开成主机上的真实文件清单，供界面「解析后」列展示。未注入时接口返回不可用。
	logGlobPreviewer LogGlobPreviewer
	// logPendingEvaluator 由 logcollect 注入（见 log_status_summary.go）：一批服务的配置态
	// （几台已同步/待下发/从未下发），供日志中心的层级视图用。未注入时汇总里 pending 为 null。
	logPendingEvaluator ServiceLogPendingEvaluator
	// serviceLogPipelineSyncer 由 logcollect 注入（见 log_extra_processors.go）：服务级后处理器
	// 保存后对账包装 pipeline。未注入时保存仍可用，但配置了后处理的服务不会被同步。
	serviceLogPipelineSyncer ServiceLogPipelineSyncer
	serviceLogDeleter        interface {
		RevokeServiceLogs(context.Context, int64) error
	}
}

func (s *Service) SetServiceLogDeleter(deleter interface {
	RevokeServiceLogs(context.Context, int64) error
}) {
	s.serviceLogDeleter = deleter
}

func NewService(repository *Repository, encryptionKey, djangoSecret string) (*Service, error) {
	encryptor, err := newSecretEncryptor(encryptionKey, djangoSecret)
	if err != nil {
		return nil, err
	}
	return &Service{repository: repository, encryptor: encryptor}, nil
}

// sqlStateError 是 PG 驱动错误类型都具备的接口：pgx 的 *pgconn.PgError 实现了
// SQLState() string。用接口断言而不是导入具体驱动，translate 就不必为「用哪个
// PG 驱动」这个还没定的问题绑定答案。若最终选 lib/pq（*pq.Error 只有 Code 字段、
// 没有这个方法），需要在这里补一个适配分支。
type sqlStateError interface {
	SQLState() string
}

// PG 的 SQLSTATE（MySQL 用数字错误号，两者的取值没有交集）。
const (
	pgUniqueViolation     = "23505" // unique_violation
	pgForeignKeyViolation = "23503" // foreign_key_violation
)

func translate(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var mysqlError *mysql.MySQLError
	if errors.As(err, &mysqlError) {
		switch mysqlError.Number {
		case 1205, 1213:
			// 可串行化写入可能被数据库中止；保留根因供日志定位，不自动重放整笔业务操作。
			return apperror.WithCause(ErrConcurrentWrite, err)
		case 1062:
			return duplicateError(err)
		case 1451:
			return ErrDeleteProtected
		case 1452:
			return ErrInvalidRelation
		case 3819:
			if strings.Contains(mysqlError.Message, "assets_application_port_chk_") {
				return apperror.WithCause(apperror.New(apperror.CodeInvalidArgument,
					"模板端口仍受旧数据库整数约束限制，请执行数据库迁移至 57 或以上版本后重试"), err)
			}
		}
	}
	var stateError sqlStateError
	if errors.As(err, &stateError) {
		switch stateError.SQLState() {
		case "40001", "40P01":
			return apperror.WithCause(ErrConcurrentWrite, err)
		case pgUniqueViolation:
			return duplicateError(err)
		case pgForeignKeyViolation:
			// MySQL 用 1451/1452 两个错误号区分「被引用不能删」和「关联不存在」，
			// PG 两者都是 23503，只能看报文：删除被引用行时 PG 报
			// "update or delete on table ..."，插入/更新指向不存在的父行时报
			// "insert or update on table ..."。message 依赖 PG 的 lc_messages（默认英文），
			// 认不出来时退到语义更宽的「关联资产不存在」，至少不会 500。
			if strings.Contains(err.Error(), "update or delete on table") {
				return ErrDeleteProtected
			}
			return ErrInvalidRelation
		}
	}
	return err
}

// duplicateError 把唯一约束冲突细分到"名称"还是"编码"。数据库报错里带着约束名
// （PG: unique constraint "..."；MySQL: for key '...'），据此区分。命中不了就退回笼统文案。
// 注意先判 code 约束，因为它的名字包含 name 约束名，作为子串会被误命中。
func duplicateError(err error) error {
	message := err.Error()
	if strings.Contains(message, "assets_dependency_scope_uniq") {
		return ErrDependencyDuplicate
	}
	if strings.Contains(message, "unique_host_application_instance") {
		return ErrDeploymentNameDuplicate
	}
	if strings.Contains(message, "unique_business_environment_service_code") {
		return ErrDuplicateCode
	}
	if strings.Contains(message, "unique_business_environment_service") {
		return ErrDuplicateName
	}
	return ErrDuplicate
}

func validNamed(name, code string) bool {
	return strings.TrimSpace(name) != "" && strings.TrimSpace(code) != ""
}

// splitBusinessSystemNames 拆分 GROUP_CONCAT(... SEPARATOR '||') 聚合出的关联业务系统名。
func splitBusinessSystemNames(raw sql.NullString) []string {
	if !raw.Valid || raw.String == "" {
		return []string{}
	}
	items := strings.Split(raw.String, "||")
	names := make([]string, 0, len(items))
	for _, item := range items {
		if item != "" {
			names = append(names, item)
		}
	}
	return names
}

// splitBusinessSystemIDs 拆分聚合出的关联业务系统 ID；解析失败的段跳过。
func splitBusinessSystemIDs(raw sql.NullString) []int64 {
	if !raw.Valid || raw.String == "" {
		return []int64{}
	}
	items := strings.Split(raw.String, "||")
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		if value, err := strconv.ParseInt(strings.TrimSpace(item), 10, 64); err == nil && value > 0 {
			ids = append(ids, value)
		}
	}
	return ids
}

// businessSystemIDsFromAny 处理 sqlc 对 COALESCE 子查询聚合列推导出的 interface{} 值。
func businessSystemIDsFromAny(value any) []int64 {
	switch raw := value.(type) {
	case string:
		return splitBusinessSystemIDs(sql.NullString{String: raw, Valid: true})
	case []byte:
		return splitBusinessSystemIDs(sql.NullString{String: string(raw), Valid: true})
	default:
		return []int64{}
	}
}

func project(row db.AssetsProject) Project {
	return Project{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, Code: row.Code, Owner: row.Owner, Enabled: row.Enabled}
}

func projectWithSystems(row db.ListProjectsRow) Project {
	return Project{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, Code: row.Code, Owner: row.Owner, Enabled: row.Enabled, BusinessSystemNames: splitBusinessSystemNames(row.BusinessSystemNames), BusinessSystems: splitBusinessSystemIDs(row.BusinessSystemIds)}
}
func (s *Service) ListProjects(ctx context.Context, search string, page pagination.Page) ([]Project, int64, error) {
	rows, count, err := s.repository.ListProjects(ctx, search, page)
	result := make([]Project, 0, len(rows))
	for _, row := range rows {
		result = append(result, projectWithSystems(row))
	}
	return result, count, translate(err)
}
func (s *Service) GetProject(ctx context.Context, id int64) (Project, error) {
	row, err := s.repository.GetProject(ctx, id)
	if err != nil {
		return Project{}, translate(err)
	}
	item := project(db.AssetsProject{ID: row.ID, CreateTime: row.CreateTime, UpdateTime: row.UpdateTime, Remark: row.Remark, Name: row.Name, Code: row.Code, Owner: row.Owner, Enabled: row.Enabled})
	item.BusinessSystemNames = splitBusinessSystemNames(nameRaw(row.BusinessSystemNames))
	item.BusinessSystems = businessSystemIDsFromAny(row.BusinessSystemIds)
	return item, nil
}

// nameRaw 将 GetProject 的聚合列（interface{}）归一为 sql.NullString。
func nameRaw(value any) sql.NullString {
	switch raw := value.(type) {
	case string:
		return sql.NullString{String: raw, Valid: true}
	case []byte:
		return sql.NullString{String: string(raw), Valid: true}
	default:
		return sql.NullString{}
	}
}
func (s *Service) CreateProject(ctx context.Context, input ProjectInput) (Project, error) {
	if !validNamed(input.Name, input.Code) {
		return Project{}, ErrInvalid
	}
	now := time.Now().UTC()
	id, err := s.repository.CreateProject(ctx, db.CreateProjectParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Owner: strings.TrimSpace(input.Owner), Enabled: enabled(input.Enabled)})
	if err != nil {
		return Project{}, translate(err)
	}
	return s.GetProject(ctx, id)
}
func (s *Service) UpdateProject(ctx context.Context, id int64, input ProjectInput) (Project, error) {
	current, err := s.repository.GetProject(ctx, id)
	if err != nil {
		return Project{}, translate(err)
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = current.Name
	}
	if strings.TrimSpace(input.Code) == "" {
		input.Code = current.Code
	}
	if input.Owner == "" {
		input.Owner = current.Owner
	}
	if input.Remark == nil {
		input.Remark = stringValue(current.Remark)
	}
	value := current.Enabled
	if input.Enabled != nil {
		value = *input.Enabled
	}
	err = s.repository.UpdateProject(ctx, db.UpdateProjectParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Owner: strings.TrimSpace(input.Owner), Enabled: value, ID: id})
	if err != nil {
		return Project{}, translate(err)
	}
	return s.GetProject(ctx, id)
}
func (s *Service) DeleteProject(ctx context.Context, id int64) error {
	if _, err := s.repository.GetProject(ctx, id); err != nil {
		return translate(err)
	}
	return translate(s.repository.DeleteProject(ctx, id))
}

func businessSystem(row db.ListBusinessSystemsRow) BusinessSystem {
	return BusinessSystem{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, Code: row.Code, Owner: row.Owner, Enabled: row.Enabled, Project: intValue(row.ProjectID), ProjectName: row.ProjectName, ProjectCode: row.ProjectCode}
}
func businessSystemDetail(row db.GetBusinessSystemRow) BusinessSystem {
	return BusinessSystem{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, Code: row.Code, Owner: row.Owner, Enabled: row.Enabled, Project: intValue(row.ProjectID), ProjectName: row.ProjectName, ProjectCode: row.ProjectCode}
}
func (s *Service) ListBusinessSystems(ctx context.Context, search string, projectID *int64, page pagination.Page) ([]BusinessSystem, int64, error) {
	rows, count, err := s.repository.ListBusinessSystems(ctx, search, projectID, page)
	result := make([]BusinessSystem, 0, len(rows))
	for _, row := range rows {
		result = append(result, businessSystem(row))
	}
	return result, count, translate(err)
}
func (s *Service) GetBusinessSystem(ctx context.Context, id int64) (BusinessSystem, error) {
	row, err := s.repository.GetBusinessSystem(ctx, id)
	return businessSystemDetail(row), translate(err)
}
func (s *Service) validateProject(ctx context.Context, id *int64) error {
	if id == nil {
		return ErrInvalidRelation
	}
	_, err := s.repository.GetProject(ctx, *id)
	if err != nil {
		return ErrInvalidRelation
	}
	return nil
}
func (s *Service) CreateBusinessSystem(ctx context.Context, input BusinessSystemInput) (BusinessSystem, error) {
	if !validNamed(input.Name, input.Code) || s.validateProject(ctx, input.Project) != nil {
		return BusinessSystem{}, ErrInvalidRelation
	}
	now := time.Now().UTC()
	id, err := s.repository.CreateBusinessSystem(ctx, db.CreateBusinessSystemParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Owner: strings.TrimSpace(input.Owner), Enabled: enabled(input.Enabled), ProjectID: nullInt(input.Project)})
	if err != nil {
		return BusinessSystem{}, translate(err)
	}
	return s.GetBusinessSystem(ctx, id)
}
func (s *Service) UpdateBusinessSystem(ctx context.Context, id int64, input BusinessSystemInput) (BusinessSystem, error) {
	current, err := s.repository.GetBusinessSystem(ctx, id)
	if err != nil {
		return BusinessSystem{}, translate(err)
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = current.Name
	}
	if strings.TrimSpace(input.Code) == "" {
		input.Code = current.Code
	}
	if input.Owner == "" {
		input.Owner = current.Owner
	}
	if input.Project == nil {
		input.Project = intValue(current.ProjectID)
	}
	if input.Remark == nil {
		input.Remark = stringValue(current.Remark)
	}
	if !validNamed(input.Name, input.Code) || s.validateProject(ctx, input.Project) != nil {
		return BusinessSystem{}, ErrInvalidRelation
	}
	value := current.Enabled
	if input.Enabled != nil {
		value = *input.Enabled
	}
	err = s.repository.UpdateBusinessSystem(ctx, db.UpdateBusinessSystemParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Owner: strings.TrimSpace(input.Owner), Enabled: value, ProjectID: nullInt(input.Project), ID: id})
	if err != nil {
		return BusinessSystem{}, translate(err)
	}
	return s.GetBusinessSystem(ctx, id)
}
func (s *Service) DeleteBusinessSystem(ctx context.Context, id int64) error {
	if _, err := s.repository.GetBusinessSystem(ctx, id); err != nil {
		return translate(err)
	}
	return translate(s.repository.DeleteBusinessSystem(ctx, id))
}

func environment(row db.AssetsBusinessEnvironment) BusinessEnvironment {
	return BusinessEnvironment{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, Code: row.Code, Order: row.Order, Owner: row.Owner, Enabled: row.Enabled}
}
func (s *Service) ListEnvironments(ctx context.Context, search string, page pagination.Page) ([]BusinessEnvironment, int64, error) {
	rows, count, err := s.repository.ListEnvironments(ctx, search, page)
	result := make([]BusinessEnvironment, 0, len(rows))
	for _, row := range rows {
		result = append(result, environment(row))
	}
	return result, count, translate(err)
}
func (s *Service) GetEnvironment(ctx context.Context, id int64) (BusinessEnvironment, error) {
	row, err := s.repository.GetEnvironment(ctx, id)
	return environment(row), translate(err)
}
func (s *Service) CreateEnvironment(ctx context.Context, input EnvironmentInput) (BusinessEnvironment, error) {
	if !validNamed(input.Name, input.Code) {
		return BusinessEnvironment{}, ErrInvalid
	}
	now := time.Now().UTC()
	id, err := s.repository.CreateEnvironment(ctx, db.CreateBusinessEnvironmentParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Order: input.Order, Owner: strings.TrimSpace(input.Owner), Enabled: enabled(input.Enabled)})
	if err != nil {
		return BusinessEnvironment{}, translate(err)
	}
	return s.GetEnvironment(ctx, id)
}
func (s *Service) UpdateEnvironment(ctx context.Context, id int64, input EnvironmentInput) (BusinessEnvironment, error) {
	current, err := s.repository.GetEnvironment(ctx, id)
	if err != nil {
		return BusinessEnvironment{}, translate(err)
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = current.Name
	}
	if strings.TrimSpace(input.Code) == "" {
		input.Code = current.Code
	}
	if input.Owner == "" {
		input.Owner = current.Owner
	}
	if input.Remark == nil {
		input.Remark = stringValue(current.Remark)
	}
	if input.Order == 0 {
		input.Order = current.Order
	}
	if !validNamed(input.Name, input.Code) {
		return BusinessEnvironment{}, ErrInvalid
	}
	value := current.Enabled
	if input.Enabled != nil {
		value = *input.Enabled
	}
	err = s.repository.UpdateEnvironment(ctx, db.UpdateBusinessEnvironmentParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), Order: input.Order, Owner: strings.TrimSpace(input.Owner), Enabled: value, ID: id})
	if err != nil {
		return BusinessEnvironment{}, translate(err)
	}
	return s.GetEnvironment(ctx, id)
}
func (s *Service) DeleteEnvironment(ctx context.Context, id int64) error {
	if _, err := s.repository.GetEnvironment(ctx, id); err != nil {
		return translate(err)
	}
	return translate(s.repository.DeleteEnvironment(ctx, id))
}

func credential(row db.AssetsCredential) Credential {
	password, privateKey := stringValue(row.Password), stringValue(row.PrivateKey)
	if password != nil && *password != "" {
		masked := secretMask
		password = &masked
	}
	if privateKey != nil && *privateKey != "" {
		masked := secretMask
		privateKey = &masked
	}
	return Credential{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: stringValue(row.Name), Password: password, PrivateKey: privateKey, AuthType: row.AuthType, Username: row.Username, Port: row.Port}
}
func (s *Service) ListCredentials(ctx context.Context, search string, page pagination.Page, includeApplication bool) ([]Credential, int64, error) {
	rows, count, err := s.repository.ListCredentials(ctx, search, page, includeApplication)
	result := make([]Credential, 0, len(rows))
	for _, row := range rows {
		result = append(result, credential(row))
	}
	return result, count, translate(err)
}
func (s *Service) GetCredential(ctx context.Context, id int64) (Credential, error) {
	row, err := s.repository.GetCredential(ctx, id)
	return credential(row), translate(err)
}
func (s *Service) credentialParams(input CredentialInput, current *db.AssetsCredential) (sql.NullString, sql.NullString, error) {
	if input.AuthType == credentialAuthApplicationPassword {
		if current != nil && (input.Password == nil || *input.Password == secretMask) {
			if !current.Password.Valid || current.Password.String == "" {
				return sql.NullString{}, sql.NullString{}, ErrInvalid
			}
			return current.Password, sql.NullString{}, nil
		}
		if input.Password == nil || *input.Password == "" || *input.Password == secretMask ||
			len(*input.Password) > 300 || strings.ContainsRune(*input.Password, 0) {
			return sql.NullString{}, sql.NullString{}, ErrInvalid
		}
		encrypted, err := s.encryptor.encryptPlaintext(*input.Password)
		return sql.NullString{String: encrypted, Valid: err == nil}, sql.NullString{}, err
	}
	password := nullString(input.Password)
	privateKey := nullString(input.PrivateKey)
	if current != nil {
		if input.Password == nil || *input.Password == secretMask {
			password = current.Password
		}
		if input.PrivateKey == nil || *input.PrivateKey == secretMask {
			privateKey = current.PrivateKey
		}
	}
	if password.Valid && password.String != "" && (!strings.HasPrefix(password.String, encryptedPrefix)) {
		encrypted, err := s.encryptor.Encrypt(password.String)
		if err != nil {
			return sql.NullString{}, sql.NullString{}, err
		}
		password.String = encrypted
	}
	return password, privateKey, nil
}

const credentialAuthApplicationPassword = 3

func isSSHCredential(authType int32) bool {
	return authType == 1 || authType == 2
}

func validateCredential(input CredentialInput) bool {
	if input.AuthType == credentialAuthApplicationPassword {
		return input.Name != nil && strings.TrimSpace(*input.Name) != "" &&
			input.Username == "" && input.Port == 0 && (input.PrivateKey == nil || *input.PrivateKey == "")
	}
	return strings.TrimSpace(input.Username) != "" && isSSHCredential(input.AuthType) && input.Port > 0 && input.Port <= 65535 && (input.PrivateKey == nil || len(*input.PrivateKey) <= 8192)
}
func (s *Service) newCredentialParams(input CredentialInput) (db.CreateCredentialParams, error) {
	if !validateCredential(input) {
		return db.CreateCredentialParams{}, ErrInvalid
	}
	password, privateKey, err := s.credentialParams(input, nil)
	if err != nil {
		return db.CreateCredentialParams{}, err
	}
	now := time.Now().UTC()
	return db.CreateCredentialParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Name: nullString(input.Name), Password: password, PrivateKey: privateKey, AuthType: input.AuthType, Username: strings.TrimSpace(input.Username), Port: input.Port}, nil
}
func (s *Service) CreateCredential(ctx context.Context, input CredentialInput) (Credential, error) {
	params, err := s.newCredentialParams(input)
	if err != nil {
		return Credential{}, err
	}
	id, err := s.repository.CreateCredential(ctx, params)
	if err != nil {
		return Credential{}, translate(err)
	}
	return s.GetCredential(ctx, id)
}
func (s *Service) UpdateCredential(ctx context.Context, id int64, input CredentialInput) (Credential, error) {
	current, err := s.repository.GetCredential(ctx, id)
	if err != nil {
		return Credential{}, translate(err)
	}
	if input.Name == nil {
		input.Name = stringValue(current.Name)
	}
	if input.Username == "" {
		input.Username = current.Username
	}
	if input.Port == 0 {
		input.Port = current.Port
	}
	if input.AuthType == 0 {
		input.AuthType = current.AuthType
	}
	if (input.AuthType == credentialAuthApplicationPassword) != (current.AuthType == credentialAuthApplicationPassword) {
		return Credential{}, ErrInvalid
	}
	if input.Remark == nil {
		input.Remark = stringValue(current.Remark)
	}
	if !validateCredential(input) {
		return Credential{}, ErrInvalid
	}
	password, privateKey, err := s.credentialParams(input, &current)
	if err != nil {
		return Credential{}, err
	}
	err = s.repository.UpdateCredential(ctx, db.UpdateCredentialParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Name: nullString(input.Name), Password: password, PrivateKey: privateKey, AuthType: input.AuthType, Username: strings.TrimSpace(input.Username), Port: input.Port, ID: id})
	if err != nil {
		return Credential{}, translate(err)
	}
	return s.GetCredential(ctx, id)
}
func (s *Service) DeleteCredential(ctx context.Context, id int64) error {
	if _, err := s.repository.GetCredential(ctx, id); err != nil {
		return translate(err)
	}
	return translate(s.repository.DeleteCredential(ctx, id))
}
func (s *Service) DeleteCredentials(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return ErrInvalid
	}
	return s.repository.DeleteCredentials(ctx, ids)
}

func hostGroup(row db.ListHostGroupsRow) HostGroup {
	return HostGroup{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, HostCount: row.HostCount}
}
func hostGroupDetail(row db.GetHostGroupRow) HostGroup {
	return HostGroup{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, HostCount: row.HostCount}
}
func (s *Service) ListHostGroups(ctx context.Context, search string, page pagination.Page) ([]HostGroup, int64, error) {
	rows, count, err := s.repository.ListHostGroups(ctx, search, page)
	result := make([]HostGroup, 0, len(rows))
	for _, row := range rows {
		result = append(result, hostGroup(row))
	}
	return result, count, translate(err)
}
func (s *Service) GetHostGroup(ctx context.Context, id int64) (HostGroup, error) {
	row, err := s.repository.GetHostGroup(ctx, id)
	return hostGroupDetail(row), translate(err)
}
func (s *Service) HostGroupTree(ctx context.Context) ([]HostGroup, error) {
	rows, err := s.repository.ListAllHostGroups(ctx)
	if err != nil {
		return nil, translate(err)
	}
	return buildHostGroupOptions(rows), nil
}

func buildHostGroupOptions(rows []db.ListAllHostGroupsRow) []HostGroup {
	result := make([]HostGroup, 0, len(rows))
	for _, row := range rows {
		result = append(result, HostGroup{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Name: row.Name, HostCount: row.HostCount})
	}
	return result
}
func (s *Service) CreateHostGroup(ctx context.Context, input HostGroupInput) (HostGroup, error) {
	if strings.TrimSpace(input.Name) == "" {
		return HostGroup{}, ErrInvalid
	}
	if input.ParentID != nil {
		return HostGroup{}, ErrGroupParent
	}
	now := time.Now().UTC()
	id, err := s.repository.CreateHostGroup(ctx, db.CreateHostGroupParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name)})
	if err != nil {
		return HostGroup{}, translate(err)
	}
	return s.GetHostGroup(ctx, id)
}
func (s *Service) UpdateHostGroup(ctx context.Context, id int64, input HostGroupInput) (HostGroup, error) {
	if input.ParentID != nil {
		return HostGroup{}, ErrGroupParent
	}
	current, err := s.repository.GetHostGroup(ctx, id)
	if err != nil {
		return HostGroup{}, translate(err)
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = current.Name
	}
	if input.Remark == nil {
		input.Remark = stringValue(current.Remark)
	}
	err = s.repository.UpdateHostGroup(ctx, db.UpdateHostGroupParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Name: strings.TrimSpace(input.Name), ID: id})
	if err != nil {
		return HostGroup{}, translate(err)
	}
	return s.GetHostGroup(ctx, id)
}
func (s *Service) DeleteHostGroup(ctx context.Context, id int64) error {
	if _, err := s.repository.GetHostGroup(ctx, id); err != nil {
		return translate(err)
	}
	return translate(s.repository.DeleteHostGroup(ctx, id))
}

// hostSystemInfo 组装列表/详情共用的 system 摘要（Django HostListSerializer.get_system 契约）：
// Agent 状态属于 Host 本身，不能因为没有 system 快照而丢失，agent_last_seen_at 取 host 最近一次 agent 在线（gRPC 会话建立/回连）的时间。
func hostSystemInfo(row db.ListHostsRow) *HostSystemInfo {
	return &HostSystemInfo{
		Hostname:        nullStringPtr(row.SystemHostname),
		AgentVersion:    nullStringPtr(row.SystemAgentVersion),
		AgentLastSeenAt: timeValue(row.AgentOnlineTime),
		AgentOnline:     row.AgentOnline,
	}
}

func hostHardwareInfo(row db.ListHostsRow) *HostHardwareInfo {
	if !row.CpuCores.Valid && !row.MemoryGb.Valid && !row.CpuModel.Valid {
		return nil
	}
	return &HostHardwareInfo{
		CpuCores:     nullInt32Ptr(row.CpuCores),
		CpuModel:     nullStringPtr(row.CpuModel),
		MemoryGB:     nullFloat64Ptr(row.MemoryGb),
		DiskTotalGB:  nullFloat64Ptr(row.DiskTotalGb),
		Architecture: nullStringPtr(row.Architecture),
	}
}

func host(row db.ListHostsRow) Host {
	return Host{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Status: row.Status, InstanceID: stringValue(row.InstanceID), IP: stringValue(row.Ip), IsDeletedInCloud: row.IsDeletedInCloud, CloudAccount: intValue(row.CloudAccountID), Group: intValue(row.GroupID), GroupName: row.GroupName, InstanceName: stringValue(row.InstanceName), CollectStatus: row.CollectStatus, CollectMessage: row.CollectMessage, CollectTime: timeValue(row.CollectTime), AgentOnline: row.AgentOnline, AgentOnlineTime: timeValue(row.AgentOnlineTime), WebSSHDefaultUsername: row.WebsshDefaultUsername, WebSSHLoginUsers: row.WebsshLoginUsers, Environment: intValue(row.EnvironmentID), EnvironmentName: row.EnvironmentName,
		System:        hostSystemInfo(row),
		Hardware:      hostHardwareInfo(row),
		OsType:        nullStringPtr(row.SystemOsType),
		OsVersion:     nullStringPtr(row.SystemOsVersion),
		KernelVersion: nullStringPtr(row.SystemKernelVersion),
	}
}
func hostDetail(row db.GetHostRow) Host {
	return Host{ID: row.ID, CreateTime: timestamp(row.CreateTime), UpdateTime: timestamp(row.UpdateTime), Remark: stringValue(row.Remark), Status: row.Status, InstanceID: stringValue(row.InstanceID), IP: stringValue(row.Ip), IsDeletedInCloud: row.IsDeletedInCloud, CloudAccount: intValue(row.CloudAccountID), Group: intValue(row.GroupID), GroupName: row.GroupName, InstanceName: stringValue(row.InstanceName), CollectStatus: row.CollectStatus, CollectMessage: row.CollectMessage, CollectTime: timeValue(row.CollectTime), AgentOnline: row.AgentOnline, AgentOnlineTime: timeValue(row.AgentOnlineTime), WebSSHDefaultUsername: row.WebsshDefaultUsername, WebSSHLoginUsers: row.WebsshLoginUsers, Environment: intValue(row.EnvironmentID), EnvironmentName: row.EnvironmentName}
}
func (s *Service) ListHosts(ctx context.Context, search string, groupID, environmentID int64, page pagination.Page, ordering string) ([]Host, int64, error) {
	rows, count, err := s.repository.ListHosts(ctx, search, groupID, environmentID, page, ordering)
	result := make([]Host, 0, len(rows))
	for _, row := range rows {
		result = append(result, host(row))
	}
	return result, count, translate(err)
}

func (s *Service) HostStatistics(ctx context.Context, groupID, environmentID int64, isOnline func(string) bool) (HostStatistics, error) {
	summary, rows, err := s.repository.HostStatistics(ctx, groupID, environmentID)
	if err != nil {
		return HostStatistics{}, translate(err)
	}
	statistics := HostStatistics{
		TotalHosts:        summary.TotalHosts,
		RecognizedOSHosts: summary.RecognizedOsHosts,
		OSVersions:        make([]HostStatisticsItem, 0),
		Kernels:           make([]HostStatisticsItem, 0),
		Architectures:     make([]HostStatisticsItem, 0),
		AgentVersions:     make([]HostStatisticsItem, 0),
	}
	for _, row := range rows {
		category := hostStatisticsString(row.Category)
		version := hostStatisticsString(row.Version)
		switch row.Dimension {
		case "os":
			statistics.OSVersions = append(statistics.OSVersions, HostStatisticsItem{
				Name: category, Version: version, Count: row.HostCount,
			})
		case "kernel":
			statistics.Kernels = append(statistics.Kernels, HostStatisticsItem{
				Name: version, Count: row.HostCount,
			})
		case "architecture":
			statistics.Architectures = append(statistics.Architectures, HostStatisticsItem{
				Name: version, Count: row.HostCount,
			})
		case "agent":
			statistics.AgentVersions = append(statistics.AgentVersions, HostStatisticsItem{
				Name: version, Count: row.HostCount,
			})
		}
	}
	sortHostStatisticsItems(statistics.OSVersions)
	sortHostStatisticsItems(statistics.Kernels)
	sortHostStatisticsItems(statistics.Architectures)
	sortHostStatisticsItems(statistics.AgentVersions)
	statusRows, err := s.repository.queries.ListHostStatisticsStatus(ctx)
	if err != nil {
		return HostStatistics{}, translate(err)
	}
	statistics.AgentStatus = map[string]int64{"online": 0, "disconnected": 0, "never_connected": 0}
	statistics.CollectionStatus = map[string]int64{"collected": 0, "failed": 0, "never_collected": 0}
	groups, environments := map[int64]string{}, map[int64]string{}
	for _, row := range statusRows {
		if row.GroupID.Valid {
			groups[row.GroupID.Int64] = row.GroupName
		}
		if row.EnvironmentID.Valid {
			environments[row.EnvironmentID.Int64] = row.EnvironmentName
		}
		if (groupID != 0 && row.GroupID.Int64 != groupID) || (environmentID != 0 && row.EnvironmentID.Int64 != environmentID) {
			continue
		}
		statistics.AgentStatus[hostAgentStatus(isOnline(strings.TrimSpace(row.InstanceName.String)), row.AgentOnlineTime.Valid)]++
		statistics.CollectionStatus[hostCollectionStatus(row.CollectStatus, row.CollectTime.Valid)]++
	}
	statistics.Groups = hostStatisticsOptions(groups)
	statistics.Environments = hostStatisticsOptions(environments)
	return statistics, nil
}

func hostAgentStatus(online, seen bool) string {
	if online {
		return "online"
	}
	if seen {
		return "disconnected"
	}
	return "never_connected"
}

func hostCollectionStatus(status string, collected bool) string {
	if status == "failed" {
		return "failed"
	}
	if collected {
		return "collected"
	}
	return "never_collected"
}

func hostStatisticsOptions(names map[int64]string) []HostStatisticsOption {
	options := make([]HostStatisticsOption, 0, len(names))
	for id, name := range names {
		options = append(options, HostStatisticsOption{ID: id, Name: name})
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].Name == options[j].Name {
			return options[i].ID < options[j].ID
		}
		return options[i].Name < options[j].Name
	})
	return options
}

func hostStatisticsString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case []byte:
		return strings.TrimSpace(string(typed))
	default:
		return ""
	}
}

func sortHostStatisticsItems(items []HostStatisticsItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Version < items[j].Version
	})
}

func (s *Service) GetHost(ctx context.Context, id int64) (Host, error) {
	row, err := s.repository.GetHost(ctx, id)
	return hostDetail(row), translate(err)
}
func (s *Service) validateHostInput(ctx context.Context, input HostInput) error {
	if input.IP != nil && *input.IP != "" && net.ParseIP(*input.IP) == nil {
		return ErrInvalid
	}
	if input.GroupID != nil {
		if _, err := s.repository.GetHostGroup(ctx, *input.GroupID); err != nil {
			return ErrInvalidRelation
		}
	}
	if input.Environment != nil {
		if _, err := s.repository.GetEnvironment(ctx, *input.Environment); err != nil {
			return ErrInvalidRelation
		}
	}
	return nil
}
func (s *Service) validateHostPatch(ctx context.Context, patch HostPatchInput) error {
	if patch.IP.Present && patch.IP.Value != nil && *patch.IP.Value != "" && net.ParseIP(*patch.IP.Value) == nil {
		return ErrInvalid
	}
	if patch.GroupID.Present && patch.GroupID.Value != nil {
		if _, err := s.repository.GetHostGroup(ctx, *patch.GroupID.Value); err != nil {
			return ErrInvalidRelation
		}
	}
	if patch.Environment.Present && patch.Environment.Value != nil {
		if _, err := s.repository.GetEnvironment(ctx, *patch.Environment.Value); err != nil {
			return ErrInvalidRelation
		}
	}
	return nil
}

// checkHostIPUnique 校验主机 IP 必填且未被其他主机占用。
func (s *Service) checkHostIPUnique(ctx context.Context, ip *string, excludeHostID int64) error {
	value := ""
	if ip != nil {
		value = strings.TrimSpace(*ip)
	}
	if value == "" {
		return ErrHostIPRequired
	}
	exists, err := s.repository.HostIPExists(ctx, value, excludeHostID)
	if err != nil {
		return err
	}
	if exists {
		return ErrHostIPDuplicate
	}
	return nil
}

// checkInstanceNameUnique 校验 instance_name 必填且全局唯一（dj-agent 的
// DJ_AGENT_INSTANCE_NAME 全局标识即来源此字段）。
func (s *Service) checkInstanceNameUnique(ctx context.Context, instanceName string, excludeHostID int64) error {
	value := strings.TrimSpace(instanceName)
	if value == "" {
		return ErrHostInstanceNameRequired
	}
	exists, err := s.repository.InstanceNameExists(ctx, value, excludeHostID)
	if err != nil {
		return err
	}
	if exists {
		return ErrHostInstanceNameDuplicate
	}
	return nil
}

// normalizeHostInput 归一化主机输入里参与比较的字段：实例名与 IP 先去掉首尾空白，
// 再走必填/格式/唯一性校验。否则「带空白的 IP 被 net.ParseIP 判非法」与
// 「带空白的实例名被当成另一个标识」会各自表现成难查的坑。
func normalizeHostInput(input *HostInput) {
	input.InstanceName = strings.TrimSpace(input.InstanceName)
	if input.IP != nil {
		value := strings.TrimSpace(*input.IP)
		input.IP = &value
	}
}

func normalizeWebSSH(input *HostInput) {
	users := strings.Fields(input.WebSSHLoginUsers)
	if len(users) == 0 {
		users = []string{"root"}
	}
	input.WebSSHLoginUsers = strings.Join(users, " ")
	if !contains(users, input.WebSSHDefaultUsername) {
		input.WebSSHDefaultUsername = users[0]
	}
}
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func mergePatchValue[T any](field PatchField[T], current *T) *T {
	if field.Present {
		return field.Value
	}
	return current
}
func mergeHostPatch(current db.GetHostRow, patch HostPatchInput) (HostInput, error) {
	status := current.Status
	if patch.Status.Present {
		if patch.Status.Value == nil {
			return HostInput{}, ErrInvalid
		}
		status = *patch.Status.Value
	}
	isDeletedInCloud := current.IsDeletedInCloud
	if patch.IsDeletedInCloud.Present {
		if patch.IsDeletedInCloud.Value == nil {
			return HostInput{}, ErrInvalid
		}
		isDeletedInCloud = *patch.IsDeletedInCloud.Value
	}
	webSSHDefaultUsername := current.WebsshDefaultUsername
	if patch.WebSSHDefaultUsername.Present {
		if patch.WebSSHDefaultUsername.Value == nil {
			return HostInput{}, ErrInvalid
		}
		webSSHDefaultUsername = *patch.WebSSHDefaultUsername.Value
	}
	webSSHLoginUsers := current.WebsshLoginUsers
	if patch.WebSSHLoginUsers.Present {
		if patch.WebSSHLoginUsers.Value == nil {
			return HostInput{}, ErrInvalid
		}
		webSSHLoginUsers = *patch.WebSSHLoginUsers.Value
	}
	mergedInstanceName := ""
	if patch.InstanceName.Present {
		if patch.InstanceName.Value == nil {
			return HostInput{}, ErrInvalid
		}
		mergedInstanceName = *patch.InstanceName.Value
	} else if current.InstanceName.Valid {
		mergedInstanceName = current.InstanceName.String
	}

	return HostInput{
		InstanceName:          mergedInstanceName,
		IP:                    mergePatchValue(patch.IP, stringValue(current.Ip)),
		InstanceID:            mergePatchValue(patch.InstanceID, stringValue(current.InstanceID)),
		Environment:           mergePatchValue(patch.Environment, intValue(current.EnvironmentID)),
		CloudAccount:          mergePatchValue(patch.CloudAccount, intValue(current.CloudAccountID)),
		GroupID:               mergePatchValue(patch.GroupID, intValue(current.GroupID)),
		Status:                status,
		IsDeletedInCloud:      isDeletedInCloud,
		WebSSHDefaultUsername: webSSHDefaultUsername,
		WebSSHLoginUsers:      webSSHLoginUsers,
		Remark:                mergePatchValue(patch.Remark, stringValue(current.Remark)),
	}, nil
}
func (s *Service) CreateHost(ctx context.Context, input HostInput) (Host, error) {
	normalizeHostInput(&input)
	if err := s.validateHostInput(ctx, input); err != nil {
		return Host{}, err
	}
	// 主机的双重唯一标识：instance_name 与 ip 均须全局唯一且非空。实例名是业务标识，
	// 也是 dj-agent 的全局标识（DJ_AGENT_INSTANCE_NAME）；IP 是寻址标识。
	if err := s.checkInstanceNameUnique(ctx, input.InstanceName, 0); err != nil {
		return Host{}, err
	}
	if err := s.checkHostIPUnique(ctx, input.IP, 0); err != nil {
		return Host{}, err
	}
	normalizeWebSSH(&input)
	if input.Status == "" {
		input.Status = "running"
	}
	now := time.Now().UTC()
	id, err := s.repository.CreateHost(ctx, db.CreateHostParams{CreateTime: now, UpdateTime: now, Remark: nullString(input.Remark), Status: input.Status, InstanceID: nullString(input.InstanceID), Ip: nullString(input.IP), IsDeletedInCloud: input.IsDeletedInCloud, CloudAccountID: nullInt(input.CloudAccount), GroupID: nullInt(input.GroupID), InstanceName: sql.NullString{String: input.InstanceName, Valid: true}, CollectStatus: "unknown", CollectMessage: "", WebsshDefaultUsername: input.WebSSHDefaultUsername, WebsshLoginUsers: input.WebSSHLoginUsers, EnvironmentID: nullInt(input.Environment)})
	if err != nil {
		return Host{}, translate(err)
	}
	return s.GetHost(ctx, id)
}
func (s *Service) UpdateHost(ctx context.Context, id int64, input HostInput) (Host, error) {
	current, err := s.repository.GetHost(ctx, id)
	if err != nil {
		return Host{}, translate(err)
	}
	if err = s.validateHostInput(ctx, input); err != nil {
		return Host{}, err
	}
	return s.updateHost(ctx, id, current, input)
}
func (s *Service) PatchHost(ctx context.Context, id int64, patch HostPatchInput) (Host, error) {
	current, err := s.repository.GetHost(ctx, id)
	if err != nil {
		return Host{}, translate(err)
	}
	if err = s.validateHostPatch(ctx, patch); err != nil {
		return Host{}, err
	}
	input, err := mergeHostPatch(current, patch)
	if err != nil {
		return Host{}, err
	}
	return s.updateHost(ctx, id, current, input)
}
func (s *Service) updateHost(ctx context.Context, id int64, current db.GetHostRow, input HostInput) (Host, error) {
	normalizeHostInput(&input)
	// 主机的双重唯一标识在变更时同样要校验。
	if err := s.checkInstanceNameUnique(ctx, input.InstanceName, id); err != nil {
		return Host{}, err
	}
	if err := s.checkHostIPUnique(ctx, input.IP, id); err != nil {
		return Host{}, err
	}
	normalizeWebSSH(&input)
	if input.Status == "" {
		input.Status = current.Status
	}
	err := s.repository.UpdateHost(ctx, db.UpdateHostParams{UpdateTime: time.Now().UTC(), Remark: nullString(input.Remark), Status: input.Status, InstanceID: nullString(input.InstanceID), Ip: nullString(input.IP), IsDeletedInCloud: input.IsDeletedInCloud, CloudAccountID: nullInt(input.CloudAccount), GroupID: nullInt(input.GroupID), InstanceName: sql.NullString{String: input.InstanceName, Valid: true}, CollectStatus: current.CollectStatus, CollectMessage: current.CollectMessage, CollectTime: current.CollectTime, AgentOnline: current.AgentOnline, AgentOnlineTime: current.AgentOnlineTime, WebsshDefaultUsername: input.WebSSHDefaultUsername, WebsshLoginUsers: input.WebSSHLoginUsers, EnvironmentID: nullInt(input.Environment), ID: id})
	if err != nil {
		return Host{}, translate(err)
	}
	return s.GetHost(ctx, id)
}
func (s *Service) DeleteHost(ctx context.Context, id int64) error {
	return translate(s.repository.DeleteHost(ctx, id))
}
func (s *Service) DeleteHosts(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return ErrInvalid
	}
	return s.repository.DeleteHosts(ctx, ids)
}

func nullStringPtr(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func nullInt32Ptr(value sql.NullInt32) *int32 {
	if !value.Valid {
		return nil
	}
	return &value.Int32
}

func nullFloat64Ptr(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	return &value.Float64
}
