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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"golang.org/x/sys/unix"
)

const auditTestKey = "dj0123456789abcdef01234567"
const otherAuditTestKey = "djfedcba9876543210fedcba98"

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
		t.Fatal("log directories and strict ancestors must not be group-writable")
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
		{"unknown", "value"}, {"rule_type", "command"}, {"rule_type", nil},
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
	h              linuxAuditHost
	dir            string
	enabled        int
	runtime        []string
	effects        []string
	failure        string
	noEffect       bool
	nonAugen       bool
	startCondition string
	beforeCall     func(string, []string)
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
		run:         m.run,
		checkLoader: func(string) error { return nil },
		openRules: func() (*auditRulesDirectory, error) {
			dir, err := os.Open(m.dir)
			return &auditRulesDirectory{File: dir, owner: uint32(os.Getuid())}, err
		},
		checkTarget: func(string, bool) (auditTarget, error) {
			return auditTarget{fileID: auditFileID{1, 2}, trusted: true}, nil
		},
		checkTree: func(string, bool) (auditTarget, error) {
			return auditTarget{fileID: auditFileID{1, 3}, trusted: true}, nil
		},
		now:          time.Now,
		cleanArchive: func(context.Context, map[string]bool) error { return nil },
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
		if !reflect.DeepEqual(args, []string{"--no-pager", "--full", "show", "auditd.service"}) {
			// Older systemctl can emit the available fields but fail for a
			// filtered property list containing newer fields.
			return auditCommandResult{exit: 1}, nil
		}
		startPost := "{ path=/sbin/augenrules ; argv[]=/sbin/augenrules --load ; ignore_errors=yes ; }"
		if m.nonAugen {
			startPost = "{ path=/sbin/auditctl ; argv[]=/sbin/auditctl -R /etc/audit/audit.rules ; ignore_errors=yes ; }"
		}
		condition := ""
		if m.startCondition != "" {
			condition = "ExecCondition=" + m.startCondition + "\n"
		}
		return auditCommandResult{stdout: "LoadState=loaded\nActiveState=active\nNeedDaemonReload=no\n" +
			"ExecStart={ path=/sbin/auditd ; argv[]=/sbin/auditd ; ignore_errors=no ; }\nExecStartPost=" + startPost + "\n" + condition}, nil
	case tool == auditctl && reflect.DeepEqual(args, []string{"-s"}):
		return auditCommandResult{stdout: fmt.Sprintf("enabled %d\nfailure 1\n", m.enabled)}, nil
	case tool == auditctl && reflect.DeepEqual(args, []string{"-l"}):
		if len(m.runtime) == 0 {
			return auditCommandResult{stdout: "No rules\n"}, nil
		}
		return auditCommandResult{stdout: strings.Join(m.runtime, "\n") + "\n"}, nil
	case tool == auditctl && len(args) == 10 && args[1] == "always,exit" && (args[0] == "-a" || args[0] == "-d"):
		want := []string{args[0], "always,exit", "-S", "all", "-F", "dir=/etc/ssh", "-F", "perm=wa", "-F", "key=" + auditTestKey}
		if !reflect.DeepEqual(args, want) {
			return auditCommandResult{}, fmt.Errorf("unexpected directory rule: %v", args)
		}
		m.effects = append(m.effects, args[0])
		if !m.noEffect {
			if args[0] == "-a" {
				m.runtime = append(m.runtime, "-w /etc/ssh -p wa -k "+auditTestKey)
			} else {
				m.runtime = slices.DeleteFunc(m.runtime, func(rule string) bool { return strings.HasSuffix(rule, " "+auditTestKey) })
			}
		}
		return auditCommandResult{}, nil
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

