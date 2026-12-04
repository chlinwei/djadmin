//go:build linux

package executor

import (
	"encoding/hex"
	"errors"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type commandAuditEvent struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	AUID    uint32    `json:"auid"`
	EUID    *uint32   `json:"euid,omitempty"`
	PID     uint32    `json:"pid"`
	Exe     string    `json:"exe,omitempty"`
	Syscall string    `json:"syscall"`
	Success bool      `json:"success"`
}

var auditSyscallField = regexp.MustCompile(`(?:^|[ \t]+)([A-Za-z0-9_]+)=("(?:[^"\\]|\\.)*"|[^ \t"]+)`)

func nativeAuditSyscallsSupported() bool {
	return nativeAuditArchitecture() != ""
}

func nativeAuditArchitecture() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return ""
	}
}

func nonExecAuditPermissions(permissions string) bool {
	return permissions != "" && strings.Trim(permissions, "rwa") == ""
}

func commandAuditFilters(scope string) []string {
	switch scope {
	case "user_exec":
		return []string{"arch=b64", "euid!=0", "auid!=4294967295"}
	case "no_login_exec":
		return []string{"arch=b64", "auid=4294967295"}
	default:
		return []string{"arch=b64", "euid=0", "auid!=4294967295"}
	}
}

func exactCommandAuditRule(fields []string, key, scope string) bool {
	return exactAuditSyscallRule(fields, key, []string{"execve", "execveat"}, commandAuditFilters(scope)...)
}

func disjointCommandAuditRule(fields []string, req auditRequest) bool {
	for i := 2; i+1 < len(fields); i += 2 {
		key := fields[i+1]
		if fields[i] == "-F" {
			var ok bool
			key, ok = strings.CutPrefix(key, "key=")
			if !ok {
				continue
			}
		} else if fields[i] != "-k" {
			continue
		}
		for _, scope := range []string{"", "user_exec", "no_login_exec"} {
			if scope != req.commandPreset && auditKeyPattern.MatchString(key) && exactCommandAuditRule(fields, key, scope) {
				return true
			}
		}
	}
	return false
}

func exactAuditSyscallRule(fields []string, key string, calls []string, filters ...string) bool {
	if len(fields) < 2 || len(fields)%2 != 0 || fields[0] != "-a" ||
		fields[1] != "always,exit" && fields[1] != "exit,always" {
		return false
	}
	remainingCalls := slices.Clone(calls)
	for i, name := range remainingCalls {
		if name == "fchmodat2" {
			remainingCalls[i] = fchmodat2AuditNumber
		}
	}
	remainingFilters := append(slices.Clone(filters), "key="+key)
	for i := 2; i < len(fields); i += 2 {
		opt, value := fields[i], fields[i+1]
		switch opt {
		case "-S":
			for name := range strings.SplitSeq(value, ",") {
				if name == "fchmodat2" {
					name = fchmodat2AuditNumber
				}
				j := slices.Index(remainingCalls, name)
				if j == -1 {
					return false
				}
				remainingCalls = slices.Delete(remainingCalls, j, j+1)
			}
		case "-F", "-k":
			if opt == "-k" {
				value = "key=" + value
			} else if value == "auid!=-1" || value == "auid!=unset" {
				value = "auid!=4294967295"
			} else if value == "auid=-1" || value == "auid=unset" {
				value = "auid=4294967295"
			}
			j := slices.IndexFunc(remainingFilters, func(expected string) bool { return auditFilterMatches(value, expected) })
			if j == -1 {
				return false
			}
			remainingFilters = slices.Delete(remainingFilters, j, j+1)
		default:
			return false
		}
	}
	return len(remainingCalls) == 0 && len(remainingFilters) == 0
}

func auditFilterMatches(listed, expected string) bool {
	if listed == expected {
		return true
	}
	if got, ok := strings.CutPrefix(listed, "auid="); ok {
		if want, ok := strings.CutPrefix(expected, "auid="); ok {
			n, err := strconv.ParseInt(got, 10, 32)
			return err == nil && n < 0 && strconv.FormatUint(uint64(uint32(n)), 10) == want
		}
	}
	if name, ok := strings.CutPrefix(listed, "exit=-"); ok {
		if want, ok := strings.CutPrefix(expected, "exit=-"); ok {
			n, err := strconv.ParseUint(want, 10, 32)
			if err == nil {
				errno := syscall.Errno(n)
				// auditctl prints symbolic errno names even without -i.
				return name != "" && name == unix.ErrnoName(errno) || name == "EWOULDBLOCK" && errno == unix.EWOULDBLOCK ||
					name == "ENOTSUP" && errno == unix.ENOTSUP || name == "EDEADLOCK" && errno == unix.EDEADLOCK
			}
		}
	}
	return false
}

