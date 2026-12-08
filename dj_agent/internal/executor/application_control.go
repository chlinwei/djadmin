package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func (e *Executor) controlApplication(ctx context.Context, job protocol.Job) protocol.JobResult {
	started := time.Now()
	action := valueString(job.Params["control_action"])
	command, commandErr := applicationControlCommand(ctx, job.Params, action)
	if commandErr != nil {
		return applicationControlResult(job, action, started, nil, commandErr)
	}
	controlType := valueString(job.Params["control_type"])
	if action == "status" && (controlType == "docker" || controlType == "docker_compose") {
		return observeApplicationContainers(ctx, job, started, command, controlType)
	}
	output, runErr := command.CombinedOutput()
	return applicationControlResult(job, action, started, output, runErr)
}

// Inspect only fields needed by the service tree. Full inspect includes environment variables.
// Docker uses missingkey=error; index permits absent optional fields without hiding missing required fields.
const containerRuntimeFormat = `{"id":{{json .Id}},"name":{{json .Name}},"image":{{json .Config.Image}},"image_id":{{json .Image}},"state":{{json .State.Status}},"health":{{with index .State "Health"}}{{json (index . "Status")}}{{else}}null{{end}},"started_at":{{json .State.StartedAt}},"restart_count":{{json .RestartCount}},"ports":{{with index . "NetworkSettings"}}{{json (index . "Ports")}}{{else}}null{{end}},"one_off":{{with index .Config "Labels"}}{{json (index . "com.docker.compose.oneoff")}}{{else}}null{{end}}}`

var dockerContainerIDPattern = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

func observeApplicationContainers(ctx context.Context, job protocol.Job, started time.Time, command *exec.Cmd, controlType string) protocol.JobResult {
	finish := func(output []byte, err error) protocol.JobResult {
		return applicationControlResult(job, "status", started, output, err)
	}
	serviceName := ""
	var diagnostic []byte
	if controlType == "docker_compose" {
		var stderr strings.Builder
		command.Stderr = &stderr
		output, err := command.Output()
		diagnostic = []byte(stderr.String())
		if err != nil {
			return finish(diagnostic, err)
		}
		ids := strings.Fields(string(output))
		if len(ids) == 0 {
			result := finish(nil, nil)
			result.Data["container_runtime"] = []json.RawMessage{}
			return result
		}
		if len(ids) > 32 {
			return finish(nil, errors.New("Compose 服务容器数量超过单次检查上限（32）"))
		}
		for _, id := range ids {
			if !dockerContainerIDPattern.MatchString(id) {
				return finish(nil, errors.New("Compose 返回了无效的容器 ID"))
			}
		}
		config := job.Params["compose_config"].(map[string]any)
		serviceName = valueString(config["service_name"])
		command = exec.CommandContext(ctx, "docker", append([]string{"inspect", "--type=container", "--format", containerRuntimeFormat}, ids...)...)
	}
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return finish(append(diagnostic, stderr.String()...), err)
	}
	containers, state, err := parseContainerRuntime(output, serviceName)
	if err != nil {
		return finish(nil, err)
	}
	result := finish([]byte(state), nil)
	result.Data["container_runtime"] = containers
	return result
}

func parseContainerRuntime(output []byte, composeService string) ([]json.RawMessage, string, error) {
	containers := make([]json.RawMessage, 0)
	status := ""
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		var target struct {
			ID     string `json:"id"`
			State  string `json:"state"`
			OneOff string `json:"one_off"`
		}
		if err := json.Unmarshal([]byte(line), &target); err != nil || !dockerContainerIDPattern.MatchString(target.ID) || target.State == "" {
			return nil, "", errors.New("Docker 返回的容器状态格式无效")
		}
		if composeService != "" && strings.EqualFold(target.OneOff, "true") {
			continue
		}
		containers = append(containers, json.RawMessage(line))
		if composeService == "" {
			status = target.State
		} else if target.State == "running" {
			status = composeService
		}
	}
	if composeService == "" && len(containers) != 1 {
		return nil, "", errors.New("Docker 容器检查未返回唯一目标")
	}
	return containers, status, nil
}

