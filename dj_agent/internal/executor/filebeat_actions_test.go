package executor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func TestFilebeatMainInspectionDoesNotExposeSettings(t *testing.T) {
	main := filepath.Join(t.TempDir(), "filebeat.yml")
	params := pathCheckParams(t, nil)
	output := params["output"].(map[string]any)
	output["username"], output["password"] = "new-user-secret", "new-pass-secret"
	job := protocol.Job{Params: params}
	assertState := func(state string, restart bool, fields ...string) {
		t.Helper()
		got := inspectFilebeatMainAt(job, main)
		changes, ok := got.Data["changes"].([]filebeatMainChange)
		if got.Status != protocol.StatusSuccess || got.Data["state"] != state ||
			got.Data["restart_required"] != restart || !ok || changes == nil || len(changes) != len(fields) {
			t.Fatalf("unexpected result: %+v", got)
		}
		for i, field := range fields {
			if changes[i].Field != field || changes[i].Current == "" || changes[i].Expected == "" {
				t.Fatalf("unusable change: %+v", changes[i])
			}
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "-secret") {
			t.Fatalf("inspection leaked a setting or did not serialize: %v", err)
		}
	}
	assertState("uninitialized", true, "configuration")
	config := renderFilebeatMainConfig("http://es:9200", "old-user-secret", "old-pass-secret", "none")
	if err := os.WriteFile(main, []byte(strings.TrimSuffix(config, renderSSHLoginModuleLoader())), 0o600); err != nil {
		t.Fatal(err)
	}
	assertState("drift", true, "filebeat.config.modules", "output.elasticsearch.credentials")
	if err := os.WriteFile(main, []byte("password: [malformed-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertState("drift", true, "configuration")
	requested, err := requestedFilebeatMain(params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, requested, 0o600); err != nil {
		t.Fatal(err)
	}
	assertState("synced", false)
}

func TestFilebeatMainApplyRollsBackAndRedactsCommandOutput(t *testing.T) {
	for _, scenario := range []string{"validation", "restart", "first-restart"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
			prior := ""
			if scenario != "first-restart" {
				prior = writeTestFilebeatMain(t, main)
			}
			script := "#!/bin/sh\nprintf private-secret >&2\nexit 1\n"
			if scenario != "validation" {
				if err := os.WriteFile(filepath.Join(dir, "filebeat"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(dir, "filebeat"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			params := pathCheckParams(t, nil)
			params["output"].(map[string]any)["password"] = "new-password-secret"
			got := applyFilebeatMainAt(t.Context(), protocol.Job{Params: params}, main, inputs)
			if got.Status != protocol.StatusFailed || strings.Contains(got.Error+got.Stdout+got.Stderr, "-secret") {
				t.Fatalf("unsafe result: %+v", got)
			}
			raw, err := os.ReadFile(main)
			if (prior == "" && !os.IsNotExist(err)) || (prior != "" && (err != nil || string(raw) != prior)) {
				t.Fatalf("failed apply did not restore original main: %v", err)
			}
		})
	}
}

func TestFilebeatMainApplyPreservesAuditOutputFence(t *testing.T) {
	dir := t.TempDir()
	main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
	prior := writeTestFilebeatMain(t, main)
	if err := os.Mkdir(inputs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inputs, ruleAuditArchiveInput), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	params := pathCheckParams(t, nil)
	params["output"].(map[string]any)["url"] = "http://other-es:9200"
	got := applyFilebeatMainAt(t.Context(), protocol.Job{Params: params}, main, inputs)
	if got.Status != protocol.StatusFailed || !strings.Contains(got.Error, "审计归档") {
		t.Fatalf("expected audit output fence: %+v", got)
	}
	if raw, err := os.ReadFile(main); err != nil || string(raw) != prior {
		t.Fatalf("output fence modified the main: %v", err)
	}
}

func TestScopedFilebeatInputsUsesLiveStructuredOwnership(t *testing.T) {
	for _, scenario := range []string{"success", "empty", "overlap", "collision", "ambiguous", "wrong-scope", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
			writeTestFilebeatMain(t, main)
			if err := os.Mkdir(inputs, 0o755); err != nil {
				t.Fatal(err)
			}
			siblingLog := filepath.Join(dir, "sibling.log")
			if err := os.WriteFile(siblingLog, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			sibling := pathCheckFragment(filepath.Join(inputs, "name__db__7__log.yml"), "sibling", "db", siblingLog)
			sibling.Content = strings.Replace(sibling.Content, "service_id: '7'", "service_id: '8'", 1)
			stale := pathCheckFragment(filepath.Join(inputs, "stale.yml"), "stale", "api", filepath.Join(dir, "stale.log"))
			incoming := pathCheckFragment(filepath.Join(inputs, "name__api__7__log.yml"), "incoming", "api", filepath.Join(dir, "incoming.log"))
			switch scenario {
			case "overlap":
				incoming.Content = strings.Replace(incoming.Content, filepath.Join(dir, "incoming.log"), siblingLog, 1)
			case "collision":
				incoming.Path = sibling.Path
			case "ambiguous":
				sibling.Content += strings.Replace(stale.Content, "id: 'stale'", "id: 'mixed'", 1)
			case "wrong-scope":
				incoming.Content = strings.Replace(incoming.Content, "service_id: '7'", "service_id: '8'", 1)
			case "revoked":
				stale.Path = filepath.Join(inputs, "name__api__7__stale.yml")
				dims := "    project: 'p'\n    business_system: 'b'\n    environment: 'e'\n"
				incoming.Content += dims
				stale.Content += dims
				if err := revokeLogInputs(inputs, "7", logRevocation{
					"project": "p", "business_system": "b", "environment": "e", "service": "api",
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []filebeatConfigFile{sibling, stale} {
				if err := os.WriteFile(file.Path, []byte(file.Content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			files := []filebeatConfigFile{incoming}
			if scenario == "empty" {
				files = []filebeatConfigFile{}
			}
			params := pathCheckParams(t, files)
			params["service_id"] = "7"
			got := applyFilebeatInputsAt(t.Context(), protocol.Job{Params: params}, main, inputs)
			if raw, err := os.ReadFile(sibling.Path); err != nil || string(raw) != sibling.Content {
				t.Fatalf("sibling changed: %v", err)
			}
			switch scenario {
			case "success", "empty", "revoked":
				receipt, ok := got.Data["path_check"].(filebeatPathReceipt)
				if got.Status != protocol.StatusSuccess || got.Data["restarted"] != false || !ok ||
					!receipt.Checked || receipt.FilesDigest != filebeatFilesDigest(files) {
					t.Fatalf("scoped apply failed or receipt includes siblings: %+v", got)
				}
				if _, err := os.Stat(stale.Path); !os.IsNotExist(err) {
					t.Fatalf("scoped apply retained stale input: %v", err)
				}
				if raw, err := os.ReadFile(incoming.Path); (scenario == "success" && (err != nil || string(raw) != incoming.Content)) ||
					(scenario != "success" && !os.IsNotExist(err)) {
					t.Fatalf("unexpected deployed fragment: %v", err)
				}
			default:
				if got.Status != protocol.StatusFailed {
					t.Fatalf("unsafe scoped apply succeeded: %+v", got)
				}
				if raw, err := os.ReadFile(stale.Path); err != nil || string(raw) != stale.Content {
					t.Fatalf("preflight failure changed stale fragment: %v", err)
				}
			}
		})
	}
}

func TestRetiredCombinedFilebeatActionIsUnsupported(t *testing.T) {
	_, err := New(0).Run(t.Context(), protocol.Job{
		JobID: "retired", Type: protocol.TaskTypeCustom, Action: "apply_filebeat_config", Params: pathCheckParams(t, nil),
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported action") {
		t.Fatalf("retired action did not fail closed: %v", err)
	}
}
