package linuxaudit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/gin-gonic/gin"
)

const (
	commandBudget = 25 * time.Second
	waitBudget    = 28 * time.Second
)

type executor interface {
	IsOnline(string) bool
	Execute(context.Context, string, *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error)
}

func (h *Handler) host(ctx context.Context, id int64) (db.GetHostRow, error) {
	host, err := h.q.GetHost(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetHostRow{}, apperror.New(404, "主机不存在")
	}
	if err != nil {
		return db.GetHostRow{}, err
	}
	if h.gateway == nil || !h.gateway.IsOnline(host.InstanceName.String) {
		return db.GetHostRow{}, apperror.New(409, "当前 API 未连接到目标主机的 Agent，请确认 Agent 服务和连接状态后重试")
	}
	return host, nil
}

func (h *Handler) acquire(ctx context.Context) (func(), error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case h.slots <- struct{}{}:
		return func() { <-h.slots }, nil
	default:
		return nil, apperror.New(409, "主机审计请求过多，请稍后重试")
	}
}

type receipt struct {
	Version                 int                       `json:"version"`
	Enabled                 *int                      `json:"enabled"`
	Rules                   []string                  `json:"rules"`
	Applied                 *bool                     `json:"applied"`
	RuntimeOnly             *bool                     `json:"runtime_only"`
	Output                  *string                   `json:"output"`
	NoChange                bool                      `json:"no_change"`
	ArchiveCleaned          bool                      `json:"archive_cleaned"`
	DirectorySupported      bool                      `json:"directory_supported"`
	CommandSupported        bool                      `json:"command_supported"`
	CommandScopesSupported  bool                      `json:"command_scopes_supported"`
	ExecWatchSupported      bool                      `json:"exec_watch_supported"`
	SyscallArchitecture     string                    `json:"syscall_architecture"`
	AccountAuditSupported   bool                      `json:"account_audit_supported"`
	OwnershipAuditSupported bool                      `json:"ownership_audit_supported"`
	OwnershipFileSupported  bool                      `json:"ownership_file_supported"`
	CommandEvents           []auditevent.CommandEvent `json:"command_events"`
	Truncated               bool                      `json:"truncated"`
}

func (h *Handler) execute(ctx context.Context, host, action, jobID string, params any) (receipt, bool, error) {
	payload, err := json.Marshal(params)
	if err != nil {
		return receipt{}, false, err
	}
	executionCtx, cancel := context.WithTimeout(ctx, waitBudget)
	defer cancel()
	if jobID == "" {
		jobID = fmt.Sprintf("linux-audit-%s-%d", action, time.Now().UnixNano())
	}
	result, err := h.gateway.Execute(executionCtx, host, &pb.AutomationExecuteRequest{
		JobId: jobID, Type: "custom", Action: "linux_audit_" + action,
		ParamsJson: string(payload), TimeoutSeconds: int32(commandBudget / time.Second),
	})
	if err != nil || result == nil {
		return receipt{}, true, apperror.WithCause(agentFailure("未收到主机审计结果，请检查 Agent 连接"), err)
	}
	var envelope struct {
		Audit receipt `json:"linux_audit"`
	}
	validReceipt := len(result.ResultDataJson) <= 1024*1024 &&
		json.Unmarshal([]byte(result.ResultDataJson), &envelope) == nil && envelope.Audit.Version == 1
	if result.Status != "success" || result.ExitCode != 0 {
		message := strings.TrimSpace(result.ErrorMessage)
		if message == "" {
			message = "Agent 未成功完成审计操作，请检查版本和主机审计工具"
		}
		text := []rune(message)
		return receipt{NoChange: validReceipt && envelope.Audit.NoChange}, false, agentFailure(string(text[:min(400, len(text))]))
	}
	if !validReceipt {
		return receipt{}, true, agentFailure("Agent 审计回执无效，请检查 Agent 版本")
	}
	return envelope.Audit, false, nil
}

