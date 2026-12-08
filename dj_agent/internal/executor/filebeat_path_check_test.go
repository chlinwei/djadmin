package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func pathCheckFragment(path, id, service, pattern string) filebeatConfigFile {
	return filebeatConfigFile{Path: path, Content: fmt.Sprintf(
		"- type: filestream\n  id: %s\n  enabled: true\n  paths: [%s]\n  fields:\n    service: %s\n    service_id: '7'\n    instance: %s\n    log_name: app.log\n",
		yamlQuote(id), yamlQuote(pattern), yamlQuote(service), yamlQuote(service+"-1"))}
}

func pathCheckParams(t *testing.T, files []filebeatConfigFile) map[string]any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"files": files, "output": map[string]any{
		"url": "http://es:9200", "username": "", "password": "", "verify_tls": false,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatal(err)
	}
	return params
}

func writeTestFilebeatMain(t *testing.T, path string) string {
	t.Helper()
	config := renderFilebeatMainConfig("http://es:9200", "", "", "none")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

func TestFilebeatPathCheckRejectsPhysicalOverlap(t *testing.T) {
	for _, kind := range []string{"exact", "wildcard", "question", "character-class", "symlink", "hardlink", "directory-symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "error.log")
			if err := os.WriteFile(source, []byte("unchanged log"), 0o600); err != nil {
				t.Fatal(err)
			}
			second := source
			switch kind {
			case "wildcard":
				second = filepath.Join(dir, "*.log")
			case "question":
				second = filepath.Join(dir, "error.lo?")
			case "character-class":
				second = filepath.Join(dir, "[e]rror.log")
			case "symlink":
				second = filepath.Join(dir, "link.log")
				if err := os.Symlink(source, second); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				second = filepath.Join(dir, "hard.log")
				if err := os.Link(source, second); err != nil {
					t.Fatal(err)
				}
			case "directory-symlink":
				link := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(dir, link); err != nil {
					t.Fatal(err)
				}
				second = filepath.Join(link, "*.log")
			}
			files := []filebeatConfigFile{
				pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", source),
				pathCheckFragment("/etc/filebeat/inputs.d/b.yml", "b", "svc-b", second),
			}
			receipt, err := checkFilebeatPaths(context.Background(), files)
			if err == nil || receipt.Checked {
				t.Fatalf("physical overlap must fail: %+v %v", receipt, err)
			}
			for _, text := range []string{"overlap", "svc-a", "svc-b", source, second} {
				if !strings.Contains(err.Error(), text) {
					t.Errorf("error missing %q: %v", text, err)
				}
			}
		})
	}
}

func TestFilebeatPathCheckDistinctAndFutureFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.log", "b.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := []filebeatConfigFile{
		pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "a.log")),
		pathCheckFragment("/etc/filebeat/inputs.d/b.yml", "b", "svc-b", filepath.Join(dir, "b.log")),
		pathCheckFragment("/etc/filebeat/inputs.d/c.yml", "c", "svc-c", filepath.Join(dir, "future", "*.log")),
	}
	receipt, err := checkFilebeatPaths(context.Background(), files)
	if err != nil || !receipt.Checked || receipt.InputsChecked != 3 || receipt.MatchedFiles != 2 ||
		len(receipt.UnmatchedPatterns) != 1 || receipt.FilesDigest != filebeatFilesDigest(files) {
		t.Fatalf("distinct/future paths: %+v err=%v", receipt, err)
	}
	empty, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{})
	if err != nil || !empty.Checked || empty.InputsChecked != 0 || empty.MatchedFiles != 0 || empty.UnmatchedPatterns == nil {
		t.Fatalf("empty configuration must allow cleanup: %+v %v", empty, err)
	}
}

func TestFilebeatPathCheckExcludeDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, directory := range []string{"active", "backup", "test-one", "backups"} {
		if err := os.Mkdir(filepath.Join(dir, directory), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, directory, "error.log"), []byte("log"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "*", "error.log"))
	first.Content += "  prospector.scanner.exclude_files:\n    - " + yamlQuote("^"+regexp.QuoteMeta(dir)+"/backup/") + "\n    - " + yamlQuote("^"+regexp.QuoteMeta(dir)+"/test-[^/]*/") + "\n"
	second := pathCheckFragment("/etc/filebeat/inputs.d/b.yml", "b", "svc-b", filepath.Join(dir, "backup", "error.log"))
	receipt, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{first, second})
	if err != nil || !receipt.Checked || receipt.MatchedFiles != 3 {
		t.Fatalf("excluded files must not overlap and backups must remain: %+v %v", receipt, err)
	}
	first.Content += "    - '[invalid'\n"
	if _, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{first}); err == nil {
		t.Fatal("invalid exclusion regex must fail closed")
	}
}

func TestFilebeatPathCheckExcludeWeekdayFiles(t *testing.T) {
	dir := t.TempDir()
	const pattern = `-(星期[一二三四五六日天]|Mon|Tue|Wed|Thu|Fri|Sat|Sun)\.log$`
	for _, name := range []string{"cat2.log", "HAK_random.log", "HAK_whatever.log", "HAK_random-星期四.log", "HAK_random-Thu.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("log"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "*.log"))
	first.Content += "  prospector.scanner.exclude_files:\n    - " + yamlQuote(pattern) + "\n"
	second := pathCheckFragment("/etc/filebeat/inputs.d/b.yml", "b", "svc-b", filepath.Join(dir, "HAK_random-Thu.log"))
	receipt, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{first, second})
	if err != nil || !receipt.Checked || receipt.MatchedFiles != 4 {
		t.Fatalf("excluded weekday files must not count as overlap, random suffixes must remain: %+v %v", receipt, err)
	}
	weekdayDir := filepath.Join(dir, "archive-Thu.log")
	if err := os.Mkdir(weekdayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weekdayDir, "HAK_random.log"), []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	first = pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(weekdayDir, "*.log"))
	first.Content += "  prospector.scanner.exclude_files:\n    - " + yamlQuote(pattern) + "\n"
	receipt, err = checkFilebeatPaths(context.Background(), []filebeatConfigFile{first})
	if err != nil || receipt.MatchedFiles != 1 {
		t.Fatalf("a directory's weekday suffix must not exclude a non-weekday filename: %+v %v", receipt, err)
	}
	first = pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "HAK_random-Thu.log"))
	first.Content += "  prospector.scanner.exclude_files:\n    - " + yamlQuote(pattern) + "\n"
	receipt, err = checkFilebeatPaths(context.Background(), []filebeatConfigFile{first})
	if err != nil || receipt.MatchedFiles != 0 || len(receipt.UnmatchedPatterns) != 1 {
		t.Fatalf("all-excluded paths must be an explicit zero-match receipt: %+v %v", receipt, err)
	}
}

func TestFilebeatPathCheckRejectsIncompleteScans(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken")
	if err := os.Symlink(filepath.Join(dir, "absent"), broken); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"relative":         "logs/app.log",
		"recursive":        filepath.Join(dir, "**", "*.log"),
		"bad-pattern":      filepath.Join(dir, "[bad"),
		"unresolved-macro": filepath.Join(dir, "${APP_HOME}", "app.log"),
		"directory":        dir,
		"broken-symlink":   broken,
		"broken-parent":    filepath.Join(broken, "app.log"),
		"not-directory":    filepath.Join(dir, "file", "*.log"),
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, pattern := range cases {
		t.Run(name, func(t *testing.T) {
			receipt, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{
				pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", pattern),
			})
			if err == nil || receipt.Checked {
				t.Fatalf("incomplete scan must fail: %+v %v", receipt, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if receipt, err := checkFilebeatPaths(ctx, nil); err == nil || receipt.Checked {
		t.Fatal("canceled scan must fail even with empty inputs")
	}
	for _, budget := range []string{"directories", "entries"} {
		scanner := filebeatPathScanner{ctx: context.Background()}
		if budget == "directories" {
			scanner.dirs = maxFilebeatCheckDirs
		} else {
			scanner.entries = maxFilebeatCheckEntries
		}
		if err := scanner.walk(dir, []string{"*"}, func(string, os.FileInfo) error { return nil }); err == nil {
			t.Fatalf("%s budget exhaustion must not truncate successfully", budget)
		}
	}
}

func TestFilebeatPathCheckPermissionError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o700)
	receipt, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{
		pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(locked, "*.log")),
	})
	if err == nil || receipt.Checked || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("permission failure must fail closed: %+v %v", receipt, err)
	}
}