func applicationControlResult(job protocol.Job, action string, started time.Time, output []byte, err error) protocol.JobResult {
	finished := time.Now()
	exitCode := readExitCode(err)
	result := protocol.JobResult{
		JobID: job.JobID, Type: job.Type, Action: job.Action,
		Status: protocol.StatusSuccess, ExitCode: exitCode, Stdout: strings.TrimSpace(string(output)),
		StartedAt: started, FinishedAt: finished, CostMS: finished.Sub(started).Milliseconds(),
		Data: map[string]any{"control_action": action, "exit_code": exitCode},
	}
	// 状态命令的非零退出码通常表示 stopped/inactive；配置和命令构造错误仍需正常报错。
	var exitErr *exec.ExitError
	if action == "status" && (err == nil || errors.As(err, &exitErr)) {
		return result
	}
	if err != nil {
		result.Status = protocol.StatusFailed
		result.Error = err.Error()
		result.Stderr = result.Stdout
		result.Stdout = ""
	}
	return result
}

func applicationControlCommand(ctx context.Context, params map[string]any, action string) (*exec.Cmd, error) {
	if action != "start" && action != "stop" && action != "status" {
		return nil, fmt.Errorf("应用控制动作必须为 start、stop 或 status")
	}
	switch valueString(params["control_type"]) {
	case "systemd":
		return applicationSystemdActionCommand(ctx, params, action)
	case "command":
		return applicationCustomControlCommand(ctx, params, action)
	case "docker":
		return applicationDockerControlCommand(ctx, params, action)
	case "docker_compose":
		return applicationComposeControlCommand(ctx, params, action)
	case "external_ha":
		if action != "status" {
			return nil, fmt.Errorf("外部 HA 应用不支持从 dj-agent 执行启停")
		}
		return applicationCustomControlCommand(ctx, params, action)
	default:
		return nil, fmt.Errorf("不支持的应用控制方式")
	}
}

func applicationCustomControlCommand(ctx context.Context, params map[string]any, action string) (*exec.Cmd, error) {
	actions, ok := params["control_actions"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("缺少命令行控制动作配置")
	}
	actionConfig, ok := actions[action].(map[string]any)
	if !ok || strings.TrimSpace(valueString(actionConfig["command"])) == "" {
		return nil, fmt.Errorf("未配置 %s 控制命令", action)
	}
	command, err := applicationRunUserCommand(ctx, valueString(actionConfig["command"]), valueString(params["run_user"]))
	if err != nil {
		return nil, err
	}
	workDirectory := valueString(params["work_directory"])
	if workDirectory != "" {
		if !filepath.IsAbs(workDirectory) {
			return nil, fmt.Errorf("工作目录必须为绝对路径")
		}
		command.Dir = workDirectory
	}
	return command, nil
}

func applicationRunUserCommand(ctx context.Context, commandText, runUser string) (*exec.Cmd, error) {
	if runUser == "" {
		return nil, fmt.Errorf("命令行控制必须配置运行用户")
	}
	targetUser, err := user.Lookup(runUser)
	if err != nil {
		return nil, fmt.Errorf("无法查找应用运行用户 %q: %w", runUser, err)
	}
	targetUID, parseErr := strconv.ParseUint(targetUser.Uid, 10, 32)
	if parseErr != nil {
		return nil, fmt.Errorf("应用运行用户 %q 的 UID 无效", runUser)
	}
	// login shell 加载目标用户 profile，使 JAVA_HOME 等用户级环境生效。
	command := exec.CommandContext(ctx, "/bin/bash", "-lc", commandText)
	command.Env = systemdUserEnvironment(os.Environ(), targetUser, targetUID)
	if uint64(os.Geteuid()) == targetUID {
		return command, nil
	}
	if os.Geteuid() != 0 {
		return nil, fmt.Errorf("dj-agent 必须以 root 或目标用户 %q 运行", runUser)
	}
	targetGID, gidErr := strconv.ParseUint(targetUser.Gid, 10, 32)
	if gidErr != nil {
		return nil, fmt.Errorf("应用运行用户 %q 的 GID 无效", runUser)
	}
	// 直接 setuid/setgid 降权，不走 sudo：sudoers 常带 requiretty，Agent 无 tty 会被拒绝执行。
	command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid:    uint32(targetUID),
		Gid:    uint32(targetGID),
		Groups: supplementaryGroupIDs(targetUser),
	}}
	return command, nil
}

