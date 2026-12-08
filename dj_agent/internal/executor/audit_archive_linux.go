//go:build linux

package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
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
	routes       map[string]archiveRoute
	runtime      []auditRequest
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
	r.routes = make(map[string]archiveRoute, len(rs))
	profiles := make(map[string]bool)
	for _, row := range rs {
		fields, _ := row.(map[string]any)
		key, _ := fields["key"].(string)
		stream, _ := fields["stream"].(string)
		if !auditKeyPattern.MatchString(key) || !validArchiveStream(stream) || r.routes[key].Stream != "" {
			return r, errors.New("invalid or duplicate Linux rule audit archive route")
		}
		route := archiveRoute{Stream: stream}
		if typed, present := fields["directory"]; present {
			config, _ := typed.(map[string]any)
			path, _ := config["path"].(string)
			perms, _ := config["permissions"].(string)
			if len(fields) != 3 || len(config) != 2 || !validAuditPath(path) || !validAuditPermissions(perms) ||
				perms == "x" && !nativeAuditSyscallsSupported() {
				return r, errors.New("invalid directory audit archive route")
			}
			route.ExecWatch = perms == "x"
			r.runtime = append(r.runtime, auditRequest{directory: true, key: key, path: path, permissions: perms})
		} else if value, present := fields["exec_file"]; present {
			path, _ := value.(string)
			if len(fields) != 3 || !validAuditPath(path) || !nativeAuditSyscallsSupported() {
				return r, errors.New("invalid file execution audit archive route")
			}
			route.ExecWatch = true
			r.runtime = append(r.runtime, auditRequest{key: key, path: path, permissions: "x"})
		} else if preset, present := fields["command"]; present {
			scope, _ := preset.(string)
			if len(fields) != 3 || !validAuditCommandPreset(scope) || !nativeAuditSyscallsSupported() {
				return r, errors.New("invalid command audit archive route")
			}
			route.Command = true
			route.CommandScope = auditCommandScope(scope)
			r.runtime = append(r.runtime, auditRequest{command: true, commandPreset: route.CommandScope, key: key})
		} else if config, present := fields["permission"]; present {
			watch := auditRequest{key: key}
			if len(fields) != 3 || !watch.parsePermissionConfig(config) || watch.ownershipChanges != "" && !nativeAuditSyscallsSupported() {
				return r, errors.New("invalid permission audit archive route")
			}
			r.runtime = append(r.runtime, watch)
		} else if config, present := fields["syscall"]; present {
			watch := parseAuditSyscallConfig(config)
			if len(fields) != 3 || watch == nil || watch.architecture != nativeAuditArchitecture() {
				return r, errors.New("invalid syscall audit archive route")
			}
			route.Syscall = true
			r.runtime = append(r.runtime, auditRequest{key: key, syscall: watch})
		} else if len(fields) != 2 {
			return r, errors.New("invalid Linux rule audit archive route fields")
		}
		if command, exists := profiles[stream]; exists && (command || route.Command) {
			return r, errors.New("command audit archive stream must have one exclusive route")
		}
		profiles[stream] = route.Command
		r.routes[key] = route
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
		streams[route.Stream] = route.Command
	}
	order := make([]string, 0, len(streams))
	for stream := range streams {
		order = append(order, stream)
	}
	slices.Sort(order)
	var fragment strings.Builder
	for _, stream := range order {
		destination := archiveDestination(state.Host, state.Output, stream)
		var pipeline string
		if !streams[stream] {
			pipeline = "  pipeline: " + yamlQuote(stream+"-parse") + "\n"
		}
		// Command streams enforce their parser as an Elasticsearch final pipeline.
		// Spool segments are immutable and have unique names. Path identity
		// avoids both inode reuse and the minimum size of fingerprint identity.
		fmt.Fprintf(&fragment, "- type: filestream\n  id: djadmin-linux-rule-audit-%s\n  paths: [%s]\n  file_identity.path: ~\n  prospector.scanner.fingerprint.enabled: false\n  close.reader.on_eof: true\n  index: %s\n%s  parsers:\n    - ndjson:\n        target: ''\n        overwrite_keys: true\n        document_id: _djadmin_archive_id\n",
			destination, yamlQuote(filepath.Join(spool, destination+"-*.ndjson")), yamlQuote(stream), pipeline)
	}
	return fragment.String()
}

