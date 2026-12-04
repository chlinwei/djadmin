package linuxaudit

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"

	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"
)

const (
	fileRuleType      = "file"
	directoryRuleType = "directory"
	commandRuleType   = "command"
)

func ruleConfigFields(raw json.RawMessage) (map[string]bool, error) {
	if !json.Valid(raw) {
		return nil, errors.New("invalid rule configuration JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return nil, errors.New("rule configuration must be an object")
	}
	fields := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		field, ok := token.(string)
		if err != nil || !ok || fields[field] {
			return nil, errors.New("invalid or duplicate rule configuration field")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return nil, errors.New("invalid rule configuration value")
		}
		fields[field] = true
	}
	return fields, nil
}

func hasRuleConfigFields(fields map[string]bool, expected ...string) bool {
	if len(fields) != len(expected) {
		return false
	}
	for _, field := range expected {
		if !fields[field] {
			return false
		}
	}
	return true
}

func validRulePath(value string) bool {
	return value != "/" && len(value) <= 512 && filePath.MatchString(value) && path.Clean(value) == value
}

func validRulePermissions(value string) bool {
	return value == "w" || value == "a" || value == "wa" || value == "r" || value == "x"
}

type directoryConfig struct {
	Path        string `json:"path"`
	Permissions string `json:"permissions"`
}

type commandConfig struct {
	Preset string `json:"preset"`
}

type permissionConfig struct {
	Preset     string   `json:"preset"`
	Targets    []string `json:"targets,omitempty"`
	Path       string   `json:"path,omitempty"`
	Changes    string   `json:"changes,omitempty"`
	TargetType string   `json:"target_type,omitempty"`
}

type syscallConfig struct {
	Architecture string   `json:"architecture"`
	Syscalls     []string `json:"syscalls"`
	AUID         *uint32  `json:"auid,omitempty"`
	Exe          string   `json:"exe,omitempty"`
	Success      *bool    `json:"success,omitempty"`
	Exit         *int32   `json:"exit,omitempty"`
}

var auditSyscallName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func (config syscallConfig) valid(fields map[string]bool) bool {
	if !fields["architecture"] || !fields["syscalls"] ||
		config.Architecture != "x86_64" && config.Architecture != "aarch64" || len(config.Syscalls) < 1 || len(config.Syscalls) > 8 {
		return false
	}
	for field := range fields {
		switch field {
		case "architecture", "syscalls", "auid", "success", "exit":
		case "exe":
			if !validRulePath(config.Exe) {
				return false
			}
		default:
			return false
		}
	}
	seen := make(map[string]bool, len(config.Syscalls))
	for _, name := range config.Syscalls {
		if name == "all" || !auditSyscallName.MatchString(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

func (input *ruleInput) normalizeConfig() error {
	if input.RuleType == "" {
		input.RuleType = fileRuleType
	}
	var fields map[string]bool
	if len(input.RuleConfig) != 0 {
		var err error
		fields, err = ruleConfigFields(input.RuleConfig)
		if err != nil {
			return apperror.New(400, "rule_config 必须是 JSON 对象，字段不能重复或为 null")
		}
	}
	if input.RuleType == fileRuleType {
		if !validRulePath(input.Path) || !validRulePermissions(input.Permissions) {
			return apperror.New(400, "文件规则须指定规范的绝对文件路径及受支持的访问权限")
		}
		if len(fields) != 0 {
			return apperror.New(400, "文件规则使用 path 和 permissions，不接受额外配置")
		}
		input.RuleConfig = json.RawMessage("{}")
		return nil
	}
	if input.Path != "" || input.Permissions != "" {
		return apperror.New(400, "非文件规则的参数须放在 rule_config 中")
	}
	var config any
	switch input.RuleType {
	case directoryRuleType:
		var value directoryConfig
		if !hasRuleConfigFields(fields, "path", "permissions") || json.Unmarshal(input.RuleConfig, &value) != nil ||
			!validRulePath(value.Path) || !validRulePermissions(value.Permissions) {
			return apperror.New(400, "目录规则须指定规范的绝对目录路径及受支持的访问权限")
		}
		config = value
	case commandRuleType:
		var value commandConfig
		if !hasRuleConfigFields(fields, "preset") || json.Unmarshal(input.RuleConfig, &value) != nil || !auditevent.ValidCommandPreset(value.Preset) {
			return apperror.New(400, "请选择受支持的命令审计预设")
		}
		config = value
	case auditevent.PermissionRuleType:
		var value permissionConfig
		if json.Unmarshal(input.RuleConfig, &value) != nil || !value.valid(fields) {
			return apperror.New(400, "权限规则须指定受支持的预设及其目标")
		}
		slices.Sort(value.Targets)
		config = value
	case auditevent.SyscallRuleType:
		var value syscallConfig
		if json.Unmarshal(input.RuleConfig, &value) != nil || !value.valid(fields) {
			return apperror.New(400, "系统调用规则须指定原生架构、1 至 8 个不同的调用名称及受支持的过滤条件")
		}
		slices.Sort(value.Syscalls)
		config = value
	default:
		return apperror.New(400, "不支持的审计规则类型")
	}
	canonical, err := json.Marshal(config)
	if err != nil {
		return err
	}
	input.RuleConfig = canonical
	return nil
}

func (config permissionConfig) valid(fields map[string]bool) bool {
	switch config.Preset {
	case auditevent.AccountConfigPreset:
		allowed := []string{"/etc/passwd", "/etc/group", "/etc/sudoers", "/etc/sudoers.d"}
		if !hasRuleConfigFields(fields, "preset", "targets") || len(config.Targets) == 0 || len(config.Targets) > len(allowed) {
			return false
		}
		seen := make(map[string]bool, len(config.Targets))
		for _, target := range config.Targets {
			if seen[target] || !slices.Contains(allowed, target) {
				return false
			}
			seen[target] = true
		}
		return true
	case auditevent.FileOwnershipPreset:
		validTarget := hasRuleConfigFields(fields, "preset", "path", "changes") ||
			hasRuleConfigFields(fields, "preset", "path", "changes", "target_type") && config.TargetType == "file"
		return validTarget && validRulePath(config.Path) &&
			(config.Changes == "mode" || config.Changes == "owner" || config.Changes == "both")
	default:
		return false
	}
}
