//go:build linux

package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"golang.org/x/sys/unix"
)

const auditTestKey = "dj0123456789abcdef01234567"

func TestAuditLogDirectoryDiagnostic(t *testing.T) {
	missing := fmt.Sprintf("/djadmin-missing-%d-%d", os.Getpid(), time.Now().UnixNano())
	unsafeDir := t.TempDir()
	if err := os.Chmod(unsafeDir, 0o777); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ dir, reason string }{
		{missing + "/nested", missing + " 不存在"},
		{unsafeDir, "要求 root 持有"},
	} {
		logFile := filepath.Join(tt.dir, "audit.log")
		_, err := openLocalAuditLogSet(context.Background(), logFile, nil)
		if err == nil || !strings.Contains(err.Error(), logFile) || !strings.Contains(err.Error(), tt.reason) {
			t.Errorf("%s: expected log path and %q, got %v", logFile, tt.reason, err)
		}
	}
}

func TestAuditLogGroupWritableAncestor(t *testing.T) {
	st := unix.Stat_t{Uid: 0, Mode: unix.S_IFDIR | 0o775}
	if !auditLogDir.permits(st, true) || auditLogDir.permits(st, false) || auditStrictDir.permits(st, true) {
		t.Fatal("only a log ancestor may be group-writable")
	}
	st.Mode |= 0o002
	if auditLogDir.permits(st, true) {
		t.Fatal("accepted world-writable log ancestor")
	}
}