type ruleAuditArchive struct {
	root, inputs, businessInputs string
	logPath                      func() (string, error)
	validateMain                 func(context.Context, string) error
	openStore                    func(string, bool) (*os.File, error)
	openInputs                   func(string) (*os.File, error)
	openSource                   func(string) (*os.File, error)
	source                       *os.File
	sourceID                     auditFileID
	sourcePath                   string
	verifiedOutput               string
	nextRotation                 time.Time
}

var linuxRuleArchive = ruleAuditArchive{
	root: archiveRoot, inputs: filebeatAuditDir, businessInputs: filebeatInputsDir, logPath: readConfiguredAuditLog, validateMain: checkArchiveFilebeat,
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
		ctx, cancel := context.WithDeadline(ctx, req.expires)
		defer cancel()
		host := linuxAuditHost{run: runAuditCommand, openRules: openAuditRules}
		err = configureAuditArchiveRoutes(ctx, req, host, linuxRuleArchive.configure)
	}
	if err != nil {
		return auditJobResult(ctx, job, started, nil, err)
	}
	return auditJobResult(ctx, job, started, map[string]any{"archive_configured": true}, nil)
}

func configureAuditArchiveRoutes(ctx context.Context, req archiveRequest, host linuxAuditHost, configure func(context.Context, archiveRequest) error) error {
	var inactive error
	if len(req.runtime) != 0 {
		// Runtime rule revocation takes the same lock before removing ownership
		// and cleaning the spool. A delayed request cannot restore that route.
		select {
		case auditMutationLock <- struct{}{}:
			defer func() { <-auditMutationLock }()
		case <-ctx.Done():
			return ctx.Err()
		}
		rules, err := host.runtimeRules(ctx)
		if err != nil {
			return err
		}
		dir, err := host.openRules()
		if err != nil {
			return err
		}
		defer dir.Close()
		req.routes = maps.Clone(req.routes)
		for _, watch := range req.runtime {
			owned, err := dir.inspect(ctx, watch, false)
			if err != nil {
				return err
			}
			active, err := inspectAuditRules(rules, watch, true, false)
			if err != nil {
				return err
			}
			ownedMode := owned == auditRuntimeOnly || watch.permissions == "x" && !watch.directory && owned == auditPersistent
			if !ownedMode || !active {
				delete(req.routes, watch.key)
				inactive = errors.Join(inactive, fmt.Errorf("archive key %s lacks a verified runtime rule", watch.key))
			}
		}
		if len(req.routes) == 0 {
			req.output = ""
		}
	}
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	return errors.Join(inactive, configure(ctx, req))
}

