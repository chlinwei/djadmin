package inspection

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/opapolicy"

	"github.com/gin-gonic/gin"
)

const CredentialAuthorizePermission = "inspection:credentials:authorize"
const credentialExecutionUnavailable = "当前未启用应用密码下发，此检查项未执行"

type bindingCredentialGrant struct {
	ServiceID    int64            `json:"service_id,omitempty"`
	Inputs       map[string]bool  `json:"inputs,omitempty"`
	Version      string           `json:"version"`
	References   map[string]int64 `json:"references"`
	AuthorizedBy string           `json:"authorized_by"`
	AuthorizedAt time.Time        `json:"authorized_at"`
}

type bindingCredentialReview struct {
	Slots           []string                                         `json:"slots"`
	Version         string                                           `json:"version"`
	Grant           *bindingCredentialGrant                          `json:"grant"`
	UncoveredInputs bool                                             `json:"uncovered_inputs,omitempty"`
	Options         []db.ListInspectionApplicationPasswordOptionsRow `json:"options"`
	Checks          []bindingCredentialCheck                         `json:"checks"`
	Mount           gin.H                                            `json:"mount"`
	Targets         []credentialTargetReview                         `json:"targets,omitempty"`
	rendered        map[string]bool
	serviceID       int64
	inputsByPlan    map[string]string
	enabled         bool
}

type credentialTargetReview struct {
	HostID int64  `json:"host_id"`
	Host   string `json:"host"`
	IP     string `json:"ip"`
	Check  gin.H  `json:"check"`
}

type bindingCredentialCheck struct {
	ID     int64          `json:"id"`
	Name   string         `json:"name"`
	Config map[string]any `json:"config"`
}

func hasCredentialInput(config map[string]any) bool {
	for _, field := range []string{"input_commands", "input_files"} {
		entries, _ := config[field].([]any)
		for _, entry := range entries {
			item, _ := entry.(map[string]any)
			if _, exists := item["credential_env"]; exists {
				return true
			}
		}
	}
	return false
}

type credentialInputObserver func(map[string]string, string) error

func reviewBindingCredentials(ctx context.Context, queries *db.Queries, taskID, bindingID int64, observe credentialInputObserver) (bindingCredentialReview, error) {
	var review bindingCredentialReview
	task, err := queries.GetInspectionTaskRunState(ctx, taskID)
	if err != nil {
		return review, err
	}
	rows, err := queries.ListInspectionTaskBindings(ctx, taskID)
	if err != nil {
		return review, err
	}
	index := slices.IndexFunc(rows, func(row db.ListInspectionTaskBindingsRow) bool { return row.BindingID == bindingID })
	if index < 0 {
		return review, sql.ErrNoRows
	}
	binding := mountBindingFromRow(rows[index])
	if binding.MountType == mountService && binding.ServiceID.Valid {
		review.serviceID = binding.ServiceID.Int64
	}
	shared, err := decodeSharedEnvironment(rows[index].SharedEnv)
	if err != nil {
		return review, err
	}
	review.enabled = task.Enabled && binding.Enabled
	review.Mount = binding.mountSummary()
	review.Mount["task_project_id"], review.Mount["task_environment_id"] = task.ProjectID, task.EnvironmentID
	review.Mount["param_values"] = binding.ParamValues
	checks, err := queries.ListInspectionCredentialReviewChecks(ctx, binding.ID)
	if err != nil {
		return review, err
	}
	review.Checks = make([]bindingCredentialCheck, 0, len(checks))
	slots := map[string]bool{}
	for _, check := range checks {
		item := bindingCredentialCheck{ID: check.ID, Name: check.Name}
		if err := json.Unmarshal(check.Config, &item.Config); err != nil {
			return review, err
		}
		item.Config, err = renderCheckEnvironment(item.Config, shared)
		if err != nil {
			return review, fmt.Errorf("检查项 %s：%w", check.Name, err)
		}
		if !hasCredentialInput(item.Config) {
			continue
		}
		review.Checks = append(review.Checks, item)
		if message := opapolicy.ValidateInspection(item.Config); message != "" {
			return review, errors.New(message)
		}
		commands, _ := item.Config["input_commands"].([]any)
		for _, command := range commands {
			input, _ := command.(map[string]any)
			names, _ := input["credential_env"].([]any)
			for _, raw := range names {
				if name, ok := raw.(string); ok {
					slots[name] = true
				}
			}
		}
	}
	review.Slots = make([]string, 0, len(slots))
	for name := range slots {
		review.Slots = append(review.Slots, name)
	}
	slices.Sort(review.Slots)
	scope := taskScope{task.ProjectID, task.EnvironmentID}
	review.Version, err = bindingCredentialVersion(scope, binding, review.Checks)
	if err != nil {
		return review, err
	}
	if len(review.Slots) > 0 {
		if message, err := scope.validateBinding(ctx, queries, binding); err != nil || message != "" {
			if err != nil {
				return review, err
			}
			return review, errors.New(message)
		}
		if err := review.resolveTargets(ctx, queries, binding, observe); err != nil {
			return review, err
		}
	}
	raw, err := queries.GetInspectionBindingCredentialGrant(ctx, db.GetInspectionBindingCredentialGrantParams{TaskID: taskID, BindingID: bindingID})
	if err != nil {
		return review, err
	}
	var grant bindingCredentialGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return review, err
	}
	if grant.Version != "" {
		review.Grant = &grant
		if grant.ServiceID != 0 {
			for key := range review.rendered {
				if review.validatePlan(key) != nil {
					review.UncoveredInputs = true
					break
				}
			}
		}
	}
	if len(review.Slots) > 0 {
		review.Options, err = queries.ListInspectionApplicationPasswordOptions(ctx)
	}
	return review, err
}