func agentFailure(message string) *apperror.Error {
	return apperror.NewWithHTTP(502, message, http.StatusBadGateway)
}

func (h *Handler) Inspect(c *gin.Context) {
	id, err := routeID(c, "hostId")
	if err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	release, err := h.acquire(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	defer release()
	host, err := h.host(ctx, id)
	if err != nil {
		response.Error(c, err)
		return
	}
	result, _, err := h.execute(ctx, host.InstanceName.String, "inspect", "", struct{}{})
	if err != nil {
		response.Error(c, err)
		return
	}
	if result.Enabled == nil || *result.Enabled < 0 || *result.Enabled > 2 || result.Rules == nil {
		response.Error(c, agentFailure("Agent 未返回有效的运行规则"))
		return
	}
	response.Success(c, gin.H{"enabled": *result.Enabled, "rules": result.Rules})
}

type eventFilter struct {
	Key               string `json:"key"`
	From              string `json:"from"`
	To                string `json:"to"`
	RuleType          string `json:"rule_type,omitempty"`
	Preset            string `json:"preset,omitempty"`
	ExecWatch         bool   `json:"exec_watch,omitempty"`
	SyscallProjection bool   `json:"syscall_projection,omitempty"`
}

func searchFilter(key, from, to string) (eventFilter, error) {
	if !auditKey.MatchString(key) {
		return eventFilter{}, apperror.New(400, "审计 key 无效")
	}
	start, startErr := time.Parse(time.RFC3339, from)
	end, endErr := time.Parse(time.RFC3339, to)
	start, end = start.UTC(), end.UTC()
	// ausearch parses two-digit C-locale dates; reject years that would be interpreted differently.
	if startErr != nil || endErr != nil || start.Year() < 2004 || end.Year() > 2068 || !end.After(start) || end.Sub(start) > 24*time.Hour {
		return eventFilter{}, apperror.New(400, "请输入 2004 至 2068 年的 RFC3339 时间范围，跨度不得超过 24 小时")
	}
	return eventFilter{Key: key, From: start.Format(time.RFC3339Nano), To: end.Format(time.RFC3339Nano)}, nil
}

func (h *Handler) Events(c *gin.Context) {
	id, err := routeID(c, "hostId")
	if err != nil {
		response.Error(c, err)
		return
	}
	filter, err := searchFilter(c.Query("key"), c.Query("from"), c.Query("to"))
	if err != nil {
		response.Error(c, err)
		return
	}
	claims, ok := identity.ClaimsFromContext(c)
	if !ok {
		response.Error(c, apperror.ErrTokenInvalid)
		return
	}
	ctx := c.Request.Context()
	release, err := h.acquire(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	defer release()
	host, err := h.host(ctx, id)
	if err != nil {
		response.Error(c, err)
		return
	}
	rule, err := h.q.GetLinuxAuditEventRuleType(ctx, db.GetLinuxAuditEventRuleTypeParams{
		AuditKey: filter.Key, HostID: id, HostName: host.InstanceName.String,
	})
	if errors.Is(err, sql.ErrNoRows) {
		response.Error(c, apperror.New(404, "该主机没有对应的规则下发历史"))
		return
	}
	if err != nil {
		response.Error(c, err)
		return
	}
	ruleType := rule.RuleType
	preset := auditevent.PermissionPreset(rule.RuleConfig)
	if ruleType == auditevent.PermissionRuleType && preset == "" {
		response.Error(c, apperror.New(409, "权限审计预设无效"))
		return
	}
	commandSearch := ruleType == commandRuleType
	if !commandSearch && !auditevent.SupportsRawEvents(ruleType) {
		response.Error(c, apperror.New(409, "该规则类型不支持查询原始审计事件"))
		return
	}
	if commandSearch {
		filter.RuleType = commandRuleType
		var config commandConfig
		if json.Unmarshal([]byte(rule.RuleConfig), &config) != nil || !auditevent.ValidCommandPreset(config.Preset) {
			response.Error(c, apperror.New(409, "命令审计预设无效"))
			return
		}
		if config.Preset != auditevent.PrivilegedExec {
			filter.Preset = config.Preset
		}
	} else if ruleType == fileRuleType {
		filter.ExecWatch = rule.Permissions == "x"
	} else if ruleType == directoryRuleType {
		var config directoryConfig
		if json.Unmarshal([]byte(rule.RuleConfig), &config) != nil {
			response.Error(c, apperror.New(409, "目录审计配置无效"))
			return
		}
		filter.ExecWatch = config.Permissions == "x"
	} else if ruleType == auditevent.SyscallRuleType {
		filter.SyscallProjection = true
	}
	result, _, err := h.execute(ctx, host.InstanceName.String, "search", "", filter)
	valid := result.Output != nil && result.CommandEvents == nil
	if commandSearch {
		valid = result.CommandEvents != nil && result.Output == nil
	}
	slog.InfoContext(ctx, "Linux audit events queried", "actor", claims.Username, "host_id", id,
		"audit_key", filter.Key, "from", filter.From, "to", filter.To, "success", err == nil && valid, "truncated", result.Truncated)
	if err != nil {
		if commandSearch {
			// A failed or outdated Agent must not forward command diagnostics.
			response.Error(c, agentFailure("未收到 Agent 的结构化命令审计结果"))
			return
		}
		response.Error(c, err)
		return
	}
	if !valid {
		response.Error(c, agentFailure("Agent 未返回有效的事件查询结果"))
		return
	}
	c.Header("Cache-Control", "no-store")
	if commandSearch {
		response.Success(c, gin.H{"events": result.CommandEvents, "truncated": result.Truncated})
		return
	}
	response.Success(c, gin.H{"output": *result.Output, "events": auditevent.SummariesForRawRule(*result.Output, ruleType, preset), "truncated": result.Truncated})
}

type watchRequest struct {
	Key         string            `json:"key"`
	Path        string            `json:"path,omitempty"`
	Permissions string            `json:"permissions,omitempty"`
	ExpiresAt   string            `json:"expires_at"`
	ArchiveKeys []string          `json:"archive_keys,omitempty"`
	RuleType    string            `json:"rule_type,omitempty"`
	Preset      string            `json:"preset,omitempty"`
	RuleConfig  *permissionConfig `json:"rule_config,omitempty"`
	Syscall     *syscallConfig    `json:"syscall,omitempty"`
}

func (h *Handler) deploy(ctx context.Context, ruleID, hostID, version int64, actor, action, requestedType string) (string, error) {
	switch requestedType {
	case "":
		requestedType = fileRuleType
	case fileRuleType, directoryRuleType, commandRuleType, auditevent.PermissionRuleType, auditevent.SyscallRuleType:
	default:
		return "", apperror.New(400, "该规则类型不支持主机下发或撤销")
	}
	release, err := h.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	host, err := h.host(ctx, hostID)
	if err != nil {
		return "", err
	}
	if action == "apply" && host.IsDeletedInCloud {
		return "", apperror.New(409, "已从云平台删除的主机不能接收新规则")
	}
	instance := host.InstanceName.String
	var inspection receipt
	if requestedType != fileRuleType {
		// Check support before recording tasks or assignments for an older Agent.
		inspection, _, err = h.execute(ctx, instance, "inspect", "", struct{}{})
		if err != nil {
			return "", err
		}
		if requestedType == directoryRuleType && !inspection.DirectorySupported {
			return "", apperror.New(409, "目标 Agent 不支持目录审计，请升级后重试")
		}
		if requestedType == commandRuleType && !inspection.CommandSupported {
			return "", apperror.New(409, "目标 Agent 或主机架构不支持命令审计")
		}
	}
	var watch watchRequest
	var taskID int64
	var started time.Time
	var archiveKeys []string
	assignmentCreated := false
	err = h.transact(ctx, func(q *db.Queries) error {
		var err error
		rule, err := lockRule(ctx, q, ruleID)
		if err != nil {
			return err
		}
		if rule.Archived {
			return apperror.New(409, "已归档规则不可下发或撤销")
		}
		if rule.Version != version {
			return apperror.New(409, "规则版本已变更，请刷新后重试")
		}
		if rule.RuleType != requestedType {
			return apperror.New(409, "请求的规则类型与当前版本不符")
		}
		watch = watchRequest{Key: rule.AuditKey, Path: rule.Path, Permissions: rule.Permissions}
		switch requestedType {
		case directoryRuleType:
			var config directoryConfig
			if err := json.Unmarshal(rule.RuleConfig, &config); err != nil {
				return fmt.Errorf("decode stored directory audit config: %w", err)
			}
			watch.RuleType, watch.Path, watch.Permissions = directoryRuleType, config.Path, config.Permissions
		case commandRuleType:
			var config commandConfig
			if err := json.Unmarshal(rule.RuleConfig, &config); err != nil {
				return fmt.Errorf("decode stored command audit config: %w", err)
			}
			if requestedType == directoryRuleType && watch.Permissions == "x" && !inspection.ExecWatchSupported {
				return apperror.New(409, "目标 Agent 不支持文件或目录执行审计，请升级后重试")
			}
			if config.Preset != auditevent.PrivilegedExec && !inspection.CommandScopesSupported {
				return apperror.New(409, "目标 Agent 不支持此命令预设，请升级后重试")
			}
			watch.RuleType, watch.Preset = commandRuleType, config.Preset
		case auditevent.PermissionRuleType:
			var config permissionConfig
			fields, err := ruleConfigFields(rule.RuleConfig)
			if err != nil || json.Unmarshal(rule.RuleConfig, &config) != nil || !config.valid(fields) {
				return apperror.New(409, "已存储的权限审计配置无效")
			}
			if config.Preset == auditevent.AccountConfigPreset && !inspection.AccountAuditSupported ||
				config.Preset == auditevent.FileOwnershipPreset && !inspection.OwnershipAuditSupported {
				return apperror.New(409, "目标 Agent 或主机架构不支持此权限审计预设")
			}
			if config.TargetType == "file" && !inspection.OwnershipFileSupported {
				return apperror.New(409, "目标 Agent 不支持单文件权限变更审计，请升级后重试")
			}
			watch.RuleType, watch.RuleConfig = requestedType, &config
		case auditevent.SyscallRuleType:
			var config syscallConfig
			fields, err := ruleConfigFields(rule.RuleConfig)
			if err != nil || json.Unmarshal(rule.RuleConfig, &config) != nil || !config.valid(fields) {
				return apperror.New(409, "已存储的系统调用审计配置无效")
			}
			if inspection.SyscallArchitecture != config.Architecture {
				return apperror.New(409, "目标 Agent 不支持指定的原生 syscall 架构，请核对主机架构及 Agent 版本")
			}
			watch.RuleType, watch.Syscall = requestedType, &config
		}
		last, err := q.GetLatestLinuxAuditTask(ctx, db.GetLatestLinuxAuditTaskParams{RuleID: ruleID, HostID: hostID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		started = time.Now().UTC()
		if last.Status == "running" || last.Status == "unknown" {
			if started.Before(last.StartedAt.Add(retryAfter)) {
				return apperror.New(409, "上次操作仍在执行或结果未确认，请稍后重试")
			}
			if last.Status == "running" {
				if err := finishTask(ctx, q, last.ID, "unknown", "任务未记录结果，已发起重新核验"); err != nil {
					return err
				}
			}
		}
		assignment, err := q.GetLinuxAuditAssignment(ctx, db.GetLinuxAuditAssignmentParams{RuleID: ruleID, HostID: hostID})
		switch {
		case errors.Is(err, sql.ErrNoRows) && action == "revoke":
			return apperror.New(409, "该主机没有待撤销的规则")
		case errors.Is(err, sql.ErrNoRows):
			if err := q.CreateLinuxAuditAssignment(ctx, db.CreateLinuxAuditAssignmentParams{RuleID: ruleID, HostID: hostID, InstanceName: instance}); err != nil {
				return err
			}
			assignmentCreated = true
		case err != nil:
			return err
		case assignment.InstanceName != instance:
			return apperror.New(409, "主机的 Agent 标识已变更，请恢复原标识并核验后重试")
		}
		if action == "revoke" {
			archiveKeys, err = q.ListLinuxAuditRuleVersionKeys(ctx, ruleID)
			if err != nil {
				return err
			}
			if !slices.Contains(archiveKeys, rule.AuditKey) {
				return apperror.New(409, "规则版本审计键缺失，无法清理主机归档")
			}
		}
		taskID, err = q.CreateLinuxAuditTask(ctx, db.CreateLinuxAuditTaskParams{
			RuleID: ruleID, Version: rule.Version, HostID: hostID, HostName: instance,
			Action: action, Actor: actor, StartedAt: started,
		})
		return err
	})
	if err != nil {
		return "", err
	}

	// Once recorded, finish reconciliation even if the initiating browser disconnects.
	runCtx := context.WithoutCancel(ctx)
	watch.ExpiresAt = started.Add(commandBudget).Format(time.RFC3339Nano)
	watch.ArchiveKeys = archiveKeys
	result, uncertain, runErr := h.execute(runCtx, instance, action, fmt.Sprintf("linux-audit-%d", taskID), watch)
	if runErr == nil && (result.Applied == nil || *result.Applied != (action == "apply") ||
		action == "apply" && (result.RuntimeOnly == nil || requestedType != fileRuleType && !*result.RuntimeOnly)) {
		uncertain = true
		runErr = agentFailure("Agent 未确认规则的预期状态")
	}
	if runErr == nil && action == "revoke" && !result.ArchiveCleaned {
		uncertain = true
		runErr = agentFailure("Agent 未确认本地审计归档已清理，请检查 Agent 版本后重试")
	}
	status, message := "applied", ""
	if action == "revoke" {
		status = "revoked"
	} else if result.RuntimeOnly != nil && *result.RuntimeOnly {
		status = "applied_runtime"
	}
	if runErr != nil {
		status = "failed"
		if uncertain {
			status = "unknown"
		}
		message = runErr.Error()
		if app, ok := apperror.As(runErr); ok {
			message = app.Message()
		}
	}
	persistCtx, cancel := context.WithTimeout(runCtx, 5*time.Second)
	defer cancel()
	err = h.transact(persistCtx, func(q *db.Queries) error {
		if _, err := q.LockLinuxAuditRule(persistCtx, ruleID); err != nil {
			return err
		}
		last, err := q.GetLatestLinuxAuditTask(persistCtx, db.GetLatestLinuxAuditTaskParams{RuleID: ruleID, HostID: hostID})
		if err != nil {
			return err
		}
		if last.ID != taskID {
			return apperror.New(409, "该任务已被更新的核验替代，请刷新查看")
		}
		// An initial apply rejected before any remote effect does not reserve the host forever.
		// Keep an older assignment or any assignment with an unverified outcome.
		if status == "revoked" || assignmentCreated && status == "failed" && result.NoChange {
			if err := q.DeleteLinuxAuditAssignment(persistCtx, db.DeleteLinuxAuditAssignmentParams{RuleID: ruleID, HostID: hostID}); err != nil {
				return err
			}
		}
		return finishTask(persistCtx, q, taskID, status, message)
	})
	if err != nil {
		return "", apperror.WithCause(apperror.NewWithHTTP(600, "未能写入审计任务结果，请核验主机状态", http.StatusInternalServerError), err)
	}
	return status, runErr
}

func finishTask(ctx context.Context, q *db.Queries, id int64, status, message string) error {
	return q.FinishLinuxAuditTask(ctx, db.FinishLinuxAuditTaskParams{
		ID: id, Status: status, ErrorMessage: message, FinishedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
	})
}
