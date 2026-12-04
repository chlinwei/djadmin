//go:build linux

package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"go.yaml.in/yaml/v3"
)

var sshLoginStreamName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*-ssh-login-t[1-9][0-9]*$`)

func renderSSHLoginModule(host, stream string) string {
	return fmt.Sprintf(`- module: system
  syslog:
    enabled: false
  auth:
    enabled: true
    var.paths: ['/var/log/auth.log', '/var/log/secure']
    var.tags: [preserve_original_event]
    input:
      index: %s
      fields_under_root: true
      fields:
        djadmin_ssh_host_id: %s
`, yamlQuote(stream), yamlQuote(host))
}

func hasConfiguredSSHLoginArchive() (bool, error) {
	dir, err := openAuditDirectory(sshLoginModuleDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = readArchiveTrusted(dir, sshLoginArchiveInput, maxFilebeatConfigBytes, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func configureSSHLoginArchive(ctx context.Context, job protocol.Job) protocol.JobResult {
	started := time.Now()
	host, hostOK := job.Params["host_id"].(string)
	output, outputOK := job.Params["output"].(string)
	stream, streamOK := job.Params["stream"].(string)
	exp, expOK := job.Params["expires_at"].(string)
	expires, parseErr := time.Parse(time.RFC3339Nano, exp)
	if job.Type != protocol.TaskTypeCustom || job.Command != "" || len(job.Args) != 0 ||
		job.WorkDir != "" || len(job.Env) != 0 || len(job.Params) != 4 || !hostOK || !outputOK || !streamOK || !expOK {
		return failedJobResult(job, started, errors.New("invalid SSH login module request type or parameter fields"))
	}
	if !auditArchiveHost.MatchString(host) {
		return failedJobResult(job, started, errors.New("invalid SSH login module host_id"))
	}
	if stream != "" && (len(stream) > 200 || !sshLoginStreamName.MatchString(stream)) {
		return failedJobResult(job, started, errors.New("invalid SSH login module data stream name"))
	}
	if stream != "" && !validArchiveOutput(output) {
		return failedJobResult(job, started, errors.New("invalid SSH login module Elasticsearch URL"))
	}
	if parseErr != nil || !archiveExpiryFormat.MatchString(exp) {
		return failedJobResult(job, started, errors.New("invalid SSH login module expiry format"))
	}
	if remaining := expires.Sub(started); remaining <= 0 || remaining > auditMaxFuture {
		return failedJobResult(job, started, fmt.Errorf("SSH login module deadline rejected (remaining %s, expected 0–60s); check API and Agent clock synchronization and dispatch delay", remaining.Round(time.Second)))
	}
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	if err := configureSSHLoginModule(ctx, host, stream, output); err != nil {
		return failedJobResult(job, started, err)
	}
	finished := time.Now()
	return protocol.JobResult{JobID: job.JobID, Type: job.Type, Action: job.Action, Status: protocol.StatusSuccess,
		StartedAt: started, FinishedAt: finished, CostMS: finished.Sub(started).Milliseconds(),
		Data: map[string]any{"ssh_login_configured": true, "version": 2}}
}

func configureSSHLoginModule(ctx context.Context, host, stream, output string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stream == "" {
		dir, err := openAuditDirectory(sshLoginModuleDir)
		if err == nil {
			err = removeArchiveInput(dir, sshLoginArchiveInput)
			dir.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		// Stop also removes a pre-upgrade input; the new Agent never reads its spool.
		return removeLegacySSHLoginInput()
	}
	parent, err := openAuditDirectory(filepath.Dir(filebeatMainConfigPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("缺少平台使用的 Filebeat 配置 %s；请在「日志管理 → 日志采集」纳管 Filebeat 后重试: %w", filebeatMainConfigPath, err)
		}
		return err
	}
	defer parent.Close()
	mainName := filepath.Base(filebeatMainConfigPath)
	main, err := readArchiveTrusted(parent, mainName, maxFilebeatConfigBytes, false)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("缺少平台使用的 Filebeat 配置 %s；请在「日志管理 → 日志采集」纳管 Filebeat 后重试: %w", filebeatMainConfigPath, err)
	}
	if err != nil {
		return fmt.Errorf("read Filebeat main configuration: %w", err)
	}
	if err := checkArchiveFilebeatSettings(main, output); err != nil {
		return err
	}
	if err := checkArchiveFilebeatService(ctx, runAuditCommand); err != nil {
		return err
	}
	version, err := exec.CommandContext(ctx, filebeatExecutable(), "version").Output()
	if err != nil || !strings.HasPrefix(string(version), "filebeat version 8.13.0 ") {
		return errors.New("SSH login module requires Filebeat 8.13.0 on the managed host")
	}
	found := false
	for _, path := range []string{"/var/log/auth.log", "/var/log/secure"} {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect SSH authentication log %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("SSH authentication log is not a regular file: %s", path)
		}
		found = true
	}
	if !found {
		return errors.New("SSH login module requires /var/log/auth.log or /var/log/secure")
	}
	inputs, err := openAuditDirectory(filebeatInputsDir)
	if err == nil {
		defer inputs.Close()
		if _, err := readArchiveTrusted(inputs, sshLoginArchiveInput, maxFilebeatConfigBytes, false); err == nil {
			return errors.New("stop existing SSH login capture before enabling the official Filebeat module")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := checkArchiveInputConflicts(ctx, inputs, sshLoginConflictInput(filebeatInputsDir), archiveRoot, func(string) bool { return false }); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	nextMain, err := withSSHLoginModuleLoader(main)
	if err != nil {
		return err
	}
	if err := archiveMkdir(parent, filepath.Base(sshLoginModuleDir), 0o755); err != nil {
		return err
	}
	module, err := openAuditDirectory(sshLoginModuleDir)
	if err != nil {
		return err
	}
	defer module.Close()
	oldModule, err := readArchiveTrusted(module, sshLoginArchiveInput, maxFilebeatConfigBytes, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	content := []byte(renderSSHLoginModule(host, stream))
	if err := archiveAtomicWrite(module, sshLoginArchiveInput, content, false); err != nil {
		return err
	}
	if bytes.Equal(main, nextMain) {
		return nil
	}
	restoreModule := func() error {
		if oldModule == nil {
			return removeArchiveInput(module, sshLoginArchiveInput)
		}
		return archiveAtomicWrite(module, sshLoginArchiveInput, oldModule, false)
	}
	if err := archiveAtomicWrite(parent, mainName, nextMain, false); err != nil {
		return errors.Join(err, restoreModule())
	}
	rollback := func() error {
		return errors.Join(restoreModule(), archiveAtomicWrite(parent, mainName, main, false))
	}
	// Validate the configuration that will actually be restarted, not the old
	// configuration as well: Filebeat startup probes can consume most of the job budget.
	if err := validateFilebeatConfig(ctx, filebeatMainConfigPath); err != nil {
		return errors.Join(fmt.Errorf("Filebeat module configuration failed validation: %w", err), rollback())
	}
	if err := exec.CommandContext(ctx, "systemctl", "restart", "filebeat.service").Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		restoreErr := rollback()
		recoverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		recoverErr := exec.CommandContext(recoverCtx, "systemctl", "restart", "filebeat.service").Run()
		return errors.Join(fmt.Errorf("restart Filebeat for module loader: %w", err), restoreErr, recoverErr)
	}
	return nil
}

func checkArchiveFilebeatSettings(config []byte, output string) error {
	var main struct {
		Inputs struct {
			Enabled bool   `yaml:"enabled"`
			Path    string `yaml:"path"`
			Reload  bool   `yaml:"reload.enabled"`
		} `yaml:"filebeat.config.inputs"`
		Output struct {
			Hosts []string `yaml:"hosts"`
		} `yaml:"output.elasticsearch"`
	}
	if err := yaml.Unmarshal(config, &main); err != nil {
		return errors.New("Filebeat main configuration is not valid YAML or has invalid settings types")
	}
	if !main.Inputs.Enabled || !main.Inputs.Reload ||
		main.Inputs.Path != filebeatInputsDir+"/*.yml" || len(main.Output.Hosts) != 1 || main.Output.Hosts[0] != output {
		return errors.New("Filebeat input reload is disabled or its Elasticsearch output differs")
	}
	return nil
}

func withSSHLoginModuleLoader(main []byte) ([]byte, error) {
	var config map[string]any
	if err := yaml.Unmarshal(main, &config); err != nil {
		return nil, err
	}
	for key := range config {
		if key == "filebeat" || key == "filebeat.config" || strings.HasPrefix(key, "filebeat.modules") ||
			strings.HasPrefix(key, "filebeat.config.modules.") {
			return nil, errors.New("existing Filebeat module configuration is unmanaged")
		}
	}
	if config["filebeat.config.modules"] != nil {
		settings, ok := config["filebeat.config.modules"].(map[string]any)
		if ok && settings["path"] == sshLoginModuleDir+"/*.yml" && settings["reload.enabled"] == true {
			return main, nil
		}
		return nil, errors.New("existing Filebeat module loader is unmanaged")
	}
	return []byte(strings.TrimRight(string(main), "\r\n") + "\n" + renderSSHLoginModuleLoader()), nil
}

func removeLegacySSHLoginInput() error {
	dir, err := openAuditDirectory(filebeatInputsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return removeArchiveInput(dir, sshLoginArchiveInput)
}