func (a *ruleAuditArchive) revoke(ctx context.Context, keys map[string]bool) error {
	filebeatConfigMu.Lock()
	defer filebeatConfigMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := a.openStore(a.root, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	state, err := loadArchiveState(dir)
	if err != nil {
		return err
	}
	for key := range keys {
		delete(state.Routes, key)
	}
	for id, group := range state.Events.Groups {
		if keys[group.Key] {
			state.Events.Pending -= group.Size
			delete(state.Events.Groups, id)
		}
	}
	outbox := make(map[string][]byte, len(state.Outbox))
	for name, raw := range state.Outbox {
		replacement, keep, err := filterRevokedArchiveSegment(name, raw, keys)
		if err != nil {
			return err
		}
		if replacement != "" {
			outbox[replacement] = keep
		}
	}
	state.Outbox = outbox
	// Commit the filtered outbox before touching published segments so a
	// restart cannot republish deleted data from the old checkpoint.
	if state.Host != "" {
		if err := storeArchiveState(dir, state); err != nil {
			return err
		}
		if err := a.applyInput(ctx, renderAuditArchiveInputs(a.root, state)); err != nil {
			return err
		}
	}
	return cleanRevokedArchiveSegments(ctx, dir, keys)
}

func checkArchiveFilebeat(ctx context.Context, output string) error {
	dir, err := openAuditDirectory(filepath.Dir(filebeatMainConfigPath))
	if err != nil {
		return err
	}
	defer dir.Close()
	config, err := readArchiveTrusted(dir, filepath.Base(filebeatMainConfigPath), 1<<20, false)
	if err != nil {
		return fmt.Errorf("read Filebeat main configuration: %w", err)
	}
	if err := checkArchiveFilebeatSettings(config, output); err != nil {
		return err
	}
	if err := checkFilebeatInputLayout(filebeatInputsGlob); err != nil {
		return err
	}
	if err := checkArchiveFilebeatService(ctx, runAuditCommand); err != nil {
		return err
	}
	if err := validateFilebeatConfig(ctx, filebeatMainConfigPath); err != nil {
		return fmt.Errorf("existing Filebeat configuration failed validation: %w", err)
	}
	return nil
}

func checkArchiveFilebeatService(ctx context.Context, run func(context.Context, string, ...string) (auditCommandResult, error)) error {
	// Older systemctl does not support --value and may omit an unset User.
	host := linuxAuditHost{run: run}
	out, err := host.checkedCommand(ctx, systemctl, "--no-pager", "--full", "show", "filebeat.service")
	if err != nil {
		return fmt.Errorf("cannot inspect Filebeat service properties: %w", err)
	}
	props := systemdUnitProperties(out)
	if props["LoadState"] != "loaded" || props["ActiveState"] != "active" {
		return errors.New("Filebeat service is not loaded and active")
	}
	user, dynamic := props["User"], props["DynamicUser"]
	if (user != "" && user != "root" && user != "0") || (dynamic != "" && dynamic != "no") {
		return errors.New("Filebeat service must run as root to read the archive spool")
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
		if len(state.Routes) == 0 {
			if err := state.begin(current, logFile); err != nil {
				return err
			}
		}
	}
	routes := make(map[string]archiveRoute, len(r.routes))
	for key, requested := range r.routes {
		route, exists := state.Routes[key]
		if !exists || state.Output != r.output || route.Stream != requested.Stream || route.Command != requested.Command ||
			route.CommandScope != requested.CommandScope || route.ExecWatch != requested.ExecWatch || route.Syscall != requested.Syscall {
			route = requested
			route.After = time.Now().UnixMilli()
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
	if len(routes) != 0 {
		if err := rotateArchiveSegments(dir, state.Outbox); err != nil {
			return err
		}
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
	file := filebeatConfigFile{Path: filepath.Join(a.inputs, ruleAuditArchiveInput), Content: content}
	dir, err := a.openInputs(a.businessInputs)
	if errors.Is(err, os.ErrNotExist) {
		_, err := checkFilebeatPathsWithArchive(ctx, []filebeatConfigFile{file}, a.root)
		return err
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	// Skip only the audit fragments being replaced; the SSH archive, if
	// present, is owned by a different action and must take part in the check.
	if _, err := readArchiveTrusted(dir, ruleAuditArchiveInput, maxFilebeatConfigBytes, false); err == nil {
		return errors.New("remove the old Linux rule audit fragment from inputs.d before enabling its replacement")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect old Linux rule audit input: %w", err)
	}
	return checkArchiveInputConflicts(ctx, dir, []filebeatConfigFile{file}, a.root, isAuditArchiveInput)
}

func checkArchiveInputConflicts(ctx context.Context, dir *os.File, files []filebeatConfigFile, spool string, skip func(string) bool) error {
	entries, err := dir.ReadDir(maxFilebeatCheckInputs + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) > maxFilebeatCheckInputs {
		return errors.New("Filebeat input directory exceeds inspection limit")
	}
	remaining := maxFilebeatConfigBytes
	for _, file := range files {
		remaining -= len(file.Content)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".yml") || skip(name) || entry.IsDir() {
			continue
		}
		raw, err := readArchiveTrusted(dir, name, remaining, false)
		if err != nil {
			return fmt.Errorf("inspect existing Filebeat input %q: %w", name, err)
		}
		remaining -= len(raw)
		files = append(files, filebeatConfigFile{Path: filepath.Join(dir.Name(), name), Content: string(raw)})
	}
	_, err = checkFilebeatPathsWithArchive(ctx, files, spool)
	return err
}

func (a *ruleAuditArchive) removeLegacyInput() error {
	dir, err := a.openInputs(a.businessInputs)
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
	if content == "" {
		if err := a.removeLegacyInput(); err != nil {
			return err
		}
	}
	dir, err := a.openInputs(a.inputs)
	if errors.Is(err, os.ErrNotExist) {
		if content == "" {
			return nil
		}
		parent, openErr := a.openInputs(filepath.Dir(a.inputs))
		if openErr != nil {
			return openErr
		}
		defer parent.Close()
		if err := archiveMkdir(parent, filepath.Base(a.inputs), 0o755); err != nil {
			return fmt.Errorf("create Filebeat audit input directory: %w", err)
		}
		dir, err = a.openInputs(a.inputs)
	}
	if err != nil {
		return err
	}
	defer dir.Close()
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
