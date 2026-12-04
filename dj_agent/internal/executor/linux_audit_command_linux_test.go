//go:build linux

package executor

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func TestCommandAuditLifecycleReusesOwnedRuntimeRules(t *testing.T) {
	if !nativeAuditSyscallsSupported() {
		t.Skip("command audit only supports amd64 and arm64")
	}
	m := makeMockAuditHost(t)
	m.runtime = []string{"-w /etc/passwd -p wa -k external"}
	params := map[string]any{"key": auditTestKey, "rule_type": "command", "preset": "privileged_exec",
		"expires_at": time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano)}
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	const listed = "-a always,exit -F arch=b64 -S execve,execveat -F euid=0 -F auid!=-1 -F key=" + auditTestKey
	var changes []string
	m.h.run = func(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
		if tool == auditctl && len(args) == 12 {
			want := []string{args[0], "always,exit", "-F", "arch=b64", "-S", "execve,execveat", "-F", "euid=0",
				"-F", "auid!=4294967295", "-F", "key=" + auditTestKey}
			if !slices.Equal(args, want) {
				t.Fatalf("unexpected fixed command rule: %v", args)
			}
			changes = append(changes, args[0])
			if args[0] == "-a" {
				m.runtime = append(m.runtime, listed)
			} else if args[0] == "-d" {
				m.runtime = m.runtime[:1]
			} else {
				t.Fatalf("unknown mutation: %v", args)
			}
			return auditCommandResult{}, nil
		}
		return m.run(ctx, tool, args...)
	}
	for range 2 {
		if data, err := m.h.execute(context.Background(), req); err != nil || data["applied"] != true || data["runtime_only"] != true {
			t.Fatalf("command apply did not verify: %v, %v", data, err)
		}
	}
	archive, err := parseArchiveRequest(protocol.Job{Type: protocol.TaskTypeCustom, Params: map[string]any{
		"host_id": "8", "output": archiveTestOutput, "expires_at": params["expires_at"],
		"routes": []any{map[string]any{"key": req.key, "stream": archiveTestStream, "command": params["preset"]}},
	}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	checkRoute := func(want bool) error {
		return configureAuditArchiveRoutes(context.Background(), archive, m.h, func(_ context.Context, r archiveRequest) error {
			route, exists := r.routes[auditTestKey]
			if exists != want || (exists && (!route.Command || route.Stream != archiveTestStream)) {
				t.Fatalf("unexpected command archive route: %+v", r.routes)
			}
			return nil
		})
	}
	if err := checkRoute(true); err != nil {
		t.Fatal(err)
	}
	params["archive_keys"] = []any{auditTestKey}
	req, err = parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditRevoke, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := m.h.execute(context.Background(), req); err != nil || data["applied"] != false || data["archive_cleaned"] != true {
		t.Fatalf("command revoke did not verify: %v, %v", data, err)
	}
	if err := checkRoute(false); err == nil {
		t.Fatal("late configuration restored a revoked command route")
	}
	if !slices.Equal(changes, []string{"-a", "-d"}) || !slices.Equal(m.runtime, []string{"-w /etc/passwd -p wa -k external"}) {
		t.Fatalf("unexpected changes or unrelated rules: %v %v", changes, m.runtime)
	}
}

func TestCommandAuditRejectsPotentialOverlapAndNearMatches(t *testing.T) {
	req := auditRequest{command: true, key: auditTestKey}
	for _, line := range []string{
		"-a always,exit -S execve -F key=" + otherAuditTestKey,
		"-w /etc/tool -p x -k " + otherAuditTestKey,
		"-a never,exit -S all -k " + otherAuditTestKey,
		"-a never,task -k " + otherAuditTestKey,
		"-a always,exit -F arch=b64 -S execve,execveat -F euid=1 -F auid!=-1 -F key=" + req.key,
	} {
		if active, err := inspectAuditRules([]string{line}, req, true, true); err == nil || active {
			t.Errorf("unsafe command overlap accepted: %s (%v)", line, err)
		}
		if nativeAuditSyscallsSupported() {
			rules := []string{"-a always,exit -F arch=b64 -S fchmod,452 -F dir=/etc/ssh -F key=" + otherAuditTestKey}
			if _, err := inspectAuditRules(rules, req, true, true); err != nil {
				t.Fatalf("native ownership audit must not block command audit: %v", err)
			}
		}
	}
}

func TestCommandAuditSearchReturnsOnlyVerifiedFields(t *testing.T) {
	const secret = "secret-argument"
	const raw = `type=EXECVE msg=audit(1795737600.001:7): argc=2 a0="tool" a1="secret-argument"
type=PROCTITLE msg=audit(1795737600.001:7): proctitle=7365637265742D617267756D656E74
type=PATH msg=audit(1795737600.001:7): item=0 name="/secret-argument"
type=SYSCALL msg=audit(1795737600.001:7): arch=c000003e syscall=59 success=yes auid=1001 euid=0 pid=23 comm="secret-argument" exe="/usr/bin/tool" key="` + auditTestKey + `"
type=SYSCALL msg=audit(1795737600.002:8): arch=c00000b7 syscall=281 success=no auid=0 euid=0 pid=24 exe="/usr/bin/tool" key="` + auditTestKey + `"
type=SYSCALL msg=audit(1795737600.003:9): arch=c000003e syscall=59 success=yes auid=4294967295 euid=0 pid=25 key="` + auditTestKey + `"
type=SYSCALL msg=audit(1795737600.004:10): arch=c000003e syscall=59 success=yes auid=1001 euid=1001 pid=26 key="` + auditTestKey + `"
type=SYSCALL msg=audit(1795737600.005:11): arch=c000003e syscall=59 success=yes auid=1001 euid=0 pid=27 key="djfedcba9876543210fedcba98"
type=SYSCALL msg=audit(1795737600.006:12): arch=c000003e syscall=2 success=yes auid=1001 euid=0 pid=28 key="` + auditTestKey + `"
`
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditSearch, Params: map[string]any{
		"key": auditTestKey, "from": "2026-11-27T00:00:00Z", "to": "2026-11-27T01:00:00Z", "rule_type": "command",
	}})
	if err != nil {
		t.Fatal(err)
	}
	host := linuxAuditHost{
		runWithInput: func(context.Context, io.Reader, string, ...string) (auditCommandResult, error) {
			last := `type=SYSCALL msg=audit(1795737600.007:13): arch=c000003e syscall=59 success=yes auid=1001 euid=0 pid=29 key="` + auditTestKey + "\"\n"
			return auditCommandResult{stdout: raw + last, truncated: true}, nil
		},
		logSnapshot: func(context.Context, bool) (auditLogSnapshot, error) {
			return auditLogSnapshot{logs: map[int]auditLogFile{0: {id: auditFileID{1, 1}, size: 50}}}, nil
		},
	}
	result, err := host.execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || len(result) != 2 || result["truncated"] != true ||
		strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), "73656372") {
		t.Fatalf("unexpected truncated command result: %s (%v)", encoded, err)
	}
	events, ok := result["command_events"].([]commandAuditEvent)
	if !ok || len(events) != 2 || events[0].Syscall != "execve" || events[0].AUID != 1001 ||
		events[0].EUID == nil || *events[0].EUID != 0 || !events[0].Success ||
		events[0].PID != 23 || events[0].Exe != "/usr/bin/tool" || events[1].Syscall != "execveat" || events[1].Success {
		t.Fatalf("unexpected projected events: %+v", events)
	}
	for _, scope := range []struct {
		preset string
		pid    uint32
		auid   uint32
		euid   uint32
	}{{"user_exec", 26, 1001, 1001}, {"no_login_exec", 25, ^uint32(0), 0}} {
		got, err := projectCommandAudit(raw, auditTestKey, scope.preset)
		if err != nil || len(got) != 1 || got[0].PID != scope.pid || got[0].AUID != scope.auid ||
			got[0].EUID == nil || *got[0].EUID != scope.euid {
			t.Fatalf("%s selected the wrong events: %v (%v)", scope.preset, got, err)
		}
	}
}

