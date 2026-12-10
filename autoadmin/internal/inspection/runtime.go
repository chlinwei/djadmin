package inspection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	"autoadmin/internal/job"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
)

type runTask struct {
	Scope          taskScope
	ID             int64
	Name           string
	Concurrency    int
	Timeout        int
	Bindings       []mountBinding
	Enabled        bool
	MountSummaries []gin.H
}

type runGroup struct {
	ID       int64
	Name     string
	Category string
	Checks   []runCheck
}

type runCheck struct {
	Name      string         `json:"name"`
	Config    map[string]any `json:"config"`
	Severity  string         `json:"severity"`
	Order     uint32         `json:"order"`
	GroupID   int64          `json:"group_id"`
	Group     string         `json:"group"`
	BindingID int64          `json:"binding_id,omitempty"`
}

type runTarget struct {
	ID, HostID, DeploymentID int64
	Name, HostName, HostIP   string
	AgentOnline              bool
	// HostInstanceName 是主机 instance_name（= assets_host.instance_name），
	// 也是 gRPC 网关会话的路由 key；与逻辑服务的 InstanceName 不是一回事。
	HostInstanceName                   string
	AppHome, RunUser, WorkDirectory    string
	InstanceName, Version, ServiceName string
	// Macros 是逻辑服务实例化宏（assets_application_service.macro_values，
	// 如 ORACLE_SID），随部署实例注入检查计划变量展开。
	Macros map[string]string
	// CheckSets 是本目标的检查计划分片：[通用组(主机级), 应用组×各逻辑服务实例]。
	CheckSets []checkSet
	// ServicesSnapshot 记录本主机涉及的逻辑服务实例（快照用）。
	ServicesSnapshot []gin.H
}

type checkResult struct {
	Key, Type, Name, Status, Severity, Message string
	Expected, Actual                           any
	GroupID, BindingID                         int64
	Group                                      string
}

// flattenChecks 把多组的检查项按组顺序摊平成一份检查计划；结果按
// inspection:{execution}:{index} 回查时用同一个摊平序列还原组归属。
func flattenChecks(groups []runGroup) []runCheck {
	checks := make([]runCheck, 0)
	for _, group := range groups {
		for _, check := range group.Checks {
			check.GroupID, check.Group = group.ID, group.Name
			checks = append(checks, check)
		}
	}
	return checks
}

func (handler *Handler) RunTask(context *gin.Context) {
	claims, _ := identity.ClaimsFromContext(context)
	userID, username := int32(0), ""
	if claims != nil {
		userID, username = claims.UserID, claims.Username
	}
	executionID, message, err := handler.startRunWithClaim(context, parseID(context.Param("id")), "manual", userID, username, nil, claims)
	if err != nil {
		response.Error(context, err)
		return
	}
	if message != "" {
		response.BusinessError(context, 400, message, nil)
		return
	}
	response.Success(context, gin.H{"execution_id": executionID, "status": "pending"})
}

// startRun prepares and dispatches one execution. message is a user-facing
// business rejection (empty when the run was accepted); err is an infrastructure failure.
func (handler *Handler) startRunWithClaim(ctx context.Context, taskID int64, triggerType string, userID int32, username string, claim *db.ClaimDueInspectionTaskParams, claims *identity.Claims) (int64, string, error) {
	// Only the internal scheduler has a claim. Manual runs use the caller's permissions.
	allowCredentials := claim != nil || middleware.HasPermission(claims, CredentialAuthorizePermission)
	task, targets, message, err := handler.prepareRunTask(ctx, taskID, allowCredentials)
	if err != nil || message != "" {
		return 0, message, err
	}
	if len(targets) == 0 {
		return 0, "巡检挂载点没有解析到任何目标", nil
	}
	task.MountSummaries = make([]gin.H, 0, len(task.Bindings))
	for _, binding := range task.Bindings {
		mount := binding.mountSummary()
		mount["target_name"] = handler.mountTargetName(ctx, []mountBinding{binding})
		task.MountSummaries = append(task.MountSummaries, mount)
	}
	executionID, err := handler.createExecution(ctx, task, targets, triggerType, userID, username, claim)
	if err != nil {
		return 0, "", err
	}
	if executionID != 0 {
		handler.enqueueExecution(executionID, task, targets)
	}
	return executionID, "", nil
}