func TestFilebeatPathPreflightBuiltinAndStrictFileParams(t *testing.T) {
	files := []filebeatConfigFile{
		pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(t.TempDir(), "future.log")),
	}
	job := protocol.Job{JobID: "check", Type: protocol.TaskTypeCustom, Action: actionCheckFilebeatPaths, Params: pathCheckParams(t, files)}
	result, err := New(0).Run(context.Background(), job)
	if err != nil || result.Status != protocol.StatusSuccess || result.Data["path_check"] == nil {
		t.Fatalf("preflight action failed: %+v %v", result, err)
	}
	for name, params := range map[string]map[string]any{
		"missing-files":       {},
		"null-files":          {"files": nil},
		"bad-row":             {"files": []any{"invalid"}},
		"outside-managed-dir": pathCheckParams(t, []filebeatConfigFile{{Path: "/tmp/other.yml", Content: files[0].Content}}),
		"duplicate-file":      pathCheckParams(t, []filebeatConfigFile{files[0], files[0]}),
		"broken-yaml":         pathCheckParams(t, []filebeatConfigFile{{Path: files[0].Path, Content: "[:["}}),
	} {
		t.Run(name, func(t *testing.T) {
			job.Params = params
			result, err := New(0).Run(context.Background(), job)
			if err == nil && result.Status != protocol.StatusFailed {
				t.Fatalf("invalid files must return explicit failed action: %+v %v", result, err)
			}
		})
	}
}