func TestCommandAuditScopesAllowOnlyExactDisjointRules(t *testing.T) {
	const other = "djfedcba9876543210fedcba98"
	req := auditRequest{command: true, commandPreset: "user_exec", key: auditTestKey}
	for _, preset := range []string{"", "no_login_exec", "user_exec"} {
		otherRule := auditRequest{command: true, commandPreset: preset, key: other}
		rules := []string{strings.Join(otherRule.mutationArgs(true), " ")}
		if active, err := inspectAuditRules(rules, req, true, true); active || (err != nil) != (preset == "user_exec") {
			t.Fatalf("unexpected overlap decision for %q: active=%v err=%v", preset, active, err)
		}
	}
}

func TestCustomSyscallAuditChecksHostAndVerifiesRuntimeRule(t *testing.T) {
	arch := nativeAuditArchitecture()
	if arch == "" {
		t.Skip("syscall audit requires a native 64-bit audit ABI")
	}
	m := makeMockAuditHost(t)
	params := map[string]any{"key": auditTestKey, "rule_type": "syscall",
		"expires_at": time.Now().UTC().Add(25 * time.Second).Format(time.RFC3339Nano),
		"syscall": map[string]any{"architecture": arch, "syscalls": []any{"openat"}, "auid": float64(4294967295),
			"exe": "/usr/bin/cat", "success": false, "exit": float64(-13)}}
	req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditApply, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	number := "257"
	if arch == "aarch64" {
		number = "56"
	}
	known := false
	const listed = "-a always,exit -F arch=b64 -S openat -F auid=-1 -F exe=/usr/bin/cat -F success=0 -F exit=-EACCES -F key=" + auditTestKey
	mutations := 0
	m.h.run = func(ctx context.Context, tool string, args ...string) (auditCommandResult, error) {
		if tool == "ausyscall" {
			switch {
			case !known:
				return auditCommandResult{exit: 1}, nil
			case slices.Equal(args, []string{arch, "openat", "--exact"}):
				return auditCommandResult{stdout: number + "\n"}, nil
			case slices.Equal(args, []string{arch, number}):
				return auditCommandResult{stdout: "openat\n"}, nil
			default:
				t.Fatalf("unexpected resolver operation: %v", args)
			}
		}
		if tool == auditctl && len(args) > 2 {
			want := []string{args[0], "always,exit", "-F", "arch=b64", "-S", "openat", "-F", "auid=4294967295",
				"-F", "exe=/usr/bin/cat", "-F", "success=0", "-F", "exit=-13", "-F", "key=" + auditTestKey}
			if !slices.Equal(args, want) {
				t.Fatalf("unexpected syscall filters: %v", args)
			}
			mutations++
			switch args[0] {
			case "-a":
				m.runtime = []string{listed}
			case "-d":
				m.runtime = nil
			default:
				t.Fatalf("unexpected mutation: %v", args)
			}
			return auditCommandResult{}, nil
		}
		return m.run(ctx, tool, args...)
	}
	if data, err := m.h.execute(context.Background(), req); err == nil || data["no_change"] != true || mutations != 0 {
		t.Fatalf("unknown syscall reached mutation: %v (%v)", data, err)
	}
	known = true
	if data, err := m.h.execute(context.Background(), req); err != nil || data["runtime_only"] != true || mutations != 1 {
		t.Fatalf("filtered syscall rule did not verify: %v (%v)", data, err)
	}
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{auditTestKey: true}
	if data, err := m.h.execute(context.Background(), req); err != nil || data["archive_cleaned"] != true || mutations != 2 {
		t.Fatalf("filtered syscall rule did not revoke: %v (%v)", data, err)
	}
}