func (handler *Handler) prepareRunTask(ctx context.Context, id int64, allowCredentials bool) (runTask, []runTarget, string, error) {
	var task runTask
	tx, err := handler.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return task, nil, "", err
	}
	defer tx.Rollback()
	queries := db.New(tx)
	current, err := queries.GetInspectionTaskRunState(ctx, id)
	if err == sql.ErrNoRows {
		return task, nil, "巡检任务不存在", nil
	}
	if err != nil {
		return task, nil, "", err
	}
	task.ID, task.Name = current.ID, current.Name
	task.Scope = taskScope{current.ProjectID, current.EnvironmentID}
	task.Concurrency, task.Timeout, task.Enabled = int(current.Concurrency), int(current.TimeoutSeconds), current.Enabled
	if !task.Enabled {
		return task, nil, "巡检任务已禁用", nil
	}
	bindingRows, err := queries.ListInspectionTaskBindings(ctx, task.ID)
	if err != nil {
		return task, nil, "", err
	}
	if len(bindingRows) == 0 {
		return task, nil, "巡检任务没有绑定巡检组", nil
	}
	task.Bindings = make([]mountBinding, 0, len(bindingRows))
	totalChecks := 0
	for _, row := range bindingRows {
		binding := mountBindingFromRow(row)
		shared, envErr := decodeSharedEnvironment(row.SharedEnv)
		if envErr != nil {
			return task, nil, "", envErr
		}
		for _, entry := range shared {
			if entry.Credential && !allowCredentials {
				return task, nil, "", apperror.ErrPermissionDenied
			}
		}
		if message, scopeErr := task.Scope.validateBinding(ctx, queries, binding); message != "" || scopeErr != nil {
			return task, nil, message, scopeErr
		}
		if !binding.Enabled {
			return task, nil, "巡检组已禁用: " + binding.Name, nil
		}
		checkRows, checkErr := queries.ListEnabledInspectionChecksForRun(ctx, binding.ID)
		if checkErr != nil {
			return task, nil, "", checkErr
		}
		binding.Checks = make([]runCheck, 0, len(checkRows))
		for _, checkRow := range checkRows {
			var config map[string]any
			if err = json.Unmarshal(checkRow.Config, &config); err != nil {
				return task, nil, "巡检检查项配置数据无效", nil
			}
			if config == nil {
				config = map[string]any{}
			}
			config, err = renderCheckEnvironment(config, shared)
			if err != nil {
				return task, nil, "检查项 " + checkRow.Name + "：" + err.Error(), nil
			}
			binding.Checks = append(binding.Checks, runCheck{Name: checkRow.Name, Config: config, Severity: checkRow.Severity, Order: checkRow.Order})
		}
		totalChecks += len(binding.Checks)
		task.Bindings = append(task.Bindings, binding)
	}
	if totalChecks == 0 {
		return task, nil, "巡检组没有启用的检查项", nil
	}
	// Boundary validation and target resolution must observe the same asset snapshot.
	targets, err := resolveMounts(ctx, queries, task.Bindings)
	if err != nil {
		return task, nil, "", err
	}
	return task, targets, "", tx.Commit()
}

// groupsFromBindings 提取绑定里的组（快照用）。
func groupsFromBindings(bindings []mountBinding) []runGroup {
	groups := make([]runGroup, 0, len(bindings))
	for _, binding := range bindings {
		groups = append(groups, binding.runGroup)
	}
	return groups
}

