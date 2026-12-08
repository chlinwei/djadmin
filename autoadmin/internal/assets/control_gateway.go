package assets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/agent/pb"
	db "autoadmin/internal/platform/database/generated"
)

var deploymentGateway *agent.Gateway

const deploymentControlTimeoutSeconds = 120

func SetDeploymentGateway(gateway *agent.Gateway) { deploymentGateway = gateway }

func deploymentControlExecutionContext(ctx context.Context, action string) (context.Context, context.CancelFunc) {
	if action == "status" {
		// Agent execution has its own 120s limit; allow its timeout response to arrive,
		// but do not wait indefinitely on a connected session that never replies.
		return context.WithTimeout(ctx, (deploymentControlTimeoutSeconds+5)*time.Second)
	}
	return context.WithCancel(ctx)
}

func (r *Repository) deploymentControl(ctx context.Context, id int64) (string, map[string]any, error) {
	tx, err := r.pool.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	queries := db.New(tx)
	contexts, err := deploymentControlContexts(ctx, queries, id)
	if err != nil {
		return "", nil, err
	}
	rows, err := queries.ListDeploymentControlActions(ctx, contexts[0].TemplateID)
	if err != nil {
		return "", nil, err
	}
	params, err := deploymentControlParams(contexts[0], rows)
	if err != nil {
		return "", nil, err
	}
	// 相同模板仍可能被服务宏覆盖成不同控制目标，不能任取其中一个执行。
	for _, row := range contexts[1:] {
		other, err := deploymentControlParams(row, rows)
		if err != nil {
			return "", nil, err
		}
		if !reflect.DeepEqual(params, other) {
			return "", nil, ErrDeploymentControlConflict
		}
	}
	// 容器目标保存在模板的独立配置中，不在通用控制上下文里。
	if err := loadContainerControlTarget(ctx, queries, contexts[0].TemplateID, params); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return contexts[0].InstanceName, params, nil
}

func loadContainerControlTarget(ctx context.Context, queries *db.Queries, templateID int64, params map[string]any) error {
	switch params["control_type"] {
	case "docker":
		config, err := queries.GetTemplateDockerConfig(ctx, templateID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("部署模板 %d 缺少 Docker 控制配置", templateID)
		}
		if err != nil {
			return fmt.Errorf("读取 Docker 控制配置: %w", err)
		}
		params["docker_config"] = map[string]string{"container_name": strings.TrimSpace(config.ContainerName)}
	case "docker_compose":
		config, err := queries.GetTemplateComposeConfig(ctx, templateID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("部署模板 %d 缺少 Docker Compose 控制配置", templateID)
		}
		if err != nil {
			return fmt.Errorf("读取 Docker Compose 控制配置: %w", err)
		}
		params["compose_config"] = map[string]string{
			"project_name":      strings.TrimSpace(config.ProjectName),
			"service_name":      strings.TrimSpace(config.ServiceName),
			"working_directory": strings.TrimSpace(config.WorkingDirectory),
			"compose_file_path": strings.TrimSpace(config.ComposeFilePath),
		}
	}
	return nil
}

func deploymentControlContext(ctx context.Context, queries *db.Queries, id int64) (db.ListDeploymentControlContextsRow, error) {
	rows, err := deploymentControlContexts(ctx, queries, id)
	if err != nil {
		return db.ListDeploymentControlContextsRow{}, err
	}
	return rows[0], nil
}

func deploymentControlContexts(ctx context.Context, queries *db.Queries, id int64) ([]db.ListDeploymentControlContextsRow, error) {
	if _, err := queries.LockApplicationDeployment(ctx, id); err != nil {
		return nil, err
	}
	rows, err := queries.ListDeploymentControlContexts(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, sql.ErrNoRows
	}
	// 共享实例只有一份运行状态；模板必须唯一，不能任取一个关联服务的命令执行。
	for _, row := range rows[1:] {
		if row.TemplateID != rows[0].TemplateID {
			return nil, ErrDeploymentTemplateConflict
		}
	}
	return rows, nil
}
func (r *Repository) updateRuntimeStatus(ctx context.Context, id int64, status, output string, containers json.RawMessage) error {
	now := time.Now().UTC()
	return r.queries.UpdateDeploymentRuntimeStatus(ctx, db.UpdateDeploymentRuntimeStatusParams{
		UpdateTime: now, RuntimeStatus: status, RuntimeStatusOutput: output,
		LastStatusCheckTime: sql.NullTime{Time: now, Valid: true}, ContainerRuntime: containers, ID: id,
	})
}
func (s *Service) executeDeploymentControl(ctx context.Context, gateway *agent.Gateway, id int64, action string) (map[string]any, error) {
	if gateway == nil {
		gateway = deploymentGateway
	}
	instanceName, params, err := s.repository.deploymentControl(ctx, id)
	if err != nil {
		s.persistRuntimeCheckFailure(ctx, id, action, err)
		return nil, translate(err)
	}
	if instanceName == "" {
		s.persistRuntimeCheckFailure(ctx, id, action, ErrAgentUnavailable)
		return nil, ErrAgentUnavailable
	}
	params["control_action"] = action
	raw, _ := json.Marshal(params)
	executionCtx, cancel := deploymentControlExecutionContext(ctx, action)
	defer cancel()
	response, err := gateway.Execute(executionCtx, instanceName, &pb.AutomationExecuteRequest{JobId: fmt.Sprintf("app-control-%d", time.Now().UnixNano()), Type: "custom", Action: "control_application", ParamsJson: string(raw), TimeoutSeconds: deploymentControlTimeoutSeconds})
	if err != nil {
		// 保留原始错误原因，便于前端区分"Agent 未连接"与其他执行失败。
		s.persistRuntimeCheckFailure(ctx, id, action, err)
		if action == "status" && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("运行状态检查超时: %w", err)
		}
		return nil, ErrAgentUnavailable
	}
	status := response.Status
	runtime := deploymentControlRuntimeStatus(action, params, response)
	output := fmt.Sprintf("action=%s control_type=%v service_name=%v systemd_scope=%v exit_code=%d\n%s",
		action, params["control_type"], params["service_name"], params["systemd_scope"], response.ExitCode,
		strings.TrimSpace(strings.Join([]string{response.Stdout, response.Stderr, response.ErrorMessage}, "\n")))
	var containers json.RawMessage
	if action == "status" && (runtime == "running" || runtime == "stopped") &&
		(params["control_type"] == "docker" || params["control_type"] == "docker_compose") {
		containers, err = containerRuntimeSnapshot(response.ResultDataJson)
		if err != nil {
			s.persistRuntimeCheckFailure(ctx, id, action, err)
			return nil, err
		}
	}
	if err := s.repository.updateRuntimeStatus(ctx, id, runtime, output, containers); err != nil {
		return nil, err
	}
	return map[string]any{"job_id": response.JobId, "action": action, "status": status, "output": response.Stdout, "exit_code": response.ExitCode, "runtime_status": runtime}, nil
}

