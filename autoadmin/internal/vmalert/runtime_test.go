package vmalert

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuleValidationSocket(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VMALERT_STORE_DIR", dir)
	var online atomic.Bool
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || !online.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer health.Close()
	t.Setenv("VMALERT_READ_URL", health.URL)

	// A stand-in for the selected binary asserts the dry-run arguments and reads only the staged draft.
	binary := []byte(`#!/bin/sh
[ "$#" -eq 2 ] && [ "$1" = "-dryRun" ] || exit 2
case "$2" in -rule=*) ;; *) exit 2 ;; esac
IFS= read -r line < "${2#-rule=}" || exit 2
if [ "$line" != "groups:" ]; then
  printf 'now\tinfo\tlogger.go:1\tstartup information\nnow\tfatal\tmain.go:1\tfailed to parse %s: unexpected token\n' "${2#-rule=}" >&2
  exit 1
fi
`)
	digest := fmt.Sprintf("%x", sha256.Sum256(binary))
	if err := os.WriteFile(filepath.Join(dir, digest), binary, 0500); err != nil {
		t.Fatal(err)
	}
	if err := writeDigest(dir, "running", digest); err != nil {
		t.Fatal(err)
	}
	ipc, err := listenForValidation(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.Close()
	valid := []byte("groups:\n")
	var rejection *RuleRejection
	if err := ValidateRule(t.Context(), valid); err == nil || errors.As(err, &rejection) {
		t.Fatalf("offline evaluator: want availability error, got %v", err)
	}
	online.Store(true)
	if err := ValidateRule(t.Context(), valid); err != nil {
		t.Fatalf("valid draft did not pass through dry run: %v", err)
	}
	if err := ValidateRule(t.Context(), []byte("invalid:\n")); !errors.As(err, &rejection) {
		t.Fatalf("rejected draft: got %v", err)
	}
	if got := strings.TrimSpace(rejection.Diagnostic); got != "failed to parse 规则草稿: unexpected token" {
		t.Fatalf("expected parser diagnostic without internal logs or paths, got %q", got)
	}
	temporaryRules, err := filepath.Glob(filepath.Join(dir, ".validate-*.yaml"))
	if err != nil || len(temporaryRules) != 0 {
		t.Fatalf("validation left staged rules behind: %v (%v)", temporaryRules, err)
	}
	if err := ipc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRule(t.Context(), valid); err == nil || errors.As(err, &rejection) {
		t.Fatalf("stopped supervisor: want availability error, got %v", err)
	}
}

func TestUploadAndRequestActivationWithoutDigestConfiguration(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("requires a supported ELF test executable")
	}
	dir := t.TempDir()
	t.Setenv("VMALERT_STORE_DIR", dir)
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz, err := gzip.NewWriterLevel(&archive, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "vmalert-prod", Size: int64(len(binary)), Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	digest, err := Upload(&archive)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(binary)) {
		t.Fatalf("upload returned %q, %v", digest, err)
	}
	if _, err := readDigest(dir, "requested"); !os.IsNotExist(err) {
		t.Fatalf("upload must not request activation: %v", err)
	}
	if err := Activate("../" + filepath.Base(dir) + "/" + digest); err == nil {
		t.Fatal("activation must not accept a path even when it resolves to an uploaded binary")
	}
	if err := Activate(digest); err != nil {
		t.Fatal(err)
	}
	if requested, err := readDigest(dir, "requested"); err != nil || requested != digest {
		t.Fatalf("requested version is %q, %v", requested, err)
	}
}

func TestStoreDirDefaultsWhenNoOverrideIsProvided(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	t.Setenv("VMALERT_STORE_DIR", "")
	if dir, err := storeDir(); err != nil || dir != filepath.Join(workDir, "vmalert") {
		t.Fatalf("unexpected default store directory: %q, %v", dir, err)
	}
}

func TestRuleFeedRequiresValidDatasourceOnlyAtStartup(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("test-token"), 0600); err != nil {
		t.Fatal(err)
	}
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Header().Set(DatasourceURLHeader, r.URL.Query().Get("datasource"))
		io.WriteString(w, "groups: []\n")
	}))
	defer feed.Close()
	for _, path := range []string{"", "?datasource=file:///tmp/metrics"} {
		if _, err := refreshRules(t.Context(), dir, feed.URL+path, tokenFile, true); err == nil {
			t.Fatalf("startup accepted feed with missing or invalid datasource (%q)", path)
		}
	}
	if got, err := refreshRules(t.Context(), dir, feed.URL+"?datasource=http://prometheus:9090", tokenFile, true); err != nil || got != "http://prometheus:9090" {
		t.Fatalf("startup datasource = %q, err = %v", got, err)
	}
	if got, err := refreshRules(t.Context(), dir, feed.URL+"?datasource=http://another-prometheus:9090", tokenFile, false); err != nil || got != "" {
		t.Fatalf("rule poll must not adopt a datasource: got %q, err = %v", got, err)
	}
}