func (handler *Handler) createExecution(ctx context.Context, task runTask, targets []runTarget, triggerType string, userID int32, username string, claim *db.ClaimDueInspectionTaskParams) (int64, error) {
	businessByHostForTargets := map[int64]gin.H{}
	names := make([]string, 0, len(task.MountSummaries))
	for _, mount := range task.MountSummaries {
		name, _ := mount["target_name"].(string)
		names = append(names, name)
	}
	targetName := combinedTargetName(names)
	if len(names) == 0 {
		targetName = handler.mountTargetName(ctx, task.Bindings)
	}
	taskSnapshot := jsonBytes(gin.H{"id": task.ID, "name": task.Name, "project_id": task.Scope.projectID, "environment_id": task.Scope.environmentID,
		"concurrency": task.Concurrency, "timeout_seconds": task.Timeout, "groups": groupsFromBindings(task.Bindings)})
	groupSnapshots := make([]gin.H, 0, len(task.Bindings))
	for _, binding := range task.Bindings {
		entry := gin.H{"id": binding.ID, "binding_id": binding.BindingID, "name": binding.Name, "category": binding.Category, "checks": binding.Checks, "mount": binding.mountSummary()}
		groupSnapshots = append(groupSnapshots, entry)
	}
	groupSnapshot := jsonBytes(groupSnapshots)
	// 业务链路快照：按目标主机的部署归属解析（纯冗余，失败不阻断执行）。
	serviceSnapshot := gin.H{"name": targetName}
	if len(targets) > 0 {
		hostIDs := make([]int64, 0, len(targets))
		for _, target := range targets {
			hostIDs = append(hostIDs, target.HostID)
		}
		if rows, err := db.New(handler.db).ListHostBusinessChains(ctx, hostIDs); err == nil {
			for _, row := range rows {
				businessByHostForTargets[row.HostID] = businessChainSnapshot(row.ProjectID, row.BusinessSystemID, row.EnvironmentID, row.ProjectName, "", row.BusinessSystemName, row.BusinessSystemOwner, row.EnvironmentName)
			}
		}
	}
	if len(task.MountSummaries) > 0 {
		serviceSnapshot["mounts"] = task.MountSummaries
	}
	targetSnapshot := make([]gin.H, 0, len(targets))
	for _, target := range targets {
		item := gin.H{"deployment_id": target.DeploymentID, "host_id": target.HostID, "host_name": target.HostName, "instance_name": target.InstanceName, "host_ip": target.HostIP, "agent_online": target.AgentOnline}
		if business, ok := businessByHostForTargets[target.HostID]; ok {
			item["business"] = business
		}
		if len(target.ServicesSnapshot) > 0 {
			item["services"] = target.ServicesSnapshot
		}
		bindingIDs := make([]int64, 0, len(target.CheckSets))
		for _, set := range target.CheckSets {
			bindingIDs = append(bindingIDs, set.BindingID)
		}
		item["binding_ids"] = uniqueInt64s(bindingIDs)
		targetSnapshot = append(targetSnapshot, item)
	}
	tx, err := handler.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	queries := db.New(tx)
	if claim != nil {
		// Commit schedule advancement only with the execution and its target rows.
		claimed, err := queries.ClaimDueInspectionTask(ctx, *claim)
		if err != nil || claimed == 0 {
			return 0, err
		}
	}
	now := time.Now().UTC()
	executionID, err := queries.CreateInspectionExecution(ctx, db.CreateInspectionExecutionParams{
		TaskID:            sql.NullInt64{Int64: task.ID, Valid: true},
		TriggerType:       triggerType,
		TaskSnapshot:      taskSnapshot,
		GroupSnapshot:     groupSnapshot,
		ServiceSnapshot:   jsonBytes(serviceSnapshot),
		TargetSnapshot:    jsonBytes(targetSnapshot),
		RequestedUserID:   sql.NullInt32{Int32: userID, Valid: true},
		RequestedUsername: username,
		CreateTime:        now,
		UpdateTime:        now,
	})
	if err != nil {
		return 0, err
	}
	for index := range targets {
		targetID, insertErr := queries.CreateInspectionTargetExecution(ctx, db.CreateInspectionTargetExecutionParams{
			ExecutionID:          executionID,
			DeploymentID:         nullablePositiveID(targets[index].DeploymentID),
			HostID:               sql.NullInt64{Int64: targets[index].HostID, Valid: true},
			TargetName:           targets[index].Name,
			HostIDSnapshot:       sql.NullInt32{Int32: int32(targets[index].HostID), Valid: true},
			HostIpSnapshot:       targets[index].HostIP,
			InstanceNameSnapshot: targets[index].HostInstanceName,
			CreateTime:           now,
			UpdateTime:           now,
		})
		if insertErr != nil {
			return 0, insertErr
		}
		targets[index].ID = targetID
	}
	payload, err := json.Marshal(inspectionDispatch{Task: task, Targets: targets})
	if err != nil {
		return 0, fmt.Errorf("encode inspection dispatch: %w", err)
	}
	if err := queries.StoreInspectionDispatch(ctx, db.StoreInspectionDispatchParams{ID: executionID, DispatchSnapshot: payload}); err != nil {
		return 0, err
	}
	if err = queries.TouchInspectionTaskLastRun(ctx, db.TouchInspectionTaskLastRunParams{
		LastRunTime: sql.NullTime{Time: now, Valid: true}, UpdateTime: now, ID: task.ID,
	}); err != nil {
		return 0, err
	}
	return executionID, tx.Commit()
}

