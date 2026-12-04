package auditevent

import "time"

const (
	CommandRuleType = "command"
	PrivilegedExec  = "privileged_exec"
	UserExec        = "user_exec"
	NoLoginExec     = "no_login_exec"
)

func ValidCommandPreset(preset string) bool {
	return preset == PrivilegedExec || preset == UserExec || preset == NoLoginExec
}

func SupportsArchive(ruleType string) bool {
	return SupportsRawEvents(ruleType) || ruleType == CommandRuleType
}

type CommandEvent struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	AUID    uint32    `json:"auid"`
	EUID    *uint32   `json:"euid,omitempty"`
	PID     uint32    `json:"pid"`
	Exe     string    `json:"exe,omitempty"`
	Syscall string    `json:"syscall"`
	Success bool      `json:"success"`
}
