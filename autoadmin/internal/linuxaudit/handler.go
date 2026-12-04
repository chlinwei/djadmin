package linuxaudit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	platformdb "autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/pagination"

	"github.com/gin-gonic/gin"
)

var (
	filePath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
	auditKey = regexp.MustCompile(`^dj[0-9a-f]{24}$`)
)

const retryAfter = 90 * time.Second

type Handler struct {
	database *sql.DB
	q        *db.Queries
	gateway  executor
	slots    chan struct{}
}

func NewHandler(database *sql.DB, gateway executor) *Handler {
	return &Handler{database: database, q: db.New(database), gateway: gateway, slots: make(chan struct{}, 8)}
}

type ruleInput struct {
	Name        string          `json:"name"`
	Path        string          `json:"path"`
	Permissions string          `json:"permissions"`
	ArchiveTier *string         `json:"archive_tier"`
	RuleType    string          `json:"rule_type"`
	RuleConfig  json.RawMessage `json:"rule_config"`
}

func (input *ruleInput) validate() error {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 120 || strings.ContainsRune(input.Name, 0) {
		return apperror.New(400, "规则名称长度须为 1 至 120 字符")
	}
	return input.normalizeConfig()
}

type ruleView struct {
	ID          int64           `json:"id"`
	Archived    bool            `json:"archived"`
	Version     int64           `json:"version"`
	AuditKey    string          `json:"key"`
	Name        string          `json:"name"`
	Path        string          `json:"path"`
	Permissions string          `json:"permissions"`
	ArchiveTier string          `json:"archive_tier"`
	RuleType    string          `json:"rule_type"`
	RuleConfig  json.RawMessage `json:"rule_config"`
}

func makeRuleView(row db.GetLinuxAuditRuleRow) (ruleView, error) {
	config := ruleInput{RuleType: row.RuleType, RuleConfig: json.RawMessage(row.RuleConfig), Path: row.Path, Permissions: row.Permissions}
	if err := config.normalizeConfig(); err != nil || config.RuleType != row.RuleType || string(config.RuleConfig) != row.RuleConfig {
		return ruleView{}, errors.New("invalid stored Linux audit rule configuration")
	}
	return ruleView{
		ID: row.ID, Archived: row.Archived, Version: row.Version, AuditKey: row.AuditKey,
		Name: row.Name, Path: row.Path, Permissions: row.Permissions, ArchiveTier: row.ArchiveTier,
		RuleType: row.RuleType, RuleConfig: json.RawMessage(row.RuleConfig),
	}, nil
}

