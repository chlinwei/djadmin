//go:build linux

package executor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func TestFilebeatConfigValidationReportsSilentFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "filebeat"), []byte("#!/bin/sh\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := validateFilebeatConfig(t.Context(), filepath.Join(dir, "filebeat.yml"))
	if err == nil || !strings.Contains(err.Error(), "exit status 7") || !strings.Contains(err.Error(), "no command output") {
		t.Fatalf("silent config validation failure must retain the exit cause: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := validateFilebeatConfig(ctx, filepath.Join(dir, "filebeat.yml")); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted config validation must retain the context error: %v", err)
	}
}

func TestSSHLoginRequestRejectionsIdentifyTheField(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct{ field, value, want string }{
		{"expires_at", now.Add(-time.Minute).Format(time.RFC3339), "deadline rejected"},
		{"expires_at", now.Add(2 * time.Minute).Format(time.RFC3339), "deadline rejected"},
		{"expires_at", "invalid", "expiry format"},
		{"stream", "wrong-index", "data stream name"},
		{"output", "not-a-url", "Elasticsearch URL"},
	} {
		t.Run(tt.field+"="+tt.want+"/"+tt.value, func(t *testing.T) {
			params := map[string]any{"host_id": "778", "stream": "logs-ssh-login-t3",
				"output": "http://127.0.0.1:9200", "expires_at": now.Add(45 * time.Second).Format(time.RFC3339)}
			params[tt.field] = tt.value
			result := configureSSHLoginArchive(t.Context(), protocol.Job{Type: protocol.TaskTypeCustom, Params: params})
			if result.Status != protocol.StatusFailed || !strings.Contains(result.Error, tt.want) {
				t.Fatalf("expected %q before touching Filebeat, got %+v", tt.want, result)
			}
		})
	}
}

func TestSSHLoginPreflightRejectsDifferentOutputBeforeConfiguring(t *testing.T) {
	const matching = "http://127.0.0.1:9200"
	main := []byte(renderFilebeatMainConfig(matching, "", "", "none"))
	if err := checkArchiveFilebeatSettings(main, matching); err != nil {
		t.Fatal(err)
	}
	if err := checkArchiveFilebeatSettings(main, "http://127.0.0.2:9200"); err == nil {
		t.Fatal("module must not use a different Elasticsearch output")
	}
}

func TestSSHLoginModuleLoaderPreservesInputsAndRejectsOtherLoaders(t *testing.T) {
	const main = "filebeat.config.inputs:\n  path: /etc/filebeat/inputs.d/*.yml\n"
	updated, err := withSSHLoginModuleLoader([]byte(main))
	if err != nil || !bytes.HasPrefix(updated, []byte(main)) || !bytes.Contains(updated, []byte(sshLoginModuleDir+"/*.yml")) {
		t.Fatalf("module loader merge failed: %s, %v", updated, err)
	}
	again, err := withSSHLoginModuleLoader(updated)
	if err != nil || !bytes.Equal(again, updated) {
		t.Fatalf("module loader merge must be idempotent: %v", err)
	}
	if _, err := withSSHLoginModuleLoader([]byte(main + "filebeat.config.modules:\n  path: /other/*.yml\n")); err == nil {
		t.Fatal("existing module loader must not be overwritten")
	}
}

func TestSSHLoginModulePathsUseExistingOverlapCheck(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth.log")
	if err := os.WriteFile(auth, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	module := sshLoginConflictInput(dir)
	module.Content = strings.NewReplacer("/var/log/auth.log", auth, "/var/log/secure", filepath.Join(dir, "secure")).Replace(module.Content)
	if _, err := checkFilebeatPaths(t.Context(), []filebeatConfigFile{module}); err != nil {
		t.Fatalf("one missing distro log should not prevent collection: %v", err)
	}
	ordinary := filebeatConfigFile{Path: filepath.Join(dir, "business.yml"),
		Content: "- type: filestream\n  id: business\n  paths: [" + yamlQuote(filepath.Join(dir, "*.log")) + "]\n"}
	if _, err := checkFilebeatPaths(t.Context(), []filebeatConfigFile{ordinary, module}); err == nil || !strings.Contains(err.Error(), "log file overlap") {
		t.Fatalf("duplicate collection must be rejected, got %v", err)
	}
}

func TestSSHLoginOfficialModuleEmitsConfiguredIndexAndPipeline(t *testing.T) {
	binary := os.Getenv("DJ_AGENT_TEST_FILEBEAT")
	if binary == "" {
		t.Skip("set DJ_AGENT_TEST_FILEBEAT to the official Filebeat 8.13.0 binary")
	}
	root := t.TempDir()
	logPath := filepath.Join(root, "auth.log")
	if err := os.WriteFile(logPath, []byte("Dec  3 12:00:00 node sshd[245]: Failed password for alice from 192.0.2.1 port 1234 ssh2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"main.yml": "filebeat.config.modules:\n  path: " + root + "/modules.d/*.yml\n  reload.enabled: true\n  reload.period: 1s\noutput.console:\n  pretty: false\nqueue.mem.flush.timeout: 1s\n",
		"modules.d/auth.yml": strings.ReplaceAll(renderSSHLoginModule("221", "logs-ssh-login-t4"),
			"'/var/log/auth.log', '/var/log/secure'", yamlQuote(logPath)),
	}
	if err := os.Mkdir(filepath.Join(root, "modules.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range files {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-e", "--path.home", filepath.Dir(binary), "--path.data", filepath.Join(root, "data"), "-c", filepath.Join(root, "main.yml"))
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if err != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Filebeat failed to run official module: %v, %s", err, stderr.String())
	}
	for _, field := range []string{`"raw_index":"logs-ssh-login-t4"`, `"pipeline":"filebeat-8.13.0-system-auth-pipeline"`,
		`"djadmin_ssh_host_id":"221"`, `"dataset":"system.auth"`, "Failed password for alice"} {
		if !strings.Contains(out.String(), field) {
			t.Fatalf("missing %s from official module event: %s; %s", field, out.String(), stderr.String())
		}
	}
}
