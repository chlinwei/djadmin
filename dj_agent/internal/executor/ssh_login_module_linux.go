//go:build linux

package executor

import (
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
	if err := checkSSHLoginModuleLoader(main); err != nil {
		return err
	}
	if err := checkFilebeatInputLayout(filebeatInputsGlob); err != nil {
		return err
	}
	if err := checkArchiveFilebeatService(ctx, runAuditCommand); err != nil {
		return err
	}
	version, err := exec.CommandContext(ctx, filebeatExecutable(), "version").Output()
	if err != nil || !strings.HasPrefix(string(version), "filebeat version 8.13.0 ") {
		return errors.New("SSH login module requires Filebeat 8.13.0 on the managed host")
	}
	if err := checkSSHLoginLogPaths("/var/log/auth.log", "/var/log/secure"); err != nil {
		return err
	}
	files := []filebeatConfigFile{sshLoginConflictInput(filebeatInputsDir)}
	auditDir, err := openAuditDirectory(filebeatAuditDir)
	if err == nil {
		raw, readErr := readArchiveTrusted(auditDir, ruleAuditArchiveInput, maxFilebeatConfigBytes, false)
		auditDir.Close()
		if readErr == nil {
			files = append(files, filebeatConfigFile{Path: filepath.Join(filebeatAuditDir, ruleAuditArchiveInput), Content: string(raw)})
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	inputs, err := openAuditDirectory(filebeatInputsDir)
	if err == nil {
		defer inputs.Close()
		if _, err := readArchiveTrusted(inputs, sshLoginArchiveInput, maxFilebeatConfigBytes, false); err == nil {
			return errors.New("stop existing SSH login capture before enabling the official Filebeat module")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := checkArchiveInputConflicts(ctx, inputs, files, archiveRoot, func(string) bool { return false }); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if _, err := checkFilebeatPathsWithArchive(ctx, files, archiveRoot); err != nil {
		return err
	}
	if err := archiveMkdir(parent, filepath.Base(filebeatAuditDir), 0o755); err != nil {
		return err
	}
	auditDir, err = openAuditDirectory(filebeatAuditDir)
	if err != nil {
		return err
	}
	defer auditDir.Close()
	if err := archiveMkdir(auditDir, filepath.Base(sshLoginModuleDir), 0o755); err != nil {
		return err
	}
	module, err := openAuditDirectory(sshLoginModuleDir)
	if err != nil {
		return err
	}
	defer module.Close()
	_, err = readArchiveTrusted(module, sshLoginArchiveInput, maxFilebeatConfigBytes, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return archiveAtomicWrite(module, sshLoginArchiveInput, []byte(renderSSHLoginModule(host, stream)), false)
}

func checkSSHLoginLogPaths(paths ...string) error {
	for _, path := range paths {
		info, err := os.Stat(path)
		// Filebeat scans the configured paths periodically and can pick up files created later.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect SSH authentication log %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("SSH authentication log is not a regular file: %s", path)
		}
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
	if !main.Inputs.Enabled || !main.Inputs.Reload || len(main.Output.Hosts) != 1 || main.Output.Hosts[0] != output {
		return errors.New("Filebeat input reload is disabled or its Elasticsearch output differs")
	}
	if main.Inputs.Path != filebeatInputsGlob {
		return errors.New("请先在「日志管理 → 日志采集」重新下发 Filebeat 配置，启用 audits.d 输入热加载")
	}
	return nil
}

func checkSSHLoginModuleLoader(main []byte) error {
	var config map[string]any
	if err := yaml.Unmarshal(main, &config); err != nil {
		return errors.New("Filebeat main configuration is not valid YAML")
	}
	for key := range config {
		if key == "filebeat" || key == "filebeat.config" || strings.HasPrefix(key, "filebeat.modules") ||
			strings.HasPrefix(key, "filebeat.config.modules.") {
			return errors.New("existing Filebeat module configuration is unmanaged")
		}
	}
	settings, ok := config["filebeat.config.modules"].(map[string]any)
	if ok && len(settings) == 3 && settings["path"] == sshLoginModuleDir+"/*.yml" &&
		settings["reload.enabled"] == true && settings["reload.period"] == "10s" {
		return nil
	}
	return errors.New("请先在「日志管理 → 日志采集」下发 Filebeat 主配置，启用 SSH 登录模块热加载")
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
