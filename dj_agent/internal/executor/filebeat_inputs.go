package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"go.yaml.in/yaml/v3"
)

type filebeatAuditFragments struct {
	files                 []filebeatConfigFile
	ruleActive, sshActive bool
}

func inspectFilebeatAuditFragments(inputsDir string) (filebeatAuditFragments, error) {
	var result filebeatAuditFragments
	root := filepath.Dir(inputsDir)
	auditDir := filepath.Join(root, filepath.Base(filebeatAuditDir))
	glob := filepath.Join(root, filepath.Base(filepath.Dir(filebeatInputsGlob)), "*.yml")
	if err := checkFilebeatInputLayout(glob); err != nil {
		return result, err
	}
	for _, path := range []string{
		filepath.Join(inputsDir, auditArchiveInput), filepath.Join(inputsDir, ruleAuditArchiveInput),
		filepath.Join(inputsDir, sshLoginArchiveInput), filepath.Join(auditDir, ruleAuditArchiveInput),
	} {
		raw, _, err := readFilebeatConfig(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return result, err
		}
		result.files = append(result.files, filebeatConfigFile{Path: path, Content: string(raw)})
		if filepath.Base(path) == sshLoginArchiveInput {
			result.sshActive = true
		} else {
			result.ruleActive = true
		}
	}
	if inputsDir == filebeatInputsDir {
		configured, err := hasConfiguredRuleAuditArchive()
		if err != nil && !result.ruleActive && !result.sshActive {
			return result, err
		}
		result.ruleActive = result.ruleActive || configured
		configured, err = hasConfiguredSSHLoginArchive()
		if err != nil {
			return result, err
		}
		result.sshActive = result.sshActive || configured
		if configured {
			result.files = append(result.files, sshLoginConflictInput(inputsDir))
		}
	}
	return result, nil
}

func filebeatServiceScope(params map[string]any) (string, error) {
	value, present := params["service_id"]
	if !present || value == "0" {
		return "", nil
	}
	id, ok := value.(string)
	if !ok || !canonicalFilebeatServiceID(id) {
		return "", errors.New("service_id must be a nonnegative decimal string")
	}
	return id, nil
}

func canonicalFilebeatServiceID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func filebeatFragmentOwner(file filebeatConfigFile) (string, error) {
	var inputs []struct {
		Fields map[string]string `yaml:"fields"`
	}
	ambiguous := fmt.Errorf("ambiguous Filebeat fragment ownership: %s", file.Path)
	if yaml.Unmarshal([]byte(file.Content), &inputs) != nil || len(inputs) == 0 {
		return "", ambiguous
	}
	var owner string
	for _, input := range inputs {
		id := input.Fields["service_id"]
		shared, generation := input.Fields["shared_source_id"], input.Fields["shared_source_generation"]
		switch {
		case id != "" && shared == "" && generation == "":
			if !canonicalFilebeatServiceID(id) {
				return "", ambiguous
			}
		case id == "" && shared != "" && generation != "":
			token, err := sharedLogRevocationToken(shared, generation)
			if err != nil {
				return "", ambiguous
			}
			id = token
		default:
			return "", ambiguous
		}
		if owner != "" && owner != id {
			return "", ambiguous
		}
		owner = id
	}
	return owner, nil
}

func applyFilebeatInputsAt(ctx context.Context, job protocol.Job, mainPath, inputsDir string) protocol.JobResult {
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	started := time.Now()
	fail := func(err error) protocol.JobResult { return failedJobResult(job, started, err) }
	expected, err := requestedFilebeatMain(job.Params)
	if err != nil {
		return fail(err)
	}
	current, _, err := readFilebeatConfig(mainPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(errors.New("cannot read Filebeat main configuration"))
	}
	if !bytes.Equal(current, expected) {
		return fail(errors.New("Filebeat main configuration is not canonical; apply it before updating inputs"))
	}
	scope, err := filebeatServiceScope(job.Params)
	if err != nil {
		return fail(err)
	}
	files, err := decodeFilebeatFiles(job.Params, inputsDir)
	if err != nil {
		return fail(err)
	}
	revocations, err := loadLogRevocations(inputsDir)
	if err != nil {
		return fail(err)
	}
	audits, err := inspectFilebeatAuditFragments(inputsDir)
	if err != nil {
		return fail(err)
	}
	requestedOwners := map[string]string{}
	delivered := map[string]bool{}
	applicable := make([]filebeatConfigFile, 0, len(files))
	for _, file := range files {
		owner, err := filebeatFragmentOwner(file)
		if err != nil {
			return fail(err)
		}
		if scope != "" && owner != scope {
			return fail(fmt.Errorf("Filebeat fragment is outside requested service scope: %s", file.Path))
		}
		requestedOwners[file.Path] = owner
		revoked, err := revokedManagedLogFile(file.Path, []byte(file.Content), revocations)
		if err != nil {
			return fail(err)
		}
		if !revoked {
			applicable = append(applicable, file)
			delivered[file.Path] = true
		}
	}
	// Plan the entire reconciliation before writing. An unchanged sibling is
	// owned by its YAML metadata, never by a substring of its filename.
	if info, err := os.Lstat(inputsDir); err == nil && !info.IsDir() {
		return fail(errors.New("expected a real Filebeat inputs directory"))
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	entries, err := os.ReadDir(inputsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	removed := []string{}
	var siblings []filebeatConfigFile
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".yml") || isProtectedFilebeatInput(name) {
			continue
		}
		path := filepath.Join(inputsDir, name)
		expectedOwner, collision := requestedOwners[path]
		if entry.IsDir() && !collision {
			continue
		}
		raw, _, err := readFilebeatConfig(path)
		if err != nil {
			return fail(fmt.Errorf("inspect live Filebeat input %s: %w", path, err))
		}
		live := filebeatConfigFile{Path: path, Content: string(raw)}
		if scope != "" || collision {
			owner, err := filebeatFragmentOwner(live)
			if err != nil {
				return fail(err)
			}
			if collision && owner != expectedOwner {
				return fail(fmt.Errorf("Filebeat fragment filename collision: %s", path))
			}
			if scope != "" && owner != scope {
				siblings = append(siblings, live)
				continue
			}
		}
		if !delivered[path] {
			removed = append(removed, path)
		}
	}
	receipt, err := checkFilebeatPaths(ctx, files)
	if err != nil {
		return fail(err)
	}
	if len(siblings)+len(audits.files) > 0 && len(applicable) > 0 {
		next := append(applicable, siblings...)
		next = append(next, audits.files...)
		if _, err := checkFilebeatPaths(ctx, next); err != nil {
			return fail(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(inputsDir, 0o755); err != nil {
		return fail(err)
	}
	changed := []string{}
	for _, file := range applicable {
		wasChanged, err := writeFileIfChanged(file.Path, []byte(file.Content), 0o644)
		if err != nil {
			return fail(err)
		}
		if wasChanged {
			changed = append(changed, file.Path)
		}
	}
	for _, path := range removed {
		if err := os.Remove(path); err != nil {
			return fail(err)
		}
	}
	return filebeatActionSuccess(job, started, map[string]any{
		"changed_files": changed, "removed_files": removed, "restarted": false, "path_check": receipt,
	})
}
