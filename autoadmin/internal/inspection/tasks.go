package inspection

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
)

// groupBindingInput 是「巡检组 → 挂载点」绑定输入。
type groupBindingInput struct {
	BindingID        int64           `json:"binding_id,omitempty"`
	Group            *int64          `json:"group_id"`
	MountType        string          `json:"mount_type"`
	ProjectID        *int64          `json:"project_id"`
	EnvironmentID    *int64          `json:"environment_id"`
	BusinessSystemID *int64          `json:"business_system_id"`
	ServiceID        *int64          `json:"service_id"`
	InstanceMode     string          `json:"instance_mode"`
	ParamValues      json.RawMessage `json:"param_values"`
}

type taskInput struct {
	Name           *string         `json:"name"`
	InspectionName *string         `json:"inspection_name"`
	Group          *int64          `json:"group"`
	ProjectID      *int64          `json:"project_id"`
	EnvironmentID  *int64          `json:"environment_id"`
	Groups         json.RawMessage `json:"groups"`
	Bindings       json.RawMessage `json:"bindings"`
	Concurrency    *int            `json:"concurrency"`
	TimeoutSeconds *int            `json:"timeout_seconds"`
	CronExpression *string         `json:"cron_expression"`
	Enabled        *bool           `json:"enabled"`
}

type taskState struct {
	Name, InspectionName, CronExpression string
	// 首条绑定决定任务的主组和名称命名空间。
	GroupIDs                    []int64
	Bindings                    []groupBindingInput
	Concurrency, TimeoutSeconds int
	Enabled                     bool
	Scope                       taskScope
}

