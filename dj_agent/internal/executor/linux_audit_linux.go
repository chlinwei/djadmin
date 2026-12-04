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
	"slices"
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
	truncated      bool
}

type linuxAuditHost struct {
	run          func(context.Context, string, ...string) (auditCommandResult, error)
	checkLoader  func(string) error
	openRules    func() (*auditRulesDirectory, error)
	checkTarget  func(string, bool) (auditTarget, error)
	checkTree    func(string, bool) (auditTarget, error)
	logSnapshot  func(context.Context, bool) (auditLogSnapshot, error)
	runWithInput func(context.Context, io.Reader, string, ...string) (auditCommandResult, error)
	now          func() time.Time
	cleanArchive func(context.Context, map[string]bool) error
}

func runLinuxAudit(ctx context.Context, job protocol.Job) protocol.JobResult {
	started := time.Now()
	req, err := parseAuditRequest(job)
	if err != nil {
		return auditJobResult(ctx, job, started, nil, err)
	}
	host := linuxAuditHost{
		run: runAuditCommand, checkLoader: checkAuditLoader, openRules: openAuditRules,
		checkTarget: checkAuditTarget, checkTree: checkAuditTree, logSnapshot: snapshotAuditLogs, runWithInput: runAuditCommandWithInput, now: time.Now,
		cleanArchive: linuxRuleArchive.revoke,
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
		return map[string]any{"enabled": enabled, "rules": rules, "directory_supported": true,
			"command_supported": nativeAuditSyscallsSupported(), "command_scopes_supported": nativeAuditSyscallsSupported(),
			"exec_watch_supported": nativeAuditSyscallsSupported(), "syscall_architecture": nativeAuditArchitecture(),
			"account_audit_supported":   true,
			"ownership_audit_supported": nativeAuditSyscallsSupported(),
			"ownership_file_supported":  nativeAuditSyscallsSupported()}, ctx.Err()
	case actionLinuxAuditSearch:
		output, truncated, err := h.search(ctx, req)
		if err != nil {
			return nil, err
		}
		if req.command {
			events, err := projectCommandAudit(output, req.key, req.commandPreset)
			if err != nil {
				return nil, err
			}
			return map[string]any{"command_events": events, "truncated": truncated}, ctx.Err()
		}
		return map[string]any{"output": fileAuditOutput(output, req.key, req.execWatch, req.syscallProjection), "truncated": truncated}, ctx.Err()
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
		if !applied {
			// A verified, already-absent rule still needs cleanup on retry.
			if err := h.cleanArchive(ctx, req.archiveKeys); err != nil {
				return nil, fmt.Errorf("rule revoked but local audit archive cleanup was not confirmed: %w", err)
			}
			return map[string]any{"applied": false, "archive_cleaned": true}, ctx.Err()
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
		if b.cancel == nil {
			// Drain ausearch after the cap so its exit status and diagnostics are still checked.
			b.buffer.Write(p[:b.limit-b.buffer.Len()])
			return len(p), nil
		}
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
	case "ausyscall":
		program = "/usr/bin/ausyscall"
		if _, err := os.Stat(program); errors.Is(err, os.ErrNotExist) {
			program = "/usr/sbin/ausyscall"
		}
	default:
		return auditCommandResult{}, errors.New("unsupported Linux audit command")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stdout := boundedAuditOutput{limit: auditOutputLimit, cancel: cancel}
	if tool == ausearch {
		stdout.cancel = nil
	}
	stderr := boundedAuditOutput{limit: 4096, cancel: cancel}
	cmd := exec.CommandContext(runCtx, program, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "TZ=UTC"}
	cmd.Dir = "/"
	cmd.Stdin = input
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, time.Second
	err := cmd.Run()
	if stderr.exceeded || stdout.exceeded && tool != ausearch {
		return auditCommandResult{}, errAuditOutputLimit
	}
	if ctx.Err() != nil {
		return auditCommandResult{}, ctx.Err()
	}
	result := auditCommandResult{stdout: stdout.buffer.String(), stderr: stderr.buffer.String(), truncated: stdout.exceeded}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 {
			return auditCommandResult{}, err
		}
		result.exit = exit.ExitCode()
	}
	return result, nil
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
	// Older systemctl can return a failure for a requested property it
	// doesn't implement (e.g. ExecCondition). Read the unit snapshot instead
	// and still reject any nonempty custom hooks that it reports.
	out, err := h.checkedCommand(ctx, systemctl, "--no-pager", "--full", "show", "auditd.service")
	if err != nil {
		return err
	}
	props := systemdUnitProperties(out)
	loader := standardAuditServiceCommand(props["ExecStartPost"], "augenrules", " --load")
	if props["LoadState"] != "loaded" || props["ActiveState"] != "active" || props["NeedDaemonReload"] != "no" ||
		props["ExecCondition"] != "" || props["ExecStartPre"] != "" ||
		standardAuditServiceCommand(props["ExecStart"], "auditd", "") == "" || loader == "" {
		return errors.New("auditd must be active and use the standard augenrules start hook")
	}
	return h.checkLoader(loader)
}

func systemdUnitProperties(snapshot string) map[string]string {
	props := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(snapshot), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			props[key] = value
		}
	}
	return props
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

