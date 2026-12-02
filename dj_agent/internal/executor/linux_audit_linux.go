//go:build linux

package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

const (
	auditctl  = "auditctl"
	ausearch  = "ausearch"
	systemctl = "systemctl"
)

var auditMutationLock = make(chan struct{}, 1)

type auditCommandResult struct {
	stdout, stderr string
	exit           int
}

type linuxAuditHost struct {
	run          func(context.Context, string, ...string) (auditCommandResult, error)
	release      func() map[string]string
	checkLoader  func(string) error
	openRules    func() (*auditRulesDirectory, error)
	checkTarget  func(string, bool) (auditTarget, error)
	logSnapshot  func(context.Context, bool) (auditLogSnapshot, error)
	runWithInput func(context.Context, io.Reader, string, ...string) (auditCommandResult, error)
	now          func() time.Time
}

func runLinuxAudit(ctx context.Context, job protocol.Job) protocol.JobResult {
	started := time.Now()
	req, err := parseAuditRequest(job)
	if err != nil {
		return auditJobResult(ctx, job, started, nil, err)
	}
	host := linuxAuditHost{
		run: runAuditCommand, release: readOSRelease, checkLoader: checkAuditLoader, openRules: openAuditRules,
		checkTarget: checkAuditTarget, logSnapshot: snapshotAuditLogs, runWithInput: runAuditCommandWithInput, now: time.Now,
	}
	ctx, cancel := context.WithTimeout(ctx, auditTimeout)
	defer cancel()
	data, err := host.execute(ctx, req)
	return auditJobResult(ctx, job, started, data, err)
}

func (h linuxAuditHost) execute(ctx context.Context, req auditRequest) (map[string]any, error) {
	switch req.action {
	case actionLinuxAuditInspect:
		enabled, err := h.auditEnabled(ctx)
		if err != nil {
			return nil, err
		}
		rules, err := h.runtimeRules(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"enabled": enabled, "rules": rules}, ctx.Err()
	case actionLinuxAuditSearch:
		output, err := h.search(ctx, req)
		if err != nil {
			return nil, err
		}
		return map[string]any{"output": output}, ctx.Err()
	case actionLinuxAuditApply, actionLinuxAuditRevoke:
		if err := h.freshMutation(ctx, req); err != nil {
			return map[string]any{"no_change": true}, err
		}
		ctx, cancel := context.WithDeadline(ctx, req.expires)
		defer cancel()
		select {
		case auditMutationLock <- struct{}{}:
			defer func() { <-auditMutationLock }()
		case <-ctx.Done():
			return map[string]any{"no_change": true}, ctx.Err()
		}
		applied := req.action == actionLinuxAuditApply
		var mutation auditMutation
		if err := h.mutate(ctx, req, applied, &mutation); err != nil {
			if !mutation.effectAttempted {
				return map[string]any{"no_change": true}, err
			}
			return nil, err
		}
		return map[string]any{"applied": applied, "runtime_only": applied && mutation.ownership == auditRuntimeOnly}, ctx.Err()
	default:
		return nil, errors.New("unknown Linux audit action")
	}
}

func (h linuxAuditHost) freshMutation(ctx context.Context, req auditRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	remaining := req.expires.Sub(h.now())
	switch {
	case remaining <= 0:
		return fmt.Errorf("Linux audit mutation expired: %w", context.DeadlineExceeded)
	case remaining > auditMaxFuture:
		return errors.New("Linux audit mutation expiry is too far in the future; verify clock synchronization")
	default:
		return nil
	}
}

type boundedAuditOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
	cancel   context.CancelFunc
}

func (b *boundedAuditOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		b.exceeded = true
		b.cancel()
		return 0, errAuditOutputLimit
	}
	return b.buffer.Write(p)
}

func runAuditCommand(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
	return runAuditCommandWithInput(ctx, nil, tool, args...)
}