func TestAuditLogInputUsesPinnedRotations(t *testing.T) {
	dir := t.TempDir()
	s := auditLogSnapshot{files: make(map[int]*os.File), logs: make(map[int]auditLogFile)}
	defer s.close()
	for i, content := range []string{"current\n", "older\n"} {
		p := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		s.files[i], s.logs[i] = f, auditLogFile{size: int64(len(content))}
		if err := os.Rename(p, p+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("replacement\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := io.ReadAll(s.input())
	if err != nil || string(got) != "older\ncurrent\n" {
		t.Fatalf("unexpected input %q: %v", got, err)
	}
}

func testAuditRequest() auditRequest {
	return auditRequest{
		action: actionLinuxAuditApply, key: auditTestKey, path: "/etc/passwd",
		permissions: "wa", expires: time.Now().Add(25 * time.Second),
	}
}

func TestLinuxAuditRequestRejectsUnsafeInput(t *testing.T) {
	req := testAuditRequest()
	for _, tt := range []struct {
		field string
		value any
	}{
		{"key", auditTestKey + " "}, {"key", "-D"}, {"path", "/"},
		{"path", "/etc//passwd"}, {"path", "/../etc/passwd"}, {"path", "/etc/passwd\n-D"},
		{"path", "/" + strings.Repeat("x", 512)}, {"permissions", "aw"},
		{"expires_at", nil}, {"expires_at", req.expires.Format("2006-01-02T15:04:05-00:00")},
		{"unknown", "value"},
	} {
		t.Run(fmt.Sprint(tt.field, tt.value), func(t *testing.T) {
			params := map[string]any{"key": req.key, "path": req.path, "permissions": req.permissions,
				"expires_at": req.expires.UTC().Format(time.RFC3339Nano)}
			params[tt.field] = tt.value
			_, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: req.action, Params: params})
			if err == nil {
				t.Fatal("invalid audit request accepted")
			}
		})
	}
	job := protocol.Job{JobID: "inspect", Type: protocol.TaskTypeCustom, Action: actionLinuxAuditInspect}
	if err := validateJobByType(job); err != nil {
		t.Fatalf("inspect cannot be dispatched without params: %v", err)
	}
	job.Params = map[string]any{"command": "-D"}
	if result, err := New(0).Run(context.Background(), job); err != nil || result.Status != protocol.StatusFailed {
		t.Fatalf("inspect should reject overrides without running commands: %+v %v", result, err)
	}
}

type mockAuditHost struct {
	h          linuxAuditHost
	dir        string
	enabled    int
	runtime    []string
	effects    []string
	failure    string
	noEffect   bool
	nonAugen   bool
	beforeCall func(string, []string)
}

func makeMockAuditHost(t *testing.T) *mockAuditHost {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".test-linux-audit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	m := &mockAuditHost{dir: dir, enabled: 1}
	m.h = linuxAuditHost{
		run: m.run, release: func() map[string]string { return map[string]string{"ID": "ubuntu", "VERSION_ID": "24.04"} },
		checkLoader: func(string) error { return nil },
		openRules: func() (*auditRulesDirectory, error) {
			dir, err := os.Open(m.dir)
			return &auditRulesDirectory{File: dir, owner: uint32(os.Getuid())}, err
		},
		checkTarget: func(string, bool) (auditTarget, error) {
			return auditTarget{fileID: auditFileID{1, 2}, trusted: true}, nil
		},
		now: time.Now,
	}
	return m
}

func (m *mockAuditHost) run(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
	if m.beforeCall != nil {
		m.beforeCall(tool, args)
	}
	if err := ctx.Err(); err != nil {
		return auditCommandResult{}, err
	}
	switch {
	case tool == systemctl:
		startPost := "{ path=/sbin/augenrules ; argv[]=/sbin/augenrules --load ; ignore_errors=yes ; }"
		if m.nonAugen {
			startPost = "{ path=/sbin/auditctl ; argv[]=/sbin/auditctl -R /etc/audit/audit.rules ; ignore_errors=yes ; }"
		}
		return auditCommandResult{stdout: "LoadState=loaded\nActiveState=active\nNeedDaemonReload=no\nExecStartPre=\n" +
			"ExecStart={ path=/sbin/auditd ; argv[]=/sbin/auditd ; ignore_errors=no ; }\nExecStartPost=" + startPost + "\n"}, nil
	case tool == auditctl && reflect.DeepEqual(args, []string{"-s"}):
		return auditCommandResult{stdout: fmt.Sprintf("enabled %d\nfailure 1\n", m.enabled)}, nil
	case tool == auditctl && reflect.DeepEqual(args, []string{"-l"}):
		if len(m.runtime) == 0 {
			return auditCommandResult{stdout: "No rules\n"}, nil
		}
		return auditCommandResult{stdout: strings.Join(m.runtime, "\n") + "\n"}, nil
	case tool == auditctl && len(args) == 6 && (args[0] == "-w" || args[0] == "-W"):
		m.effects = append(m.effects, args[0])
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 25*time.Second {
			return auditCommandResult{}, errors.New("mutation was not bounded by request deadline")
		}
		if !m.noEffect {
			if args[0] == "-w" {
				m.runtime = []string{"-w " + strings.Join(args[1:], " ")}
			} else {
				m.runtime = nil
			}
		}
		if m.failure == args[0] {
			return auditCommandResult{stderr: "SENSITIVE COMMAND DIAGNOSTIC", exit: 1}, nil
		}
		return auditCommandResult{}, nil
	default:
		return auditCommandResult{}, fmt.Errorf("unexpected mock command: %s %v", tool, args)
	}
}

func (m *mockAuditHost) fragment(req auditRequest) (string, error) {
	name, _ := auditArtifact(req, auditPersistent)
	contents, err := os.ReadFile(filepath.Join(m.dir, name))
	return string(contents), err
}

func TestLinuxAuditMutationRecoversAmbiguousApplyAndRevoke(t *testing.T) {
	m := makeMockAuditHost(t)
	ctx := context.Background()
	req := testAuditRequest()
	_, expected := auditArtifact(req, auditPersistent)
	m.failure = "-w" // kernel succeeds but command reports failure
	if _, err := m.h.execute(ctx, req); err == nil || strings.Contains(err.Error(), "SENSITIVE") {
		t.Fatalf("expected sanitized ambiguous apply error, got %v", err)
	}
	if got, err := m.fragment(req); err != nil || got != expected {
		t.Fatalf("missing apply ownership evidence: %q, %v", got, err)
	}
	if got, err := m.h.execute(ctx, req); err != nil || got["applied"] != true || got["runtime_only"] != false {
		t.Fatalf("apply retry failed: %v %v", got, err)
	}
	req.action, m.failure = actionLinuxAuditRevoke, "-W"
	if _, err := m.h.execute(ctx, req); err == nil {
		t.Fatal("ambiguous revoke succeeded")
	}
	if got, err := m.fragment(req); err != nil || got != expected {
		t.Fatalf("removed proof without verified revoke: %q, %v", got, err)
	}
	if got, err := m.h.execute(ctx, req); err != nil || got["applied"] != false {
		t.Fatalf("revoke retry failed: %v %v", got, err)
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) || !reflect.DeepEqual(m.effects, []string{"-w", "-W"}) {
		t.Fatalf("unexpected final fragment or repeated mutation: %v %v", err, m.effects)
	}
}

func TestLinuxAuditMutationRefusesConflictsAndUnverifiedEffects(t *testing.T) {
	for _, tt := range []struct {
		name        string
		arrange     func(*testing.T, *mockAuditHost, auditRequest)
		effectCount int
	}{
		{"immutable", func(_ *testing.T, m *mockAuditHost, _ auditRequest) { m.enabled = 2 }, 0},
		{"non-augenrules", func(_ *testing.T, m *mockAuditHost, _ auditRequest) { m.nonAugen = true }, 0},
		{"unowned exact runtime", func(_ *testing.T, m *mockAuditHost, r auditRequest) {
			m.runtime = []string{"-w " + r.path + " -p wa -k " + r.key}
		}, 0},
		{"overlapping runtime directory", func(_ *testing.T, m *mockAuditHost, _ auditRequest) {
			m.runtime = []string{"-a always,exit -F arch=b64 -S all -F dir=/etc -F perm=w -F key=external"}
		}, 0},
		{"collision in persistent file", func(t *testing.T, m *mockAuditHost, r auditRequest) {
			if err := os.WriteFile(filepath.Join(m.dir, "90-external.rules"), []byte("-w /etc/shadow -p w -k "+r.key+"\n"), 0o640); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"symlink fragment", func(t *testing.T, m *mockAuditHost, r auditRequest) {
			name, _ := auditArtifact(r, auditPersistent)
			if err := os.Symlink("/dev/null", filepath.Join(m.dir, name)); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"success exit without runtime rule", func(_ *testing.T, m *mockAuditHost, _ auditRequest) { m.noEffect = true }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, req := makeMockAuditHost(t), testAuditRequest()
			tt.arrange(t, m, req)
			data, err := m.h.execute(context.Background(), req)
			if err == nil || len(m.effects) != tt.effectCount {
				t.Fatalf("unexpected effects %v or result %v", m.effects, err)
			}
			result := auditJobResult(context.Background(), protocol.Job{}, time.Now(), data, err)
			if (result.Data != nil) != (tt.effectCount == 0) || result.Data != nil && data["no_change"] != true {
				t.Fatalf("incorrect no-change receipt: %v", result.Data)
			}
		})
	}
}

func TestLinuxAuditRevokeLeavesExternalWatchAtSamePath(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	req.action = actionLinuxAuditRevoke
	m.runtime = []string{"-w " + req.path + " -p wa -k external"}
	if data, err := m.h.execute(context.Background(), req); err != nil || data["applied"] != false || len(m.effects) != 0 {
		t.Fatalf("revoke did not confirm absence without disturbing external rule: %v, %v, effects %v", data, err, m.effects)
	}
}

func TestLinuxAuditWritableTargetUsesRuntimeOwnershipAcrossReboot(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	target := auditTarget{fileID: auditFileID{1, 2}}
	m.h.checkTarget = func(string, bool) (auditTarget, error) { return target, nil }
	ctx := context.Background()
	name, expected := auditArtifact(req, auditRuntimeOnly)
	marker := filepath.Join(m.dir, name)
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != true || data["runtime_only"] != true {
		t.Fatalf("runtime apply: %v, %v", data, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != expected {
		t.Fatalf("missing runtime ownership: %q, %v", data, err)
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) {
		t.Fatalf("runtime-only target wrote a rules fragment: %v", err)
	}

	// A reboot clears the kernel rule, not ownership. Even if the path is
	// now trusted, retry must not silently promote the rule to persistent.
	m.runtime = nil
	target.trusted = true
	if data, err := m.h.execute(ctx, req); err != nil || data["runtime_only"] != true {
		t.Fatalf("reapply: %v, %v", data, err)
	}
	req.action = actionLinuxAuditRevoke
	m.runtime = nil
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != false {
		t.Fatalf("revoke after reboot: %v, %v", data, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) || !reflect.DeepEqual(m.effects, []string{"-w", "-w"}) {
		t.Fatalf("unexpected remaining ownership or kernel mutations: %v, %v", err, m.effects)
	}
}

func TestLinuxAuditTargetDoesNotFollowLinksInWritableDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "a.txt")
	if _, err := checkAuditTarget(target, false); err == nil || !strings.Contains(err.Error(), "文件不存在") {
		t.Fatalf("missing target diagnostic: %v", err)
	}
	if _, err := checkAuditTarget(target, true); err != nil {
		t.Fatalf("missing target must still allow revocation: %v", err)
	}
	if _, err := checkAuditTarget(dir, false); err == nil || !strings.Contains(err.Error(), "不是普通文件") {
		t.Fatalf("directory diagnostic: %v", err)
	}
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := checkAuditTarget(target, false); err != nil || got.trusted {
		t.Fatalf("writable directory target should be eligible only for runtime: %+v, %v", got, err)
	}
	if handle, err := openAuditDirectory(dir); err == nil {
		handle.Close()
		t.Fatal("strict config and log directory check accepted a writable directory")
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAuditTarget(filepath.Join(alias, "a.txt"), false); err == nil || !strings.Contains(err.Error(), "父目录") {
		t.Fatalf("symlink ancestor diagnostic: %v", err)
	}
	if _, err := checkAuditTarget(alias, false); err == nil || !strings.Contains(err.Error(), "目标是符号链接") {
		t.Fatalf("symlink target diagnostic: %v", err)
	}
	if err := os.Link(target, filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAuditTarget(target, false); err == nil || !strings.Contains(err.Error(), "2 个硬链接") {
		t.Fatalf("hard link diagnostic: %v", err)
	}
}

func TestLinuxAuditRuntimeDoesNotConfirmReplacedTarget(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	target := auditTarget{fileID: auditFileID{1, 2}, parentID: auditFileID{1, 3}}
	m.h.checkTarget = func(string, bool) (auditTarget, error) { return target, nil }
	m.beforeCall = func(tool string, args []string) {
		if tool == auditctl && len(args) > 0 && args[0] == "-w" {
			target.parentID.inode++
		}
	}
	data, err := m.h.execute(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "target changed during runtime verification") || data != nil {
		t.Fatalf("replaced target should not be confirmed: %v, %v", data, err)
	}
	name, _ := auditArtifact(req, auditRuntimeOnly)
	if _, err := os.Stat(filepath.Join(m.dir, name)); err != nil {
		t.Fatalf("ownership must remain available for revoke: %v", err)
	}
}

func TestLinuxAuditMutationExpiryAfterWaitingForLock(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	auditMutationLock <- struct{}{}
	waiting := make(chan struct{})
	clockCalls := 0
	m.h.now = func() time.Time {
		clockCalls++
		if clockCalls == 1 {
			close(waiting)
			return req.expires.Add(-5 * time.Second)
		}
		return req.expires
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.h.execute(context.Background(), req)
		done <- err
	}()
	<-waiting
	<-auditMutationLock
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) || len(m.effects) > 0 {
		t.Fatalf("stale frame was not rejected: %v %v", err, m.effects)
	}
	req.expires = time.Now().Add(61 * time.Second)
	m.h.now = time.Now
	if _, err := m.h.execute(context.Background(), req); err == nil {
		t.Fatal("excessively future expiry accepted")
	}
}

func TestLinuxAuditMutationExpiryBeforeCommittingFragment(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	now := time.Now()
	m.h.now = func() time.Time { return now }
	m.beforeCall = func(tool string, args []string) {
		if tool == auditctl && reflect.DeepEqual(args, []string{"-l"}) {
			now = req.expires
		}
	}
	if _, err := m.h.execute(context.Background(), req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected expiry after preflight: %v", err)
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) || len(m.effects) != 0 {
		t.Fatalf("late mutation altered rules: %v %v", err, m.effects)
	}
}

func TestLinuxAuditInspectReturnsRawRulesAndVersion(t *testing.T) {
	m := makeMockAuditHost(t)
	m.enabled = 2
	m.runtime = []string{"-w /etc/passwd -p w -k external ", "-a never,task"}
	job := protocol.Job{JobID: "inspect", Type: protocol.TaskTypeCustom, Action: actionLinuxAuditInspect}
	ctx := context.Background()
	data, err := m.h.execute(ctx, auditRequest{action: job.Action})
	result := auditJobResult(ctx, job, time.Now(), data, err)
	want := map[string]any{"linux_audit": map[string]any{"version": 1, "enabled": 2, "rules": m.runtime}}
	if result.Status != protocol.StatusSuccess || !reflect.DeepEqual(result.Data, want) ||
		result.Stdout != "" || result.Stderr != "" {
		t.Fatalf("unexpected inspect result: %+v", result)
	}
	m.runtime = nil
	data, err = m.h.execute(ctx, auditRequest{action: job.Action})
	if err != nil || !reflect.DeepEqual(data["rules"], []string{}) {
		t.Fatalf("no-rules marker should produce empty array: %v %v", data, err)
	}
}

func TestLinuxAuditSearchBoundsAndLogFailures(t *testing.T) {
	from := time.Date(2026, 12, 2, 0, 0, 0, 500_000_000, time.UTC)
	to := from.Add(500 * time.Millisecond)
	req := auditRequest{action: actionLinuxAuditSearch, key: auditTestKey, from: from, to: to}
	record := func(ms int) string {
		return fmt.Sprintf("type=SYSCALL msg=audit(%d.%03d:1): key=\"%s\"\n", from.Unix(), ms, auditTestKey)
	}
	wantArgs := []string{"--raw", "--word", "-k", req.key, "-ts", "12/02/26", "00:00:00", "-te", "12/02/26", "00:00:01"}
	for _, tt := range []struct {
		name              string
		result            auditCommandResult
		commandErr        error
		snapshotErr       error
		rotation, wantErr bool
		want              string
	}{
		{name: "raw bounded range", result: auditCommandResult{stdout: record(499) + record(500)}, want: record(500)},
		{name: "real empty", result: auditCommandResult{exit: 1}},
		{name: "missing", snapshotErr: errors.New("missing"), wantErr: true},
		{name: "read failure", result: auditCommandResult{stderr: "SENSITIVE", exit: 1}, wantErr: true},
		{name: "partial diagnostics", result: auditCommandResult{stdout: record(500), stderr: "SENSITIVE"}, wantErr: true},
		{name: "too large", commandErr: errAuditOutputLimit, wantErr: true},
		{name: "rotation", result: auditCommandResult{exit: 1}, rotation: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			snapshots, calls := 0, 0
			h := linuxAuditHost{
				runWithInput: func(_ context.Context, input io.Reader, tool string, args ...string) (auditCommandResult, error) {
					calls++
					if input == nil || tool != ausearch || !reflect.DeepEqual(args, wantArgs) {
						t.Fatalf("incorrect query command: %s %v", tool, args)
					}
					return tt.result, tt.commandErr
				},
				logSnapshot: func(context.Context, bool) (auditLogSnapshot, error) {
					snapshots++
					inode := uint64(1)
					if tt.rotation && snapshots == 2 {
						inode++
					}
					return auditLogSnapshot{logs: map[int]auditLogFile{0: {id: auditFileID{1, inode}, size: 50}}}, tt.snapshotErr
				},
			}
			data, err := h.execute(context.Background(), req)
			if (err != nil) != tt.wantErr || strings.Contains(fmt.Sprint(err), "SENSITIVE") ||
				err == nil && data["output"] != tt.want || err != nil && data != nil || tt.snapshotErr != nil && calls != 0 {
				t.Fatalf("unexpected query result: %#v %v", data, err)
			}
		})
	}
}

func TestLinuxAuditSearchRejectsUnsupportedCDateRange(t *testing.T) {
	job := protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditSearch}
	for _, tt := range []struct {
		from, to string
		valid    bool
	}{
		{"2004-01-01T00:00:00Z", "2004-01-02T00:00:00+00:00", true},
		{"2068-12-31T00:00:00Z", "2068-12-31T23:59:59Z", true},
		{"2003-12-31T00:00:00Z", "2004-01-01T00:00:00Z", false},
		{"2068-12-31T00:00:00Z", "2069-01-01T00:00:00Z", false},
		{"2026-12-01T00:00:00Z", "2026-12-02T00:00:00.001Z", false},
		{"2026-12-02T00:00:00-08:00", "2026-12-02T08:30:00Z", false},
	} {
		job.Params = map[string]any{"key": auditTestKey, "from": tt.from, "to": tt.to}
		if _, err := parseAuditRequest(job); (err == nil) != tt.valid {
			t.Errorf("%s to %s: %v", tt.from, tt.to, err)
		}
	}
}

func TestLinuxAuditOutputLimitCannotBeBypassedViaCopy(t *testing.T) {
	canceled := false
	writer := boundedAuditOutput{limit: 4, cancel: func() { canceled = true }}
	_, err := io.Copy(&writer, strings.NewReader("12345"))
	if !errors.Is(err, errAuditOutputLimit) || !canceled || writer.buffer.Len() > 4 {
		t.Fatalf("command output did not stop at limit: %v", err)
	}
}