func (handler *Handler) GetTask(context *gin.Context) {
	item, err := handler.loadTask(context, parseID(context.Param("id")))
	if err != nil {
		if err == sql.ErrNoRows {
			response.BusinessError(context, 404, "巡检任务不存在", nil)
		} else {
			response.Error(context, err)
		}
		return
	}
	// Resolve only persisted targets, without granting asset list access.
	names := make([]string, 0, len(item.Groups))
	for index := range item.Groups {
		group := &item.Groups[index]
		group.TargetName = handler.mountTargetName(context, []mountBinding{{
			MountType: group.MountType, ProjectID: nullableIDParam(group.ProjectID),
			BusinessSystemID: nullableIDParam(group.BusinessSystemID),
			EnvironmentID:    nullableIDParam(group.EnvironmentID), ServiceID: nullableIDParam(group.ServiceID),
		}})
		names = append(names, group.TargetName)
	}
	item.TargetName = combinedTargetName(names)
	response.Success(context, item)
}
func (handler *Handler) SaveTask(context *gin.Context) {
	var input taskInput
	if context.ShouldBindJSON(&input) != nil {
		response.BusinessError(context, 400, "请求参数无效", nil)
		return
	}
	id := parseID(context.Param("id"))
	replaceBindings := id == 0 || input.Bindings != nil || input.Groups != nil || input.Group != nil
	state := taskState{Concurrency: 20, TimeoutSeconds: 60, Enabled: true}
	transaction, err := handler.db.BeginTx(context, nil)
	if err != nil {
		response.Error(context, err)
		return
	}
	defer transaction.Rollback()
	queries := db.New(transaction)
	if id > 0 {
		current, loadErr := queries.GetInspectionTaskState(context, id)
		if errors.Is(loadErr, sql.ErrNoRows) {
			response.BusinessError(context, 404, "巡检任务不存在", nil)
			return
		}
		if loadErr != nil {
			response.Error(context, loadErr)
			return
		}
		state.Name, state.InspectionName = current.Name, current.InspectionName
		state.Concurrency, state.TimeoutSeconds = int(current.Concurrency), int(current.TimeoutSeconds)
		state.CronExpression, state.Enabled = current.CronExpression, current.Enabled
		state.GroupIDs = []int64{current.GroupID}
		state.Scope = taskScope{current.ProjectID, current.EnvironmentID}
		claims, _ := identity.ClaimsFromContext(context)
		if !middleware.HasPermission(claims, CredentialAuthorizePermission) {
			// Check the saved bindings too: removing a binding or submitting only a cron
			// patch must not bypass the credential-task maintenance permission.
			bindings, err := queries.ListInspectionTaskBindings(context, id)
			if err != nil {
				response.Error(context, err)
				return
			}
			for _, row := range bindings {
				if err := requireTaskCredentialPermission(claims, row.SharedEnv); err != nil {
					response.Error(context, err)
					return
				}
			}
		}
	}
	previousScope := state.Scope
	existingTask := id != 0
	mergeTaskInput(&state, input)
	if id != 0 && previousScope != state.Scope && !replaceBindings {
		response.BusinessError(context, 400, "修改任务项目或环境时必须同时提交全部巡检绑定", nil)
		return
	}
	message, validationErr := validateTask(context, queries, &state, replaceBindings, id)
	if validationErr != nil {
		response.Error(context, validationErr)
		return
	}
	if message != "" {
		response.BusinessError(context, 400, message, nil)
		return
	}
	now := time.Now().UTC()
	nextRun := nextRunTime(state.CronExpression, state.Enabled)
	if id == 0 {
		id, err = queries.CreateInspectionTask(context, db.CreateInspectionTaskParams{
			Name: state.Name, InspectionName: state.InspectionName, GroupID: state.GroupIDs[0],
			Concurrency: uint32(state.Concurrency), TimeoutSeconds: uint32(state.TimeoutSeconds),
			CronExpression: state.CronExpression, NextRunTime: nextRun, Enabled: state.Enabled,
			CreateTime: now, UpdateTime: now,
			ProjectID: state.Scope.projectID, EnvironmentID: state.Scope.environmentID,
		})
	} else {
		_, err = queries.UpdateInspectionTask(context, db.UpdateInspectionTaskParams{
			Name: state.Name, InspectionName: state.InspectionName, GroupID: state.GroupIDs[0],
			Concurrency: uint32(state.Concurrency), TimeoutSeconds: uint32(state.TimeoutSeconds),
			CronExpression: state.CronExpression, NextRunTime: nextRun, Enabled: state.Enabled,
			UpdateTime: now, ID: id,
			ProjectID: state.Scope.projectID, EnvironmentID: state.Scope.environmentID,
		})
	}
	if err != nil {
		response.Error(context, err)
		return
	}
	if replaceBindings {
		if err = saveTaskGroups(context, queries, id, state.Bindings, existingTask && previousScope == state.Scope); err != nil {
			response.Error(context, err)
			return
		}
	}
	if err = transaction.Commit(); err != nil {
		response.Error(context, err)
		return
	}
	item, err := handler.loadTask(context, id)
	if err != nil {
		response.Error(context, err)
		return
	}
	response.Success(context, item)
}