type taskView struct {
	HostID     int64      `json:"host_id"`
	HostName   string     `json:"host_name"`
	Key        string     `json:"key"`
	Action     string     `json:"action"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

type assignedHost struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	IP                string `json:"ip,omitempty"`
	ArchiveSyncStatus string `json:"archive_sync_status"`
}

type ruleListItem struct {
	ruleView
	AssignedHosts []assignedHost `json:"assigned_hosts"`
}

func assignmentHost(host db.ListLinuxAuditAssignedHostsRow) assignedHost {
	return assignedHost{ID: host.HostID, Name: host.InstanceName, IP: host.Ip.String, ArchiveSyncStatus: host.ArchiveSyncStatus}
}

func (h *Handler) List(c *gin.Context) {
	number, err := strconv.ParseInt(c.DefaultQuery("page", "1"), 10, 32)
	if err != nil || number < 1 {
		response.Error(c, apperror.ErrPageInvalid)
		return
	}
	size, err := strconv.ParseInt(c.DefaultQuery("page_size", strconv.Itoa(pagination.DefaultSize)), 10, 32)
	if err != nil || size < 1 {
		response.Error(c, apperror.ErrPageSizeInvalid)
		return
	}
	page, err := pagination.New(int32(number), int32(size))
	if err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	rows, err := h.q.ListLinuxAuditRules(ctx, db.ListLinuxAuditRulesParams{Limit: page.Size, Offset: page.Offset})
	if err != nil {
		response.Error(c, err)
		return
	}
	count, err := h.q.CountLinuxAuditRules(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	results := make([]ruleListItem, len(rows))
	for i, row := range rows {
		view, err := makeRuleView(db.GetLinuxAuditRuleRow(row))
		if err != nil {
			response.Error(c, err)
			return
		}
		results[i].ruleView = view
	}
	claims, _ := identity.ClaimsFromContext(c)
	// Host visibility is independent of rule visibility; don't even fetch
	// assignments without both permissions.
	if len(rows) > 0 && middleware.HasPermission(claims, "assets:hosts:view") {
		ids := make([]int64, len(rows))
		index := make(map[int64]int, len(rows))
		for i, row := range rows {
			ids[i], index[row.ID] = row.ID, i
			results[i].AssignedHosts = []assignedHost{}
		}
		hosts, err := h.q.ListLinuxAuditAssignedHosts(ctx, ids)
		if err != nil {
			response.Error(c, err)
			return
		}
		for _, host := range hosts {
			item := &results[index[host.RuleID]]
			item.AssignedHosts = append(item.AssignedHosts, assignmentHost(host))
		}
	}
	response.Paginated(c, results, count, page.Number, page.Size)
}

func (h *Handler) Get(c *gin.Context) {
	id, err := routeID(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	rule, err := loadRule(ctx, h.q, id)
	if err != nil {
		response.Error(c, err)
		return
	}
	var rows []db.ListLinuxAuditTasksRow
	var versionKeys []string
	var assignedHosts *[]assignedHost
	claims, _ := identity.ClaimsFromContext(c)
	if middleware.HasPermission(claims, "assets:hosts:view") {
		rows, err = h.q.ListLinuxAuditTasks(ctx, id)
		if err != nil {
			response.Error(c, err)
			return
		}
		// Log links must outlive the bounded task history shown on the rule page.
		if middleware.HasPermission(claims, "security:linux-audit:events") {
			versionKeys, err = h.q.ListLinuxAuditRuleVersionKeys(ctx, id)
			if err != nil {
				response.Error(c, err)
				return
			}
			if c.Query("include") == "assigned_hosts" {
				bindings, err := h.q.ListLinuxAuditAssignedHosts(ctx, []int64{id})
				if err != nil {
					response.Error(c, err)
					return
				}
				hosts := make([]assignedHost, 0, len(bindings))
				for _, host := range bindings {
					hosts = append(hosts, assignmentHost(host))
				}
				assignedHosts = &hosts
			}
		}
	}
	now := time.Now()
	tasks := make([]taskView, 0, len(rows))
	for _, row := range rows {
		task := taskView{HostID: row.HostID, HostName: row.HostName, Key: row.AuditKey, Action: row.Action,
			Status: row.Status, Error: row.ErrorMessage, StartedAt: row.StartedAt.UTC()}
		if row.FinishedAt.Valid {
			finished := row.FinishedAt.Time.UTC()
			task.FinishedAt = &finished
		} else if row.Status == "running" && !now.Before(row.StartedAt.Add(retryAfter)) {
			task.Status, task.Error = "unknown", "任务未记录结果，请重新核验或重试"
		}
		tasks = append(tasks, task)
	}
	response.Success(c, struct {
		ruleView
		Tasks         []taskView      `json:"tasks"`
		VersionKeys   []string        `json:"version_keys,omitempty"`
		AssignedHosts *[]assignedHost `json:"assigned_hosts,omitempty"`
	}{rule, tasks, versionKeys, assignedHosts})
}

func (h *Handler) Create(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input ruleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	if err := input.validate(); err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	claims, _ := identity.ClaimsFromContext(c)
	tier := ""
	if input.ArchiveTier != nil && *input.ArchiveTier != "" {
		if !middleware.HasPermission(claims, "assets:hosts:view") || !middleware.HasPermission(claims, "security:linux-audit:archive") {
			response.Error(c, apperror.New(403, "缺少配置审计归档所需权限"))
			return
		}
		tier = *input.ArchiveTier
	}
	var saved ruleView
	err := h.transact(ctx, func(q *db.Queries) error {
		id, err := q.CreateLinuxAuditRule(ctx)
		if err != nil {
			return err
		}
		if tier != "" {
			if err := writeArchiveTier(ctx, q, id, tier); err != nil {
				return err
			}
		}
		var random [12]byte
		rand.Read(random[:])
		key := "dj" + hex.EncodeToString(random[:])
		saved = ruleView{ID: id, Version: 1, AuditKey: key, Name: input.Name, Path: input.Path,
			Permissions: input.Permissions, ArchiveTier: tier, RuleType: input.RuleType, RuleConfig: input.RuleConfig}
		return q.CreateLinuxAuditVersion(ctx, db.CreateLinuxAuditVersionParams{
			RuleID: id, Version: 1, AuditKey: key, Name: input.Name, Path: input.Path, Permissions: input.Permissions,
			RuleType: input.RuleType, RuleConfig: string(input.RuleConfig),
		})
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, saved)
}

func (h *Handler) UpdateArchiveTier(c *gin.Context) {
	id, err := routeID(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		ArchiveTier *string `json:"archive_tier"`
	}
	if err := decoder.Decode(&input); err != nil || input.ArchiveTier == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	ctx := c.Request.Context()
	var rule ruleView
	err = h.transact(ctx, func(q *db.Queries) error {
		var err error
		rule, err = lockRule(ctx, q, id)
		if err != nil {
			return err
		}
		if rule.Archived {
			return apperror.New(409, "已删除规则不可配置归档")
		}
		// Retention is independent of the kernel configuration and its audit key.
		if rule.ArchiveTier != *input.ArchiveTier {
			if err := writeArchiveTier(ctx, q, id, *input.ArchiveTier); err != nil {
				return err
			}
			rule.ArchiveTier = *input.ArchiveTier
		}
		return nil
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, rule)
}

func writeArchiveTier(ctx context.Context, q *db.Queries, id int64, tier string) error {
	if utf8.RuneCountInString(tier) > 32 {
		return apperror.New(400, "请选择已启用的保留档位")
	}
	if tier != "" {
		canonical, err := q.GetEnabledLinuxAuditArchiveTier(ctx, tier)
		if errors.Is(err, sql.ErrNoRows) || err == nil && canonical != tier {
			return apperror.New(400, "请选择已启用的保留档位")
		}
		if err != nil {
			return err
		}
	}
	return q.SetLinuxAuditRuleArchiveTier(ctx, db.SetLinuxAuditRuleArchiveTierParams{ID: id, ArchiveTier: tier})
}

func routeID(c *gin.Context, field string) (int64, error) {
	id, err := strconv.ParseInt(c.Param(field), 10, 64)
	if err != nil || id < 1 {
		return 0, apperror.ErrIDInvalid
	}
	return id, nil
}

func loadRule(ctx context.Context, q *db.Queries, id int64) (ruleView, error) {
	row, err := q.GetLinuxAuditRule(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = apperror.ErrResourceNotFound
	}
	if err != nil {
		return ruleView{}, err
	}
	return makeRuleView(row)
}

func lockRule(ctx context.Context, q *db.Queries, id int64) (ruleView, error) {
	if _, err := q.LockLinuxAuditRule(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = apperror.ErrResourceNotFound
		}
		return ruleView{}, err
	}
	return loadRule(ctx, q, id)
}

func requireUnassigned(ctx context.Context, q *db.Queries, id int64) error {
	count, err := q.CountLinuxAuditAssignments(ctx, id)
	if err == nil && count != 0 {
		return apperror.New(409, "有目标主机尚未完成撤销，请先撤销规则")
	}
	return err
}

func (h *Handler) transact(ctx context.Context, fn func(*db.Queries) error) error {
	return platformdb.InTransaction(ctx, h.database, fn)
}

func (h *Handler) Apply(c *gin.Context)  { h.change(c, "apply") }
func (h *Handler) Revoke(c *gin.Context) { h.change(c, "revoke") }

func (h *Handler) change(c *gin.Context, action string) {
	id, err := routeID(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var input struct {
		HostID   int64  `json:"host_id" binding:"required,gt=0"`
		Version  int64  `json:"version" binding:"required,gt=0"`
		RuleType string `json:"rule_type"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	claims, ok := identity.ClaimsFromContext(c)
	if !ok {
		response.Error(c, apperror.ErrTokenInvalid)
		return
	}
	status, err := h.deploy(c.Request.Context(), id, input.HostID, input.Version, claims.Username, action, input.RuleType)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"status": status})
}