func runAuditCommandWithInput(ctx context.Context, input io.Reader, tool string, args ...string) (auditCommandResult, error) {
	if err := ctx.Err(); err != nil {
		return auditCommandResult{}, err
	}
	var program string
	switch tool {
	case auditctl, ausearch:
		program = "/sbin/" + tool
		if _, err := os.Stat(program); errors.Is(err, os.ErrNotExist) {
			program = "/usr/sbin/" + tool
		}
	case systemctl:
		program = "/usr/bin/systemctl"
	default:
		return auditCommandResult{}, errors.New("unsupported Linux audit command")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stdout := boundedAuditOutput{limit: auditOutputLimit, cancel: cancel}
	stderr := boundedAuditOutput{limit: 4096, cancel: cancel}
	cmd := exec.CommandContext(runCtx, program, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "TZ=UTC"}
	cmd.Dir = "/"
	cmd.Stdin = input
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, time.Second
	err := cmd.Run()
	if stdout.exceeded || stderr.exceeded {
		return auditCommandResult{}, errAuditOutputLimit
	}
	if ctx.Err() != nil {
		return auditCommandResult{}, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 {
			return auditCommandResult{}, err
		}
		return auditCommandResult{stdout.buffer.String(), stderr.buffer.String(), exit.ExitCode()}, nil
	}
	return auditCommandResult{stdout.buffer.String(), stderr.buffer.String(), 0}, nil
}

func (h linuxAuditHost) checkedCommand(ctx context.Context, tool string, args ...string) (string, error) {
	r, err := h.run(ctx, tool, args...)
	diagnostic := strings.TrimSpace(r.stderr)
	knownWatchNotice := tool == auditctl && len(args) > 0 && args[0] == "-w" && diagnostic == "Old style watch rules are slower"
	if err == nil && (r.exit != 0 || diagnostic != "" && !knownWatchNotice || !utf8.ValidString(r.stdout)) {
		err = errors.New("invalid or unsuccessful command result")
	}
	if err != nil {
		return "", auditCommandError(tool, err)
	}
	return r.stdout, nil
}

func (h linuxAuditHost) auditEnabled(ctx context.Context) (int, error) {
	out, err := h.checkedCommand(ctx, auditctl, "-s")
	if err != nil {
		return 0, err
	}
	enabled := -1
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "enabled" {
			continue
		}
		if len(f) != 2 || enabled != -1 || len(f[1]) != 1 || f[1][0] < '0' || f[1][0] > '2' {
			return 0, errors.New("unrecognized auditctl enabled state")
		}
		enabled = int(f[1][0] - '0')
	}
	if enabled == -1 {
		return 0, errors.New("auditctl did not report enabled state")
	}
	return enabled, nil
}

func (h linuxAuditHost) runtimeRules(ctx context.Context) ([]string, error) {
	out, err := h.checkedCommand(ctx, auditctl, "-l")
	if err != nil {
		return nil, err
	}
	rules := make([]string, 0)
	if strings.TrimSpace(out) == "No rules" {
		return rules, nil
	}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "-") {
			return nil, errors.New("unrecognized auditctl rule listing")
		}
		rules = append(rules, line)
	}
	if len(rules) == 0 {
		return nil, errors.New("auditctl returned an empty rule listing without a no-rules marker")
	}
	return rules, nil
}

var auditSystemdCommand = regexp.MustCompile(`^\{ path=([^ ]+) ; argv\[\]=([^;]+) ;[^{}]*\}$`)

func (h linuxAuditHost) checkPersistenceLoader(ctx context.Context) error {
	out, err := h.checkedCommand(ctx, systemctl, "show", "auditd.service",
		"--property=LoadState,ActiveState,NeedDaemonReload,ExecCondition,ExecStartPre,ExecStart,ExecStartPost")
	if err != nil {
		return err
	}
	props := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			props[k] = v
		}
	}
	loader := standardAuditServiceCommand(props["ExecStartPost"], "augenrules", " --load")
	if props["LoadState"] != "loaded" || props["ActiveState"] != "active" || props["NeedDaemonReload"] != "no" ||
		props["ExecCondition"] != "" || props["ExecStartPre"] != "" ||
		standardAuditServiceCommand(props["ExecStart"], "auditd", "") == "" || loader == "" {
		return errors.New("auditd must be active and use the standard augenrules start hook")
	}
	return h.checkLoader(loader)
}