func TestCustomSyscallAuditDistinguishesPathAndSyscallConflicts(t *testing.T) {
	for _, tt := range []struct {
		rule, conflict string
		calls          []string
	}{
		{"-a always,exit -F arch=b64 -S openat -F dir=/etc -F key=" + otherAuditTestKey, "", []string{"mount"}},
		{"-a always,exit -F arch=b64 -S mount -F dir=/etc -F key=" + otherAuditTestKey, "may intercept a selected syscall", []string{"mount"}},
		{"-w /etc/passwd -p wa -k " + otherAuditTestKey, "", []string{"mount"}},
		{"-w /etc/passwd -p wa -k " + otherAuditTestKey, "may intercept a selected syscall", []string{"mount", "openat"}},
		{"-a always,exit -F arch=b64 -S mount -F key=external", "", []string{"mount"}},
		{"-w /etc/passwd -p wa -k " + auditTestKey, "key or target path conflicts", []string{"mount"}},
		{"-a never,exit -F arch=b64 -S mount -k " + otherAuditTestKey, "may intercept a selected syscall", []string{"mount"}},
	} {
		t.Run(strings.Join(tt.calls, ",")+"/"+tt.rule, func(t *testing.T) {
			req := auditRequest{key: auditTestKey, syscall: &auditSyscallConfig{names: tt.calls}}
			_, err := inspectAuditRules([]string{tt.rule}, req, true, true)
			if (err != nil) != (tt.conflict != "") || err != nil && !strings.Contains(err.Error(), tt.conflict) {
				t.Fatalf("want conflict %q, got %v", tt.conflict, err)
			}
		})
	}
}