func TestFilebeatApplyRechecksBeforeAnyMutation(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "filebeat.yml")
	inputs := filepath.Join(dir, "inputs.d")
	if err := os.Mkdir(inputs, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(inputs, "stale.yml")
	canonical := writeTestFilebeatMain(t, main)
	if err := os.WriteFile(stale, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "app.log")
	if err := os.WriteFile(logFile, []byte("original log"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := []filebeatConfigFile{
		pathCheckFragment(filepath.Join(inputs, "a.yml"), "a", "svc-a", logFile),
		pathCheckFragment(filepath.Join(inputs, "b.yml"), "b", "svc-b", filepath.Join(dir, "alias.log")),
	}
	// A link created after preflight must be caught inside the apply action.
	if receipt, err := checkFilebeatPaths(context.Background(), files); err != nil || !receipt.Checked {
		t.Fatalf("preflight: %+v %v", receipt, err)
	}
	if err := os.Link(logFile, filepath.Join(dir, "alias.log")); err != nil {
		t.Fatal(err)
	}
	result := applyFilebeatInputsAt(context.Background(), protocol.Job{
		JobID: "apply", Type: protocol.TaskTypeCustom, Action: actionApplyFilebeatInputs, Params: pathCheckParams(t, files),
	}, main, inputs)
	if result.Status != protocol.StatusFailed || !strings.Contains(result.Error, "overlap") {
		t.Fatalf("apply must reject new overlap: %+v", result)
	}
	for path, expected := range map[string]string{main: canonical, stale: "original"} {
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != expected {
			t.Fatalf("failed check changed existing file %s: %s %v", path, raw, err)
		}
	}
	for _, file := range files {
		if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
			t.Fatalf("failed check created input %s: %v", file.Path, err)
		}
	}
}

func TestFilebeatReconcilePreservesAuditArchiveAndRejectsOverlap(t *testing.T) {
	dir := t.TempDir()
	main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
	if err := os.Mkdir(inputs, 0o700); err != nil {
		t.Fatal(err)
	}
	auditLog := filepath.Join(dir, "audit.log")
	auditDir := filepath.Join(dir, filepath.Base(filebeatAuditDir))
	if err := os.Mkdir(auditDir, 0o700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(auditDir, ruleAuditArchiveInput)
	content := fmt.Sprintf("- type: filestream\n  id: audit\n  paths: [%s]\n", yamlQuote(auditLog))
	for path, data := range map[string]string{
		main: renderFilebeatMainConfig("http://es:9200", "", "", "none"), archive: content, auditLog: "event",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	params := pathCheckParams(t, []filebeatConfigFile{})
	params["output"] = map[string]any{"url": "http://es:9200", "username": "", "password": "", "verify_tls": false}
	job := protocol.Job{Params: params}
	if result := applyFilebeatInputsAt(context.Background(), job, main, inputs); result.Status != protocol.StatusSuccess {
		t.Fatalf("ordinary reconcile failed: %+v", result)
	}
	if raw, err := os.ReadFile(archive); err != nil || string(raw) != content {
		t.Fatalf("audit input modified: %s %v", raw, err)
	}
	other := pathCheckFragment(filepath.Join(inputs, "other.yml"), "other", "svc", auditLog)
	for k, v := range pathCheckParams(t, []filebeatConfigFile{other}) {
		if k != "output" {
			params[k] = v
		}
	}
	if result := applyFilebeatInputsAt(context.Background(), job, main, inputs); result.Status != protocol.StatusFailed ||
		!strings.Contains(result.Error, "overlap") {
		t.Fatalf("expected overlap rejection: %+v", result)
	}
}

func TestFilebeatApplyPreservesSSHLoginModuleLoader(t *testing.T) {
	root := t.TempDir()
	main, inputs := filepath.Join(root, "filebeat.yml"), filepath.Join(root, "inputs.d")
	config := writeTestFilebeatMain(t, main)
	params := pathCheckParams(t, []filebeatConfigFile{})
	params["output"] = map[string]any{"url": "http://es:9200", "username": "", "password": "", "verify_tls": false}
	result := applyFilebeatInputsAt(t.Context(), protocol.Job{Params: params}, main, inputs)
	if result.Status != protocol.StatusSuccess {
		t.Fatalf("unexpected apply result: %+v", result)
	}
	if raw, err := os.ReadFile(main); err != nil || string(raw) != config {
		t.Fatalf("module loader was not preserved: %v", err)
	}
}

func TestFilebeatInputsApplyDoesNotNeedServiceManager(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
	writeTestFilebeatMain(t, main)
	files := []filebeatConfigFile{
		pathCheckFragment(filepath.Join(inputs, "a.yml"), "a", "svc-a", filepath.Join(dir, "future.log")),
	}
	result := applyFilebeatInputsAt(context.Background(), protocol.Job{
		Params: pathCheckParams(t, files),
	}, main, inputs)
	if result.Status != protocol.StatusSuccess || result.Data["path_check"] == nil || result.Data["restarted"] != false {
		t.Fatalf("checked apply failed: %+v", result)
	}
	raw, err := os.ReadFile(main)
	if err != nil || !strings.Contains(string(raw), "http://es:9200") {
		t.Fatalf("missing output config: %s %v", raw, err)
	}
	raw, err = os.ReadFile(files[0].Path)
	if err != nil || string(raw) != files[0].Content {
		t.Fatalf("missing inputs: %s %v", raw, err)
	}
	empty := pathCheckParams(t, []filebeatConfigFile{})
	empty["service_id"] = "0"
	result = applyFilebeatInputsAt(context.Background(), protocol.Job{Params: empty}, main, inputs)
	if result.Status != protocol.StatusSuccess {
		t.Fatalf("empty configuration cleanup failed: %+v", result)
	}
	if _, err := os.Stat(files[0].Path); !os.IsNotExist(err) {
		t.Fatalf("empty config must remove old managed fragment: %v", err)
	}
}

func TestFilebeatApplyReconcilesActualConfig(t *testing.T) {
	for _, state := range []string{
		"missing-inputs-directory", "missing-input-fragment", "missing-main-config",
		"modified-main-config", "modified-input-fragment", "stale-input-fragment", "unchanged",
	} {
		t.Run(state, func(t *testing.T) {
			// A regression must not invoke the host's real service manager.
			t.Setenv("PATH", t.TempDir())
			dir := t.TempDir()
			main, inputs := filepath.Join(dir, "filebeat.yml"), filepath.Join(dir, "inputs.d")
			writeTestFilebeatMain(t, main)
			files := []filebeatConfigFile{
				pathCheckFragment(filepath.Join(inputs, "a.yml"), "a", "svc-a", filepath.Join(dir, "future.log")),
			}
			job := protocol.Job{Params: pathCheckParams(t, files)}
			if result := applyFilebeatInputsAt(context.Background(), job, main, inputs); result.Status != protocol.StatusSuccess {
				t.Fatalf("initial apply: %+v", result)
			}
			mainContent, err := os.ReadFile(main)
			if err != nil {
				t.Fatal(err)
			}
			stale := filepath.Join(inputs, "stale.yml")
			switch state {
			case "missing-inputs-directory":
				if err := os.Remove(files[0].Path); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(inputs); err != nil {
					t.Fatal(err)
				}
			case "missing-input-fragment":
				if err := os.Remove(files[0].Path); err != nil {
					t.Fatal(err)
				}
			case "missing-main-config":
				if err := os.Remove(main); err != nil {
					t.Fatal(err)
				}
			case "modified-main-config":
				if err := os.WriteFile(main, []byte("outdated"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "modified-input-fragment":
				if err := os.WriteFile(files[0].Path, []byte(files[0].Content+"# outdated\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "stale-input-fragment":
				if err := os.WriteFile(stale, []byte("outdated"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			result := applyFilebeatInputsAt(context.Background(), job, main, inputs)
			if state == "missing-main-config" || state == "modified-main-config" {
				if result.Status != protocol.StatusFailed || !strings.Contains(result.Error, "not canonical") {
					t.Fatalf("fragment apply should reject main drift: %+v", result)
				}
				deployedInput, err := os.ReadFile(files[0].Path)
				if err != nil || string(deployedInput) != files[0].Content {
					t.Fatalf("main drift changed live input: %v", err)
				}
				if raw, err := os.ReadFile(main); (state == "missing-main-config" && !os.IsNotExist(err)) ||
					(state == "modified-main-config" && (err != nil || string(raw) != "outdated")) {
					t.Fatalf("fragment action wrote main: %v", err)
				}
				return
			}
			if result.Status != protocol.StatusSuccess || result.Data["path_check"] == nil {
				t.Fatalf("config reconciliation failed: %+v", result)
			}
			if raw, err := os.ReadFile(main); err != nil || string(raw) != string(mainContent) {
				t.Fatalf("main config not restored: %q %v", raw, err)
			}
			if raw, err := os.ReadFile(files[0].Path); err != nil || string(raw) != files[0].Content {
				t.Fatalf("input directory/fragment not restored: %q %v", raw, err)
			}
			if _, err := os.Stat(stale); !os.IsNotExist(err) {
				t.Fatalf("stale fragment remains: %v", err)
			}
			changed, changedOK := result.Data["changed_files"].([]string)
			removed, removedOK := result.Data["removed_files"].([]string)
			if !changedOK || !removedOK || result.Data["restarted"] != false {
				t.Fatalf("invalid reconciliation result: %+v", result.Data)
			}
			if state == "unchanged" && (len(changed) != 0 || len(removed) != 0) {
				t.Fatalf("unchanged config must not be rewritten or restarted: %+v", result.Data)
			}
			if state != "unchanged" && len(changed)+len(removed) == 0 {
				t.Fatalf("missing/drifted config must be repaired: %+v", result.Data)
			}
		})
	}
}

func TestFilebeatPathCheckFileAndInputLimits(t *testing.T) {
	dir := t.TempDir()
	for id := 0; id <= maxFilebeatCheckFiles; id++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%04d.log", id)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := []filebeatConfigFile{
		pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "*.log")),
	}
	receipt, err := checkFilebeatPaths(context.Background(), files)
	if err == nil || receipt.Checked || !strings.Contains(err.Error(), "file limit exceeded") {
		t.Fatalf("file count must not truncate successfully: %+v %v", receipt, err)
	}
	var content strings.Builder
	future := filepath.Join(dir, "future")
	for id := 0; id <= maxFilebeatCheckInputs; id++ {
		content.WriteString(pathCheckFragment("", fmt.Sprintf("input-%d", id), "svc", future).Content)
	}
	receipt, err = checkFilebeatPaths(context.Background(), []filebeatConfigFile{
		{Path: "/etc/filebeat/inputs.d/a.yml", Content: content.String()},
	})
	if err == nil || receipt.Checked || !strings.Contains(err.Error(), "input limit exceeded") {
		t.Fatalf("input count must not truncate successfully: %+v %v", receipt, err)
	}
	_, err = decodeFilebeatFiles(pathCheckParams(t, []filebeatConfigFile{
		{Path: "/etc/filebeat/inputs.d/a.yml", Content: strings.Repeat("x", maxFilebeatConfigBytes+1)},
	}), filebeatInputsDir)
	if err == nil {
		t.Fatal("oversized config must not be accepted")
	}
}

func TestFilebeatPathCheckDoesNotConflictWithinOneInput(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "app.log")
	if err := os.WriteFile(source, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, filepath.Join(dir, "alias.log")); err != nil {
		t.Fatal(err)
	}
	receipt, err := checkFilebeatPaths(context.Background(), []filebeatConfigFile{
		pathCheckFragment("/etc/filebeat/inputs.d/a.yml", "a", "svc-a", filepath.Join(dir, "*.log")),
	})
	if err != nil || !receipt.Checked || receipt.MatchedFiles != 2 {
		t.Fatalf("aliases inside a single input are not competing inputs: %+v %v", receipt, err)
	}
}

func TestFilebeatMainApplyValidatesAndRestartsOnce(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "commands.log")
	t.Setenv("DJ_TEST_COMMAND_LOG", logPath)
	t.Setenv("PATH", dir)
	for _, name := range []string{"filebeat", "systemctl"} {
		script := "#!/bin/sh\nprintf '" + name + "\\n' >> \"$DJ_TEST_COMMAND_LOG\"\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	main, inputs := filepath.Join(dir, "config", "filebeat.yml"), filepath.Join(dir, "config", "inputs.d")
	job := protocol.Job{Params: pathCheckParams(t, nil)}
	result := applyFilebeatMainAt(context.Background(), job, main, inputs)
	if result.Status != protocol.StatusSuccess || result.Data["restarted"] != true {
		t.Fatalf("changed main config must validate and restart: %+v", result)
	}
	result = applyFilebeatMainAt(context.Background(), job, main, inputs)
	if result.Status != protocol.StatusSuccess || result.Data["restarted"] != false {
		t.Fatalf("unchanged config must not restart: %+v", result)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil || string(raw) != "filebeat\nsystemctl\n" {
		t.Fatalf("expected one test-config then one restart, got %q err=%v", raw, err)
	}
	if _, err := os.Stat(inputs); !os.IsNotExist(err) {
		t.Fatalf("main apply must not write fragments: %v", err)
	}
}
