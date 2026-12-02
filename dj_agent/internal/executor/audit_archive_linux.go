//go:build linux

package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
)

const (
	archiveMaxRoutes = 256
)

var auditArchiveStream = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,192}-host-audit-[a-z0-9][a-z0-9-]{1,128}$`)
var auditArchiveHost = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
var archiveExpiryFormat = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-](0[0-9]|1[0-9]|2[0-3]):[0-5][0-9])$`)

type archiveRequest struct {
	host, output string
	routes       map[string]string
	expires      time.Time
}

func parseArchiveRequest(job protocol.Job, now time.Time) (archiveRequest, error) {
	var r archiveRequest
	if job.Type != protocol.TaskTypeCustom || job.Command != "" || len(job.Args) != 0 ||
		job.WorkDir != "" || len(job.Env) != 0 || len(job.Params) != 4 {
		return r, errors.New("invalid Linux rule audit archive action")
	}
	r.host, _ = job.Params["host_id"].(string)
	output, outputOK := job.Params["output"].(string)
	rs, routesOK := job.Params["routes"].([]any)
	exp, expOK := job.Params["expires_at"].(string)
	r.expires, _ = time.Parse(time.RFC3339Nano, exp)
	r.output = output
	if !auditArchiveHost.MatchString(r.host) || !outputOK || !routesOK || len(rs) > archiveMaxRoutes ||
		!expOK || !archiveExpiryFormat.MatchString(exp) || !r.expires.After(now) || r.expires.Sub(now) > auditMaxFuture ||
		(output == "" && len(rs) != 0) || (output != "" && !validArchiveOutput(output)) {
		return r, errors.New("invalid or expired Linux rule audit archive request")
	}
	r.routes = make(map[string]string, len(rs))
	for _, row := range rs {
		fields, _ := row.(map[string]any)
		key, _ := fields["key"].(string)
		stream, _ := fields["stream"].(string)
		if len(fields) != 2 || !auditKeyPattern.MatchString(key) || !validArchiveStream(stream) || r.routes[key] != "" {
			return r, errors.New("invalid or duplicate Linux rule audit archive route")
		}
		r.routes[key] = stream
	}
	return r, nil
}