func saveTaskGroups(context *gin.Context, queries *db.Queries, taskID int64, bindings []groupBindingInput, sameScope bool) error {
	current, err := queries.ListInspectionTaskBindings(context, taskID)
	if err != nil {
		return err
	}
	if sameScope {
		same, err := sameTaskBindings(current, bindings)
		if err != nil || same {
			return err
		}
	}
	rows := make(map[int64]mountBinding, len(current))
	for _, row := range current {
		rows[row.BindingID] = mountBindingFromRow(row)
	}
	seen := make(map[int64]bool)
	retained := make(map[int64]bool)
	for _, binding := range bindings {
		if binding.BindingID == 0 {
			continue
		}
		old, found := rows[binding.BindingID]
		if !found || seen[binding.BindingID] {
			return apperror.New(409, "巡检绑定已变更或重复，请重新加载任务")
		}
		seen[binding.BindingID] = true
		// Credential grants belong to this task/group/mount, never to a form row's position.
		retained[binding.BindingID] = sameScope && binding.Group != nil && *binding.Group == old.ID &&
			binding.MountType == old.MountType && nullableIDParam(binding.ProjectID) == old.ProjectID &&
			nullableIDParam(binding.EnvironmentID) == old.EnvironmentID && nullableIDParam(binding.ServiceID) == old.ServiceID &&
			nullableIDParam(binding.BusinessSystemID) == old.BusinessSystemID
	}
	for _, row := range current {
		if !retained[row.BindingID] {
			if err := queries.DeleteInspectionBinding(context, db.DeleteInspectionBindingParams{TaskID: taskID, BindingID: row.BindingID}); err != nil {
				return err
			}
		}
	}
	for index, binding := range bindings {
		paramValues := binding.ParamValues
		if len(paramValues) == 0 {
			paramValues = json.RawMessage("{}")
		}
		if retained[binding.BindingID] {
			if err := queries.UpdateInspectionBindingSettings(context, db.UpdateInspectionBindingSettingsParams{
				TaskID: taskID, BindingID: binding.BindingID, BindingOrder: int32(index),
				InstanceMode: instanceModeValue(binding.InstanceMode), ParamValues: paramValues,
			}); err != nil {
				return err
			}
			if err := approveSavedLiterals(context, queries, taskID, rows[binding.BindingID], paramValues); err != nil {
				return err
			}
			continue
		}
		if err := queries.CreateInspectionTaskGroup(context, db.CreateInspectionTaskGroupParams{
			BindingOrder: int32(index),
			TaskID:       taskID, GroupID: *binding.Group, MountType: binding.MountType,
			ProjectID: nullableIDParam(binding.ProjectID), EnvironmentID: nullableIDParam(binding.EnvironmentID),
			BusinessSystemID: nullableIDParam(binding.BusinessSystemID), ServiceID: nullableIDParam(binding.ServiceID),
			InstanceMode: instanceModeValue(binding.InstanceMode), ParamValues: paramValues,
		}); err != nil {
			return err
		}
	}
	return nil
}

func sameTaskBindings(current []db.ListInspectionTaskBindingsRow, submitted []groupBindingInput) (bool, error) {
	if len(current) != len(submitted) {
		return false, nil
	}
	for i, row := range current {
		if submitted[i].BindingID != 0 && submitted[i].BindingID != row.BindingID {
			return false, nil
		}
		binding := mountBindingFromRow(row)
		oldKey, err := taskBindingKey(groupBindingInput{
			Group: &binding.ID, MountType: binding.MountType, ProjectID: nullableInt64Ptr(binding.ProjectID),
			EnvironmentID: nullableInt64Ptr(binding.EnvironmentID), BusinessSystemID: nullableInt64Ptr(binding.BusinessSystemID),
			ServiceID: nullableInt64Ptr(binding.ServiceID), InstanceMode: binding.InstanceMode, ParamValues: binding.ParamValues,
		})
		if err != nil {
			return false, err
		}
		newKey, err := taskBindingKey(submitted[i])
		if err != nil || oldKey != newKey {
			return false, err
		}
	}
	return true, nil
}

func instanceModeValue(mode string) sql.NullString {
	if mode == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: mode, Valid: true}
}

func nullableInt64Ptr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