func projectCommandAudit(output, key, scope string) ([]commandAuditEvent, error) {
	events := make([]commandAuditEvent, 0)
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(output, "\n") {
		head := auditArchiveRecordHead.FindStringSubmatch(line)
		if head == nil || head[2] != "SYSCALL" {
			continue
		}
		raw, _, _ := strings.Cut(strings.TrimSpace(line[len(head[0]):]), "\x1d")
		match := auditArchiveRecordKey.FindStringSubmatch(raw)
		if match == nil || match[1] != key {
			continue
		}
		id := head[3] + "." + head[4] + ":" + head[5]
		identity := head[1] + "\x00" + id
		if seen[identity] {
			return nil, errors.New("multiple SYSCALL records for a command audit event")
		}
		seen[identity] = true
		fields := make(map[string]string)
		end := 0
		for _, indexes := range auditSyscallField.FindAllStringSubmatchIndex(raw, -1) {
			name := raw[indexes[2]:indexes[3]]
			if indexes[0] != end || fields[name] != "" {
				return nil, errors.New("ambiguous command audit syscall fields")
			}
			fields[name] = raw[indexes[4]:indexes[5]]
			end = indexes[1]
		}
		if strings.TrimSpace(raw[end:]) != "" {
			return nil, errors.New("invalid command audit syscall record")
		}
		op := execAuditSyscall(fields["arch"], fields["syscall"])
		auid, idErr := strconv.ParseUint(fields["auid"], 10, 32)
		euid, euidErr := strconv.ParseUint(fields["euid"], 10, 32)
		if op == "" || idErr != nil || euidErr != nil || euid == uint64(^uint32(0)) || !matchesCommandAuditScope(scope, auid, euid) {
			continue
		}
		pid, pidErr := strconv.ParseUint(fields["pid"], 10, 32)
		seconds, timeErr := strconv.ParseInt(head[3], 10, 64)
		ms, _ := strconv.Atoi(head[4])
		success := fields["success"]
		if pidErr != nil || pid == 0 || timeErr != nil || success != "yes" && success != "no" {
			return nil, errors.New("command audit syscall is missing required fields")
		}
		effectiveUID := uint32(euid)
		events = append(events, commandAuditEvent{
			ID: id, Time: time.Unix(seconds, int64(ms)*int64(time.Millisecond)).UTC(),
			AUID: uint32(auid), EUID: &effectiveUID, PID: uint32(pid), Exe: commandAuditExe(fields["exe"]),
			Syscall: op, Success: success == "yes",
		})
	}
	return events, nil
}

func matchesCommandAuditScope(scope string, auid, euid uint64) bool {
	switch scope {
	case "user_exec":
		return auid != 1<<32-1 && euid != 0
	case "no_login_exec":
		return auid == 1<<32-1
	default:
		return auid != 1<<32-1 && euid == 0
	}
}

func execAuditSyscall(arch, number string) string {
	switch {
	case arch == "c000003e" && number == "59", arch == "c00000b7" && number == "221":
		return "execve"
	case arch == "c000003e" && number == "322", arch == "c00000b7" && number == "281":
		return "execveat"
	default:
		return ""
	}
}

func isSupportedExecAuditRecord(record string) bool {
	raw, _, _ := strings.Cut(record, "\x1d")
	var arch, syscall string
	for _, field := range auditSyscallField.FindAllStringSubmatch(raw, -1) {
		switch field[1] {
		case "arch":
			arch = field[2]
		case "syscall":
			syscall = field[2]
		}
	}
	return execAuditSyscall(arch, syscall) != ""
}

func fileAuditOutput(output, key string, execWatch, syscallProjection bool) string {
	executions := make(map[string]bool)
	selected := make(map[string]bool)
	for line := range strings.SplitSeq(output, "\n") {
		head := auditArchiveRecordHead.FindStringSubmatch(line)
		if head != nil && (head[2] == "EXECVE" || head[2] == "SYSCALL") {
			identity := head[1] + "\x00" + head[3] + "." + head[4] + ":" + head[5]
			executed := head[2] == "EXECVE" || isSupportedExecAuditRecord(line[len(head[0]):])
			if executed {
				executions[identity] = true
			}
			if (syscallProjection || execWatch && executed) && head[2] == "SYSCALL" {
				raw, _, _ := strings.Cut(line[len(head[0]):], "\x1d")
				keyMatch := auditArchiveRecordKey.FindStringSubmatch(raw)
				selected[identity] = keyMatch != nil && keyMatch[1] == key
			}
		}
	}
	var result strings.Builder
	for line := range strings.SplitSeq(output, "\n") {
		head := auditArchiveRecordHead.FindStringSubmatch(line)
		if head == nil || !rawArchiveRecordType(head[2]) {
			continue
		}
		identity := head[1] + "\x00" + head[3] + "." + head[4] + ":" + head[5]
		if (execWatch || syscallProjection) && !selected[identity] {
			continue
		}
		if executions[identity] || syscallProjection {
			if !selected[identity] {
				continue
			}
			line = executionWatchLine(line, head[0], head[2])
		}
		if line != "" {
			result.WriteString(line)
			result.WriteByte('\n')
		}
	}
	return result.String()
}

func executionWatchLine(line, head, kind string) string {
	// Execute watches need kernel identity and path evidence, not command data.
	var allowed []string
	switch kind {
	case "SYSCALL":
		allowed = []string{"arch", "syscall", "success", "exit", "items", "auid", "euid", "pid", "exe", "key"}
	case "PATH":
		allowed = []string{"item", "name", "nametype"}
	default:
		return ""
	}
	raw, _, _ := strings.Cut(line[len(head):], "\x1d")
	var result strings.Builder
	result.WriteString(head)
	for _, field := range auditSyscallField.FindAllStringSubmatch(raw, -1) {
		if slices.Contains(allowed, field[1]) {
			result.WriteByte(' ')
			result.WriteString(field[1] + "=" + field[2])
		}
	}
	return result.String()
}

func commandAuditExe(raw string) string {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = raw[1 : len(raw)-1]
	} else {
		decoded, err := hex.DecodeString(raw)
		if err != nil {
			return ""
		}
		raw = string(decoded)
	}
	if len(raw) > 4096 || !strings.HasPrefix(raw, "/") || !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return ""
	}
	return raw
}
