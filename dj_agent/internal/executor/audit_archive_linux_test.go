//go:build linux

package executor

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"go.yaml.in/yaml/v3"
)

const (
	archiveTestStream = "autoadmin-host-audit-prod-7d"
	archiveTestOutput = "https://es.example.test:9200"
)

func TestArchiveFilebeatServiceChecksLegacySnapshot(t *testing.T) {
	const active = "LoadState=loaded\nMainPID=19198\nActiveState=active\n"
	for _, tt := range []struct {
		name, snapshot, wantError string
		exit                      int
	}{
		{name: "legacy unset user", snapshot: active},
		{name: "explicit root", snapshot: active + "User=root\nDynamicUser=no\n"},
		{name: "non-root", snapshot: active + "User=filebeat\n", wantError: "must run as root"},
		{name: "dynamic user", snapshot: active + "DynamicUser=yes\n", wantError: "must run as root"},
		{name: "inactive", snapshot: "LoadState=loaded\nActiveState=inactive\n", wantError: "not loaded and active"},
		{name: "failed query", snapshot: active, exit: 1, wantError: "cannot inspect"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run := func(_ context.Context, tool string, args ...string) (auditCommandResult, error) {
				if tool != systemctl || !slices.Equal(args, []string{"--no-pager", "--full", "show", "filebeat.service"}) {
					t.Fatalf("unexpected command: %s %v", tool, args)
				}
				return auditCommandResult{stdout: tt.snapshot, exit: tt.exit}, nil
			}
			err := checkArchiveFilebeatService(context.Background(), run)
			if (tt.wantError == "" && err != nil) || (tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError))) {
				t.Fatalf("want error %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestRuleAuditArchiveActionContract(t *testing.T) {
	now := time.Now()
	req := protocol.Job{
		JobID: "archive", Type: protocol.TaskTypeCustom, Action: actionConfigureAuditArchive,
		Params: map[string]any{
			"host_id": "221", "output": archiveTestOutput,
			"routes":     []any{map[string]any{"key": auditTestKey, "stream": archiveTestStream}},
			"expires_at": now.Add(30 * time.Second).Format(time.RFC3339Nano),
		},
	}
	if parsed, err := parseArchiveRequest(req, now); err != nil || parsed.routes[auditTestKey].Stream != archiveTestStream {
		t.Fatalf("valid exact desired state rejected: %+v %v", parsed, err)
	}
	req.Params["routes"] = append(req.Params["routes"].([]any), req.Params["routes"].([]any)...)
	if _, err := parseArchiveRequest(req, now); err == nil {
		t.Fatal("duplicate rule key accepted")
	}
	req.Params["routes"], req.Params["output"] = []any{}, ""
	if parsed, err := parseArchiveRequest(req, now); err != nil || len(parsed.routes) != 0 {
		t.Fatalf("empty desired state rejected: %+v %v", parsed, err)
	}
	req.Params["routes"] = nil
	if _, err := parseArchiveRequest(req, now); err == nil {
		t.Fatal("missing full desired state accepted")
	}
	req.Action, req.Command = "configure_audit_archive", "/path/that/must/not/be/executed"
	result, err := New(0).Run(context.Background(), req)
	if err != nil || result.Status != protocol.StatusFailed || !strings.Contains(result.Error, "no longer supported") {
		t.Fatalf("legacy action reached executable path: %+v %v", result, err)
	}
}

func TestDirectoryArchiveDoesNotRestoreRevokedRoute(t *testing.T) {
	m := makeMockAuditHost(t)
	ctx := context.Background()
	req := testAuditRequest()
	req.directory, req.path = true, "/etc/ssh"
	if _, err := m.h.execute(ctx, req); err != nil {
		t.Fatal(err)
	}
	const fileKey = "djfedcba9876543210fedcba98"
	job := protocol.Job{Type: protocol.TaskTypeCustom, Params: map[string]any{
		"host_id": "8", "output": "http://localhost:9200", "expires_at": req.expires.UTC().Format(time.RFC3339Nano),
		"routes": []any{map[string]any{"key": req.key, "stream": archiveTestStream,
			"directory": map[string]any{"path": req.path, "permissions": req.permissions}},
			map[string]any{"key": fileKey, "stream": archiveTestStream}},
	}}
	parsed, err := parseArchiveRequest(job, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	configure := func(_ context.Context, request archiveRequest) error {
		calls++
		if request.routes[fileKey].Stream != archiveTestStream || (request.routes[req.key].Stream != "") != (calls == 1) {
			t.Fatalf("unexpected reconciled routes after call %d: %v", calls, request.routes)
		}
		return nil
	}
	if err := configureAuditArchiveRoutes(ctx, parsed, m.h, configure); err != nil || calls != 1 {
		t.Fatalf("owned live directory route was not configured: calls=%d err=%v", calls, err)
	}
	req.action, req.archiveKeys = actionLinuxAuditRevoke, map[string]bool{req.key: true}
	if _, err := m.h.execute(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := configureAuditArchiveRoutes(ctx, parsed, m.h, configure); err == nil || calls != 2 {
		t.Fatalf("stale route was not rejected while preserving the other route: calls=%d err=%v", calls, err)
	}
}

func TestArchiveDoesNotPersistArgumentRecordsOrRouteExecAsFile(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	state := &archiveState{Version: 1, Host: "8", Output: "http://localhost:9200",
		Routes: map[string]archiveRoute{auditTestKey: {Stream: archiveTestStream}}}
	const secret = "argument-secret"
	const execID = "1795737600.001:7"
	const fileID = "1795737600.002:8"
	prefix := []string{
		`type=PROCTITLE msg=audit(` + execID + `): proctitle=617267756D656E742D736563726574`,
		`type=EXECVE msg=audit(` + execID + `): argc=2 a1="` + secret + `"`,
		`type=USER_CMD msg=audit(` + execID + `): cmd="` + secret + `"`,
		`type=PATH msg=audit(` + execID + `): item=0 name="/` + secret + `"`,
	}
	for _, line := range prefix {
		if err := state.Events.accept(line, state); err != nil {
			t.Fatal(err)
		}
	}
	assertPrivate := func() {
		t.Helper()
		if err := storeArchiveState(dir, state); err != nil {
			t.Fatal(err)
		}
		disk, err := os.ReadFile(filepath.Join(dir.Name(), archiveStateName))
		if err != nil || bytes.Contains(disk, []byte(secret)) || bytes.Contains(disk, []byte("617267756D656E74")) {
			t.Fatalf("argument data persisted before or after grouping: %v", err)
		}
	}
	assertPrivate()
	state, err = loadArchiveState(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`type=SYSCALL msg=audit(` + execID + `): arch=c000003e syscall=59 key="` + auditTestKey + `"`,
		`type=EOE msg=audit(` + execID + `):`,
		`type=SYSCALL msg=audit(` + fileID + `): arch=c000003e syscall=257 key="` + auditTestKey + `"`,
		`type=PATH msg=audit(` + fileID + `): item=0 name="/etc/watched"`,
		`type=PROCTITLE msg=audit(` + fileID + `): proctitle=617267756D656E742D736563726574`,
		`type=EOE msg=audit(` + fileID + `):`,
	} {
		if err := state.Events.accept(line, state); err != nil {
			t.Fatal(err)
		}
	}
	deliveries, err := state.Events.finish(time.Now(), false)
	if err != nil || len(deliveries) != 1 || deliveries[0].document.Event != fileID ||
		!strings.Contains(deliveries[0].document.Message, `name="/etc/watched"`) ||
		strings.Contains(deliveries[0].document.Message, "PROCTITLE") {
		t.Fatalf("raw route accepted exec or lost ordinary file event: %+v, %v", deliveries, err)
	}
	if err := state.stage(deliveries); err != nil {
		t.Fatal(err)
	}
	for _, batch := range state.Outbox {
		if bytes.Contains(batch, []byte(secret)) || bytes.Contains(batch, []byte("617267756D656E74")) {
			t.Fatal("argument data survived in staged NDJSON")
		}
	}
	assertPrivate()
}

func TestCommandArchivePersistsOnlyProjectionAcrossCheckpoint(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	const fileKey = "djfedcba9876543210fedcba98"
	const commandStream = "logs-host-audit-prod--root-exec-7"
	const event = "1795737600.001:7"
	state := &archiveState{Version: 1, Host: "8", Output: "http://localhost:9200", Routes: map[string]archiveRoute{
		fileKey: {Stream: archiveTestStream},
	}}
	read := func(lines ...string) {
		t.Helper()
		for _, line := range lines {
			if err := state.Events.accept(line, state); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkpoint := func() {
		t.Helper()
		if err := storeArchiveState(dir, state); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir.Name(), archiveStateName))
		if err != nil || bytes.Contains(raw, []byte("private-arg")) || bytes.Contains(raw, []byte("70726976617465")) {
			t.Fatalf("unclassified or raw command data reached checkpoint: %v", err)
		}
		state, err = loadArchiveState(dir)
		if err != nil {
			t.Fatal(err)
		}
	}
	read(`type=PATH msg=audit(` + event + `): item=0 name="/private-arg"`)
	checkpoint()
	state.Routes[auditTestKey] = archiveRoute{Stream: commandStream, Command: true}
	read(`type=SYSCALL msg=audit(` + event + `): arch=c000003e syscall=59 success=yes auid=1001 euid=0 pid=23 comm="private-arg" exe="/usr/bin/tool" key="` + auditTestKey + `"`)
	checkpoint()
	read(
		`type=EXECVE msg=audit(`+event+`): argc=2 a1="private-arg"`,
		`type=PROCTITLE msg=audit(`+event+`): proctitle=707269766174652d617267`,
		`type=EOE msg=audit(`+event+`):`,
		`type=SYSCALL msg=audit(1795737600.002:8): arch=c000003e syscall=257 key="`+fileKey+`"`,
		`type=PATH msg=audit(1795737600.002:8): item=0 name="/etc/watched"`,
		`type=EOE msg=audit(1795737600.002:8):`,
	)
	deliveries, err := state.Events.finish(time.Now(), false)
	if err != nil || len(deliveries) != 2 {
		t.Fatalf("command projection or file event lost: %+v, %v", deliveries, err)
	}
	if err := state.stage(deliveries); err != nil {
		t.Fatal(err)
	}
	commandDestination := archiveDestination(state.Host, state.Output, commandStream)
	fileDestination := archiveDestination(state.Host, state.Output, archiveTestStream)
	var command, file bool
	for name, payload := range state.Outbox {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(payload, &doc); err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(name, commandDestination):
			command = doc["message"] == nil && bytes.Contains(doc["command_event"], []byte(`"exe":"/usr/bin/tool"`)) &&
				bytes.Contains(doc["command_event"], []byte(`"euid":0`)) &&
				!bytes.Contains(payload, []byte("private-arg"))
		case strings.HasPrefix(name, fileDestination):
			file = doc["command_event"] == nil && bytes.Contains(doc["message"], []byte(`/etc/watched`))
		}
	}
	if !command || !file {
		t.Fatal("command and raw archive document profiles did not stay separated")
	}
	if text := renderAuditArchiveInputs(dir.Name(), state); !strings.Contains(text, commandStream) ||
		strings.Contains(text, commandStream+"-parse") || strings.Contains(text, commandStream+"-command-parse") ||
		!strings.Contains(text, archiveTestStream+"-parse") {
		t.Fatalf("wrong archive ingest profiles: %s", text)
	}
}

func TestRuleAuditArchiveInterleavedAndBoundedCompletion(t *testing.T) {
	var s archiveState
	s.Host, s.Output = "221", archiveTestOutput
	s.Routes = map[string]archiveRoute{auditTestKey: {Stream: archiveTestStream}}
	const id = "1796203743.403:370522304"
	syscall := `node=local type=SYSCALL msg=audit(` + id + `): key="` + auditTestKey + `"` + "\x1dARCH=x86_64"
	path := `node=local type=PATH msg=audit(` + id + `): name="/this/event"`
	eoe := `node=local type=EOE msg=audit(` + id + `):`
	first := []string{
		path,
		`node=remote type=PATH msg=audit(` + id + `): name="/wrong/node"`,
		`node=local type=SYSCALL msg=audit(1796203743.404:2): key="` + auditTestKey + `0"`,
		`node=local type=PATH msg=audit(1796203743.404:2): key="` + auditTestKey + `"`,
		syscall,
		`type=SYSCALL msg=audit(1796203743.405:3): key=(null)` + "\x1d" + `key="` + auditTestKey + `"`,
	}
	now := time.Now()
	s.Events.LastRead = now.UnixMilli()
	for _, line := range first {
		if err := s.Events.accept(line, &s); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Events.finish(now.Add(time.Second), true); err != nil || len(got) != 0 {
		t.Fatalf("read batch or early EOF was treated as complete: %+v %v", got, err)
	}
	if err := s.Events.accept(eoe, &s); err != nil {
		t.Fatal(err)
	}
	got, err := s.Events.finish(now.Add(time.Second), true)
	if err != nil || len(got) != 1 {
		t.Fatalf("EOE did not flush exactly one event: %+v %v", got, err)
	}
	doc := got[0].document
	if doc.Event != id || doc.Host != "221" || doc.Key != auditTestKey || doc.Message != strings.Join([]string{path, syscall, eoe}, "\n") {
		t.Fatalf("incorrect grouping or archive metadata: %+v", doc)
	}
	if err := s.Events.accept(syscall, &s); err != nil || s.Events.Late != 1 {
		t.Fatalf("late SYSCALL reopened a completed event: %v", err)
	}
	second := `type=SYSCALL msg=audit(1796203743.406:4): key="` + auditTestKey + `"`
	if err := s.Events.accept(second, &s); err != nil {
		t.Fatal(err)
	}
	got, err = s.Events.finish(now.Add(archiveEventTimeout), true)
	if err != nil || len(got) != 1 || got[0].document.Message != second {
		t.Fatalf("quiet-window completion without EOE failed: %+v %v", got, err)
	}
}

func TestRuleAuditArchiveCutoverResumeAndFullDesiredState(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	spool, inputs, business := filepath.Join(base, "private"), filepath.Join(base, "audits.d"), filepath.Join(base, "inputs.d")
	for _, path := range []string{spool, business} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	logFile := filepath.Join(base, "audit.log")
	if err := os.WriteFile(logFile, []byte("prior unfinished line"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(business, auditArchiveInput)
	if err := os.WriteFile(legacy, []byte("old unsafe input"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := func(path string, _ bool) (*os.File, error) { return os.Open(path) }
	archive := ruleAuditArchive{
		root: spool, inputs: inputs, businessInputs: business, openStore: store, openInputs: os.Open, openSource: os.Open,
		logPath: func() (string, error) { return logFile, nil },
		validateMain: func(_ context.Context, output string) error {
			if output != archiveTestOutput {
				return errors.New("wrong output")
			}
			return nil
		},
	}
	t.Cleanup(archive.closeSource)
	r := archiveRequest{host: "221", output: archiveTestOutput, routes: map[string]archiveRoute{auditTestKey: {Stream: archiveTestStream}}, expires: time.Now().Add(time.Minute)}
	if err := archive.configure(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy raw input still present: %v", err)
	}
	fragment := filepath.Join(inputs, ruleAuditArchiveInput)
	raw, err := os.ReadFile(fragment)
	if err != nil {
		t.Fatal(err)
	}
	var rendered []struct {
		Paths    []string `yaml:"paths"`
		Index    string   `yaml:"index"`
		Pipeline string   `yaml:"pipeline"`
		Parsers  []struct {
			NDJSON struct {
				Target    string `yaml:"target"`
				Overwrite bool   `yaml:"overwrite_keys"`
			} `yaml:"ndjson"`
		} `yaml:"parsers"`
	}
	if err := yaml.Unmarshal(raw, &rendered); err != nil || len(rendered) != 1 || len(rendered[0].Paths) != 1 ||
		filepath.Dir(rendered[0].Paths[0]) != spool || rendered[0].Index != archiveTestStream ||
		rendered[0].Pipeline != archiveTestStream+"-parse" || len(rendered[0].Parsers) != 1 ||
		rendered[0].Parsers[0].NDJSON.Target != "" || !rendered[0].Parsers[0].NDJSON.Overwrite {
		t.Fatalf("Filebeat did not get a dedicated NDJSON input: %s (%v)", raw, err)
	}
	id := fmt.Sprintf("%d.999:12", time.Now().Unix()+1)
	syscall := fmt.Sprintf("type=SYSCALL msg=audit(%s): key=\"%s\"", id, auditTestKey)
	path := fmt.Sprintf("type=PATH msg=audit(%s): name=\"/test\"", id)
	eoe := fmt.Sprintf("type=EOE msg=audit(%s):", id)
	appendArchiveTestLog(t, logFile, "\n"+syscall+"\n"+path[:20])
	if err := archive.tick(ctx); err != nil {
		t.Fatal(err)
	}
	archive.closeSource() // Simulate process restart with a partial raw line.
	archive.verifiedOutput = ""
	if err := archive.configure(ctx, r); err != nil {
		t.Fatal(err)
	}
	appendArchiveTestLog(t, logFile, path[20:]+"\n"+eoe+"\n")
	if err := archive.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := archive.tick(ctx); err != nil {
		t.Fatal(err)
	}
	segments, err := filepath.Glob(filepath.Join(spool, "*.ndjson"))
	if err != nil || len(segments) != 1 {
		t.Fatalf("resume or idempotent retry did not retain exactly one segment: %v %v", segments, err)
	}
	docRaw, err := os.ReadFile(segments[0])
	var doc archiveDocument
	if err != nil || json.Unmarshal(docRaw, &doc) != nil || doc.Message != strings.Join([]string{syscall, path, eoe}, "\n") {
		t.Fatalf("incomplete or duplicated capture: %q %v", docRaw, err)
	}
	r.output, r.routes = "", map[string]archiveRoute{}
	if err := archive.configure(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(fragment); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty desired state retained an input: %v", err)
	}
	if _, err := os.Stat(segments[0]); err != nil {
		t.Fatalf("stop deleted unacknowledged spool: %v", err)
	}
	stale := filepath.Join(spool, archiveDestination("221", archiveTestOutput, archiveTestStream)+"-"+strings.Repeat("Z", 26)+".ndjson")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(stale, archiveMaxSpool); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	archive.nextRotation = past
	if err := archive.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scheduled rotation did not remove the oldest segment while capture was stopped: %v", err)
	}
	if _, err := os.Stat(segments[0]); err != nil {
		t.Fatalf("scheduled rotation removed a newer segment unnecessarily: %v", err)
	}
	if err := os.Remove(inputs); err != nil {
		t.Fatal(err)
	}
	if err := archive.configure(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inputs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled archive must not create the input directory: %v", err)
	}
	r.output, r.routes = archiveTestOutput, map[string]archiveRoute{auditTestKey: {Stream: archiveTestStream}}
	oldRuleInput := filepath.Join(business, ruleAuditArchiveInput)
	if err := os.WriteFile(oldRuleInput, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := archive.configure(ctx, r); err == nil || !strings.Contains(err.Error(), "remove the old Linux rule audit fragment") {
		t.Fatalf("must not start duplicate collection while the old fragment exists: %v", err)
	}
	if _, err := os.Lstat(fragment); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("duplicate input was created: %v", err)
	}
	if err := os.Remove(oldRuleInput); err != nil {
		t.Fatal(err)
	}
	if err := archive.configure(ctx, r); err != nil {
		t.Fatalf("enable archive with no input directory: %v", err)
	}
	if got, err := os.ReadFile(fragment); err != nil || string(got) != string(raw) {
		t.Fatalf("archive did not create its input fragment: %v", err)
	}
}

func TestRuleAuditArchiveRevokeCleansOnlyRuleKeys(t *testing.T) {
	const oldKey = "dj111111111111111111111111"
	const otherKey = "dj222222222222222222222222"
	ctx := context.Background()
	spool, inputs := t.TempDir(), t.TempDir()
	a := ruleAuditArchive{root: spool, inputs: inputs, businessInputs: t.TempDir(), openInputs: os.Open,
		openStore: func(path string, _ bool) (*os.File, error) { return os.Open(path) }}
	dir, err := os.Open(spool)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	destination := archiveDestination("221", archiveTestOutput, archiveTestStream)
	mixed := destination + "-" + strings.Repeat("A", 26) + ".ndjson"
	old := destination + "-" + strings.Repeat("B", 26) + ".ndjson"
	pending := destination + "-" + strings.Repeat("C", 26) + ".ndjson"
	record := func(key string) []byte { return []byte(`{"audit_archive_key":"` + key + `"}` + "\n") }
	mixedRaw := append(record(auditTestKey), record(otherKey)...)
	for name, raw := range map[string][]byte{mixed: mixedRaw, old: record(oldKey)} {
		if err := archiveAtomicWrite(dir, name, raw, true); err != nil {
			t.Fatal(err)
		}
	}
	state := &archiveState{Version: 1, Host: "221", Output: archiveTestOutput,
		Routes: map[string]archiveRoute{auditTestKey: {Stream: archiveTestStream}, otherKey: {Stream: archiveTestStream}},
		Events: archiveAssembler{Pending: 2, Groups: map[string]*archiveGroup{
			"revoked": {Key: auditTestKey, Size: 1, Syscall: true}, "kept": {Key: otherKey, Size: 1, Syscall: true},
		}},
		Outbox: map[string][]byte{mixed: mixedRaw, pending: record(oldKey)},
	}
	if err := storeArchiveState(dir, state); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.revoke(ctx, map[string]bool{auditTestKey: true, oldKey: true}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := loadArchiveState(dir)
	if err != nil || len(got.Routes) != 1 || got.Routes[otherKey].Stream != archiveTestStream ||
		got.Events.Pending != 1 || got.Events.Groups["kept"] == nil || len(got.Outbox) != 1 {
		t.Fatalf("unexpected checkpoint after revocation: %+v, %v", got, err)
	}
	if err := flushArchiveOutbox(dir, got); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(spool, "*.ndjson"))
	if err != nil || len(files) != 1 || files[0] == filepath.Join(spool, mixed) {
		t.Fatalf("expected one replacement segment: %v, %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil || string(raw) != string(record(otherKey)) {
		t.Fatalf("unexpected archived records: %q, %v", raw, err)
	}
}

func appendArchiveTestLog(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestRuleAuditArchiveDurableOutbox(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	destination := archiveDestination("221", archiveTestOutput, archiveTestStream)
	s := archiveState{Version: 1, Host: "221", Output: archiveTestOutput}
	if err := s.stage([]archiveDelivery{{destination, archiveDocument{Message: "test"}}}); err != nil {
		t.Fatal(err)
	}
	if err := storeArchiveState(dir, &s); err != nil {
		t.Fatal(err)
	}
	for name, raw := range s.Outbox {
		if err := archiveAtomicWrite(dir, name, raw, true); err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := loadArchiveState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := flushArchiveOutbox(dir, reloaded); err != nil {
		t.Fatalf("partial publication replay was not idempotent: %v", err)
	}
}

func TestRuleAuditArchiveRotatesOldestWithoutTouchingOutboxOrCheckpoint(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	destination := archiveDestination("221", archiveTestOutput, archiveTestStream)
	old := destination + "-" + strings.Repeat("Z", 26) + ".ndjson"
	newer := destination + "-" + strings.Repeat("A", 26) + ".ndjson"
	pending := destination + "-" + strings.Repeat("B", 26) + ".ndjson"
	outbox := map[string][]byte{pending: []byte("{}\n")}
	for name, size := range map[string]int64{old: 1, newer: archiveMaxSpool - 3} {
		if err := os.WriteFile(filepath.Join(dir.Name(), name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(filepath.Join(dir.Name(), name), size); err != nil {
			t.Fatal(err)
		}
	}
	previous := time.Now().Add(-time.Hour)
	for _, name := range []string{old, pending} {
		if name == pending {
			if err := archiveAtomicWrite(dir, name, outbox[name], true); err != nil {
				t.Fatal(err)
			}
			previous = previous.Add(-time.Hour)
		}
		if err := os.Chtimes(filepath.Join(dir.Name(), name), previous, previous); err != nil {
			t.Fatal(err)
		}
	}
	state := &archiveState{Version: 1, Host: "221", Outbox: outbox}
	if err := storeArchiveState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := rotateArchiveSegments(dir, state.Outbox); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir.Name(), old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldest published segment was not rotated: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir.Name(), newer)); err != nil || info.Size() != archiveMaxSpool-3 {
		t.Fatalf("newer segment was not kept intact: %v, %v", info, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir.Name(), pending)); err != nil || string(raw) != string(outbox[pending]) {
		t.Fatalf("in-flight segment was modified: %q, %v", raw, err)
	}
	if reloaded, err := loadArchiveState(dir); err != nil || len(reloaded.Outbox) != 1 {
		t.Fatalf("checkpoint was modified: %+v, %v", reloaded, err)
	}
}

func TestRuleAuditArchiveRotatesAtSegmentCountLimit(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	destination := archiveDestination("221", archiveTestOutput, archiveTestStream)
	encoding := base32.StdEncoding.WithPadding(base32.NoPadding)
	for i := 0; i < archiveMaxFiles; i++ {
		var id [16]byte
		binary.BigEndian.PutUint64(id[:], uint64(i))
		if err := os.WriteFile(filepath.Join(dir.Name(), destination+"-"+encoding.EncodeToString(id[:])+".ndjson"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state := &archiveState{Version: 1, Host: "221", Outbox: map[string][]byte{
		destination + "-" + strings.Repeat("Z", 26) + ".ndjson": []byte("{}\n"),
	}}
	if err := flushArchiveOutbox(dir, state); err != nil {
		t.Fatal(err)
	}
	entries, err := filepath.Glob(filepath.Join(dir.Name(), "*.ndjson"))
	if err != nil || len(entries) != archiveMaxFiles {
		t.Fatalf("published segment count = %d, want %d: %v", len(entries), archiveMaxFiles, err)
	}
}