func TestOfficialVmalertSmoke(t *testing.T) {
	archive := os.Getenv("VMALERT_SMOKE_ARCHIVE")
	if archive == "" {
		t.Skip("set VMALERT_SMOKE_ARCHIVE to test the official release")
	}
	dir := t.TempDir()
	t.Setenv("VMALERT_STORE_DIR", dir)
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest, err := Upload(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "requested")); !os.IsNotExist(err) {
		t.Fatalf("upload must not activate: %v", err)
	}
	if err := Activate(digest); err != nil {
		t.Fatal(err)
	}
	var matching atomic.Bool
	matching.Store(true)
	var emptyRules atomic.Bool
	events := make(chan bool, 32)
	token := "smoke-test-only-not-a-real-credential"
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rules.yaml":
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(403)
				return
			}
			w.Header().Set("Content-Type", "application/yaml")
			w.Header().Set(DatasourceURLHeader, "http://"+r.Host)
			if emptyRules.Load() {
				io.WriteString(w, "groups: []\n")
				return
			}
			io.WriteString(w, "groups:\n- name: smoke\n  interval: 1s\n  rules:\n  - alert: Smoke\n    expr: up == 0\n    labels:\n      djadmin_rule_id: example\n    annotations:\n      djadmin_release: test-release\n")
		case "/api/v1/query":
			result := "[]"
			if matching.Load() {
				result = fmt.Sprintf(`[{"metric":{"instance":"test"},"value":[%d,"0"]}]`, time.Now().Unix())
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
		case "/events/api/v2/alerts":
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(403)
				return
			}
			var body []struct {
				EndsAt      time.Time         `json:"endsAt"`
				Labels      map[string]string `json:"labels"`
				Annotations map[string]string `json:"annotations"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 ||
				body[0].Labels["djadmin_rule_id"] != "example" || body[0].Annotations["djadmin_release"] != "test-release" {
				w.WriteHeader(400)
				return
			}
			select {
			case events <- !body[0].EndsAt.IsZero() && !body[0].EndsAt.After(time.Now()):
			default:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	t.Setenv("VMALERT_LISTEN_ADDR", address)
	t.Setenv("VMALERT_READ_URL", "http://"+address)
	t.Setenv("VMALERT_RULE_URL", backend.URL+"/rules.yaml")
	t.Setenv("VMALERT_NOTIFIER_URL", backend.URL+"/events")
	t.Setenv("VMALERT_NOTIFIER_TOKEN_FILE", tokenFile)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	done := make(chan error, 1)
	go func() { done <- Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	await := func(resolved bool) {
		t.Helper()
		for {
			select {
			case got := <-events:
				if got == resolved {
					return
				}
			case <-ctx.Done():
				t.Fatalf("did not receive vmalert event resolved=%t", resolved)
			}
		}
	}
	await(false)
	readAPI := func(path, field string) []json.RawMessage {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var payload struct {
			Status string
			Data   map[string][]json.RawMessage
		}
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil || res.StatusCode != 200 ||
			payload.Status != "success" || payload.Data[field] == nil {
			t.Fatalf("invalid %s response: %+v (%v)", path, payload, err)
		}
		return payload.Data[field]
	}
	alerts := readAPI("/api/v1/alerts", "alerts")
	var live struct {
		Annotations map[string]string
	}
	if len(alerts) != 1 || json.Unmarshal(alerts[0], &live) != nil || live.Annotations["djadmin_release"] != "test-release" {
		t.Fatalf("expected live alert with release identity: %s", alerts)
	}
	groups := readAPI("/api/v1/rules", "groups")
	var group struct {
		Rules []struct{ Annotations map[string]string }
	}
	if len(groups) != 1 || json.Unmarshal(groups[0], &group) != nil || len(group.Rules) != 1 ||
		group.Rules[0].Annotations["djadmin_release"] != "test-release" {
		t.Fatalf("expected loaded rule with release identity: %s", groups)
	}
	matching.Store(false)
	await(true)
	emptyRules.Store(true)
	for len(readAPI("/api/v1/rules", "groups")) != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("empty release not loaded")
		case <-time.After(500 * time.Millisecond):
		}
	}
	if alerts := readAPI("/api/v1/alerts", "alerts"); len(alerts) != 0 {
		t.Fatalf("expected no live alerts after loading the empty release: %s", alerts)
	}
}
