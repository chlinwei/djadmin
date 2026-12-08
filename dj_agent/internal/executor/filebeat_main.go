package executor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"go.yaml.in/yaml/v3"
)

func requestedFilebeatMain(params map[string]any) ([]byte, error) {
	output, ok := params["output"].(map[string]any)
	if !ok {
		return nil, errors.New("Filebeat output is required")
	}
	url, urlOK := output["url"].(string)
	user, userOK := output["username"].(string)
	password, passwordOK := output["password"].(string)
	verify, verifyOK := output["verify_tls"].(bool)
	if !urlOK || strings.TrimSpace(url) == "" || !userOK || !passwordOK || !verifyOK {
		return nil, errors.New("invalid Filebeat output")
	}
	// Single-quoted YAML folds line breaks; do not silently change credentials
	// or let line breaks create additional settings in the generated file.
	for _, value := range []string{url, user, password} {
		if strings.ContainsAny(value, "\x00\r\n\u0085\u2028\u2029") {
			return nil, errors.New("invalid Filebeat output scalar")
		}
	}
	verification := "none"
	if verify {
		verification = "full"
	}
	config := renderFilebeatMainConfig(url, user, password, verification)
	if len(config) > maxFilebeatConfigBytes {
		return nil, errors.New("Filebeat main configuration exceeds the size limit")
	}
	return []byte(config), nil
}

