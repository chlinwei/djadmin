package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type filebeatMainConfigChange struct {
	Field    string `json:"field"`
	Current  string `json:"current"`
	Expected string `json:"expected"`
}

type filebeatMainConfigDiff struct {
	State           string                     `json:"state"`
	Changes         []filebeatMainConfigChange `json:"changes"`
	RestartRequired bool                       `json:"restart_required"`
}

func parseFilebeatMainConfigDiff(raw string) (filebeatMainConfigDiff, error) {
	var receipt struct {
		State           string                     `json:"state"`
		Changes         []filebeatMainConfigChange `json:"changes"`
		RestartRequired *bool                      `json:"restart_required"`
	}
	if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.RestartRequired == nil || receipt.Changes == nil {
		return filebeatMainConfigDiff{}, fmt.Errorf("Filebeat 主配置检查回执无效")
	}
	switch receipt.State {
	case "uninitialized", "drift", "synced":
	default:
		return filebeatMainConfigDiff{}, fmt.Errorf("Filebeat 主配置检查状态无效")
	}
	diff := filebeatMainConfigDiff{
		State: receipt.State, Changes: []filebeatMainConfigChange{}, RestartRequired: *receipt.RestartRequired,
	}
	for _, change := range receipt.Changes {
		// Diff is safe even if an agent sends additional fields, raw YAML or credentials.
		switch change.Field {
		case "configuration", "path.data", "filebeat.inputs", "filebeat.config.inputs",
			"filebeat.config.modules", "output.elasticsearch.hosts", "output.elasticsearch.credentials",
			"output.elasticsearch.ssl.verification_mode":
			change.Current = safeFilebeatMainConfigSummary(change.Current, "different")
			change.Expected = safeFilebeatMainConfigSummary(change.Expected, "canonical")
			diff.Changes = append(diff.Changes, change)
		}
	}
	return diff, nil
}

func safeFilebeatMainConfigSummary(value, defaultValue string) string {
	switch value {
	case "missing", "different", "unreadable", "invalid", "canonical", "managed", "malformed", "noncanonical":
		return value
	default:
		return defaultValue
	}
}

func (handler *Handler) lockLogTargetConfig(ctx context.Context, hostID int64) (func(), error) {
	handler.logConfigLockOnce.Do(func() {
		for i := range handler.logConfigLocks {
			handler.logConfigLocks[i] = make(chan struct{}, 1)
		}
	})
	lock := handler.logConfigLocks[uint64(hostID)%uint64(len(handler.logConfigLocks))]
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	}
}

func (handler *Handler) filebeatOutputForCluster(cluster db.GetDefaultEnabledElasticsearchClusterRow) (filebeatOutputParams, error) {
	password, err := handler.secrets.Decrypt(cluster.Password)
	if err != nil {
		return filebeatOutputParams{}, err
	}
	output, err := buildFilebeatOutputParams(cluster.Hosts, cluster.Username, password, cluster.VerifyTls)
	if err != nil {
		return filebeatOutputParams{}, fmt.Errorf("默认 Elasticsearch 集群地址无效")
	}
	return output, nil
}

func (handler *Handler) runFilebeatMainConfigAction(ctx context.Context, row logTargetRow, action string, timeoutSeconds int32) (string, error) {
	if !handler.agentOnline(row.HostName) {
		return "", fmt.Errorf("host agent is offline")
	}
	cluster, err := db.New(handler.db).GetDefaultEnabledElasticsearchCluster(ctx)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("没有已启用的默认 Elasticsearch 集群，请先在日志存储里配置")
	}
	if err != nil {
		return "", err
	}
	output, err := handler.filebeatOutputForCluster(cluster)
	if err != nil {
		return "", err
	}
	params, err := json.Marshal(gin.H{"output": output})
	if err != nil {
		return "", err
	}
	executeCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	result, err := handler.gateway.Execute(executeCtx, row.HostName, &pb.AutomationExecuteRequest{
		JobId: uuid.NewString(), Type: "custom", Action: action, ParamsJson: string(params), TimeoutSeconds: timeoutSeconds,
	})
	if err != nil || result.GetStatus() != "success" || result.GetExitCode() != 0 {
		// Never propagate agent stdout/stderr for actions which receive the ES password.
		return "", fmt.Errorf("Agent 未能完成 Filebeat 主配置操作，请检查主机、Filebeat 服务及 Agent 版本")
	}
	return result.GetResultDataJson(), nil
}