// deleteTaskByID 复用原单删逻辑：执行记录 task_id 置空（Django ORM SET_NULL，物理外键
// NO ACTION）、解绑任务-组挂载，再删任务。不存在时返回 sql.ErrNoRows。
func (handler *Handler) deleteTaskByID(context *gin.Context, id int64) error {
	transaction, err := handler.db.BeginTx(context, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	queries := db.New(transaction)
	if err = queries.DetachInspectionExecutionsFromTask(context, db.DetachInspectionExecutionsFromTaskParams{
		TaskID: sql.NullInt64{Int64: id, Valid: true}, UpdateTime: time.Now().UTC(),
	}); err != nil {
		return err
	}
	if err = queries.DeleteInspectionTaskGroups(context, id); err != nil {
		return err
	}
	affected, err := queries.DeleteInspectionTask(context, id)
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return transaction.Commit()
}

func (handler *Handler) BatchDeleteTasks(context *gin.Context) {
	batchDeleteInspection(context, handler, handler.deleteTaskByID)
}

func (handler *Handler) loadTask(context *gin.Context, id int64) (inspectionTaskResponse, error) {
	row, err := db.New(handler.db).GetInspectionTask(context, id)
	if err != nil {
		return inspectionTaskResponse{}, err
	}
	return inspectionTaskResponseFrom(db.ListInspectionTasksTypedRow(row))
}

func mergeTaskInput(state *taskState, input taskInput) {
	if input.ProjectID != nil {
		state.Scope.projectID = *input.ProjectID
	}
	if input.EnvironmentID != nil {
		state.Scope.environmentID = *input.EnvironmentID
	}
	if input.Name != nil {
		state.Name = strings.TrimSpace(*input.Name)
	}
	if input.InspectionName != nil {
		state.InspectionName = strings.TrimSpace(*input.InspectionName)
	}
	// bindings（组+挂载点对象）优先；groups 接收对象数组（须带显式挂载）；
	// 都没提交时保留原值。
	switch {
	case input.Bindings != nil:
		state.Bindings = parseGroupBindings(input.Bindings)
		state.GroupIDs = bindingGroupIDs(state.Bindings)
	case input.Groups != nil:
		state.Bindings = parseGroupBindings(input.Groups)
		state.GroupIDs = bindingGroupIDs(state.Bindings)
	case input.Group != nil && *input.Group > 0:
		state.Bindings = []groupBindingInput{{Group: input.Group, MountType: mountProject}}
		state.GroupIDs = bindingGroupIDs(state.Bindings)
	case input.Group != nil:
		state.GroupIDs = nil
	}
	if input.Concurrency != nil {
		state.Concurrency = *input.Concurrency
	}
	if input.TimeoutSeconds != nil {
		state.TimeoutSeconds = *input.TimeoutSeconds
	}
	if input.CronExpression != nil {
		state.CronExpression = strings.TrimSpace(*input.CronExpression)
	}
	if input.Enabled != nil {
		state.Enabled = *input.Enabled
	}
}

func validateTask(context *gin.Context, queries *db.Queries, state *taskState, replaceBindings bool, excludeID int64) (string, error) {
	// GroupIDs 从 Bindings 派生（直接构造 taskState 的调用方只填 Bindings 也应通过）。
	if len(state.GroupIDs) == 0 {
		state.GroupIDs = bindingGroupIDs(state.Bindings)
	}
	if state.Name == "" || len(state.GroupIDs) == 0 {
		return "名称和巡检组不能为空", nil
	}
	if state.Scope.projectID <= 0 || state.Scope.environmentID <= 0 {
		return "请选择巡检任务所属的项目和环境", nil
	}
	if state.Concurrency < 1 || state.Concurrency > 100 {
		return "并发数必须在 1 到 100 之间", nil
	}
	if state.TimeoutSeconds < 5 || state.TimeoutSeconds > 3600 {
		return "单目标超时必须在 5 到 3600 秒之间", nil
	}
	if state.CronExpression != "" {
		if state.InspectionName == "" {
			return "配置定时计划时必须填写巡检名称", nil
		}
		if _, err := cron.ParseStandard(state.CronExpression); err != nil {
			return "cron 表达式无效，必须为 5 段：分 时 日 月 周", nil
		}
	}
	count, err := queries.CountInspectionTasksByNameInGroup(context, db.CountInspectionTasksByNameInGroupParams{
		Name: state.Name, GroupID: state.GroupIDs[0], ExcludeID: excludeID,
	})
	if err != nil {
		return "", err
	}
	if count > 0 {
		return "同一巡检组下任务名称已存在", nil
	}
	if !replaceBindings {
		return "", nil
	}
	exists, err := queries.CountInspectionProjectEnvironment(context, db.CountInspectionProjectEnvironmentParams{
		ProjectID: state.Scope.projectID, EnvironmentID: state.Scope.environmentID,
	})
	if err != nil {
		return "", err
	}
	if exists == 0 {
		return "巡检任务所属的项目或环境不存在", nil
	}
	// Take group locks in a consistent order even when tasks list the same groups in different orders.
	groupIDs := slices.Clone(state.GroupIDs)
	slices.Sort(groupIDs)
	groups := make(map[int64]db.GetInspectionGroupRunMetaRow, len(groupIDs))
	for _, groupID := range groupIDs {
		current, err := queries.GetInspectionGroupRunMeta(context, groupID)
		if errors.Is(err, sql.ErrNoRows) {
			return "巡检组不存在", nil
		}
		if err != nil {
			return "", err
		}
		claims, _ := identity.ClaimsFromContext(context)
		if err := requireTaskCredentialPermission(claims, current.SharedEnv); err != nil {
			return "", err
		}
		groups[groupID] = current
	}
	seen := make(map[string]bool, len(state.Bindings))
	for index := range state.Bindings {
		binding := &state.Bindings[index]
		if binding.Group == nil || *binding.Group <= 0 {
			return "巡检组无效", nil
		}
		current := groups[*binding.Group]
		if !current.Enabled {
			return fmt.Sprintf("巡检组已禁用（组 %d）", *binding.Group), nil
		}
		if current.EnabledCheckCount == 0 {
			return fmt.Sprintf("巡检组没有启用的检查项（组 %d）", *binding.Group), nil
		}
		category := current.Category
		if binding.MountType == "" {
			return "挂载范围无效：请通过页面选择巡检对象", nil
		}
		resolved, message, validateErr := validateMountBinding(context, queries, binding, category, current.ApplicationID)
		if validateErr != nil {
			return "", validateErr
		} else if message != "" {
			return message, nil
		}
		if message, err := state.Scope.validateBinding(context, queries, resolved); message != "" || err != nil {
			return message, err
		}
		if message := validateParamValues(binding.ParamValues, category); message != "" {
			return message, nil
		}
		if missing, err := missingRequiredParams(current.Params, binding.ParamValues); err != nil {
			return "", err
		} else if missing != "" {
			return missing, nil
		}
		binding.ProjectID, binding.EnvironmentID = nullableInt64Ptr(resolved.ProjectID), nullableInt64Ptr(resolved.EnvironmentID)
		binding.BusinessSystemID, binding.ServiceID = nullableInt64Ptr(resolved.BusinessSystemID), nullableInt64Ptr(resolved.ServiceID)
		binding.InstanceMode = resolved.InstanceMode
		key, err := taskBindingKey(*binding)
		if err != nil {
			return "", err
		}
		if seen[key] {
			return "巡检组、挂载范围和参数相同的绑定不能重复添加", nil
		}
		seen[key] = true
	}
	return "", nil
}

func requireTaskCredentialPermission(claims *identity.Claims, shared json.RawMessage) error {
	required, err := sharedEnvironmentUsesCredentials(shared)
	if err != nil {
		return err
	}
	if required && !middleware.HasPermission(claims, CredentialAuthorizePermission) {
		return apperror.ErrPermissionDenied
	}
	return nil
}

func taskBindingKey(binding groupBindingInput) (string, error) {
	binding.BindingID = 0 // Identity is not part of duplicate mount/parameter validation.
	assignments := map[string]paramAssignment{}
	if len(binding.ParamValues) != 0 {
		if err := json.Unmarshal(binding.ParamValues, &assignments); err != nil {
			return "", err
		}
	}
	if len(assignments) == 0 {
		assignments = nil
	}
	canonical, err := json.Marshal(assignments)
	if err != nil {
		return "", err
	}
	binding.ParamValues = canonical
	key, err := json.Marshal(binding)
	return string(key), err
}

func uniqueInt64s(values []int64) []int64 {
	result := make([]int64, 0, len(values))
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// parseGroupBindings 解析 groups 输入（对象数组，须带 mount_type）。
func parseGroupBindings(raw []byte) []groupBindingInput {
	var bindings []groupBindingInput
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return nil
	}
	return bindings
}

func bindingGroupIDs(bindings []groupBindingInput) []int64 {
	ids := make([]int64, 0, len(bindings))
	for _, binding := range bindings {
		if binding.Group != nil && *binding.Group > 0 {
			ids = append(ids, *binding.Group)
		}
	}
	return uniqueInt64s(ids)
}

func nextRunTime(expression string, enabled bool) sql.NullTime {
	if expression == "" || !enabled {
		return sql.NullTime{}
	}
	schedule, err := cron.ParseStandard(expression)
	if err != nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: schedule.Next(time.Now().UTC()), Valid: true}
}