func (handler *Handler) enqueueExecution(executionID int64, task runTask, targets []runTarget) {
	handler.jobs.Go(func(ctx context.Context) { handler.execute(ctx, executionID, task, targets) })
}

func (handler *Handler) execute(ctx context.Context, executionID int64, task runTask, targets []runTarget) {
	stopping, queries := handler.jobs.Stopping(), db.New(handler.db)
	now := time.Now().UTC()
	claimed, claimErr := queries.MarkInspectionExecutionRunning(stopping, db.MarkInspectionExecutionRunningParams{
		StartTime: sql.NullTime{Time: now, Valid: true}, UpdateTime: now, ID: executionID,
	})
	if claimErr != nil {
		slog.Error("claim inspection execution", "execution_id", executionID, "error", claimErr)
		return
	}
	if claimed == 0 {
		return
	}
	limit := task.Concurrency
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}
	semaphore, group := make(chan struct{}, limit), sync.WaitGroup{}
	for _, target := range targets {
		if handler.isCanceled(executionID) || !job.AcquireAgentSlot(ctx, stopping, semaphore) {
			break
		}
		if !job.AcquireAgentSlot(ctx, stopping, handler.globalSlots) {
			<-semaphore
			break
		}
		group.Add(1)
		go func(target runTarget) {
			defer group.Done()
			defer func() { <-semaphore }()
			defer func() { <-handler.globalSlots }()
			handler.executeTarget(ctx, stopping, executionID, task, target)
		}(target)
	}
	group.Wait()
	if stopping.Err() != nil || handler.isCanceled(executionID) {
		return // Persisted pending targets remain eligible for startup recovery.
	}
	if err := handler.interruptDispatch(stopping, executionID, true, false); err != nil {
		slog.Error("reconcile unfinished inspection targets", "execution_id", executionID, "error", err)
		return
	}
	handler.finishExecution(stopping, executionID, task.Bindings)
}

func (handler *Handler) finishExecution(ctx context.Context, executionID int64, bindings []mountBinding) {
	queries := db.New(handler.db)
	outcomes, err := queries.CountInspectionTargetOutcomes(ctx, executionID)
	if err != nil {
		slog.Error("count inspection outcomes", "execution_id", executionID, "error", err)
		return
	}
	warnings, err := queries.CountInspectionWarningResults(ctx, executionID)
	if err != nil {
		slog.Error("count inspection warnings", "execution_id", executionID, "error", err)
		return
	}
	status := "success"
	skippedBindings := 0
	for _, binding := range bindings {
		if binding.SkippedReason != "" {
			skippedBindings++
		}
	}
	switch {
	case outcomes.Failed > 0:
		status = "failed"
	case outcomes.Success == 0 && outcomes.Canceled > 0:
		status = "canceled"
	case outcomes.Success == 0 && outcomes.Skipped > 0:
		// 没有任何目标真正执行（全部离线跳过）时不算失败。
		status = "skipped"
	case outcomes.Success == 0:
		status = "failed"
	case len(bindings) > 1 && (skippedBindings > 0 || outcomes.Skipped > 0):
		// A multi-binding round must not report complete success for partial coverage.
		status = "failed"
	}
	if handler.isCanceled(executionID) {
		status = "canceled"
	}
	summary := jsonBytes(gin.H{"total": outcomes.Success + outcomes.Failed + outcomes.Canceled + outcomes.Skipped, "success": outcomes.Success, "failed": outcomes.Failed,
		"canceled": outcomes.Canceled, "skipped": outcomes.Skipped, "warning": warnings, "skipped_bindings": skippedBindings})
	now := time.Now().UTC()
	if _, err := queries.FinishInspectionExecution(ctx, db.FinishInspectionExecutionParams{
		Status: status, Summary: summary, EndTime: sql.NullTime{Time: now, Valid: true},
		UpdateTime: now, ID: executionID,
	}); err != nil {
		slog.Error("finish inspection execution", "execution_id", executionID, "error", err)
	}
}