func (handler *Handler) GetLogTargetMainConfigDiff(c *gin.Context) {
	if parseID(c.Param("id")) < 1 {
		response.BusinessError(c, 400, "invalid log collection target ID", nil)
		return
	}
	row, err := loadLogTarget(c.Request.Context(), handler.db, parseID(c.Param("id")))
	if err != nil {
		response.Error(c, err)
		return
	}
	raw, err := handler.runFilebeatMainConfigAction(c.Request.Context(), row, "inspect_filebeat_main_config", 25)
	if err != nil {
		response.BusinessError(c, 400, err.Error(), nil)
		return
	}
	diff, err := parseFilebeatMainConfigDiff(raw)
	if err != nil {
		response.BusinessError(c, 400, err.Error(), nil)
		return
	}
	response.Success(c, diff)
}

func (handler *Handler) ApplyLogTargetMainConfig(c *gin.Context) {
	if parseID(c.Param("id")) < 1 {
		response.BusinessError(c, 400, "invalid log collection target ID", nil)
		return
	}
	row, err := loadLogTarget(c.Request.Context(), handler.db, parseID(c.Param("id")))
	if err != nil {
		response.Error(c, err)
		return
	}
	restarted, err := handler.applyLogTargetMainConfig(c.Request.Context(), row)
	if err != nil {
		response.BusinessError(c, 400, err.Error(), nil)
		return
	}
	response.Success(c, gin.H{"restarted": restarted})
}

func (handler *Handler) applyLogTargetMainConfig(ctx context.Context, row logTargetRow) (bool, error) {
	unlock, err := handler.lockLogTargetConfig(ctx, row.HostID)
	if err != nil {
		return false, err
	}
	defer unlock()
	return handler.applyLogTargetMainConfigLocked(ctx, row)
}

func (handler *Handler) applyLogTargetMainConfigLocked(ctx context.Context, row logTargetRow) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// The gateway does not cancel a dispatched agent action on HTTP disconnect.
	// Keep the host lock until the bounded action and its DB receipt have finished.
	applyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 135*time.Second)
	defer cancel()
	raw, err := handler.runFilebeatMainConfigAction(applyCtx, row, "apply_filebeat_main_config", 120)
	if err != nil {
		return false, err
	}
	var receipt struct {
		Restarted *bool `json:"restarted"`
	}
	if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Restarted == nil {
		return false, fmt.Errorf("Filebeat 主配置应用回执无效")
	}
	if *receipt.Restarted {
		if err := db.New(handler.db).MarkLogTargetMainConfigRestarted(applyCtx, db.MarkLogTargetMainConfigRestartedParams{
			ID: row.ID, UpdateTime: time.Now().UTC(),
		}); err != nil {
			return true, err
		}
	}
	return *receipt.Restarted, nil
}

func (handler *Handler) initializeLogTargetConfig(ctx context.Context, row logTargetRow) error {
	unlock, err := handler.lockLogTargetConfig(ctx, row.HostID)
	if err != nil {
		return fmt.Errorf("Filebeat 已安装，主配置初始化失败: %w", err)
	}
	defer unlock()
	if _, err := handler.applyLogTargetMainConfigLocked(ctx, row); err != nil {
		return fmt.Errorf("Filebeat 已安装，主配置初始化失败: %w", err)
	}
	if _, err := handler.applyLogTargetInputsLocked(ctx, row, 0); err != nil {
		return fmt.Errorf("Filebeat 已安装，业务片段下发失败: %w", err)
	}
	return nil
}