func (review *bindingCredentialReview) resolveTargets(ctx context.Context, queries *db.Queries, binding mountBinding, observe credentialInputObserver) error {
	for _, item := range review.Checks {
		if hasCredentialInput(item.Config) {
			binding.Checks = append(binding.Checks, runCheck{Name: item.Name, Config: item.Config})
		}
	}
	targets, err := resolveMounts(ctx, queries, []mountBinding{binding})
	if err != nil {
		return err
	}
	review.rendered = map[string]bool{}
	review.inputsByPlan = map[string]string{}
	for _, target := range targets {
		for _, set := range target.CheckSets {
			params, missing := resolveCheckParams(binding, set.Context)
			if len(missing) != 0 {
				return errors.New("巡检参数缺失，无法审阅凭据命令")
			}
			for _, check := range binding.Checks {
				rendered, err := reviewedCredentialCheck(target, compileAgentCheck(set.Context, check, 0, 0, params))
				if err != nil {
					return err
				}
				review.Targets = append(review.Targets, rendered)
				key, err := credentialDigest(rendered)
				if err != nil {
					return err
				}
				review.rendered[key] = true
				if review.serviceID != 0 {
					inputs := credentialInputs(check.Config, set.Context, params)
					profile, err := credentialDigest(inputs)
					if err != nil {
						return err
					}
					review.inputsByPlan[key] = profile
					if observe != nil {
						if err := observe(inputs, profile); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	review.Version, err = credentialDigest(struct {
		Base    string
		Targets []credentialTargetReview
	}{review.Version, review.Targets})
	return err
}

func reviewedCredentialCheck(target runTarget, compiled gin.H) (credentialTargetReview, error) {
	if _, ok := compiled["config"].(gin.H); !ok {
		return credentialTargetReview{}, errors.New("凭据检查配置无效")
	}
	check := make(gin.H, len(compiled)-1)
	for key, value := range compiled {
		if key != "key" {
			check[key] = value
		}
	}
	return credentialTargetReview{target.HostID, target.HostInstanceName, target.HostIP, check}, nil
}

func bindingCredentialVersion(scope taskScope, binding mountBinding, checks []bindingCredentialCheck) (string, error) {
	// Group saves can recreate check rows without changing the approved recipients or commands.
	type approvedCheck struct {
		Name   string
		Config map[string]any
	}
	approved := make([]approvedCheck, 0, len(checks))
	for _, check := range checks {
		approved = append(approved, approvedCheck{check.Name, check.Config})
	}
	state := struct {
		Project, Environment int64
		Binding              mountBinding
		Checks               []approvedCheck
	}{scope.projectID, scope.environmentID, binding, approved}
	return credentialDigest(state)
}

func credentialDigest(state any) (string, error) {
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Group editors are credential-authorized. Asset and task editors are not: pin only
// their inputs to the Shell program, rather than pinning every host and the group editor's code.
func credentialInputs(config map[string]any, target runTarget, params map[string]string) map[string]string {
	inputs := map[string]string{}
	for _, field := range []string{"input_commands", "input_files"} {
		entries, _ := config[field].([]any)
		for _, entry := range entries {
			item, _ := entry.(map[string]any)
			for _, name := range []string{"exec", "path"} {
				if source, ok := item[name].(string); ok {
					resolveVariablesWithInputs(source, target, params, inputs)
				}
			}
		}
	}
	user, _ := config["run_user"].(string)
	if first(resolveVariablesWithInputs(user, target, params, inputs)) == "" {
		inputs["default_run_user"] = first(target.RunUser, "root")
	}
	return inputs
}

// Only carry approvals from the pre-save grant. A second host's unapproved inputs must
// not become trusted just because another host used an approved combination in this save.
func carryLiteralApproval(approved, additions map[string]bool, previous map[string]string, inputs map[string]string, digest string) error {
	if approved[digest] {
		return nil
	}
	before := maps.Clone(inputs)
	changed := false
	for key, value := range previous {
		if _, used := before[key]; used {
			before[key] = value
			changed = true
		}
	}
	if changed {
		oldDigest, err := credentialDigest(before)
		if err != nil {
			return err
		}
		if approved[oldDigest] {
			additions[digest] = true
		}
	}
	return nil
}

func approveSavedLiterals(c *gin.Context, queries *db.Queries, taskID int64, old mountBinding, updated json.RawMessage) error {
	claims, _ := identity.ClaimsFromContext(c)
	if old.MountType != mountService || !middleware.HasPermission(claims, "inspection:view") || !middleware.HasPermission(claims, "inspection:tasks:update") ||
		!middleware.HasPermission(claims, CredentialAuthorizePermission) {
		return nil
	}
	var before, after map[string]paramAssignment
	if err := json.Unmarshal(old.ParamValues, &before); err != nil {
		return err
	}
	if err := json.Unmarshal(updated, &after); err != nil {
		return err
	}
	previous := map[string]string{}
	for name, next := range after {
		prior := before[name]
		if prior.Value != nil && next.Value != nil && *prior.Value != *next.Value {
			previous["param:${"+name+"}"] = *prior.Value
		}
	}
	if len(previous) == 0 {
		return nil
	}
	// Use a locking read, not the transaction's earlier snapshot: never restore a
	// credential reference another operator revoked or replaced during the edit.
	raw, err := queries.LockInspectionBindingCredentialGrant(c, db.LockInspectionBindingCredentialGrantParams{TaskID: taskID, BindingID: old.BindingID})
	if err != nil {
		return err
	}
	var grant bindingCredentialGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return err
	}
	if grant.ServiceID == 0 || grant.ServiceID != old.ServiceID.Int64 || len(grant.Inputs) == 0 {
		return nil
	}
	additions := map[string]bool{}
	_, err = reviewBindingCredentials(c, queries, taskID, old.BindingID, func(inputs map[string]string, digest string) error {
		return carryLiteralApproval(grant.Inputs, additions, previous, inputs, digest)
	})
	if err != nil || len(additions) == 0 {
		return err
	}
	maps.Copy(grant.Inputs, additions)
	encoded, err := json.Marshal(grant)
	if err != nil {
		return err
	}
	affected, err := queries.SetInspectionBindingCredentialGrant(c, db.SetInspectionBindingCredentialGrantParams{TaskID: taskID, BindingID: old.BindingID, CredentialGrant: encoded})
	if err == nil && affected != 1 {
		return fmt.Errorf("绑定 #%d 的固定参数授权未保存", old.BindingID)
	}
	return err
}

func (review bindingCredentialReview) newGrant(references map[string]int64, username string) *bindingCredentialGrant {
	grant := &bindingCredentialGrant{Version: review.Version, References: references, AuthorizedBy: username, AuthorizedAt: time.Now().UTC()}
	if review.serviceID != 0 {
		grant.ServiceID = review.serviceID
		grant.Inputs = make(map[string]bool)
		for _, profile := range review.inputsByPlan {
			grant.Inputs[profile] = true
		}
	}
	return grant
}

func (review bindingCredentialReview) validatePlan(digest string) error {
	if review.Grant == nil {
		return errors.New("当前绑定未授权应用密码")
	}
	if review.Grant.ServiceID == 0 {
		if review.Grant.Version != review.Version {
			if review.serviceID != 0 {
				return errors.New("此逻辑服务仍使用旧版本授权，请在任务绑定中点击「授权此服务绑定」")
			}
			return errors.New("绑定的版本授权与当前配置不符，请审阅后点击「授权此版本」")
		}
	} else if review.Grant.ServiceID != review.serviceID {
		return errors.New("当前绑定与授权的逻辑服务不一致，请核对巡检对象")
	}
	if !review.rendered[digest] {
		return errors.New("执行快照中的目标或命令与当前绑定配置不一致，请按当前配置重新运行任务")
	}
	if review.Grant.ServiceID != 0 {
		profile, found := review.inputsByPlan[digest]
		if !found || !review.Grant.Inputs[profile] {
			return errors.New("当前检查项使用了未确认的外部参数组合，请核对任务参数、资产变量和运行用户后点击「授权此服务绑定」")
		}
	}
	return nil
}

func (handler *Handler) GetBindingCredentials(c *gin.Context) {
	taskID, bindingID := parseID(c.Param("id")), parseID(c.Param("bindingId"))
	if taskID <= 0 || bindingID <= 0 {
		response.BusinessError(c, 400, "巡检任务或绑定 ID 无效", nil)
		return
	}
	tx, err := handler.db.BeginTx(c, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		response.Error(c, err)
		return
	}
	defer tx.Rollback()
	review, err := reviewBindingCredentials(c, db.New(tx), taskID, bindingID, nil)
	if err != nil {
		respondBindingCredentialError(c, err)
		return
	}
	response.Success(c, review)
}

func (handler *Handler) AuthorizeBindingCredentials(c *gin.Context) {
	var input struct {
		Version    string           `json:"version"`
		References map[string]int64 `json:"references"`
	}
	if c.ShouldBindJSON(&input) != nil || input.References == nil {
		response.BusinessError(c, 400, "请提交凭据引用；空对象表示撤销授权", nil)
		return
	}
	taskID, bindingID := parseID(c.Param("id")), parseID(c.Param("bindingId"))
	if taskID <= 0 || bindingID <= 0 {
		response.BusinessError(c, 400, "巡检任务或绑定 ID 无效", nil)
		return
	}
	if len(input.References) == 0 {
		handler.revokeBindingCredentials(c, taskID, bindingID)
		return
	}
	if input.Version == "" {
		response.BusinessError(c, 400, "授权版本无效", nil)
		return
	}
	tx, err := handler.db.BeginTx(c, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		response.Error(c, err)
		return
	}
	defer tx.Rollback()
	queries := db.New(tx)
	review, err := reviewBindingCredentials(c, queries, taskID, bindingID, nil)
	if err != nil {
		respondBindingCredentialError(c, err)
		return
	}
	if input.Version != review.Version {
		response.BusinessError(c, 409, "巡检绑定或命令已修改，请重新查看后授权", nil)
		return
	}
	if len(review.Targets) == 0 || !review.acceptsReferences(input.References) {
		response.BusinessError(c, 400, "请为每个凭据变量选择有效的应用密码", nil)
		return
	}
	claims, _ := identity.ClaimsFromContext(c)
	review.Grant = review.newGrant(input.References, claims.Username)
	review.UncoveredInputs = false
	raw, err := json.Marshal(review.Grant)
	if err != nil {
		response.Error(c, err)
		return
	}
	affected, err := queries.SetInspectionBindingCredentialGrant(c, db.SetInspectionBindingCredentialGrantParams{
		CredentialGrant: raw, TaskID: taskID, BindingID: bindingID,
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	if affected != 1 {
		response.BusinessError(c, 409, "巡检绑定已修改，请重新加载任务", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, review)
}

func (handler *Handler) revokeBindingCredentials(c *gin.Context, taskID, bindingID int64) {
	// Revocation must still work when the current configuration cannot be reviewed.
	queries := db.New(handler.db)
	affected, err := queries.SetInspectionBindingCredentialGrant(c, db.SetInspectionBindingCredentialGrantParams{
		TaskID: taskID, BindingID: bindingID,
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	if affected == 0 {
		// MySQL also returns zero for a matching row that already had no grant.
		if _, err := queries.GetInspectionBindingCredentialGrant(c, db.GetInspectionBindingCredentialGrantParams{
			TaskID: taskID, BindingID: bindingID,
		}); err != nil {
			respondBindingCredentialError(c, err)
			return
		}
	}
	response.Success(c, gin.H{"grant": nil})
}

func (review bindingCredentialReview) acceptsReferences(references map[string]int64) bool {
	if len(references) != len(review.Slots) {
		return false
	}
	for _, slot := range review.Slots {
		id := references[slot]
		if id <= 0 || !slices.ContainsFunc(review.Options, func(option db.ListInspectionApplicationPasswordOptionsRow) bool { return option.ID == id }) {
			return false
		}
	}
	return true
}

func respondBindingCredentialError(c *gin.Context, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		response.BusinessError(c, 404, "巡检绑定不存在", nil)
		return
	}
	response.Error(c, err)
}