func standardAuditServiceCommand(value, program, suffix string) string {
	m := auditSystemdCommand.FindStringSubmatch(value)
	if len(m) == 3 && (m[1] == "/sbin/"+program || m[1] == "/usr/sbin/"+program) && m[2] == m[1]+suffix {
		return m[1]
	}
	return ""
}

func checkAuditLoader(program string) error {
	resolved, err := filepath.EvalSymlinks(program) // allow the standard /sbin -> /usr/sbin alias
	if err != nil {
		return errors.New("configured augenrules executable is unavailable")
	}
	dir, err := openAuditDirectory(filepath.Dir(resolved))
	if err != nil {
		return errors.New("configured augenrules executable path is unsafe")
	}
	defer dir.Close()
	f, stat, err := openAuditRegularAt(dir, filepath.Base(resolved))
	if err != nil {
		return errors.New("configured augenrules executable is unreadable or unsafe")
	}
	f.Close()
	if stat.Uid != 0 || stat.Mode&0o022 != 0 || stat.Mode&0o100 == 0 {
		return errors.New("configured augenrules executable is unsafe or not executable")
	}
	return nil
}

func (h linuxAuditHost) checkMutable(ctx context.Context) error {
	enabled, err := h.auditEnabled(ctx)
	if err != nil {
		return err
	}
	switch enabled {
	case 0:
		return errors.New("内核审计未启用（enabled 0）。请在目标主机用 auditctl -s 核对，由管理员按运维策略启用后重试")
	case 2:
		return errors.New("内核审计规则已锁定（enabled 2），当前不能修改。请在维护窗口处理后重试")
	default:
		return nil
	}
}

type auditMutation struct {
	ownership       auditOwnership
	effectAttempted bool
}

func (h linuxAuditHost) mutate(ctx context.Context, req auditRequest, apply bool, mutation *auditMutation) error {
	if err := h.freshMutation(ctx, req); err != nil {
		return err
	}
	release := h.release()
	distro, version := release["ID"], release["VERSION_ID"]
	major, _, _ := strings.Cut(version, ".")
	if !(distro == "ubuntu" && (version == "22.04" || version == "24.04") ||
		(distro == "rhel" || distro == "rocky") && (major == "8" || major == "9")) {
		return errors.New("Linux audit mutations require Ubuntu 22.04/24.04 or RHEL/Rocky 8/9")
	}
	if err := h.checkPersistenceLoader(ctx); err != nil {
		return err
	}
	if err := h.checkMutable(ctx); err != nil {
		return err
	}
	target, err := h.checkTarget(req.path, !apply)
	if err != nil {
		return err
	}
	dir, err := h.openRules()
	if err != nil {
		return err
	}
	defer dir.Close()

	observe := func() (owned auditOwnership, active bool, err error) {
		owned, err = dir.inspect(ctx, req, apply)
		if err != nil {
			return
		}
		rules, listErr := h.runtimeRules(ctx)
		if listErr != nil {
			return auditUnowned, false, listErr
		}
		active, err = inspectAuditRules(rules, req, true, apply)
		return
	}
	owned, active, err := observe()
	if err != nil {
		return err
	}
	if active && owned == auditUnowned {
		return errors.New("exact runtime rule exists without platform ownership")
	}
	if apply && owned == auditPersistent && !target.trusted {
		return errors.New("persistent target path is now untrusted; revoke the rule before reapplying")
	}
	if apply && owned == auditUnowned {
		// Commit ownership before the kernel call. Even if its outcome is ambiguous,
		// a retry can reconcile the exact rule instead of claiming an unmanaged one.
		if err := h.checkMutable(ctx); err != nil {
			return err
		}
		mode := auditPersistent
		if !target.trusted {
			mode = auditRuntimeOnly
		}
		mutation.effectAttempted = true
		if err := dir.install(req, mode, func() error {
			if current, err := h.checkTarget(req.path, false); err != nil || current != target {
				return errors.New("audit target changed before recording rule ownership")
			}
			return h.freshMutation(ctx, req)
		}); err != nil {
			return err
		}
		owned, active, err = observe()
		if err != nil {
			return err
		}
		if owned != mode {
			return errors.New("audit rule ownership could not be verified")
		}
	}
	if active != apply {
		if err := h.checkMutable(ctx); err != nil {
			return err
		}
		if current, err := h.checkTarget(req.path, !apply); err != nil || (apply && current != target) {
			return errors.New("audit target changed before runtime mutation")
		}
		option := "-W"
		if apply {
			option = "-w"
		}
		if err := h.freshMutation(ctx, req); err != nil {
			return err
		}
		mutation.effectAttempted = true
		if _, err := h.checkedCommand(ctx, auditctl, option, req.path, "-p", req.permissions, "-k", req.key); err != nil {
			return fmt.Errorf("runtime audit mutation could not be confirmed; ownership record retained: %w", err)
		}
	}
	ownedAfter, activeAfter, err := observe()
	if err != nil {
		return err
	}
	if ownedAfter != owned || activeAfter != apply {
		return errors.New("audit rule state changed or runtime mutation could not be verified")
	}
	if apply {
		if current, err := h.checkTarget(req.path, false); err != nil || current != target {
			return errors.New("audit target changed during runtime verification; ownership record retained")
		}
	}
	if !apply && owned != auditUnowned {
		// Keep proof of ownership until the exact runtime rule is confirmed gone.
		if err := h.checkMutable(ctx); err != nil {
			return err
		}
		mutation.effectAttempted = true
		if err := dir.remove(req, owned, func() error { return h.freshMutation(ctx, req) }); err != nil {
			return err
		}
		ownedAfter, activeAfter, err = observe()
		if err != nil {
			return err
		}
		if ownedAfter != auditUnowned || activeAfter {
			return errors.New("audit rule revocation could not be verified")
		}
	}
	mutation.ownership = owned
	return h.checkPersistenceLoader(ctx)
}

