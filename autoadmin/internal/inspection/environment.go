package inspection

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"autoadmin/internal/shared/opapolicy"
)

type sharedEnvironmentEntry struct {
	Name       string  `json:"name"`
	Value      *string `json:"value,omitempty"`
	Credential bool    `json:"credential,omitempty"`
}

type checkEnvironmentEntry struct {
	Name   string  `json:"name"`
	Value  *string `json:"value,omitempty"`
	Shared bool    `json:"shared,omitempty"`
}

func validateSharedEnvironment(entries []sharedEnvironmentEntry) (map[string]sharedEnvironmentEntry, error) {
	index := make(map[string]sharedEnvironmentEntry, len(entries))
	for _, entry := range entries {
		if !opapolicy.ValidEnvironmentName(entry.Name) || (entry.Value != nil) == entry.Credential ||
			(entry.Value != nil && strings.ContainsRune(*entry.Value, 0)) {
			return nil, fmt.Errorf("共享环境变量 %q 无效：必须使用合法名称并选择唯一的值来源", entry.Name)
		}
		if _, duplicate := index[entry.Name]; duplicate {
			return nil, fmt.Errorf("共享环境变量 %q 重复", entry.Name)
		}
		index[entry.Name] = entry
	}
	return index, nil
}

func decodeSharedEnvironment(raw json.RawMessage) (map[string]sharedEnvironmentEntry, error) {
	var entries []sharedEnvironmentEntry
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("巡检组共享环境变量格式无效: %w", err)
		}
	}
	return validateSharedEnvironment(entries)
}

func sharedEnvironmentUsesCredentials(raw json.RawMessage) (bool, error) {
	shared, err := decodeSharedEnvironment(raw)
	if err != nil {
		return false, err
	}
	for _, entry := range shared {
		if entry.Credential {
			return true, nil
		}
	}
	return false, nil
}

// The stored check has one environment. Render it to the existing Agent command protocol
// before authorization review and dispatch so both paths see exactly the same recipient set.
func renderCheckEnvironment(config map[string]any, shared map[string]sharedEnvironmentEntry) (map[string]any, error) {
	var entries []checkEnvironmentEntry
	if raw, exists := config["environment"]; exists {
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entries); err != nil || entries == nil {
			return nil, fmt.Errorf("检查项环境变量必须是数组，且只能填写值或引用共享变量")
		}
	}
	env, credentials := map[string]any{}, []any{}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !opapolicy.ValidEnvironmentName(entry.Name) || seen[entry.Name] || (entry.Value != nil) == entry.Shared ||
			(entry.Value != nil && strings.ContainsRune(*entry.Value, 0)) {
			return nil, fmt.Errorf("检查项环境变量 %q 无效或重复", entry.Name)
		}
		seen[entry.Name] = true
		value := entry.Value
		if entry.Shared {
			source, exists := shared[entry.Name]
			if !exists {
				return nil, fmt.Errorf("共享环境变量 %q 不存在", entry.Name)
			}
			if source.Credential {
				credentials = append(credentials, entry.Name)
				continue
			}
			value = source.Value
		}
		env[entry.Name] = *value
	}
	for _, key := range []string{"input_commands", "input_files"} {
		inputs, _ := config[key].([]any)
		for _, raw := range inputs {
			input, _ := raw.(map[string]any)
			_, direct := input["env"]
			_, directCredential := input["credential_env"]
			if direct || directCredential {
				return nil, fmt.Errorf("环境变量只能配置在检查项，不能配置在采集条目")
			}
		}
	}
	if len(entries) == 0 {
		return config, nil
	}
	rawCommands, _ := config["input_commands"].([]any)
	if len(rawCommands) == 0 {
		return nil, fmt.Errorf("配置环境变量的检查项必须含采集命令")
	}
	commands := make([]any, 0, len(rawCommands))
	for _, raw := range rawCommands {
		input, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("采集命令配置无效")
		}
		input = maps.Clone(input)
		if len(env) != 0 {
			input["env"] = env
		}
		if len(credentials) != 0 {
			input["credential_env"] = credentials
		}
		commands = append(commands, input)
	}
	result := maps.Clone(config)
	delete(result, "environment")
	result["input_commands"] = commands
	return result, nil
}
