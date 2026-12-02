//go:build linux

package executor

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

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
	Stream string
	After  int64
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
	for k, route := range s.Routes {
		if !auditKeyPattern.MatchString(k) || !validArchiveStream(route.Stream) {
			return false
		}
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

// Filebeat 8.x does not expose a supported per-file Elasticsearch ACK to the
// Agent. Retain all published segments, never evict on age/size, and fail closed
// with explicit backpressure until an operator verifies delivery and frees space.
func checkArchiveCapacity(dir *os.File, additional map[string][]byte) error {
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
	var bytesUsed int64
	count := 0
	seen := make(map[string]bool)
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
		count++
		bytesUsed += stat.Size
		seen[name] = true
	}
	for name, raw := range additional {
		if !seen[name] {
			count++
			bytesUsed += int64(len(raw))
		}
	}
	if len(names) >= archiveMaxFiles+4 || count > archiveMaxFiles || bytesUsed > archiveMaxSpool ||
		(len(additional) == 0 && (count >= archiveMaxFiles || bytesUsed >= archiveMaxSpool)) {
		return errors.New("Linux rule audit archive spool is full; verify delivery before removing retained segments")
	}
	return nil
}

func flushArchiveOutbox(dir *os.File, state *archiveState) error {
	if len(state.Outbox) == 0 {
		return nil
	}
	if err := checkArchiveCapacity(dir, state.Outbox); err != nil {
		return err
	}
	for name, raw := range state.Outbox {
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
	state.Outbox = nil
	return storeArchiveState(dir, state)
}