func TestLinuxAuditDirectoryRuntimeLifecycle(t *testing.T) {
	m := makeMockAuditHost(t)
	m.runtime = []string{"-w /etc/passwd -p wa -k external"}
	m.h.checkTree = func(_ string, requireTrusted bool) (auditTarget, error) {
		if requireTrusted {
			t.Fatal("ordinary runtime directory watches must accept writable paths")
		}
		return auditTarget{fileID: auditFileID{1, 2}}, nil
	}
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: map[string]any{
		"key": auditTestKey, "path": "/etc/ssh", "permissions": "wa", "rule_type": "directory",
		"expires_at": time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano),
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 2 {
		if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != true || data["runtime_only"] != true {
			t.Fatalf("want verified runtime-only directory rule: %v %v", data, err)
		}
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) {
		t.Fatalf("directory must not create a boot rule: %v", err)
	}
	name, _ := auditArtifact(req, auditRuntimeOnly)
	if marker, err := os.ReadFile(filepath.Join(m.dir, name)); err != nil || !strings.Contains(string(marker), "-F dir=/etc/ssh") {
		t.Fatalf("typed ownership marker missing: %q, %v", marker, err)
	}
	m.h.checkTree = func(string, bool) (auditTarget, error) { return auditTarget{}, os.ErrNotExist }
	m.h.cleanArchive = func(_ context.Context, keys map[string]bool) error {
		if !keys[auditTestKey] || !reflect.DeepEqual(m.runtime, []string{"-w /etc/passwd -p wa -k external"}) {
			t.Fatalf("cleanup ran before verified targeted removal: %v, %v", keys, m.runtime)
		}
		return nil
	}
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{auditTestKey: true}
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != false || data["archive_cleaned"] != true {
		t.Fatalf("revoke of disappeared directory did not finish: %v %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, name)); !os.IsNotExist(err) || !reflect.DeepEqual(m.effects, []string{"-a", "-d"}) {
		t.Fatalf("unexpected ownership or runtime mutations: %v, %v", err, m.effects)
	}
}

func TestAuditTreeWritablePathKeepsStrictPresetBoundary(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "a")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAuditTree(target, true); err == nil || !strings.Contains(err.Error(), "要求 root 持有") {
		t.Fatalf("strict preset accepted a shared ancestor: %v", err)
	}
	if got, err := checkAuditTree(target, false); err != nil {
		if !strings.Contains(err.Error(), "仅支持 ext 系列或 XFS") {
			t.Fatalf("ordinary watch rejected the shared path before filesystem checks: %v", err)
		}
	} else if got.trusted {
		t.Fatal("a shared path must not become trusted for boot rules")
	}
}