func TestExecutionAndSyscallAuditProjectLocalAndArchiveWithoutArguments(t *testing.T) {
	for _, tt := range []struct {
		name, syscall string
		route         archiveRoute
	}{
		{"execute watch", "59", archiveRoute{Stream: archiveTestStream, ExecWatch: true}},
		{"custom syscall", "165", archiveRoute{Stream: archiveTestStream, Syscall: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const stamp = "1795737600.001:7"
			lines := []string{
				`type=SYSCALL msg=audit(` + stamp + `): arch=c000003e syscall=` + tt.syscall + ` success=no exit=-13 a0=SECRET auid=42 euid=0 pid=23 comm="private" exe="/usr/bin/tool" key="` + auditTestKey + `"`,
				`type=PATH msg=audit(` + stamp + `): item=0 name="/target" nametype=NORMAL`,
				`type=PROCTITLE msg=audit(` + stamp + `): proctitle=SECRET`,
				`type=EOE msg=audit(` + stamp + `):`,
			}
			state := &archiveState{Host: "8", Output: archiveTestOutput, Routes: map[string]archiveRoute{auditTestKey: tt.route}}
			for _, line := range lines {
				if err := state.Events.accept(line, state); err != nil {
					t.Fatal(err)
				}
			}
			state.Events.redactPendingArguments()
			deliveries, err := state.Events.finish(time.Now(), true)
			if err != nil || len(deliveries) != 1 {
				t.Fatalf("expected one projected archive event: %v (%v)", deliveries, err)
			}
			archived := deliveries[0].document.Message
			params := map[string]any{"key": auditTestKey, "from": "2026-11-27T00:00:00Z", "to": "2026-11-27T00:15:00Z"}
			if tt.route.ExecWatch {
				params["exec_watch"] = true
			} else {
				params["syscall_projection"] = true
			}
			req, err := parseAuditRequest(protocol.Job{Type: protocol.TaskTypeCustom, Action: actionLinuxAuditSearch, Params: params})
			if err != nil {
				t.Fatal(err)
			}
			host := linuxAuditHost{
				runWithInput: func(context.Context, io.Reader, string, ...string) (auditCommandResult, error) {
					return auditCommandResult{stdout: strings.Join(lines, "\n") + "\n"}, nil
				},
				logSnapshot: func(context.Context, bool) (auditLogSnapshot, error) {
					return auditLogSnapshot{logs: map[int]auditLogFile{0: {id: auditFileID{1, 1}, size: 50}}}, nil
				},
			}
			result, err := host.execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			local, ok := result["output"].(string)
			if !ok || strings.TrimSpace(local) != archived || strings.Contains(archived, "SECRET") || strings.Contains(archived, "private") ||
				!strings.Contains(archived, "exit=-13") || !strings.Contains(archived, "euid=0") || !strings.Contains(archived, `name="/target"`) {
				t.Fatalf("inconsistent or unsafe projection: local=%q archive=%q", local, archived)
			}
		})
	}
}

func TestCommandAuditRejectsAmbiguousSyscall(t *testing.T) {
	const syscall = `type=SYSCALL msg=audit(1795737600.001:7): arch=c000003e syscall=59 success=yes auid=1001 euid=0 pid=23 key="` + auditTestKey + `"`
	for _, raw := range []string{
		syscall + "\n" + syscall,
		strings.Replace(syscall, "euid=0", `euid=0 euid=1001 comm="private"`, 1),
	} {
		if events, err := projectCommandAudit(raw, auditTestKey, ""); err == nil || events != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("ambiguous command event was not rejected safely: %+v, %v", events, err)
		}
	}
}

func TestFileAuditOutputExcludesOverlappingExecEvents(t *testing.T) {
	const file = `type=SYSCALL msg=audit(1795737600.001:7): arch=c000003e syscall=257` + "\n"
	const mixed = `node=other type=PATH msg=audit(1795737600.001:7): name="/secret"` + "\n" +
		`node=other type=EXECVE msg=audit(1795737600.001:7): argc=2 a1="secret"` + "\n" +
		`node=other type=SYSCALL msg=audit(1795737600.001:7): arch=40000003 syscall=11` + "\n" +
		file + `type=PROCTITLE msg=audit(1795737600.001:7): proctitle=736563726574` + "\n"
	if got := fileAuditOutput(mixed, auditTestKey, false, false); got != file {
		t.Fatalf("unexpected file output after excluding an overlapping exec event: %q", got)
	}
}