func containerRuntimeSnapshot(raw string) (json.RawMessage, error) {
	if raw == "" {
		return nil, nil
	}
	type binding struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}
	type container struct {
		ID           string               `json:"id"`
		Name         string               `json:"name"`
		Image        string               `json:"image"`
		ImageID      string               `json:"image_id"`
		State        string               `json:"state"`
		Health       *string              `json:"health"`
		StartedAt    string               `json:"started_at"`
		RestartCount int                  `json:"restart_count"`
		Ports        map[string][]binding `json:"ports"`
	}
	var result struct {
		Containers []container `json:"container_runtime"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("解析容器运行快照: %w", err)
	}
	if len(result.Containers) > 32 {
		return nil, errors.New("容器运行快照超出单次检查上限")
	}
	for i := range result.Containers {
		item := &result.Containers[i]
		if item.ID == "" || item.Name == "" || item.State == "" {
			return nil, errors.New("容器运行快照缺少标识或状态")
		}
		item.Name = strings.TrimPrefix(item.Name, "/")
	}
	if result.Containers == nil {
		return nil, nil
	}
	return json.Marshal(result.Containers)
}

func deploymentControlRuntimeStatus(action string, params map[string]any, response *pb.AutomationExecuteResponse) string {
	if response.Status != "success" {
		return "error"
	}
	if action != "status" {
		return "unknown"
	}
	switch params["control_type"] {
	case "docker":
		if response.ExitCode != 0 {
			return "error"
		}
		// inspect 成功不代表容器在运行，它也能查询已停止的容器。
		switch strings.TrimSpace(response.Stdout) {
		case "running":
			return "running"
		case "created", "exited", "dead", "paused", "restarting", "removing":
			return "stopped"
		default:
			return "error"
		}
	case "docker_compose":
		if response.ExitCode != 0 {
			return "error"
		}
		config, _ := params["compose_config"].(map[string]string)
		service := config["service_name"]
		if service == "" {
			return "error"
		}
		for _, line := range strings.Split(response.Stdout, "\n") {
			if strings.TrimSpace(line) == service {
				return "running"
			}
		}
		return "stopped"
	}
	if response.ExitCode == 0 {
		return "running"
	}
	// systemctl 的未知单元、权限或总线错误不是“已停止”；只接受明确的非活跃状态。
	state := strings.TrimSpace(response.Stdout)
	if params["control_type"] == "systemd" && (response.ExitCode != 3 || (state != "inactive" && state != "failed")) {
		return "error"
	}
	return "stopped"
}

// persistRuntimeCheckFailure 只在 status 检查失败时把 error 与原因写回，start/stop 的失败不改运行状态；
// 否则前端在 Agent 未连接 / 命令执行失败时只会看到"未知"且没有任何报错。
func (s *Service) persistRuntimeCheckFailure(ctx context.Context, id int64, action string, cause error) {
	if action != "status" || cause == nil {
		return
	}
	if err := s.repository.updateRuntimeStatus(ctx, id, "error", cause.Error(), nil); err != nil {
		slog.Error("persist deployment runtime check failure", "deployment_id", id, "cause", cause, "error", err)
	}
}

// checkDeploymentRuntimeStatus 对单个部署实例执行一次 status 检查并返回落库后的状态。
func (s *Service) checkDeploymentRuntimeStatus(ctx context.Context, id int64) string {
	result, err := s.executeDeploymentControl(ctx, nil, id, "status")
	if err != nil {
		return "error"
	}
	status, _ := result["runtime_status"].(string)
	if status == "" {
		return "unknown"
	}
	return status
}

var _ = sql.ErrNoRows
