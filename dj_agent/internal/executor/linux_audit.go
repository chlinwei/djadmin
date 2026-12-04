package executor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

const (
	actionLinuxAuditInspect = "linux_audit_inspect"
	actionLinuxAuditApply   = "linux_audit_apply"
	actionLinuxAuditRevoke  = "linux_audit_revoke"
	actionLinuxAuditSearch  = "linux_audit_search"
	auditOutputLimit        = 128 * 1024
	auditTimeout            = 30 * time.Second
	auditMaxFuture          = 60 * time.Second
)

var (
	auditKeyPattern     = regexp.MustCompile(`^dj[0-9a-f]{24}$`)
	auditPathPattern    = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	auditTimePattern    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|\+00:00)$`)
	auditSyscallPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

type auditRequest struct {
	action, key, path, permissions string
	directory                      bool
	command                        bool
	commandPreset                  string
	execWatch                      bool
	syscallProjection              bool
	syscall                        *auditSyscallConfig
	accountPart                    bool
	accountTargets                 []string
	ownershipChanges               string
	from, to, expires              time.Time
	archiveKeys                    map[string]bool
}

func parseAuditTime(value any) (time.Time, error) {
	s, ok := value.(string)
	if !ok || !auditTimePattern.MatchString(s) {
		return time.Time{}, errors.New("expected an RFC3339 UTC timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, errors.New("expected an RFC3339 UTC timestamp")
	}
	return t.UTC(), nil
}

func validAuditPath(p string) bool {
	return len(p) <= 512 && auditPathPattern.MatchString(p) && path.Clean(p) == p
}

func isLinuxAuditAction(action string) bool {
	switch action {
	case actionLinuxAuditInspect, actionLinuxAuditApply, actionLinuxAuditRevoke, actionLinuxAuditSearch:
		return true
	default:
		return false
	}
}

func parseAuditRequest(job protocol.Job) (auditRequest, error) {
	r := auditRequest{action: job.Action}
	if !isLinuxAuditAction(r.action) || job.Type != protocol.TaskTypeCustom || job.Command != "" ||
		len(job.Args) != 0 || job.WorkDir != "" || len(job.Env) != 0 {
		return r, errors.New("Linux audit requires a typed custom action without command overrides")
	}
	if r.action == actionLinuxAuditInspect {
		if len(job.Params) != 0 {
			return r, errors.New("Linux audit inspect takes no parameters")
		}
		return r, nil
	}
	r.key, _ = job.Params["key"].(string)
	if !auditKeyPattern.MatchString(r.key) {
		return r, errors.New("invalid Linux audit key")
	}
	if r.action == actionLinuxAuditSearch {
		count := 3
		if value, present := job.Params["rule_type"]; present {
			if value != "command" {
				return r, errors.New("unsupported Linux audit search rule type")
			}
			r.command = true
			count++
		}
		if preset, present := job.Params["preset"]; present {
			r.commandPreset, _ = preset.(string)
			if !r.command || r.commandPreset != "user_exec" && r.commandPreset != "no_login_exec" {
				return r, errors.New("unsupported Linux audit search command preset")
			}
			count++
		}
		if value, present := job.Params["exec_watch"]; present {
			if value != true || r.command {
				return r, errors.New("invalid Linux audit execution watch search")
			}
			r.execWatch = true
			count++
		}
		if value, present := job.Params["syscall_projection"]; present {
			if value != true || r.command || r.execWatch {
				return r, errors.New("invalid Linux syscall projection search")
			}
			r.syscallProjection = true
			count++
		}
		if len(job.Params) != count {
			return r, errors.New("unexpected Linux audit search parameters")
		}
		var fromErr, toErr error
		r.from, fromErr = parseAuditTime(job.Params["from"])
		r.to, toErr = parseAuditTime(job.Params["to"])
		if fromErr != nil || toErr != nil || !r.to.After(r.from) || r.to.Sub(r.from) > 24*time.Hour {
			return r, errors.New("Linux audit search requires an increasing RFC3339 UTC range of at most 24 hours")
		}
		// Target ausearch versions use glibc's C-locale %x (%m/%d/%y)
		// and reject years before 2004; %y stops mapping to 20xx after 2068.
		if r.from.Year() < 2004 || r.to.Year() > 2068 {
			return r, errors.New("Linux audit search dates are outside the supported ausearch range (2004–2068)")
		}
		return r, nil
	}
	r.path, _ = job.Params["path"].(string)
	r.permissions, _ = job.Params["permissions"].(string)
	paramCount := 4
	validTarget := validAuditPath(r.path) && validAuditPermissions(r.permissions)
	if value, present := job.Params["rule_type"]; present {
		switch value {
		case "directory":
			r.directory = true
			paramCount++
		case "command":
			r.command = true
			_, hasPath := job.Params["path"]
			_, hasPermissions := job.Params["permissions"]
			preset, _ := job.Params["preset"].(string)
			validTarget = validAuditCommandPreset(preset) && !hasPath && !hasPermissions
			r.commandPreset = auditCommandScope(preset)
		case "permission":
			// Only the saved, fixed preset is accepted; no raw filters or paths.
			_, hasPath := job.Params["path"]
			_, hasPermissions := job.Params["permissions"]
			validTarget = !hasPath && !hasPermissions && r.parsePermissionConfig(job.Params["rule_config"])
		case "syscall":
			_, hasPath := job.Params["path"]
			_, hasPermissions := job.Params["permissions"]
			r.syscall = parseAuditSyscallConfig(job.Params["syscall"])
			validTarget = !hasPath && !hasPermissions && r.syscall != nil
		default:
			return r, errors.New("unsupported Linux audit mutation rule type")
		}
	}
	if r.action == actionLinuxAuditRevoke {
		paramCount++
		keys, ok := job.Params["archive_keys"].([]any)
		if !ok {
			return r, errors.New("Linux audit revoke requires the rule's archive keys")
		}
		r.archiveKeys = make(map[string]bool, len(keys))
		for _, value := range keys {
			key, ok := value.(string)
			if !ok || !auditKeyPattern.MatchString(key) {
				return r, errors.New("invalid Linux audit archive key")
			}
			r.archiveKeys[key] = true
		}
		if !r.archiveKeys[r.key] {
			return r, errors.New("Linux audit revoke archive keys must include the current rule key")
		}
	}
	if len(job.Params) != paramCount || !validTarget {
		return r, errors.New("invalid Linux audit mutation target or preset")
	}
	expires, err := parseAuditTime(job.Params["expires_at"])
	if err != nil {
		return r, errors.New("Linux audit mutation requires expires_at in RFC3339 UTC")
	}
	r.expires = expires
	return r, nil
}

type auditSyscallConfig struct {
	architecture string
	names        []string
	filters      []string
}

func parseAuditSyscallConfig(value any) *auditSyscallConfig {
	config, _ := value.(map[string]any)
	arch, _ := config["architecture"].(string)
	names, _ := config["syscalls"].([]any)
	if arch != "x86_64" && arch != "aarch64" || len(names) < 1 || len(names) > 8 {
		return nil
	}
	rule := &auditSyscallConfig{architecture: arch, filters: []string{"arch=b64"}}
	for _, value := range names {
		name, _ := value.(string)
		if name == "all" || !auditSyscallPattern.MatchString(name) || slices.Contains(rule.names, name) {
			return nil
		}
		rule.names = append(rule.names, name)
	}
	slices.Sort(rule.names)
	for _, field := range []string{"auid", "exe", "success", "exit"} {
		value, ok := config[field]
		if !ok {
			continue
		}
		var filter string
		switch field {
		case "exe":
			filter, ok = value.(string)
			if !ok || !validAuditPath(filter) {
				return nil
			}
		case "success":
			success, ok := value.(bool)
			if !ok {
				return nil
			}
			filter = "0"
			if success {
				filter = "1"
			}
		case "auid", "exit":
			n, ok := value.(float64)
			minimum, maximum := float64(math.MinInt32), float64(math.MaxInt32)
			if field == "auid" {
				minimum, maximum = 0, math.MaxUint32
			}
			if !ok || math.Trunc(n) != n || n < minimum || n > maximum {
				return nil
			}
			filter = fmt.Sprintf("%d", int64(n))
		}
		rule.filters = append(rule.filters, field+"="+filter)
	}
	if len(config) != len(rule.filters)+1 {
		return nil
	}
	return rule
}

func validAuditPermissions(permissions string) bool {
	switch permissions {
	case "a", "w", "wa", "r", "x":
		return true
	default:
		return false
	}
}

func validAuditCommandPreset(preset string) bool {
	return preset == "privileged_exec" || preset == "user_exec" || preset == "no_login_exec"
}

func auditCommandScope(preset string) string {
	if preset == "privileged_exec" {
		return ""
	}
	return preset
}

func (r *auditRequest) parsePermissionConfig(value any) bool {
	config, _ := value.(map[string]any)
	if config["preset"] == "file_ownership" {
		p, _ := config["path"].(string)
		changes, _ := config["changes"].(string)
		target, scoped := config["target_type"]
		if !(len(config) == 3 && !scoped || len(config) == 4 && target == "file") ||
			!validAuditPath(p) || (changes != "mode" && changes != "owner" && changes != "both") {
			return false
		}
		r.path, r.directory, r.ownershipChanges = p, !scoped, changes
		return true
	}
	targets, _ := config["targets"].([]any)
	if len(config) != 2 || config["preset"] != "account_config" || len(targets) == 0 || len(targets) > 4 {
		return false
	}
	paths := make([]string, 0, len(targets))
	for _, value := range targets {
		target, _ := value.(string)
		switch target {
		case "/etc/passwd", "/etc/group", "/etc/sudoers", "/etc/sudoers.d":
		default:
			return false
		}
		if slices.Contains(paths, target) {
			return false
		}
		paths = append(paths, target)
	}
	slices.Sort(paths)
	r.accountTargets = paths
	return true
}

func auditJobResult(ctx context.Context, job protocol.Job, start time.Time, data map[string]any, err error) protocol.JobResult {
	var envelope map[string]any
	if data != nil {
		data["version"] = 1
		envelope = map[string]any{"linux_audit": data}
	}
	if err != nil {
		res := failedJobResult(job, start, err)
		res.Data = envelope
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
			res.Status = protocol.StatusTimeout
		case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
			res.Status = protocol.StatusCanceled
		}
		return res
	}
	finish := time.Now()
	return protocol.JobResult{
		JobID: job.JobID, Type: job.Type, Action: job.Action, Status: protocol.StatusSuccess,
		StartedAt: start, FinishedAt: finish, CostMS: finish.Sub(start).Milliseconds(),
		Data: envelope,
	}
}

func auditCommandError(tool string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if errors.Is(err, errAuditOutputLimit) {
		return fmt.Errorf("%s exceeded the Linux audit output limit", tool)
	}
	// Command diagnostics can contain rule paths or raw audit records.
	return fmt.Errorf("%s failed; verify tool availability, permissions and audit configuration", tool)
}

var errAuditOutputLimit = errors.New("Linux audit output limit exceeded")
