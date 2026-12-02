//go:build linux

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	if parsed, err := parseArchiveRequest(req, now); err != nil || parsed.routes[auditTestKey] != archiveTestStream {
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
	spool, inputs := filepath.Join(base, "private"), filepath.Join(base, "inputs")
	for _, path := range []string{spool, inputs} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	logFile := filepath.Join(base, "audit.log")
	if err := os.WriteFile(logFile, []byte("prior unfinished line"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(inputs, auditArchiveInput)
	if err := os.WriteFile(legacy, []byte("old unsafe input"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := func(path string, _ bool) (*os.File, error) { return os.Open(path) }
	archive := ruleAuditArchive{
		root: spool, inputs: inputs, openStore: store, openInputs: os.Open, openSource: os.Open,
		logPath: func() (string, error) { return logFile, nil },
		validateMain: func(_ context.Context, output string) error {
			if output != archiveTestOutput {
				return errors.New("wrong output")
			}
			return nil
		},
	}
	t.Cleanup(archive.closeSource)
	r := archiveRequest{host: "221", output: archiveTestOutput, routes: map[string]string{auditTestKey: archiveTestStream}, expires: time.Now().Add(time.Minute)}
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
	r.output, r.routes = "", map[string]string{}
	if err := archive.configure(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(fragment); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty desired state retained an input: %v", err)
	}
	if _, err := os.Stat(segments[0]); err != nil {
		t.Fatalf("stop deleted unacknowledged spool: %v", err)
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

func TestRuleAuditArchiveDurableOutboxAndCapacity(t *testing.T) {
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
	for name := range s.Outbox {
		if err := os.Truncate(filepath.Join(dir.Name(), name), archiveMaxSpool); err != nil {
			t.Fatal(err)
		}
		if err := checkArchiveCapacity(dir, nil); err == nil {
			t.Fatal("full spool should block further capture")
		}
		if info, err := os.Stat(filepath.Join(dir.Name(), name)); err != nil || info.Size() != archiveMaxSpool {
			t.Fatalf("backpressure discarded unacknowledged data: %v %v", info, err)
		}
	}
}
