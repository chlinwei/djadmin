package inspection

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
)

// 这个文件是 groups.go/read_config.go/executions.go 里 scanRows 通用扫描的类型化替代——
// inspection_group/inspection_check/inspection_task 的 enabled 都是 TINYINT(1)，之前
// Scan 进 interface{} 时和 monitor_target 是同一类隐患；现在全部换成 sqlc 类型化查询，
// 从根上不用再靠列名猜。

type inspectionGroupResponse struct {
	ID              int64                     `json:"id"`
	Name            string                    `json:"name"`
	Description     string                    `json:"description"`
	Enabled         bool                      `json:"enabled"`
	Category        string                    `json:"category"`
	Application     *int64                    `json:"application"`
	ApplicationName string                    `json:"application_name"`
	Params          json.RawMessage           `json:"params"`
	SharedEnv       json.RawMessage           `json:"shared_env"`
	CreateTime      time.Time                 `json:"create_time"`
	UpdateTime      time.Time                 `json:"update_time"`
	Checks          []inspectionCheckResponse `json:"checks"`
}

type inspectionCheckResponse struct {
	ID       int64          `json:"id"`
	Name     string         `json:"name"`
	Config   map[string]any `json:"config"`
	Severity string         `json:"severity"`
	Enabled  bool           `json:"enabled"`
	Order    int64          `json:"order"`
}

func inspectionCheckResponseFrom(row db.ListInspectionChecksByGroupRow) inspectionCheckResponse {
	var config map[string]any
	_ = json.Unmarshal(row.Config, &config)
	if config == nil {
		config = map[string]any{}
	}
	return inspectionCheckResponse{
		ID: row.ID, Name: row.Name,
		Config: config, Severity: row.Severity, Enabled: row.Enabled, Order: int64(row.Order),
	}
}

func (handler *Handler) loadGroup(context *gin.Context, id int64) (inspectionGroupResponse, error) {
	queries := db.New(handler.db)
	group, err := queries.GetInspectionGroup(context, id)
	if err != nil {
		return inspectionGroupResponse{}, err
	}
	checkRows, err := queries.ListInspectionChecksByGroup(context, id)
	if err != nil {
		return inspectionGroupResponse{}, err
	}
	checks := make([]inspectionCheckResponse, 0, len(checkRows))
	for _, row := range checkRows {
		checks = append(checks, inspectionCheckResponseFrom(row))
	}
	return inspectionGroupResponse{
		ID: group.ID, Name: group.Name, Description: group.Description,
		Enabled: group.Enabled, Category: group.Category, Application: nullableInt64(group.Application),
		ApplicationName: group.ApplicationName, Params: emptyJSON(group.Params),
		SharedEnv:  emptyJSON(group.SharedEnv),
		CreateTime: group.CreateTime, UpdateTime: group.UpdateTime, Checks: checks,
	}, nil
}

func (handler *Handler) ListGroups(context *gin.Context) {
	page, size := pagination(context)
	queries := db.New(handler.db)
	pattern := optionalSearchPattern(context)
	count, err := queries.CountInspectionGroups(context, db.CountInspectionGroupsParams{Pattern: pattern})
	if err != nil {
		response.Error(context, err)
		return
	}
	rows, err := queries.ListInspectionGroups(context, db.ListInspectionGroupsParams{Pattern: pattern, Limit: int32(size), Offset: int32((page - 1) * size)})
	if err != nil {
		response.Error(context, err)
		return
	}
	items := make([]inspectionGroupResponse, 0, len(rows))
	for _, row := range rows {
		checkRows, checkErr := queries.ListInspectionChecksByGroup(context, row.ID)
		if checkErr != nil {
			response.Error(context, checkErr)
			return
		}
		checks := make([]inspectionCheckResponse, 0, len(checkRows))
		for _, checkRow := range checkRows {
			checks = append(checks, inspectionCheckResponseFrom(checkRow))
		}
		items = append(items, inspectionGroupResponse{
			ID: row.ID, Name: row.Name, Description: row.Description,
			Enabled: row.Enabled, Category: row.Category, Application: nullableInt64(row.Application),
			ApplicationName: row.ApplicationName, Params: emptyJSON(row.Params),
			SharedEnv:  emptyJSON(row.SharedEnv),
			CreateTime: row.CreateTime, UpdateTime: row.UpdateTime, Checks: checks,
		})
	}
	response.Paginated(context, items, count, int32(page), int32(size))
}

// ---- inspection_task ----

type inspectionTaskResponse struct {
	ID                           int64           `json:"id"`
	Name                         string          `json:"name"`
	InspectionName               string          `json:"inspection_name"`
	Group                        int64           `json:"group"`
	GroupName                    string          `json:"group_name"`
	Groups                       []taskGroupItem `json:"groups"`
	Concurrency                  int64           `json:"concurrency"`
	TimeoutSeconds               int64           `json:"timeout_seconds"`
	CronExpression               string          `json:"cron_expression"`
	NextRunTime                  *time.Time      `json:"next_run_time"`
	LastRunTime                  *time.Time      `json:"last_run_time"`
	Enabled                      bool            `json:"enabled"`
	CreateTime                   time.Time       `json:"create_time"`
	UpdateTime                   time.Time       `json:"update_time"`
	TargetName                   string          `json:"target_name"`
	ProjectID                    int64           `json:"project_id"`
	EnvironmentID                int64           `json:"environment_id"`
	ProjectName                  string          `json:"project_name"`
	EnvironmentName              string          `json:"environment_name"`
	RequiresCredentialPermission bool            `json:"requires_credential_permission"`
}

func emptyJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("[]")
	}
	return raw
}

func nullableInt64(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

type taskGroupItem struct {
	ID                  int64           `json:"id"`
	BindingID           int64           `json:"binding_id"`
	TargetName          string          `json:"target_name,omitempty"`
	Name                string          `json:"name"`
	Category            string          `json:"category"`
	ApplicationID       *int64          `json:"application_id"`
	MountType           string          `json:"mount_type"`
	ProjectID           *int64          `json:"project_id"`
	ProjectName         string          `json:"project_name,omitempty"`
	EnvironmentID       *int64          `json:"environment_id"`
	EnvironmentName     string          `json:"environment_name,omitempty"`
	BusinessSystemID    *int64          `json:"business_system_id"`
	BusinessSystemName  string          `json:"business_system_name,omitempty"`
	ServiceID           *int64          `json:"service_id"`
	InstanceMode        string          `json:"instance_mode"`
	Params              json.RawMessage `json:"params"`
	ParamValues         json.RawMessage `json:"param_values"`
	requiresCredentials bool
}

func decodeTaskGroups(raw any) ([]taskGroupItem, error) {
	var data []byte
	switch value := raw.(type) {
	case []byte:
		data = value
	case json.RawMessage:
		data = value
	case string:
		data = []byte(value)
	default:
		return nil, fmt.Errorf("unexpected inspection task groups type %T", raw)
	}
	var stored []struct {
		taskGroupItem
		SharedEnv    json.RawMessage `json:"shared_env"`
		BindingOrder int32           `json:"binding_order"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("decode inspection task groups: %w", err)
	}
	// JSON aggregation does not guarantee row order across database dialects.
	sort.SliceStable(stored, func(i, j int) bool {
		if stored[i].BindingOrder != stored[j].BindingOrder {
			return stored[i].BindingOrder < stored[j].BindingOrder
		}
		return stored[i].BindingID < stored[j].BindingID
	})
	decoded := make([]taskGroupItem, len(stored))
	for i := range stored {
		decoded[i] = stored[i].taskGroupItem
		group := &decoded[i]
		raw, err := decodeBindingJSON(stored[i].SharedEnv, "[]")
		if err != nil {
			return nil, err
		}
		group.requiresCredentials, err = sharedEnvironmentUsesCredentials(raw)
		if err != nil {
			return nil, err
		}
		group.Params, err = decodeBindingJSON(group.Params, "[]")
		if err != nil {
			return nil, fmt.Errorf("decode inspection group %d params: %w", group.ID, err)
		}
		group.ParamValues, err = decodeBindingJSON(group.ParamValues, "{}")
		if err != nil {
			return nil, fmt.Errorf("decode inspection group %d param_values: %w", group.ID, err)
		}
	}
	return decoded, nil
}

func decodeBindingJSON(raw json.RawMessage, empty string) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return json.RawMessage(empty), nil
	}
	// SQL JSON aggregation can quote nested values as strings; expose only native JSON to clients.
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		raw = bytes.TrimSpace([]byte(text))
	}
	if !json.Valid(raw) || raw[0] != empty[0] {
		return nil, fmt.Errorf("expected JSON shaped like %s", empty)
	}
	return raw, nil
}

func inspectionTaskResponseFrom(row db.ListInspectionTasksTypedRow) (inspectionTaskResponse, error) {
	groups, err := decodeTaskGroups(row.Groups)
	if err != nil {
		return inspectionTaskResponse{}, err
	}
	requiresCredentials := false
	for _, group := range groups {
		requiresCredentials = requiresCredentials || group.requiresCredentials
	}
	var nextRunTime, lastRunTime *time.Time
	if row.NextRunTime.Valid {
		nextRunTime = &row.NextRunTime.Time
	}
	if row.LastRunTime.Valid {
		lastRunTime = &row.LastRunTime.Time
	}
	return inspectionTaskResponse{
		ID: row.ID, Name: row.Name, InspectionName: row.InspectionName, Group: row.Group, GroupName: row.GroupName,
		Groups:                       groups,
		RequiresCredentialPermission: requiresCredentials,
		Concurrency:                  int64(row.Concurrency), TimeoutSeconds: int64(row.TimeoutSeconds),
		CronExpression: row.CronExpression, NextRunTime: nextRunTime, LastRunTime: lastRunTime, Enabled: row.Enabled,
		CreateTime: row.CreateTime, UpdateTime: row.UpdateTime,
		ProjectID: row.ProjectID, EnvironmentID: row.EnvironmentID,
		ProjectName: row.ProjectName, EnvironmentName: row.EnvironmentName,
	}, nil
}

func (handler *Handler) ListTasks(context *gin.Context) {
	page, size := pagination(context)
	queries := db.New(handler.db)
	pattern := optionalSearchPattern(context)
	count, err := queries.CountInspectionTasks(context, db.CountInspectionTasksParams{Pattern: pattern})
	if err != nil {
		response.Error(context, err)
		return
	}
	rows, err := queries.ListInspectionTasksTyped(context, db.ListInspectionTasksTypedParams{Pattern: pattern, Limit: int32(size), Offset: int32((page - 1) * size)})
	if err != nil {
		response.Error(context, err)
		return
	}
	items := make([]inspectionTaskResponse, 0, len(rows))
	for _, row := range rows {
		item, err := inspectionTaskResponseFrom(row)
		if err != nil {
			response.Error(context, err)
			return
		}
		items = append(items, item)
	}
	response.Paginated(context, items, count, int32(page), int32(size))
}