var rawAuditHead = regexp.MustCompile(`^(?:node=\S+ )?type=\S+ msg=audit\(([0-9]+)\.([0-9]{3}):[0-9]+\):`)

func (h linuxAuditHost) search(ctx context.Context, req auditRequest) (string, error) {
	before, err := h.logSnapshot(ctx, true)
	if err != nil {
		return "", err
	}
	defer before.close()
	r, err := h.runWithInput(ctx, before.input(), ausearch, "--raw", "--word", "-k", req.key,
		"-ts", req.from.Format("01/02/06"), req.from.Format("15:04:05"),
		"-te", req.to.Format("01/02/06"), req.to.Format("15:04:05"))
	if err != nil {
		return "", auditCommandError(ausearch, err)
	}
	diagnostic := strings.TrimSpace(r.stderr)
	empty := r.exit == 1 && r.stdout == "" && (diagnostic == "" || diagnostic == "<no matches>")
	if !empty && (r.exit != 0 || diagnostic != "" || r.stdout == "") {
		return "", errors.New("ausearch could not read or search the configured audit logs")
	}
	after, err := h.logSnapshot(ctx, false)
	if err != nil {
		return "", err
	}
	if !before.stillReadable(after) {
		return "", errors.New("audit logs changed during search; retry")
	}
	if empty {
		return "", nil
	}
	return filterRawAuditOutput(r.stdout, req.from, req.to)
}

func filterRawAuditOutput(output string, from, to time.Time) (string, error) {
	if !utf8.ValidString(output) || !strings.HasSuffix(output, "\n") {
		return "", errors.New("ausearch returned incomplete or non-UTF-8 raw output")
	}
	var kept strings.Builder
	// ausearch filters whole seconds. Preserve each raw record, but drop events
	// outside the requested inclusive interval at either subsecond boundary.
	for line := range strings.SplitAfterSeq(output, "\n") {
		if line == "" {
			continue
		}
		m := rawAuditHead.FindStringSubmatch(line)
		if m == nil {
			return "", errors.New("ausearch returned an unrecognized raw record")
		}
		sec, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return "", errors.New("ausearch returned an unrecognized event timestamp")
		}
		ms, _ := strconv.Atoi(m[2])
		when := time.Unix(sec, int64(ms)*int64(time.Millisecond))
		if !when.Before(from) && !when.After(to) {
			kept.WriteString(line)
		}
	}
	return kept.String(), nil
}
