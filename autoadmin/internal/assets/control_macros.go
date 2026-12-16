package assets

import (
	"encoding/json"
	"fmt"
	"strings"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/logmacro"
)

func deploymentMacroValues(row db.ListDeploymentControlContextsRow) map[string]string {
	values := logmacro.Merge(
		logmacro.TemplateDefaults(string(row.MacroDefinitions)),
		logmacro.ParseValues(string(row.MacroValues)),
		logmacro.ParseValues(string(row.RuntimeVariables)),
	)
	if _, exists := values["APP_HOME"]; !exists && row.AppHome != "" {
		values["APP_HOME"] = row.AppHome
	}
	return values
}

func deploymentInstanceMacroNames(raw json.RawMessage) ([]string, error) {
	var definitions []struct {
		Name        string `json:"name"`
		PerInstance bool   `json:"per_instance"`
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &definitions); err != nil {
			return nil, apperror.WithCause(apperror.New(apperror.CodeInvalidArgument, "部署模板宏定义格式无效"), err)
		}
	}
	var names []string
	for _, macro := range definitions {
		if macro.PerInstance {
			names = append(names, strings.TrimSpace(macro.Name))
		}
	}
	return names, nil
}

func validateDeploymentInstanceMacros(rows []db.ListDeploymentControlContextsRow) error {
	for _, row := range rows {
		names, err := deploymentInstanceMacroNames(row.MacroDefinitions)
		if err != nil {
			return err
		}
		values := deploymentMacroValues(row)
		for _, name := range names {
			resolved, err := logmacro.ResolveChecked("${"+name+"}", values)
			if values[name] == "" || err != nil || strings.TrimSpace(resolved) == "" {
				return apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("部署实例 %s 的宏 %s 缺少有效值", row.DeploymentInstanceName, name))
			}
		}
	}
	return nil
}

func deploymentControlParams(row db.ListDeploymentControlContextsRow, actions []db.ListDeploymentControlActionsRow) (map[string]any, error) {
	values := deploymentMacroValues(row)
	render := func(value, field string, shell bool) (string, error) {
		// 命令中的未声明变量留给目标用户的 shell；用户名和路径等结构字段必须完整解析。
		resolve := logmacro.ResolveChecked
		if shell {
			resolve = logmacro.ResolveShell
		}
		resolved, err := resolve(value, values)
		if err != nil {
			return "", apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("应用控制字段 %s：%s", field, err))
		}
		return resolved, nil
	}
	params := map[string]any{
		"control_type": row.ControlType, "systemd_scope": row.SystemdScope,
		"instance_name": row.DeploymentInstanceName,
	}
	for _, field := range []struct{ name, value string }{
		{"run_user", row.RunUser}, {"work_directory", row.WorkDirectory},
		{"app_home", row.AppHome}, {"service_name", row.ServiceName},
	} {
		value, err := render(field.value, field.name, false)
		if err != nil {
			return nil, err
		}
		if field.name == "run_user" && field.value != "" && strings.TrimSpace(value) == "" {
			return nil, apperror.New(apperror.CodeInvalidArgument, "应用控制运行用户的宏解析结果为空")
		}
		params[field.name] = value
	}
	controlActions := map[string]any{}
	for _, action := range actions {
		command, err := render(action.Command, action.Action, true)
		if err != nil {
			return nil, err
		}
		var codes []int
		if err := json.Unmarshal(action.SuccessExitCodes, &codes); err != nil {
			return nil, fmt.Errorf("decode %s control success exit codes: %w", action.Action, err)
		}
		controlActions[action.Action] = map[string]any{
			"command": command, "timeout_seconds": action.TimeoutSeconds, "success_exit_codes": codes,
		}
	}
	params["control_actions"] = controlActions
	return params, nil
}
