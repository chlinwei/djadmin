//go:build linux

package executor

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	archiveStateName = "checkpoint.json"
	archiveMaxState  = 32 << 20
	archiveMaxFiles  = 4096
	archiveMaxSpool  = 256 << 20
)

var archiveSegmentName = regexp.MustCompile(`^[0-9a-f]{64}-[A-Z2-7]{26}\.ndjson$`)
var archiveTempName = regexp.MustCompile(`^\.write-[A-Z2-7]{26}$`)
var archiveDestinationName = regexp.MustCompile(`^[0-9a-f]{64}$`)

type archiveRoute struct {
	Stream       string
	After        int64
	Command      bool   `json:",omitempty"`
	CommandScope string `json:",omitempty"`
	ExecWatch    bool   `json:",omitempty"`
	Syscall      bool   `json:",omitempty"`
}

type archiveDelivery struct {
	destination string
	document    archiveDocument
}

type archiveState struct {
	Version int
	Host    string
	Output  string
	Routes  map[string]archiveRoute
	Source  archiveCheckpoint
	Events  archiveAssembler
	Outbox  map[string][]byte
}

func archiveHash(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

func archiveDestination(host, output, stream string) string {
	return archiveHash(host + "\x00" + output + "\x00" + stream)
}

func openArchiveStore(path string, create bool) (*os.File, error) {
	dir, err := openAuditDirectory(path)
	if errors.Is(err, os.ErrNotExist) && create && path == archiveRoot {
		// Create only beneath a pinned, strictly trusted ancestor. Existing
		// symlinks are rejected by the same no-follow directory walk.
		parent, openErr := openAuditDirectory("/var/lib")
		if openErr != nil {
			return nil, openErr
		}
		defer parent.Close()
		if err = archiveMkdir(parent, "dj-agent", 0o755); err != nil {
			return nil, err
		}
		agent, err := openAuditDirectory(filepath.Dir(path))
		if err != nil {
			return nil, err
		}
		defer agent.Close()
		if err = archiveMkdir(agent, filepath.Base(path), 0o700); err != nil {
			return nil, err
		}
		dir, err = openAuditDirectory(path)
	}
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err != nil || info.Mode().Perm() != 0o700 {
		dir.Close()
		return nil, errors.New("audit archive spool must be a root-only 0700 directory")
	}
	return dir, nil
}

func archiveMkdir(dir *os.File, name string, mode uint32) error {
	err := unix.Mkdirat(int(dir.Fd()), name, mode)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return dir.Sync()
}

func readArchiveTrusted(dir *os.File, name string, limit int, private bool) ([]byte, error) {
	f, stat, err := openAuditRegularAt(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var owner unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &owner); err != nil {
		return nil, err
	}
	mask := uint32(0o022)
	if private {
		mask = 0o077
	}
	if stat.Uid != owner.Uid || stat.Nlink != 1 || stat.Mode&mask != 0 {
		return nil, errors.New("audit archive file has unsafe ownership or permissions")
	}
	if limit < 0 || stat.Size > int64(limit) {
		return nil, errors.New("audit archive file size exceeds limit")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return nil, errors.New("audit archive file could not be read within limit")
	}
	return raw, nil
}

func archiveAtomicWrite(dir *os.File, name string, raw []byte, immutable bool) error {
	dirfd := int(dir.Fd())
	temp := ".write-" + rand.Text()
	fd, err := unix.Openat(dirfd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dirfd, temp, 0)
	f := os.NewFile(uintptr(fd), temp)
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if immutable {
		err = unix.Renameat2(dirfd, temp, dirfd, name, unix.RENAME_NOREPLACE)
	} else {
		err = unix.Renameat(dirfd, temp, dirfd, name)
	}
	if err != nil {
		return err
	}
	return dir.Sync()
}

func loadArchiveState(dir *os.File) (*archiveState, error) {
	raw, err := readArchiveTrusted(dir, archiveStateName, archiveMaxState, true)
	if errors.Is(err, os.ErrNotExist) {
		return &archiveState{Version: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	var state archiveState
	if json.Unmarshal(raw, &state) != nil || !state.valid() {
		return nil, errors.New("Linux rule audit archive checkpoint is invalid")
	}
	state.Events.redactPendingArguments()
	state.Events.discardUnclassified()
	return &state, nil
}

func (s *archiveState) valid() bool {
	if s.Version != 1 || !auditArchiveHost.MatchString(s.Host) || len(s.Routes) > archiveMaxRoutes ||
		(s.Output != "" && !validArchiveOutput(s.Output)) || (len(s.Routes) != 0 && s.Output == "") ||
		len(s.Outbox) > archiveMaxGroups || len(s.Events.Groups) > archiveMaxGroups ||
		len(s.Events.Ended) > archiveMaxGroups || s.Events.Pending < 0 || s.Events.Pending > archiveMaxPending ||
		(s.Source.Path != "" && (!validAuditPath(s.Source.Path) || s.Source.Offset < 0)) {
		return false
	}
	profiles := make(map[string]bool)
	for k, route := range s.Routes {
		if !auditKeyPattern.MatchString(k) || !validArchiveStream(route.Stream) ||
			route.Command && (route.ExecWatch || route.Syscall) || route.ExecWatch && route.Syscall ||
			route.CommandScope != "" && (!route.Command || !validAuditCommandPreset(route.CommandScope) || route.CommandScope == "privileged_exec") {
			return false
		}
		if profile, exists := profiles[route.Stream]; exists && (profile || route.Command) {
			return false
		}
		profiles[route.Stream] = route.Command
	}
	pending := 0
	for _, group := range s.Events.Groups {
		if group == nil || group.Size < 0 || group.Size > archiveMaxEvent || len(group.Records) > archiveMaxRecords {
			return false
		}
		if group.Target != "" && (!archiveDestinationName.MatchString(group.Target) ||
			!auditKeyPattern.MatchString(group.Key) || group.Host != s.Host || !group.Syscall) {
			return false
		}
		if group.Command != nil && (!group.Exec || group.Target == "" || group.Command.ID != group.ID || len(group.Records) != 0 || group.Size != 0) {
			return false
		}
		if group.Projected && (group.Target == "" || group.Command != nil) {
			return false
		}
		pending += group.Size
	}
	if pending != s.Events.Pending {
		return false
	}
	for name, raw := range s.Outbox {
		if !archiveSegmentName.MatchString(name) || len(raw) == 0 || raw[len(raw)-1] != '\n' {
			return false
		}
	}
	return true
}

func storeArchiveState(dir *os.File, state *archiveState) error {
	// A command rule can already be live before it has an archive route.
	// Keep unclassified PATH/CWD in the current batch only, not on disk.
	state.Events.discardUnclassified()
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(raw) > archiveMaxState {
		return errors.New("Linux rule audit archive checkpoint exceeds size limit")
	}
	return archiveAtomicWrite(dir, archiveStateName, raw, false)
}

func (s *archiveState) stage(deliveries []archiveDelivery) error {
	if len(deliveries) == 0 {
		return nil
	}
	batches := make(map[string]*bytes.Buffer)
	for _, delivery := range deliveries {
		if !archiveDestinationName.MatchString(delivery.destination) {
			return errors.New("invalid Linux rule audit spool destination")
		}
		if (delivery.document.Command == nil) == (delivery.document.Message == "") {
			return errors.New("Linux rule audit spool document must contain exactly one event format")
		}
		batch := batches[delivery.destination]
		if batch == nil {
			batch = new(bytes.Buffer)
			batches[delivery.destination] = batch
		}
		encoder := json.NewEncoder(batch)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(delivery.document); err != nil {
			return err
		}
	}
	s.Outbox = make(map[string][]byte, len(batches))
	for destination, data := range batches {
		s.Outbox[destination+"-"+rand.Text()+".ndjson"] = data.Bytes()
	}
	return nil
}

// Rotate only published segments. The checkpoint may reference a partially
// published batch; preserve every file in that batch until publication commits.
func rotateArchiveSegments(dir *os.File, outbox map[string][]byte) (err error) {
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	listing := os.NewFile(uintptr(fd), dir.Name())
	defer listing.Close()
	var owner unix.Stat_t
	if err := unix.Fstat(fd, &owner); err != nil {
		return err
	}
	names, err := listing.Readdirnames(archiveMaxFiles + 4)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(names) >= archiveMaxFiles+4 {
		return errors.New("audit archive spool exceeds the directory inspection limit")
	}
	type segment struct {
		name  string
		size  int64
		mtime unix.Timespec
	}
	var published []segment
	var bytesUsed int64
	var batchBytes int64
	for _, raw := range outbox {
		batchBytes += int64(len(raw))
	}
	if len(outbox) > archiveMaxFiles || batchBytes > archiveMaxSpool {
		return errors.New("Linux rule audit archive batch exceeds spool capacity")
	}
	for _, name := range names {
		if name == archiveStateName {
			continue
		}
		var stat unix.Stat_t
		if err := unix.Fstatat(fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // verified segments may be manually removed
			}
			return err
		}
		if stat.Uid != owner.Uid || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0o077 != 0 || stat.Nlink != 1 {
			return errors.New("audit archive spool contains an unsafe entry")
		}
		if archiveTempName.MatchString(name) {
			// A crash can leave an unpublished temporary copy. Its source is
			// either the previous durable checkpoint or the durable outbox.
			if err := unix.Unlinkat(fd, name, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if !archiveSegmentName.MatchString(name) {
			return errors.New("audit archive spool contains an unexpected entry")
		}
		if raw, pending := outbox[name]; pending {
			if stat.Size != int64(len(raw)) {
				return errors.New("audit archive spool segment differs from its durable outbox")
			}
			continue
		}
		published = append(published, segment{name, stat.Size, stat.Mtim})
		bytesUsed += stat.Size
	}
	count := len(published) + len(outbox)
	bytesUsed += batchBytes
	if count <= archiveMaxFiles && bytesUsed <= archiveMaxSpool {
		return nil
	}
	slices.SortFunc(published, func(a, b segment) int {
		if a.mtime.Sec != b.mtime.Sec {
			return cmp.Compare(a.mtime.Sec, b.mtime.Sec)
		}
		if a.mtime.Nsec != b.mtime.Nsec {
			return cmp.Compare(a.mtime.Nsec, b.mtime.Nsec)
		}
		return cmp.Compare(a.name, b.name)
	})
	var removed int
	var freed int64
	defer func() {
		if removed != 0 {
			err = errors.Join(err, dir.Sync())
			slog.Warn("Linux rule audit archive rotated old segments without ingestion confirmation",
				"segments", removed, "bytes", freed)
		}
	}()
	for _, file := range published {
		if count <= archiveMaxFiles && bytesUsed <= archiveMaxSpool {
			break
		}
		if err := unix.Unlinkat(fd, file.name, 0); err == nil {
			removed++
			freed += file.size
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("rotate Linux audit archive segment %q: %w", file.name, err)
		}
		count--
		bytesUsed -= file.size
	}
	return nil
}

func flushArchiveOutbox(dir *os.File, state *archiveState) error {
	if len(state.Outbox) == 0 {
		return nil
	}
	if err := publishArchiveOutbox(dir, state.Outbox); err != nil {
		return err
	}
	state.Outbox = nil
	return storeArchiveState(dir, state)
}

// Filter by the embedded key, not the filename: old streams may contain
// several rules, and the same rule may have used several destinations.
func filterRevokedArchiveSegment(name string, raw []byte, keys map[string]bool) (string, []byte, error) {
	var keep []byte
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var doc struct {
			Key string `json:"audit_archive_key"`
		}
		if json.Unmarshal(line, &doc) != nil || !auditKeyPattern.MatchString(doc.Key) {
			return "", nil, fmt.Errorf("invalid audit archive record in %q", name)
		}
		if !keys[doc.Key] {
			keep = append(append(keep, line...), '\n')
		}
	}
	if bytes.Equal(raw, keep) {
		return name, raw, nil
	}
	if len(keep) == 0 {
		return "", nil, nil
	}
	// Filebeat tracks immutable segments by path. A deterministic new path
	// lets a retry find the same replacement without overwriting it.
	hash := sha256.New()
	io.WriteString(hash, name)
	hash.Write(keep)
	id := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash.Sum(nil)[:16])
	return name[:64] + "-" + id + ".ndjson", keep, nil
}

func cleanRevokedArchiveSegments(ctx context.Context, dir *os.File, keys map[string]bool) error {
	list, err := dir.Readdirnames(archiveMaxFiles + 4)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(list) >= archiveMaxFiles+4 {
		return errors.New("audit archive spool exceeds the directory inspection limit")
	}
	for _, name := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !archiveSegmentName.MatchString(name) {
			if strings.HasSuffix(name, ".ndjson") {
				return fmt.Errorf("unexpected audit archive segment %q", name)
			}
			continue
		}
		raw, err := readArchiveTrusted(dir, name, archiveMaxState, true)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		replacement, keep, err := filterRevokedArchiveSegment(name, raw, keys)
		if err != nil {
			return err
		}
		if replacement == name {
			continue
		}
		if replacement != "" {
			err := archiveAtomicWrite(dir, replacement, keep, true)
			if errors.Is(err, os.ErrExist) {
				existing, err := readArchiveTrusted(dir, replacement, len(keep), true)
				if err != nil {
					return err
				}
				if !bytes.Equal(existing, keep) {
					return fmt.Errorf("replacement audit archive segment %q differs", replacement)
				}
			} else if err != nil {
				return err
			}
		}
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := dir.Sync(); err != nil {
			return err
		}
	}
	return nil
}

func publishArchiveOutbox(dir *os.File, outbox map[string][]byte) error {
	if err := rotateArchiveSegments(dir, outbox); err != nil {
		return err
	}
	for name, raw := range outbox {
		existing, err := readArchiveTrusted(dir, name, len(raw), true)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := archiveAtomicWrite(dir, name, raw, true); err != nil {
				return err
			}
		case err != nil:
			return err
		case !bytes.Equal(existing, raw):
			return errors.New("audit archive spool segment differs from its durable outbox")
		}
	}
	// A crash between segment publication and this checkpoint replays the
	// same names, verifies existing bytes, and never overwrites a segment.
	return nil
}