func combinedTargetName(names []string) string {
	seen := make(map[string]bool, len(names))
	unique := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" && !seen[name] {
			seen[name] = true
			unique = append(unique, name)
		}
	}
	return strings.Join(unique, "；")
}

// mountTargetName 把首个挂载点绑定转成带完整业务链路的目标名，如
// "项目 kul · 业务 cdm @ test · 逻辑服务 artemis"；查不到名称时回退 ID。
func (handler *Handler) mountTargetName(ctx context.Context, bindings []mountBinding) string {
	if len(bindings) == 0 {
		return ""
	}
	binding := bindings[0]
	queries := db.New(handler.db)
	switch binding.MountType {
	case mountService:
		if !binding.ServiceID.Valid {
			return ""
		}
		serviceName, err := queries.GetApplicationServiceName(ctx, binding.ServiceID.Int64)
		if err != nil || serviceName == "" {
			return fmt.Sprintf("逻辑服务 #%d", binding.ServiceID.Int64)
		}
		chain, err := queries.GetInspectionServiceBusinessChain(ctx, binding.ServiceID.Int64)
		if err != nil {
			return "逻辑服务 " + serviceName
		}
		name := "逻辑服务 " + serviceName
		if prefix := chainPrefix(chain.ProjectName, chain.BusinessSystemName, chain.EnvironmentName); prefix != "" {
			name = prefix + " · " + name
		}
		return name
	case mountBusiness:
		if !binding.BusinessSystemID.Valid {
			return ""
		}
		business, err := queries.GetBusinessSystem(ctx, binding.BusinessSystemID.Int64)
		if err != nil || business.Name == "" {
			return fmt.Sprintf("业务 #%d", binding.BusinessSystemID.Int64)
		}
		text := "业务 " + business.Name
		if binding.EnvironmentID.Valid {
			if environmentName, envErr := queries.GetBusinessEnvironmentNameByID(ctx, binding.EnvironmentID.Int64); envErr == nil && environmentName != "" {
				text += " @ " + environmentName
			}
		}
		if business.ProjectName != "" {
			text = "项目 " + business.ProjectName + " · " + text
		}
		return text
	case mountProject, mountEnv:
		if !binding.ProjectID.Valid {
			return ""
		}
		projectName, _ := queries.GetProjectNameByID(ctx, binding.ProjectID.Int64)
		if projectName == "" {
			return fmt.Sprintf("项目 #%d", binding.ProjectID.Int64)
		}
		if binding.MountType == mountEnv && binding.EnvironmentID.Valid {
			if environmentName, envErr := queries.GetBusinessEnvironmentNameByID(ctx, binding.EnvironmentID.Int64); envErr == nil && environmentName != "" {
				return fmt.Sprintf("项目 %s @ %s", projectName, environmentName)
			}
		}
		return "项目 " + projectName
	}
	return ""
}