func readFilebeatConfig(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFilebeatConfigBytes {
		return nil, 0, errors.New("expected a bounded regular Filebeat configuration file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFilebeatConfigBytes+1))
	if len(raw) > maxFilebeatConfigBytes {
		return nil, 0, errors.New("Filebeat configuration exceeds the size limit")
	}
	return raw, info.Mode().Perm(), err
}

type filebeatMainChange struct {
	Field    string `json:"field"`
	Current  string `json:"current"`
	Expected string `json:"expected"`
}

func filebeatMainChanges(current, expected []byte) []filebeatMainChange {
	var before, after map[string]any
	// Neither user-controlled setting values nor parser errors may escape:
	// credentials can also occur in an unexpected key or an Elasticsearch URL.
	if yaml.Unmarshal(current, &before) != nil || before == nil || yaml.Unmarshal(expected, &after) != nil {
		return []filebeatMainChange{{"configuration", "invalid", "canonical"}}
	}
	var changes []filebeatMainChange
	for _, field := range []string{"path.data", "filebeat.inputs", "filebeat.config.inputs", "filebeat.config.modules"} {
		if !reflect.DeepEqual(before[field], after[field]) {
			changes = append(changes, filebeatMainChange{field, "different", "managed"})
		}
	}
	oldOutput, _ := before["output.elasticsearch"].(map[string]any)
	newOutput, _ := after["output.elasticsearch"].(map[string]any)
	for _, field := range []string{"hosts", "credentials", "ssl.verification_mode"} {
		differs := !reflect.DeepEqual(oldOutput[field], newOutput[field])
		if field == "credentials" {
			differs = oldOutput["username"] != newOutput["username"] || oldOutput["password"] != newOutput["password"]
		}
		if differs {
			changes = append(changes, filebeatMainChange{"output.elasticsearch." + field, "different", "managed"})
		}
	}
	if len(changes) == 0 {
		changes = append(changes, filebeatMainChange{"configuration", "different", "canonical"})
	}
	return changes
}

func inspectFilebeatMainAt(job protocol.Job, mainPath string) protocol.JobResult {
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	started := time.Now()
	expected, err := requestedFilebeatMain(job.Params)
	if err != nil {
		return failedJobResult(job, started, err)
	}
	current, _, err := readFilebeatConfig(mainPath)
	state, changes := "synced", []filebeatMainChange{}
	switch {
	case errors.Is(err, os.ErrNotExist):
		state = "uninitialized"
		changes = append(changes, filebeatMainChange{"configuration", "missing", "canonical"})
	case err != nil:
		return failedJobResult(job, started, errors.New("cannot read Filebeat main configuration"))
	case !bytes.Equal(current, expected):
		state, changes = "drift", filebeatMainChanges(current, expected)
	}
	return filebeatActionSuccess(job, started, map[string]any{
		"state": state, "changes": changes, "restart_required": state != "synced",
	})
}

func applyFilebeatMainAt(ctx context.Context, job protocol.Job, mainPath, inputsDir string) protocol.JobResult {
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	started := time.Now()
	expected, err := requestedFilebeatMain(job.Params)
	if err != nil {
		return failedJobResult(job, started, err)
	}
	current, priorMode, err := readFilebeatConfig(mainPath)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return failedJobResult(job, started, errors.New("cannot read Filebeat main configuration"))
	}
	if bytes.Equal(current, expected) {
		return filebeatActionSuccess(job, started, map[string]any{"restarted": false})
	}
	audits, err := inspectFilebeatAuditFragments(inputsDir)
	if err != nil {
		return failedJobResult(job, started, errors.New("cannot verify Filebeat audit archive ownership or input layout"))
	}
	// Archive routes are tied to the on-host main configuration. Keep the
	// existing fence even for pending routes that have no input fragment yet.
	if audits.sshActive {
		return failedJobResult(job, started, errors.New("请先停止 SSH 登录归档，再修改 Filebeat 主配置"))
	}
	if audits.ruleActive {
		return failedJobResult(job, started, errors.New("请先停止 Linux 审计归档，再修改 Filebeat 主配置"))
	}
	if err := installFilebeatMain(ctx, mainPath, expected, current, priorMode, existed); err != nil {
		return failedJobResult(job, started, err)
	}
	return filebeatActionSuccess(job, started, map[string]any{"restarted": true})
}

func installFilebeatMain(ctx context.Context, path string, expected, prior []byte, mode os.FileMode, existed bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("cannot create Filebeat configuration directory")
	}
	f, err := os.CreateTemp(dir, ".djadmin-main-")
	if err != nil {
		return errors.New("cannot stage Filebeat main configuration")
	}
	defer os.Remove(f.Name())
	_, err = f.Write(expected)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("cannot stage Filebeat main configuration")
	}
	// Validate the exact candidate before replacing the live file. Child
	// output can contain secrets, including through YAML parser diagnostics.
	if err := exec.CommandContext(ctx, filebeatExecutable(), "test", "config", "-c", f.Name(), "-e").Run(); err != nil {
		return errors.New("Filebeat main configuration validation failed")
	}
	if ctx.Err() != nil {
		return errors.New("Filebeat main configuration apply interrupted")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return errors.New("cannot replace Filebeat main configuration")
	}
	if err := exec.CommandContext(ctx, "systemctl", "restart", "filebeat.service").Run(); err == nil {
		return nil
	}
	if !existed {
		if err := os.Remove(path); err != nil {
			return errors.New("Filebeat restart failed; could not remove the new main configuration")
		}
		return errors.New("Filebeat restart failed; new main configuration removed")
	}
	if _, err := writeFileIfChanged(path, prior, mode); err != nil {
		return errors.New("Filebeat restart failed; could not restore the previous main configuration")
	}
	// The failed restart may already have stopped Filebeat. Try restoring the
	// old service even when the original job deadline triggered the failure.
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(recovery, "systemctl", "restart", "filebeat.service").Run(); err != nil {
		return errors.New("Filebeat restart failed; previous configuration restored but service recovery failed")
	}
	return errors.New("Filebeat restart failed; previous configuration and service restored")
}

func filebeatActionSuccess(job protocol.Job, started time.Time, data map[string]any) protocol.JobResult {
	finished := time.Now()
	return protocol.JobResult{JobID: job.JobID, Type: job.Type, Action: job.Action,
		Status: protocol.StatusSuccess, StartedAt: started, FinishedAt: finished,
		CostMS: finished.Sub(started).Milliseconds(), Data: data}
}