func supplementaryGroupIDs(targetUser *user.User) []uint32 {
	groupIDs, err := targetUser.GroupIds()
	if err != nil {
		return nil
	}
	groups := make([]uint32, 0, len(groupIDs))
	for _, rawGID := range groupIDs {
		gid, parseErr := strconv.ParseUint(rawGID, 10, 32)
		if parseErr != nil {
			continue
		}
		groups = append(groups, uint32(gid))
	}
	return groups
}

func applicationDockerControlCommand(ctx context.Context, params map[string]any, action string) (*exec.Cmd, error) {
	if os.Geteuid() != 0 {
		return nil, fmt.Errorf("Docker 控制命令必须由 root 执行")
	}
	config, ok := params["docker_config"].(map[string]any)
	containerName := ""
	if ok {
		containerName = valueString(config["container_name"])
	}
	if !safeResourceNamePattern.MatchString(containerName) {
		return nil, fmt.Errorf("Docker 容器名称格式无效")
	}
	if action == "status" {
		return exec.CommandContext(ctx, "docker", "inspect", "--type=container", "--format", containerRuntimeFormat, containerName), nil
	}
	return exec.CommandContext(ctx, "docker", action, containerName), nil
}

func applicationComposeControlCommand(ctx context.Context, params map[string]any, action string) (*exec.Cmd, error) {
	config, ok := params["compose_config"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("缺少 Docker Compose 配置")
	}
	projectName := valueString(config["project_name"])
	serviceName := valueString(config["service_name"])
	composeFile := valueString(config["compose_file_path"])
	workingDirectory := valueString(config["working_directory"])
	if !safeResourceNamePattern.MatchString(projectName) || !safeResourceNamePattern.MatchString(serviceName) || !filepath.IsAbs(composeFile) || !filepath.IsAbs(workingDirectory) {
		return nil, fmt.Errorf("Docker Compose 项目、服务或路径格式无效")
	}
	args := []string{"compose", "-f", composeFile, "--project-name", projectName}
	if action == "status" {
		args = append(args, "ps", "--all", "--quiet", serviceName)
	} else {
		args = append(args, action, serviceName)
	}
	command := exec.CommandContext(ctx, "docker", args...)
	command.Dir = workingDirectory
	return command, nil
}

// safeResourceNamePattern 校验 systemd 服务名/容器/资源名白名单（防注入）。
var safeResourceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]*$`)

func applicationSystemdActionCommand(ctx context.Context, params map[string]any, action string) (*exec.Cmd, error) {
	serviceName := valueString(params["service_name"])
	if !safeResourceNamePattern.MatchString(serviceName) {
		return nil, fmt.Errorf("systemd 服务名格式无效")
	}
	systemdAction := map[string]string{"start": "start", "stop": "stop", "status": "is-active"}[action]
	if systemdAction == "" {
		return nil, fmt.Errorf("不支持的应用控制动作")
	}

	scope := valueString(params["systemd_scope"])
	switch scope {
	case "system":
		return exec.CommandContext(ctx, "systemctl", systemdAction, serviceName), nil
	case "user":
		runUser := valueString(params["run_user"])
		if runUser == "" {
			return nil, fmt.Errorf("用户级 Systemd 必须配置运行用户")
		}
		return applicationRunUserCommand(ctx, fmt.Sprintf("systemctl --user %s %s", systemdAction, serviceName), runUser)
	default:
		return nil, fmt.Errorf("Systemd 作用域无效")
	}
}

func systemdUserEnvironment(environment []string, targetUser *user.User, uid uint64) []string {
	overrides := map[string]string{
		"HOME":            targetUser.HomeDir,
		"USER":            targetUser.Username,
		"LOGNAME":         targetUser.Username,
		"XDG_RUNTIME_DIR": fmt.Sprintf("/run/user/%d", uid),
	}
	result := make([]string, 0, len(environment)+len(overrides))
	for _, entry := range environment {
		key, _, found := strings.Cut(entry, "=")
		if found {
			if _, overridden := overrides[key]; overridden {
				continue
			}
		}
		result = append(result, entry)
	}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "XDG_RUNTIME_DIR"} {
		result = append(result, key+"="+overrides[key])
	}
	return result
}
