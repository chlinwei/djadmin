package auditevent

import "encoding/json"

func PermissionPreset(raw string) string {
	var config struct {
		Preset string `json:"preset"`
	}
	if json.Unmarshal([]byte(raw), &config) == nil {
		switch config.Preset {
		case AccountConfigPreset, FileOwnershipPreset:
			return config.Preset
		}
	}
	return ""
}

func ownershipOperation(fields map[string]string) (name, change string) {
	name = rawSyscallName(fields["arch"], fields["syscall"], true)
	switch name {
	case "chmod", "fchmod", "fchmodat", "fchmodat2":
		return name, "mode"
	case "chown", "lchown", "fchown", "fchownat":
		return name, "owner"
	default:
		return "", ""
	}
}
