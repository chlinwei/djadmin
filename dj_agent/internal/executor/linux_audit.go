package executor

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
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
	auditKeyPattern  = regexp.MustCompile(`^dj[0-9a-f]{24}$`)
	auditPathPattern = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	auditTimePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|\+00:00)$`)
)

type auditRequest struct {
	action, key, path, permissions string
	from, to, expires              time.Time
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
		var fromErr, toErr error
		r.from, fromErr = parseAuditTime(job.Params["from"])
		r.to, toErr = parseAuditTime(job.Params["to"])
		if len(job.Params) != 3 || fromErr != nil || toErr != nil || !r.to.After(r.from) || r.to.Sub(r.from) > 24*time.Hour {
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
	if len(job.Params) != 4 || !validAuditPath(r.path) || (r.permissions != "w" && r.permissions != "a" && r.permissions != "wa") {
		return r, errors.New("Linux audit mutation requires a canonical absolute file path and w, a or wa permissions")
	}
	expires, err := parseAuditTime(job.Params["expires_at"])
	if err != nil {
		return r, errors.New("Linux audit mutation requires expires_at in RFC3339 UTC")
	}
	r.expires = expires
	return r, nil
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