func TestAccountAuditRuleSetReconcilesAndRollsBack(t *testing.T) {
	m := makeMockAuditHost(t)
	ctx := context.Background()
	const unrelated = "-w /etc/hosts -p wa -k external"
	m.runtime = []string{unrelated}
	config := map[string]any{"preset": "account_config", "targets": []any{"/etc/sudoers.d", "/etc/passwd"}}
	params := map[string]any{"rule_type": "permission", "key": auditTestKey, "rule_config": config,
		"expires_at": time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano)}
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	var changes []string
	failSecond := true
	m.h.run = func(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
		if tool == auditctl && len(args) > 2 {
			changes = append(changes, args[0])
			var rule string
			switch args[0] {
			case "-w", "-W":
				rule = "-w " + strings.Join(args[1:], " ")
			case "-a", "-d":
				rule = "-a " + strings.Join(args[1:], " ")
			default:
				t.Fatalf("unexpected mutation: %v", args)
			}
			if args[0] == "-a" || args[0] == "-w" {
				m.runtime = append(m.runtime, rule)
				if args[0] == "-a" && failSecond {
					return auditCommandResult{exit: 1}, nil
				}
			} else {
				m.runtime = slices.DeleteFunc(m.runtime, func(current string) bool { return current == rule })
			}
			return auditCommandResult{}, nil
		}
		return m.run(ctx, tool, args...)
	}
	m.h.checkTarget = func(string, bool) (auditTarget, error) { return auditTarget{missing: true, trusted: true}, nil }
	if data, err := m.h.execute(ctx, req); err == nil || data["no_change"] != true || len(changes) != 0 {
		t.Fatalf("missing account file must block all mutations: %v %v %v", data, err, changes)
	}
	m.h.checkTarget = func(string, bool) (auditTarget, error) { return auditTarget{trusted: true}, nil }
	if data, err := m.h.execute(ctx, req); err == nil || data != nil || !slices.Equal(m.runtime, []string{unrelated}) ||
		!slices.Equal(changes, []string{"-w", "-a", "-d", "-W"}) {
		t.Fatalf("ambiguous partial apply did not restore original set: %v %v %v %v", data, err, m.runtime, changes)
	}
	failSecond = false
	if data, err := m.h.execute(ctx, req); err != nil || data["runtime_only"] != true || len(m.runtime) != 3 {
		t.Fatalf("retry did not verify the full set: %v %v %v", data, err, m.runtime)
	}
	archive, err := parseArchiveRequest(protocol.Job{Type: protocol.TaskTypeCustom, Params: map[string]any{
		"host_id": "8", "output": archiveTestOutput, "expires_at": params["expires_at"],
		"routes": []any{map[string]any{"key": req.key, "stream": archiveTestStream, "permission": config}},
	}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	checkRoute := func(want bool) {
		t.Helper()
		err := configureAuditArchiveRoutes(ctx, archive, m.h, func(_ context.Context, r archiveRequest) error {
			if _, found := r.routes[req.key]; found != want {
				t.Fatalf("unexpected archive routes: %+v", r.routes)
			}
			return nil
		})
		if (err == nil) != want {
			t.Fatalf("unexpected archive result: %v", err)
		}
	}
	checkRoute(true)
	m.runtime = m.runtime[:2]
	checkRoute(false)
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{req.key: true}
	if data, err := m.h.execute(ctx, req); err != nil || data["archive_cleaned"] != true ||
		!slices.Equal(m.runtime, []string{unrelated}) {
		t.Fatalf("revoke did not clean the remaining owned rule: %v %v %v", data, err, m.runtime)
	}
}

func TestOwnershipAuditSingleFileLifecycle(t *testing.T) {
	if !nativeAuditSyscallsSupported() {
		t.Skip("ownership audit requires a supported native ABI")
	}
	m := makeMockAuditHost(t)
	ctx := context.Background()
	const target = "/tmp/a.txt"
	config := map[string]any{"preset": "file_ownership", "target_type": "file", "path": target, "changes": "mode"}
	expiry := time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano)
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: map[string]any{
		"rule_type": "permission", "key": auditTestKey, "rule_config": config, "expires_at": expiry,
	}})
	if err != nil {
		t.Fatal(err)
	}
	missing := true
	m.h.checkTarget = func(p string, allowMissingParent bool) (auditTarget, error) {
		if p != target || allowMissingParent {
			t.Fatalf("unexpected file check: %q, %t", p, allowMissingParent)
		}
		return auditTarget{missing: missing, trusted: false}, nil
	}
	m.h.checkTree = func(string, bool) (auditTarget, error) {
		t.Fatal("single file must not run directory preflight")
		return auditTarget{}, nil
	}
	var mutations []string
	m.h.run = func(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
		if tool != auditctl || len(args) <= 2 {
			return m.run(ctx, tool, args...)
		}
		if len(args) != 10 || args[7] != "path="+target || strings.Contains(args[5], "chown") || !strings.Contains(args[5], "fchmodat") {
			t.Fatalf("unexpected single-file filter: %v", args)
		}
		mutations = append(mutations, args[0])
		if args[0] == "-a" {
			m.runtime = []string{strings.Join(args, " ")}
		} else {
			m.runtime = nil
		}
		return auditCommandResult{}, nil
	}
	if data, err := m.h.execute(ctx, req); err == nil || data["no_change"] != true || len(mutations) != 0 {
		t.Fatalf("missing file must fail without mutation: %v %v %v", data, err, mutations)
	}
	missing = false
	if data, err := m.h.execute(ctx, req); err != nil || data["runtime_only"] != true {
		t.Fatalf("existing file under writable parent: %v %v", data, err)
	}
	archive, err := parseArchiveRequest(protocol.Job{Type: protocol.TaskTypeCustom, Params: map[string]any{
		"host_id": "8", "output": archiveTestOutput, "expires_at": expiry,
		"routes": []any{map[string]any{"key": req.key, "stream": archiveTestStream, "permission": config}},
	}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	checkArchive := func(want bool) {
		t.Helper()
		if err := configureAuditArchiveRoutes(ctx, archive, m.h, func(_ context.Context, r archiveRequest) error {
			if _, ok := r.routes[req.key]; !ok {
				t.Fatal("expected single-file archive route")
			}
			return nil
		}); (err == nil) != want {
			t.Fatalf("unexpected archive result: %v", err)
		}
	}
	checkArchive(true)
	original := m.runtime[0]
	m.runtime[0] = strings.Replace(original, "path="+target, "path=/tmp/other.txt", 1)
	checkArchive(false)
	m.runtime[0] = original
	missing = true
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{req.key: true}
	if data, err := m.h.execute(ctx, req); err != nil || data["archive_cleaned"] != true || !slices.Equal(mutations, []string{"-a", "-d"}) {
		t.Fatalf("must revoke even when file was removed: %v %v %v", data, err, mutations)
	}
}

func TestOwnershipAuditVerifiesExactSyscallScope(t *testing.T) {
	if !nativeAuditSyscallsSupported() {
		t.Skip("ownership audit requires a supported native ABI")
	}
	m := makeMockAuditHost(t)
	ctx := context.Background()
	const target = "/etc/ssh"
	config := map[string]any{"preset": "file_ownership", "path": target, "changes": "both"}
	params := map[string]any{"rule_type": "permission", "key": auditTestKey, "rule_config": config,
		"expires_at": time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano)}
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	var changes []string
	m.h.run = func(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
		if tool == auditctl && len(args) > 2 {
			changes = append(changes, args[0])
			if len(args) != 10 || args[3] != "arch=b64" || args[4] != "-S" || args[7] != "dir="+target ||
				strings.Contains(args[5], "all") || !strings.Contains(args[5], "452") || !strings.Contains(args[5], "fchownat") {
				t.Fatalf("unsafe permission mutation: %v", args)
			}
			if args[0] == "-a" {
				listed := slices.Clone(args)
				listed[5] = strings.ReplaceAll(listed[5], "452", "fchmodat2")
				m.runtime = []string{strings.Join(listed, " ")}
			} else {
				m.runtime = nil
			}
			return auditCommandResult{}, nil
		}
		return m.run(ctx, tool, args...)
	}
	for range 2 {
		if data, err := m.h.execute(ctx, req); err != nil || data["runtime_only"] != true {
			t.Fatalf("ownership apply failed: %v %v", data, err)
		}
	}
	archive, err := parseArchiveRequest(protocol.Job{Type: protocol.TaskTypeCustom, Params: map[string]any{
		"host_id": "8", "output": archiveTestOutput, "expires_at": params["expires_at"],
		"routes": []any{map[string]any{"key": req.key, "stream": archiveTestStream, "permission": config}},
	}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := configureAuditArchiveRoutes(ctx, archive, m.h, func(_ context.Context, r archiveRequest) error {
		if _, ok := r.routes[req.key]; !ok {
			t.Fatal("verified ownership rule did not publish an archive route")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	original := m.runtime[0]
	m.runtime[0] = "-w " + target + " -p wa -k " + auditTestKey
	if _, err := m.h.execute(ctx, req); err == nil || len(changes) != 1 {
		t.Fatalf("broader same-key watch must not be accepted or changed: %v %v", err, changes)
	}
	m.runtime[0] = original
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{req.key: true}
	if data, err := m.h.execute(ctx, req); err != nil || data["archive_cleaned"] != true || !slices.Equal(changes, []string{"-a", "-d"}) {
		t.Fatalf("ownership revoke failed: %v %v %v", data, err, changes)
	}
}

func TestLinuxAuditDirectoryRejectsUnverifiableOwnershipAndScope(t *testing.T) {
	for _, line := range []string{
		"-w /etc/ssh/sshd_config -p wa -k " + otherAuditTestKey,
		"-w /etc/ssh -p wa -k " + auditTestKey,
		"-a always,exit -S renameat -F key=external," + otherAuditTestKey,
		"-a never,exit -S all -k " + otherAuditTestKey,
		"-a never,exclude -F msgtype=PATH -F key=" + otherAuditTestKey,
	} {
		t.Run(line, func(t *testing.T) {
			m := makeMockAuditHost(t)
			m.runtime = []string{line}
			req := testAuditRequest()
			req.directory, req.path = true, "/etc/ssh"
			if data, err := m.h.execute(context.Background(), req); err == nil || data["no_change"] != true || len(m.effects) != 0 {
				t.Fatalf("conflicting rule must not mutate host state: %v %v, %v", data, err, m.effects)
			}
		})
	}
	req := testAuditRequest()
	req.directory, req.path = true, "/etc/ssh"
	for _, tt := range []struct {
		rule  string
		exact bool
	}{
		{"-a always,exit -S all -F dir=/etc/ssh -F perm=aw -F key=" + req.key, true},
		{"-a always,exit -S all -F path=/etc/ssh -F perm=wa -F key=" + req.key, false},
		{"-a always,exit -S open -F dir=/etc/ssh -F perm=wa -F key=" + req.key, false},
	} {
		if got := exactAuditTree(strings.Fields(tt.rule), req); got != tt.exact {
			t.Errorf("exact match for %q: got %t", tt.rule, got)
		}
	}
}

func TestLinuxAuditDirectoryIgnoresExternalRules(t *testing.T) {
	m := makeMockAuditHost(t)
	existing := []string{
		"-a always,exit -F arch=b64 -S semctl -F a2=0x0 -F key=sem_all",
		"-a always,exit -S all -k external",
		"-w /etc/ssh/sshd_config -p wa -k dj_external",
		"-a never,exclude -F msgtype=PATH",
	}
	m.runtime = slices.Clone(existing)
	fragment := filepath.Join(m.dir, "90-external.rules")
	content := strings.Join(existing, "\n") + "\n"
	if err := os.WriteFile(fragment, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	req := testAuditRequest()
	req.directory, req.path = true, "/etc/ssh"
	if data, err := m.h.execute(context.Background(), req); err != nil || data["runtime_only"] != true {
		t.Fatalf("external rules prevented directory application: %v %v", data, err)
	}
	if len(m.runtime) != len(existing)+1 || !slices.Equal(m.runtime[:len(existing)], existing) {
		t.Fatalf("external runtime rules were changed: %v", m.runtime)
	}
	if got, err := os.ReadFile(fragment); err != nil || string(got) != content {
		t.Fatalf("external fragment was changed: %q, %v", got, err)
	}
}

func TestLinuxAuditDirectoryChangeBeforeOwnershipStopsApply(t *testing.T) {
	m := makeMockAuditHost(t)
	req := testAuditRequest()
	req.directory, req.path = true, "/etc/ssh"
	var inode uint64
	m.h.checkTree = func(string, bool) (auditTarget, error) {
		inode++
		return auditTarget{fileID: auditFileID{1, inode}, trusted: true}, nil
	}
	if _, err := m.h.execute(context.Background(), req); err == nil || !strings.Contains(err.Error(), "target changed") {
		t.Fatalf("changed directory identity must stop apply: %v", err)
	}
	name, _ := auditArtifact(req, auditRuntimeOnly)
	if _, err := os.Stat(filepath.Join(m.dir, name)); !os.IsNotExist(err) || len(m.effects) != 0 {
		t.Fatalf("changed directory was recorded or applied: %v, %v", err, m.effects)
	}
}

func TestLinuxAuditDirectoryMountBoundary(t *testing.T) {
	root := "20 10 8:1 / / rw - ext4 /dev/sda1 rw\n"
	entry := "21 20 8:2 / "
	for _, tt := range []struct {
		mount   string
		blocked bool
	}{
		{"/etc/ssh", false},
		{"/etc/ssh-old", false},
		{"/etc/ssh/subdir", true},
		{`/etc/ssh/sub\040dir`, true},
	} {
		mounts := root + entry + tt.mount + " rw - ext4 /dev/sda2 rw\n"
		if err := checkAuditTreeMounts(strings.NewReader(mounts), "/etc/ssh"); (err != nil) != tt.blocked {
			t.Errorf("mount %s: got %v, blocked=%t", tt.mount, err, tt.blocked)
		}
	}
	if err := checkAuditTreeMounts(strings.NewReader("invalid\n"), "/etc/ssh"); err == nil {
		t.Fatal("invalid mount table should not pass preflight")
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
			m.runtime = []string{"-a always,exit -F arch=b64 -S all -F dir=/etc -F perm=w -F key=" + otherAuditTestKey}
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

func TestLinuxAuditRevokeConfirmsArchiveCleanupOnlyAfterVerifiedRemoval(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	ctx := context.Background()
	if _, err := m.h.execute(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.action = actionLinuxAuditRevoke
	req.archiveKeys = map[string]bool{req.key: true}
	calls := 0
	cleanupErr := errors.New("spool unavailable")
	m.h.cleanArchive = func(_ context.Context, keys map[string]bool) error {
		calls++
		if len(m.runtime) != 0 || !keys[req.key] {
			t.Fatalf("cleanup ran before removal or with wrong keys: runtime %v, keys %v", m.runtime, keys)
		}
		if calls == 1 {
			return cleanupErr
		}
		return nil
	}
	m.failure = "-W"
	if data, err := m.h.execute(ctx, req); err == nil || calls != 0 || data["archive_cleaned"] == true {
		t.Fatalf("failed removal called or confirmed cleanup: %v, %v, calls %d", data, err, calls)
	}
	m.failure = ""
	if data, err := m.h.execute(ctx, req); !errors.Is(err, cleanupErr) || calls != 1 || data["archive_cleaned"] == true {
		t.Fatalf("failed cleanup was not reported: %v, %v, calls %d", data, err, calls)
	}
	if data, err := m.h.execute(ctx, req); err != nil || calls != 2 || data["applied"] != false || data["archive_cleaned"] != true {
		t.Fatalf("retry of already-removed rule did not confirm cleanup: %v, %v, calls %d", data, err, calls)
	}
}

func TestLinuxAuditMutationUsesLiveLoader(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	ctx := context.Background()
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != true || data["runtime_only"] != false {
		t.Fatalf("standard loader with mutable audit must permit persistent apply: %v, %v", data, err)
	}
	req.action = actionLinuxAuditRevoke
	m.nonAugen = true
	if data, err := m.h.execute(ctx, req); err == nil || data["no_change"] != true ||
		!reflect.DeepEqual(m.effects, []string{"-w"}) {
		t.Fatalf("revoke must not bypass loader verification: %+v, %v, effects %v", data, err, m.effects)
	}
	m.nonAugen = false
	m.startCondition = "{ path=/usr/bin/true ; argv[]=/usr/bin/true ; ignore_errors=no ; }"
	if data, err := m.h.execute(ctx, req); err == nil || data["no_change"] != true ||
		!reflect.DeepEqual(m.effects, []string{"-w"}) {
		t.Fatalf("revoke must reject custom startup conditions: %+v, %v, effects %v", data, err, m.effects)
	}
	m.startCondition = ""
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != false {
		t.Fatalf("revoke blocked after restoring the standard loader: %+v, %v", data, err)
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) || len(m.runtime) != 0 ||
		!reflect.DeepEqual(m.effects, []string{"-w", "-W"}) {
		t.Fatalf("expected removal of only the owned rule: %v, rules %v, effects %v", err, m.runtime, m.effects)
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
	if got, err := checkAuditTarget(target, false); err != nil || !got.missing || got.trusted || got.parentID == (auditFileID{}) {
		t.Fatalf("missing file must retain the existing parent's identity: %+v, %v", got, err)
	}
	missingParent := filepath.Join(dir, "absent", "a.txt")
	if _, err := checkAuditTarget(missingParent, false); err == nil || !strings.Contains(err.Error(), "父目录不存在") {
		t.Fatalf("missing parent diagnostic: %v", err)
	}
	if _, err := checkAuditTarget(missingParent, true); err != nil {
		t.Fatalf("missing parent must still allow revocation: %v", err)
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

func TestLinuxAuditMissingFileUsesExactRuntimeWatch(t *testing.T) {
	m, req := makeMockAuditHost(t), testAuditRequest()
	m.h.checkTarget = func(string, bool) (auditTarget, error) {
		return auditTarget{parentID: auditFileID{1, 3}, trusted: true, missing: true}, nil
	}
	ctx := context.Background()
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != true || data["runtime_only"] != true {
		t.Fatalf("missing file must be enrolled as runtime-only: %v, %v", data, err)
	}
	want := "-w " + req.path + " -p " + req.permissions + " -k " + req.key
	if !reflect.DeepEqual(m.runtime, []string{want}) {
		t.Fatalf("expected exact file watch, got %v", m.runtime)
	}
	if _, err := m.fragment(req); !os.IsNotExist(err) {
		t.Fatalf("unexpected persistent fragment: %v", err)
	}
	req.action = actionLinuxAuditRevoke
	if data, err := m.h.execute(ctx, req); err != nil || data["applied"] != false || len(m.runtime) != 0 {
		t.Fatalf("could not revoke before file creation: %v, %v", data, err)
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
	want := map[string]any{"linux_audit": map[string]any{"version": 1, "enabled": 2, "rules": m.runtime, "directory_supported": true,
		"command_supported": nativeAuditSyscallsSupported(), "command_scopes_supported": nativeAuditSyscallsSupported(),
		"exec_watch_supported": nativeAuditSyscallsSupported(), "syscall_architecture": nativeAuditArchitecture(), "account_audit_supported": true,
		"ownership_audit_supported": nativeAuditSyscallsSupported(), "ownership_file_supported": nativeAuditSyscallsSupported()}}
	if result.Status != protocol.StatusSuccess || !reflect.DeepEqual(result.Data, want) ||
		result.Stdout != "" || result.Stderr != "" {
		t.Fatalf("unexpected inspect result: %+v", result)
	}
	m.runtime = nil
	data, err = m.h.execute(ctx, auditRequest{action: job.Action})
	if err != nil || !reflect.DeepEqual(data["rules"], []string{}) {
		t.Fatalf("expected empty rules: %v %v", data, err)
	}
}

func TestLinuxAuditSearchBoundsAndLogFailures(t *testing.T) {
	from := time.Date(2026, 12, 2, 0, 0, 0, 500_000_000, time.UTC)
	to := from.Add(500 * time.Millisecond)
	req := auditRequest{action: actionLinuxAuditSearch, key: auditTestKey, from: from, to: to}
	record := func(ms int) string {
		return fmt.Sprintf("type=SYSCALL msg=audit(%d.%03d:1): key=\"%s\"\n", from.Unix(), ms, auditTestKey)
	}
	path := fmt.Sprintf("type=PATH msg=audit(%d.500:1): item=0 name=\"/etc/test\"\n", from.Unix())
	wantArgs := []string{"--raw", "--word", "-k", req.key, "-ts", "12/02/26", "00:00:00", "-te", "12/02/26", "00:00:01"}
	for _, tt := range []struct {
		name              string
		result            auditCommandResult
		commandErr        error
		snapshotErr       error
		rotation, wantErr bool
		wantTruncated     bool
		want              string
	}{
		{name: "raw bounded range", result: auditCommandResult{stdout: record(499) + record(500)}, want: record(500)},
		{name: "cap drops all records of the last event", result: auditCommandResult{
			stdout: record(500) + path + record(501) + "type=PATH msg=audit(", truncated: true,
		}, want: record(500) + path, wantTruncated: true},
		{name: "partial next header confirms previous event at same time", result: auditCommandResult{
			stdout: record(500) + path + fmt.Sprintf("type=SYSCALL msg=audit(%d.500:2):", from.Unix()), truncated: true,
		}, want: record(500) + path, wantTruncated: true},
		{name: "cap before the first complete line", result: auditCommandResult{stdout: "type=SYSCALL", truncated: true}, wantTruncated: true},
		{name: "diagnostics after cap still fail", result: auditCommandResult{stdout: record(500), truncated: true, stderr: "SENSITIVE"}, wantErr: true},
		{name: "read error after cap still fails", result: auditCommandResult{stdout: record(500), truncated: true, exit: 2}, wantErr: true},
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
				err == nil && (data["output"] != tt.want || data["truncated"] != tt.wantTruncated) ||
				err != nil && data != nil || tt.snapshotErr != nil && calls != 0 {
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

func TestLinuxAuditSearchRejectsMixedProjections(t *testing.T) {
	for _, params := range []map[string]any{
		{"rule_type": "command", "exec_watch": true},
		{"rule_type": "command", "syscall_projection": true},
		{"exec_watch": true, "syscall_projection": true},
		{"syscall_projection": false},
	} {
		params["key"], params["from"], params["to"] = auditTestKey, "2026-11-27T00:00:00Z", "2026-11-27T00:15:00Z"
		_, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditSearch, Params: params})
		if err == nil || !strings.Contains(err.Error(), "search") || strings.Contains(err.Error(), "range") {
			t.Errorf("expected a projection error for %v, got %v", params, err)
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

func TestLinuxAuditSearchOutputKeepsOnlyBoundedPrefix(t *testing.T) {
	writer := boundedAuditOutput{limit: auditOutputLimit}
	prefix := strings.Repeat("x", auditOutputLimit)
	if _, err := io.Copy(&writer, strings.NewReader(prefix)); err != nil || writer.exceeded {
		t.Fatalf("output exactly at the limit was truncated: %v", err)
	}
	tail := strings.Repeat("y", 2*auditOutputLimit)
	if n, err := io.Copy(&writer, strings.NewReader(tail)); err != nil || n != int64(len(tail)) ||
		!writer.exceeded || writer.buffer.String() != prefix {
		t.Fatalf("overflow was not drained with a bounded prefix: copied %d, retained %d, err %v", n, writer.buffer.Len(), err)
	}
}