func (h linuxAuditHost) mutate(ctx context.Context, req auditRequest, apply bool, mutation *auditMutation) (err error) {
	if err := h.freshMutation(ctx, req); err != nil {
		return err
	}
	if (req.command || req.permissions == "x" || req.ownershipChanges != "") && !nativeAuditSyscallsSupported() {
		return errors.New("主机架构不支持此系统调用审计规则")
	}
	if req.syscall != nil {
		if req.syscall.architecture != nativeAuditArchitecture() {
			return errors.New("系统调用审计规则的架构与目标主机不符")
		}
		if apply {
			for _, name := range req.syscall.names {
				out, err := h.checkedCommand(ctx, "ausyscall", req.syscall.architecture, name, "--exact")
				number := strings.TrimSpace(out)
				if _, parseErr := strconv.ParseUint(number, 10, 32); err != nil || parseErr != nil {
					return fmt.Errorf("无法在目标主机核验系统调用 %s；请核对架构和 ausyscall 版本", name)
				}
				canonical, err := h.checkedCommand(ctx, "ausyscall", req.syscall.architecture, number)
				if err != nil || strings.TrimSpace(canonical) != name {
					return fmt.Errorf("系统调用 %s 不是目标主机可核验的规范名称", name)
				}
			}
		}
	}
	// The live loader and kernel state determine whether audit rules can be changed.
	if err := h.checkPersistenceLoader(ctx); err != nil {
		return err
	}
	if err := h.checkMutable(ctx); err != nil {
		return err
	}
	parts := req.ruleParts()
	account := len(req.accountTargets) != 0
	runtimeOnly := req.command || req.directory || req.syscall != nil || account || req.ownershipChanges != ""
	checkTargets := func() ([]auditTarget, error) {
		targets := make([]auditTarget, len(parts))
		for i, part := range parts {
			// Typed revocation is scoped by ownership, even if a target disappeared.
			if part.command || part.syscall != nil || !apply && runtimeOnly {
				continue
			}
			var err error
			if part.directory {
				targets[i], err = h.checkTree(part.path, part.accountPart || part.ownershipChanges != "")
			} else {
				targets[i], err = h.checkTarget(part.path, !apply)
			}
			if err != nil {
				return nil, err
			}
			if account && (targets[i].missing || !targets[i].trusted) {
				return nil, fmt.Errorf("account audit target must exist and be trusted: %s", part.path)
			}
			if part.ownershipChanges != "" && !part.directory && targets[i].missing {
				return nil, errors.New("权限变更审计的目标文件不存在，请在目标主机创建文件后重试")
			}
		}
		return targets, nil
	}
	targets, err := checkTargets()
	if err != nil {
		return err
	}
	dir, err := h.openRules()
	if err != nil {
		return err
	}
	defer dir.Close()

	observe := func(applying bool) (owned auditOwnership, active []bool, err error) {
		owned, err = dir.inspect(ctx, req, applying)
		if err != nil {
			return
		}
		rules, listErr := h.runtimeRules(ctx)
		if listErr != nil {
			return auditUnowned, nil, listErr
		}
		active, err = inspectAuditRuleSet(rules, parts, true, applying)
		return
	}
	owned, active, err := observe(apply)
	if err != nil {
		return err
	}
	if slices.Contains(active, true) && owned == auditUnowned {
		return errors.New("exact runtime rule exists without platform ownership")
	}
	if runtimeOnly && owned == auditPersistent {
		return errors.New("typed audit rule is runtime-only; unexpected persistent fragment")
	}
	if apply && owned == auditPersistent && !targets[0].trusted {
		return errors.New("persistent target path is now untrusted; revoke the rule before reapplying")
	}
	if apply && owned == auditPersistent && targets[0].missing {
		return errors.New("持久化规则的目标文件已不存在；如需监控重新创建，请先撤销再下发")
	}
	if apply && owned == auditUnowned {
		// Commit ownership before the kernel call. Even if its outcome is ambiguous,
		// a retry can reconcile the exact rule instead of claiming an unmanaged one.
		if err := h.checkMutable(ctx); err != nil {
			return err
		}
		mode := auditPersistent
		// At boot auditctl would interpret a directory created at this path
		// as a directory watch, so an absent target must not be persisted.
		// A directory's mount boundaries must be checked before activation,
		// which the boot loader cannot do.
		if runtimeOnly || !targets[0].trusted || targets[0].missing {
			mode = auditRuntimeOnly
		}
		mutation.effectAttempted = true
		if err := dir.install(req, mode, func() error {
			if current, err := checkTargets(); err != nil || !slices.Equal(current, targets) {
				return errors.New("audit target changed before recording rule ownership")
			}
			return h.freshMutation(ctx, req)
		}); err != nil {
			return err
		}
		owned, active, err = observe(apply)
		if err != nil {
			return err
		}
		if owned != mode {
			return errors.New("audit rule ownership could not be verified")
		}
		if slices.Contains(active, true) {
			return errors.New("an unmanaged runtime rule appeared while recording ownership")
		}
	}
	attempted := make([]bool, len(parts))
	if apply && len(parts) > 1 {
		defer func() {
			if err == nil || !slices.Contains(attempted, true) {
				return
			}
			// Reconcile against the original set, not just command exits: an
			// unsuccessful command can still have changed the kernel state.
			owner, current, rollbackErr := observe(false)
			if rollbackErr == nil && owner == owned {
				for i := len(parts) - 1; i >= 0; i-- {
					if !attempted[i] || !current[i] || active[i] {
						continue
					}
					if rollbackErr = h.freshMutation(ctx, req); rollbackErr != nil {
						break
					}
					if rollbackErr = h.checkMutable(ctx); rollbackErr != nil {
						break
					}
					if _, rollbackErr = h.checkedCommand(ctx, auditctl, parts[i].mutationArgs(false)...); rollbackErr != nil {
						break
					}
				}
				owner, current, rollbackErr = observe(false)
			}
			if rollbackErr != nil || owner != owned || !slices.Equal(current, active) {
				err = errors.Join(err, errors.New("partial audit rule rollback could not be verified; ownership retained"), rollbackErr)
			}
		}()
	}
	for i, part := range parts {
		if active[i] == apply {
			continue
		}
		if err := h.checkMutable(ctx); err != nil {
			return err
		}
		if current, err := checkTargets(); err != nil || apply && !slices.Equal(current, targets) {
			return errors.New("audit target changed before runtime mutation")
		}
		if err := h.freshMutation(ctx, req); err != nil {
			return err
		}
		mutation.effectAttempted = true
		attempted[i] = true
		if _, err := h.checkedCommand(ctx, auditctl, part.mutationArgs(apply)...); err != nil {
			return fmt.Errorf("runtime audit mutation could not be confirmed; ownership record retained: %w", err)
		}
	}
	ownedAfter, activeAfter, err := observe(apply)
	if err != nil {
		return err
	}
	if ownedAfter != owned || slices.Contains(activeAfter, !apply) {
		return errors.New("audit rule state changed or runtime mutation could not be verified")
	}
	if apply {
		if current, err := checkTargets(); err != nil || !slices.Equal(current, targets) {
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
		ownedAfter, activeAfter, err = observe(apply)
		if err != nil {
			return err
		}
		if ownedAfter != auditUnowned || slices.Contains(activeAfter, true) {
			return errors.New("audit rule revocation could not be verified")
		}
	}
	mutation.ownership = owned
	return h.checkPersistenceLoader(ctx)
}

var rawAuditHead = regexp.MustCompile(`^(?:node=(\S+) )?type=\S+ msg=audit\((([0-9]+)\.([0-9]{3}):[0-9]+)\):`)

func (h linuxAuditHost) search(ctx context.Context, req auditRequest) (string, bool, error) {
	before, err := h.logSnapshot(ctx, true)
	if err != nil {
		return "", false, err
	}
	defer before.close()
	r, err := h.runWithInput(ctx, before.input(), ausearch, "--raw", "--word", "-k", req.key,
		"-ts", req.from.Format("01/02/06"), req.from.Format("15:04:05"),
		"-te", req.to.Format("01/02/06"), req.to.Format("15:04:05"))
	if err != nil {
		return "", false, auditCommandError(ausearch, err)
	}
	diagnostic := strings.TrimSpace(r.stderr)
	empty := r.exit == 1 && r.stdout == "" && (diagnostic == "" || diagnostic == "<no matches>")
	if !empty && (r.exit != 0 || diagnostic != "" || r.stdout == "") {
		return "", false, errors.New("ausearch could not read or search the configured audit logs")
	}
	after, err := h.logSnapshot(ctx, false)
	if err != nil {
		return "", false, err
	}
	if !before.stillReadable(after) {
		return "", false, errors.New("audit logs changed during search; retry")
	}
	if empty {
		return "", false, nil
	}
	output, err := filterRawAuditOutput(r.stdout, req.from, req.to, r.truncated)
	return output, r.truncated, err
}

func filterRawAuditOutput(output string, from, to time.Time, truncated bool) (string, error) {
	var trailingHead []string
	if truncated {
		boundary := strings.LastIndexByte(output, '\n') + 1
		trailingHead = rawAuditHead.FindStringSubmatch(output[boundary:])
		output = output[:boundary]
	}
	if !utf8.ValidString(output) || (!truncated && !strings.HasSuffix(output, "\n")) {
		return "", errors.New("ausearch returned incomplete or non-UTF-8 raw output")
	}
	var kept strings.Builder
	var lastNode, lastID string
	var lastStart int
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
		if m[1] != lastNode || m[2] != lastID {
			lastNode, lastID, lastStart = m[1], m[2], kept.Len()
		}
		sec, err := strconv.ParseInt(m[3], 10, 64)
		if err != nil {
			return "", errors.New("ausearch returned an unrecognized event timestamp")
		}
		ms, _ := strconv.Atoi(m[4])
		when := time.Unix(sec, int64(ms)*int64(time.Millisecond))
		if !when.Before(from) && !when.After(to) {
			kept.WriteString(line)
		}
	}
	if truncated && (trailingHead == nil || trailingHead[1] == lastNode && trailingHead[2] == lastID) {
		// In --raw output, ausearch writes each event as consecutive records.
		// Without the next event's header, the cap may be inside the last event.
		return kept.String()[:lastStart], nil
	}
	return kept.String(), nil
}