func validArchiveOutput(raw string) bool {
	if len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func validArchiveStream(stream string) bool {
	return len(stream) <= 200 && auditArchiveStream.MatchString(stream)
}

func renderAuditArchiveInputs(spool string, state *archiveState) string {
	streams := make(map[string]bool)
	for _, route := range state.Routes {
		streams[route.Stream] = true
	}
	order := make([]string, 0, len(streams))
	for stream := range streams {
		order = append(order, stream)
	}
	slices.Sort(order)
	var fragment strings.Builder
	for _, stream := range order {
		destination := archiveDestination(state.Host, state.Output, stream)
		// Spool segments are immutable and have unique names. Path identity
		// avoids both inode reuse and the minimum size of fingerprint identity.
		fmt.Fprintf(&fragment, "- type: filestream\n  id: djadmin-linux-rule-audit-%s\n  paths: [%s]\n  file_identity.path: ~\n  prospector.scanner.fingerprint.enabled: false\n  close.reader.on_eof: true\n  index: %s\n  pipeline: %s\n  parsers:\n    - ndjson:\n        target: ''\n        overwrite_keys: true\n        document_id: _djadmin_archive_id\n",
			destination, yamlQuote(filepath.Join(spool, destination+"-*.ndjson")), yamlQuote(stream), yamlQuote(stream+"-parse"))
	}
	return fragment.String()
}

type ruleAuditArchive struct {
	root, inputs   string
	logPath        func() (string, error)
	validateMain   func(context.Context, string) error
	openStore      func(string, bool) (*os.File, error)
	openInputs     func(string) (*os.File, error)
	openSource     func(string) (*os.File, error)
	source         *os.File
	sourceID       auditFileID
	sourcePath     string
	verifiedOutput string
}

var linuxRuleArchive = ruleAuditArchive{
	root: archiveRoot, inputs: filebeatInputsDir, logPath: readConfiguredAuditLog, validateMain: checkArchiveFilebeat,
	openStore: openArchiveStore, openInputs: openAuditDirectory, openSource: openArchiveSource,
}

// During a torn cutover the checkpoint can exist before its input fragment.
// Ordinary Filebeat reconciliation must fence output changes in that window too.
func hasConfiguredRuleAuditArchive() (bool, error) {
	dir, err := openArchiveStore(archiveRoot, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	state, err := loadArchiveState(dir)
	return err == nil && len(state.Routes) != 0, err
}

func configureAuditArchive(ctx context.Context, job protocol.Job) protocol.JobResult {
	started := time.Now()
	req, err := parseArchiveRequest(job, started)
	if err == nil {
		filebeatConfigMu.Lock()
		err = linuxRuleArchive.configure(ctx, req)
		filebeatConfigMu.Unlock()
	}
	if err != nil {
		return auditJobResult(ctx, job, started, nil, err)
	}
	return auditJobResult(ctx, job, started, map[string]any{"archive_configured": true}, nil)
}

func checkArchiveFilebeat(ctx context.Context, output string) error {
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
	dir, err := openAuditDirectory(filepath.Dir(filebeatMainConfigPath))
	if err != nil {
		return err
	}
	defer dir.Close()
	config, err := readArchiveTrusted(dir, filepath.Base(filebeatMainConfigPath), 1<<20, false)
	if err != nil || yaml.Unmarshal(config, &main) != nil || !main.Inputs.Enabled || !main.Inputs.Reload ||
		main.Inputs.Path != filebeatInputsDir+"/*.yml" || len(main.Output.Hosts) != 1 || main.Output.Hosts[0] != output {
		return errors.New("Filebeat input reload is disabled or its Elasticsearch output differs")
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "is-active", "--quiet", "filebeat.service").Run(); err != nil {
		return errors.New("Filebeat service is not running")
	}
	user, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=User", "--value", "filebeat.service").Output()
	if serviceUser := strings.TrimSpace(string(user)); err != nil || (serviceUser != "" && serviceUser != "root" && serviceUser != "0") {
		return errors.New("Filebeat service must be able to read the root-only audit archive spool")
	}
	if err := validateFilebeatConfig(ctx, filebeatMainConfigPath); err != nil {
		return errors.New("existing Filebeat configuration failed validation")
	}
	return nil
}

func (a *ruleAuditArchive) configure(ctx context.Context, r archiveRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := a.openStore(a.root, len(r.routes) != 0)
	if errors.Is(err, os.ErrNotExist) && len(r.routes) == 0 {
		return a.applyInput(ctx, "")
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	state, err := loadArchiveState(dir)
	if err != nil {
		if len(r.routes) == 0 {
			// A damaged checkpoint must not prevent an explicit stop. Keep
			// the damaged state for diagnosis and do not claim reconciliation.
			return errors.Join(err, a.applyInput(ctx, ""))
		}
		return err
	}
	if state.Host != "" && state.Host != r.host {
		return errors.New("Linux audit archive state belongs to another host")
	}
	var current *os.File
	if len(r.routes) != 0 {
		if err := a.validateMain(ctx, r.output); err != nil {
			return err
		}
		logFile, err := a.logPath()
		if err != nil {
			return err
		}
		current, err = a.openSource(logFile)
		if err != nil {
			return err
		}
		defer func() {
			if current != nil {
				current.Close()
			}
		}()
		if err := checkArchiveCapacity(dir, nil); err != nil {
			return err
		}
		if len(state.Routes) == 0 {
			if err := state.begin(current, logFile); err != nil {
				return err
			}
		}
	}
	routes := make(map[string]archiveRoute, len(r.routes))
	for key, stream := range r.routes {
		route, exists := state.Routes[key]
		if !exists || state.Output != r.output || route.Stream != stream {
			route = archiveRoute{Stream: stream, After: time.Now().UnixMilli()}
		}
		routes[key] = route
	}
	before := state.Host == r.host && state.Output == r.output && sameArchiveRoutes(state.Routes, routes)
	state.Host, state.Output, state.Routes = r.host, r.output, routes
	content := renderAuditArchiveInputs(a.root, state)
	if content != "" {
		if err := a.checkInputs(ctx, content); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(r.expires) {
		return errors.New("Linux rule audit archive request expired")
	}
	// Remove the raw-log input before exposing any new fragment. Persist
	// intent before fragment publication so startup can finish a torn cutover.
	if err := a.removeLegacyInput(); err != nil {
		return err
	}
	if !before {
		if err := storeArchiveState(dir, state); err != nil {
			return err
		}
	}
	if err := a.applyInput(ctx, content); err != nil {
		return err
	}
	a.verifiedOutput = r.output
	if len(routes) == 0 {
		a.closeSource()
	} else if a.source == nil || a.sourcePath != state.Source.Path || a.sourceID != state.Source.fileID() {
		a.closeSource()
		// Only pin a file if it is the one represented by the checkpoint.
		if id, _, err := archiveSourceStat(current); err == nil && id == state.Source.fileID() {
			a.source, a.sourceID, a.sourcePath, current = current, id, state.Source.Path, nil
		}
	}
	return nil
}

func sameArchiveRoutes(a, b map[string]archiveRoute) bool {
	if len(a) != len(b) {
		return false
	}
	for k, route := range a {
		if b[k] != route {
			return false
		}
	}
	return true
}

func (a *ruleAuditArchive) checkInputs(ctx context.Context, content string) error {
	dir, err := a.openInputs(a.inputs)
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxFilebeatCheckInputs + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) > maxFilebeatCheckInputs {
		return errors.New("Filebeat input directory exceeds inspection limit")
	}
	files := []filebeatConfigFile{{Path: filepath.Join(a.inputs, ruleAuditArchiveInput), Content: content}}
	remaining := maxFilebeatConfigBytes - len(content)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".yml") || isAuditArchiveInput(name) || entry.IsDir() {
			continue
		}
		raw, err := readArchiveTrusted(dir, name, remaining, false)
		if err != nil {
			return fmt.Errorf("inspect existing Filebeat input %q: %w", name, err)
		}
		remaining -= len(raw)
		files = append(files, filebeatConfigFile{Path: filepath.Join(a.inputs, name), Content: string(raw)})
	}
	_, err = checkFilebeatPathsWithArchive(ctx, files, a.root)
	return err
}

func (a *ruleAuditArchive) removeLegacyInput() error {
	dir, err := a.openInputs(a.inputs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return removeArchiveInput(dir, auditArchiveInput)
}

func removeArchiveInput(dir *os.File, name string) error {
	err := unix.Unlinkat(int(dir.Fd()), name, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return dir.Sync()
}

func (a *ruleAuditArchive) applyInput(ctx context.Context, content string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := a.openInputs(a.inputs)
	if errors.Is(err, os.ErrNotExist) && content == "" {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := removeArchiveInput(dir, auditArchiveInput); err != nil {
		return err
	}
	if content == "" {
		return removeArchiveInput(dir, ruleAuditArchiveInput)
	}
	existing, err := readArchiveTrusted(dir, ruleAuditArchiveInput, maxFilebeatConfigBytes, false)
	if err == nil && string(existing) == content {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return archiveAtomicWrite(dir, ruleAuditArchiveInput, []byte(content), false)
}

// RunRuleAuditArchive is tied to the Agent lifetime, not a gRPC job's context.
// The same lock serializes config cutovers, source reads and ordinary Filebeat
// reconciliation. All reads and writes in an iteration have explicit bounds.
func RunRuleAuditArchive(ctx context.Context) {
	a := &linuxRuleArchive
	defer func() {
		filebeatConfigMu.Lock()
		a.closeSource()
		filebeatConfigMu.Unlock()
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var previous string
	var lastReport time.Time
	cutover := false
	for {
		poll, cancel := context.WithTimeout(ctx, 10*time.Second)
		filebeatConfigMu.Lock()
		var err error
		if !cutover && poll.Err() == nil {
			// A legacy host may have no new state yet, especially while its
			// API is offline. Stop the whole-file input before any new capture.
			err = a.removeLegacyInput()
			cutover = err == nil
		}
		if err == nil {
			err = a.tick(poll)
		}
		filebeatConfigMu.Unlock()
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if err.Error() != previous || time.Since(lastReport) >= time.Minute {
				slog.Error("Linux rule audit archive capture", "err", err)
				previous, lastReport = err.Error(), time.Now()
			}
		} else {
			previous = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