// chainPrefix 组合 "项目 X · 业务 Y @ 环境 Z" 前缀，空层级跳过。
func chainPrefix(projectName, businessName, environmentName string) string {
	parts := make([]string, 0, 3)
	if projectName != "" {
		parts = append(parts, "项目 "+projectName)
	}
	if businessName != "" {
		text := "业务 " + businessName
		if environmentName != "" {
			text += " @ " + environmentName
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " · ")
}

// businessChainSnapshot 把 项目/业务系统/环境 链路整理进快照；ID 为空的层级省略。
func businessChainSnapshot(projectID, businessSystemID, environmentID sql.NullInt64, projectName, projectOwner, businessSystemName, businessSystemOwner, environmentName string) gin.H {
	chain := gin.H{}
	if projectID.Valid {
		chain["project"] = gin.H{"id": projectID.Int64, "name": projectName, "owner": projectOwner}
	}
	if businessSystemID.Valid {
		chain["business_system"] = gin.H{"id": businessSystemID.Int64, "name": businessSystemName, "owner": businessSystemOwner}
	}
	if environmentID.Valid {
		chain["environment"] = gin.H{"id": environmentID.Int64, "name": environmentName}
	}
	if len(chain) == 0 {
		return nil
	}
	return chain
}
func jsonBytes(value any) []byte { raw, _ := json.Marshal(value); return raw }

// nullablePositiveID 把非正的 ID 当成"没有值"写 NULL。
func nullablePositiveID(value int64) sql.NullInt64 {
	if value > 0 {
		return sql.NullInt64{Int64: value, Valid: true}
	}
	return sql.NullInt64{}
}

func inspectionTargetPassed(results []checkResult) bool {
	for _, item := range results {
		if item.Status != "pass" && item.Status != "skipped" {
			return false
		}
	}
	return len(results) > 0
}

func (handler *Handler) executeTarget(ctx, stopping context.Context, executionID int64, task runTask, target runTarget) {
	if handler.isCanceled(executionID) {
		return
	}
	queries := db.New(handler.db)
	now := func() time.Time { return time.Now().UTC() }
	claimed, err := queries.ClaimInspectionDispatchTarget(stopping, db.ClaimInspectionDispatchTargetParams{
		StartTime: sql.NullTime{Time: now(), Valid: true}, UpdateTime: now(), ID: target.ID,
	})
	if err != nil {
		slog.Error("claim inspection target", "target_id", target.ID, "error", err)
		return
	}
	if claimed == 0 {
		return
	}
	dispatch := credentialDispatch{handler: handler, ctx: ctx, taskID: task.ID, target: target}
	if handler.credentialDecryptor != nil {
		dispatch.generation = handler.gateway.ReadySessionGeneration(target.HostInstanceName)
	}
	agentChecks, checks, results := buildCheckPlan(task, target, executionID, dispatch.inject)
	dispatch.close()
	errorMessage := ""
	if len(results) > 0 {
		errorMessage = results[0].Message
	}
	skipOffline := func() {
		if err := queries.SkipInspectionTarget(ctx, db.SkipInspectionTargetParams{
			ErrorMessage: "Agent 离线，未执行巡检", EndTime: sql.NullTime{Time: now(), Valid: true},
			UpdateTime: now(), ID: target.ID,
		}); err != nil {
			slog.Error("skip offline inspection target", "target_id", target.ID, "error", err)
		}
	}
	if len(agentChecks) > 0 {
		if target.HostInstanceName == "" || !handler.gateway.IsOnline(target.HostInstanceName) {
			if len(results) == 0 {
				skipOffline()
				return
			}
			errorMessage += "；Agent 离线，其余检查未执行"
		} else {
			// 巡检中心模式：只下发检查计划，基线类的应用控制状态/端口/路径/日志内置检查已移除。
			plan := gin.H{"schema_version": 1, "checks": agentChecks}
			for _, check := range agentChecks {
				config, _ := check["config"].(gin.H)
				commands, _ := config["input_commands"].([]any)
				if slices.ContainsFunc(commands, func(raw any) bool {
					command, _ := raw.(gin.H)
					env, _ := command["env"].(map[string]any)
					return len(env) != 0
				}) {
					plan["required_capabilities"] = []string{"opa:command-env"}
					break
				}
			}
			params := jsonBytes(gin.H{"check_plan": plan})
			requestCtx, cancel := context.WithTimeout(ctx, time.Duration(task.Timeout+45)*time.Second)
			request := &pb.AutomationExecuteRequest{JobId: fmt.Sprintf("inspection-%d-%d", executionID, target.ID), Type: "custom", Action: "check_application_baseline", ParamsJson: string(params), TimeoutSeconds: int32(task.Timeout)}
			generation := uint64(0)
			if dispatch.injected {
				generation = dispatch.generation
			}
			agentResponse, err := handler.gateway.ExecuteOnSession(requestCtx, target.HostInstanceName, generation, request)
			cancel()
			if err != nil {
				// 与前置在线检查一致：下发瞬间掉线按"未执行"跳过，不计为检查失败。
				if errors.Is(err, agent.ErrAgentOffline) && len(results) == 0 && !dispatch.injected {
					skipOffline()
					return
				}
				errorMessage = err.Error()
				if dispatch.injected && errors.Is(err, agent.ErrAgentOffline) {
					errorMessage = "已校验的 Agent 会话断开或变更，未重试应用密码下发"
				}
				results = append(results, checkResult{Key: "check_plan", Type: "plan", Name: "Agent 检查计划", Status: "error", Severity: "critical", Message: errorMessage})
			} else {
				results = append(results, decodeAgentResults(agentResponse.ResultDataJson, checks)...)
				errorMessage = first(agentResponse.ErrorMessage, errorMessage)
			}
		}
		errorMessage = dispatch.redact(results, errorMessage)
	}
	if handler.isCanceled(executionID) {
		_ = queries.CancelInspectionTarget(ctx, db.CancelInspectionTargetParams{
			EndTime: sql.NullTime{Time: now(), Valid: true}, UpdateTime: now(), ID: target.ID,
		})
		return
	}
	status := "success"
	if !inspectionTargetPassed(results) {
		status = "failed"
	}
	if insertErr := handler.insertResults(ctx, target.ID, results); insertErr != nil {
		errorMessage = strings.TrimSpace(errorMessage + "；巡检结果写入失败: " + insertErr.Error())
		status = "failed"
	}
	passed := status == "success"
	_ = queries.FinishInspectionTarget(ctx, db.FinishInspectionTargetParams{
		Status: status, Passed: &passed, ErrorMessage: errorMessage,
		RawResult: jsonBytes(gin.H{"passed": passed, "checks": results}),
		EndTime:   sql.NullTime{Time: now(), Valid: true}, UpdateTime: now(), ID: target.ID,
	})
}

// insertResults 逐条落检查结果。
//
// 原实现按 100 行/批拼一条多行 INSERT：占位符个数随入参变化、且用 `?` 占位符——是 sqlc
// 表达不了、PG 变体（pgx）也跑不通的形状。改为逐条 sqlc INSERT：结果落在"每主机一次远端
// 检查"之后，条数由检查项数量决定（几十到几百），摊在以远端命令为主的耗时里可以忽略；
// 真要回到批量插入就按方言各写一份。与 baseline 的 flushResults 同一取舍（SQL_DESIGN §6.3）。
func (handler *Handler) insertResults(ctx context.Context, targetID int64, results []checkResult) error {
	queries := db.New(handler.db)
	now := time.Now().UTC()
	for _, item := range results {
		if err := queries.CreateInspectionResult(ctx, db.CreateInspectionResultParams{
			TargetID: targetID, CheckKey: item.Key, CheckType: item.Type, Name: item.Name, Status: item.Status,
			Severity: item.Severity, GroupID: nullablePositiveID(item.GroupID), GroupName: item.Group,
			BindingID:     nullablePositiveID(item.BindingID),
			ExpectedValue: nullableJSON(item.Expected), ActualValue: nullableJSON(item.Actual),
			Message: item.Message, CreateTime: now, UpdateTime: now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func compileAgentCheck(context runTarget, check runCheck, index int, executionID int64, params map[string]string) gin.H {
	config := check.Config
	// 唯一执行器 OPA：check_plan 不再携带 executor 字段（Agent 侧恒按 opa 处理）。
	compiled := gin.H{"key": fmt.Sprintf("inspection:%d:%d", executionID, index), "name": check.Name, "requires_running": false}
	resolve := func(value any) string { return resolveVariables(fmt.Sprint(value), context, params) }
	compiled["config"] = gin.H{
		"input_commands": resolveOpaInputs(config["input_commands"], resolve),
		"input_files":    resolveOpaInputs(config["input_files"], resolve),
		"policy":         config["policy"], // Rego 是代码不是路径，不做变量展开
	}
	compiled["run_user"] = first(resolve(config["run_user"]), context.RunUser, "root")
	// 主机上下文走独立字段（input 信封的 host），不混入 policy。
	compiled["host_ip"] = context.HostIP
	compiled["host_name"] = context.HostName
	if vars, ok := config["vars"]; ok {
		compiled["vars"] = vars
	}
	return compiled
}

// resolveOpaInputs 展开采集条目 exec/path 里的 ${变量}（HOST_IP、APP_HOME 等），
// 其余字段原样透传。
func resolveOpaInputs(raw any, resolve func(any) string) []any {
	items, ok := raw.([]any)
	if !ok {
		return []any{}
	}
	resolved := make([]any, 0, len(items))
	for _, item := range items {
		entry, valid := item.(map[string]any)
		if !valid {
			continue
		}
		clone := gin.H{}
		for key, value := range entry {
			if key == "exec" || key == "path" {
				clone[key] = resolve(value)
			} else {
				clone[key] = value
			}
		}
		resolved = append(resolved, clone)
	}
	return resolved
}

// standardVars 是部署实例内置的变量表（来自部署模板/资产，每个实例各异）。
func standardVars(target runTarget) map[string]string {
	return map[string]string{
		"APP_HOME":            target.AppHome,
		"RUN_USER":            target.RunUser,
		"INSTANCE_NAME":       target.InstanceName,
		"APPLICATION_VERSION": target.Version,
		"HOST_IP":             target.HostIP,
		"HOST_NAME":           target.HostName,
		"SERVICE_NAME":        target.ServiceName,
	}
}

var inspectionVariable = regexp.MustCompile(`\$\{[^{}]+\}`)

// 先展开检查参数，再展开内置变量；每一阶段只扫描一次，避免审阅和下发因 map 顺序不同而产生不同命令。
func resolveVariables(value string, target runTarget, params map[string]string) string {
	return resolveVariablesWithInputs(value, target, params, nil)
}

func resolveVariablesWithInputs(value string, target runTarget, params, inputs map[string]string) string {
	expand := func(text, stage string, variables map[string]string) string {
		return inspectionVariable.ReplaceAllStringFunc(text, func(token string) string {
			if replacement, ok := variables[token[2:len(token)-1]]; ok {
				if inputs != nil {
					inputs[stage+token] = replacement
				}
				return replacement
			}
			return token
		})
	}
	return expand(expand(value, "param:", params), "builtin:", standardVars(target))
}

func decodeAgentResults(raw string, checks []runCheck) []checkResult {
	var data struct {
		Checks []struct {
			Key, Type, Name, Status, Message string
			Expected, Actual                 any
		} `json:"checks"`
	}
	if json.Unmarshal([]byte(raw), &data) != nil {
		return []checkResult{{Key: "check_plan", Type: "plan", Name: "Agent 检查计划", Status: "error", Severity: "critical", Message: "Agent 返回结果格式无效"}}
	}
	results := make([]checkResult, 0, len(data.Checks))
	for _, item := range data.Checks {
		severity := "critical"
		var groupID, bindingID int64
		var groupName string
		parts := strings.Split(item.Key, ":")
		if len(parts) == 3 {
			var index int
			if _, err := fmt.Sscanf(parts[2], "%d", &index); err == nil && index >= 0 && index < len(checks) {
				severity = first(checks[index].Severity, "critical")
				groupID, groupName = checks[index].GroupID, checks[index].Group
				bindingID = checks[index].BindingID
			}
		}
		results = append(results, checkResult{Key: item.Key, Type: item.Type, Name: item.Name, Status: item.Status, Severity: severity, Expected: item.Expected, Actual: item.Actual, Message: item.Message, GroupID: groupID, Group: groupName, BindingID: bindingID})
	}
	return results
}

func nullableJSON(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	return jsonBytes(value)
}
func first(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" && value != "<nil>" {
			return value
		}
	}
	return ""
}
