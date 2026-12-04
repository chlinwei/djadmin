//go:build linux

package executor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	archiveReadLimit        = 1 << 20
	archiveRecordLimit      = 64 << 10
	archiveAnchorSize       = 256
	archiveRotationInterval = time.Minute
)

type archiveCheckpoint struct {
	Path        string
	Dev         uint64
	Inode       uint64
	Offset      int64
	Anchor      string
	SkipPartial bool
}

func (c archiveCheckpoint) fileID() auditFileID { return auditFileID{c.Dev, c.Inode} }

func openArchiveSource(path string) (*os.File, error) {
	dir, _, err := walkAuditDirectory(filepath.Dir(path), auditLogDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, _, err := openTrustedAuditLogAt(dir, filepath.Base(path))
	return f, err
}

func archiveSourceStat(f *os.File) (auditFileID, int64, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return auditFileID{}, 0, err
	}
	return auditID(stat), stat.Size, nil
}

func archiveAnchor(f *os.File, offset int64) (string, error) {
	n := min(offset, archiveAnchorSize)
	raw := make([]byte, n)
	if n != 0 {
		if _, err := f.ReadAt(raw, offset-n); err != nil {
			return "", err
		}
	}
	return archiveHash(string(raw)), nil
}

func (s *archiveState) begin(f *os.File, path string) error {
	id, size, err := archiveSourceStat(f)
	if err != nil {
		return err
	}
	next := archiveCheckpoint{Path: path, Dev: id.device, Inode: id.inode, Offset: size}
	next.Anchor, err = archiveAnchor(f, size)
	if err != nil {
		return err
	}
	if size > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], size-1); err != nil {
			return err
		}
		next.SkipPartial = last[0] != '\n'
	}
	s.Source = next
	if len(s.Events.Groups) != 0 {
		slog.Warn("Linux rule audit archive resumed after capture was disabled; unmatched partial groups are not carried across the gap", "groups", len(s.Events.Groups))
	}
	s.Events = archiveAssembler{}
	return nil
}

func (a *ruleAuditArchive) closeSource() {
	if a.source != nil {
		a.source.Close()
		a.source = nil
	}
	a.sourcePath = ""
	a.sourceID = auditFileID{}
}

func (a *ruleAuditArchive) tick(ctx context.Context) error {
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
	if err != nil || state.Host == "" {
		return err
	}
	if now := time.Now(); !now.Before(a.nextRotation) {
		if err := rotateArchiveSegments(dir, state.Outbox); err != nil {
			return err
		}
		a.nextRotation = now.Add(archiveRotationInterval)
	}
	content := renderAuditArchiveInputs(a.root, state)
	if len(state.Routes) != 0 && a.verifiedOutput != state.Output {
		if err := a.validateMain(ctx, state.Output); err != nil {
			return errors.Join(err, a.applyInput(ctx, ""))
		}
		if err := a.checkInputs(ctx, content); err != nil {
			return errors.Join(err, a.applyInput(ctx, ""))
		}
		a.verifiedOutput = state.Output
	}
	if err := a.applyInput(ctx, content); err != nil {
		return err
	}
	if err := flushArchiveOutbox(dir, state); err != nil {
		return err
	}
	if len(state.Routes) == 0 {
		a.closeSource()
		a.verifiedOutput = ""
		return nil
	}
	path, err := a.logPath()
	if err != nil {
		return err
	}
	current, err := a.openSource(path)
	if err != nil {
		return err
	}
	defer func() {
		if current != nil {
			current.Close()
		}
	}()
	id, size, err := archiveSourceStat(current)
	if err != nil {
		return err
	}
	old := state.Source
	var warning error
	source := current
	onPinnedPrevious, contiguous := false, false
	sourceChanged := path != old.Path || id != old.fileID()
	if sourceChanged && a.source != nil && a.sourcePath == old.Path && a.sourceID == old.fileID() {
		// Finish the descriptor we opened when it was current. No rotated
		// filenames are ever opened, including on restart.
		_, previousSize, err := archiveSourceStat(a.source)
		if err != nil {
			return err
		}
		contiguous = previousSize >= old.Offset && archiveAnchorMatches(a.source, old)
		if contiguous && previousSize > old.Offset {
			source, size, onPinnedPrevious = a.source, previousSize, true
		}
	}
	if !onPinnedPrevious {
		if sourceChanged {
			state.Source = archiveCheckpoint{Path: path, Dev: id.device, Inode: id.inode, Anchor: archiveHash("")}
			if !contiguous {
				warning = errors.New("audit current file changed while Agent was not following it; possible source gap, discarding incomplete groups rather than joining across it")
				state.Events = archiveAssembler{}
			}
		}
	}
	c := &state.Source
	if c.Offset > size || !archiveAnchorMatches(source, *c) {
		warning = errors.New("audit current file was truncated or rewritten; possible source gap, discarding incomplete groups rather than joining across it")
		*c = archiveCheckpoint{Path: c.Path, Dev: c.Dev, Inode: c.Inode, Anchor: archiveHash("")}
		state.Events = archiveAssembler{}
	}
	advanced, eof, err := state.readSource(ctx, source, size, time.Now())
	if err != nil {
		return err
	}
	switchPrevious := onPinnedPrevious && (eof || !advanced && size-c.Offset < archiveRecordLimit)
	if switchPrevious {
		// A partial last line in a retired file cannot ever be completed by
		// concatenating it with the first line of the new file.
		if c.Offset != size {
			warning = errors.New("audit rotation left an incomplete raw line; partial events are not carried across the gap")
			state.Events = archiveAssembler{}
		}
		state.Source = archiveCheckpoint{Path: path, Dev: id.device, Inode: id.inode, Anchor: archiveHash("")}
	}
	now := time.Now()
	beforeClose, beforeGroups := state.Events.Closed, len(state.Events.Groups)
	deliveries, err := state.Events.finish(now, eof && !onPinnedPrevious)
	if err != nil {
		return err
	}
	if state.Events.Late != 0 {
		warning = errors.Join(warning, fmt.Errorf("%d audit records arrived after their EOE or completion timeout; not re-associated", state.Events.Late))
		state.Events.Late = 0
	}
	if state.Events.Partial != 0 {
		warning = errors.Join(warning, fmt.Errorf("%d audit event fragments arrived before classification and could not be retained across the checkpoint", state.Events.Partial))
		state.Events.Partial = 0
	}
	if err := state.stage(deliveries); err != nil {
		return err
	}
	if advanced || old != state.Source || beforeClose != state.Events.Closed || beforeGroups != len(state.Events.Groups) || warning != nil {
		if err := storeArchiveState(dir, state); err != nil {
			return err
		}
	}
	if (!onPinnedPrevious || switchPrevious) && (a.source == nil || a.sourcePath != path || id != a.sourceID) {
		a.closeSource()
		a.source, a.sourcePath, a.sourceID, current = current, path, id, nil
	}
	return errors.Join(warning, flushArchiveOutbox(dir, state))
}

func archiveAnchorMatches(f *os.File, c archiveCheckpoint) bool {
	current, err := archiveAnchor(f, c.Offset)
	return err == nil && current == c.Anchor
}

func (s *archiveState) readSource(ctx context.Context, f *os.File, size int64, now time.Time) (bool, bool, error) {
	c := &s.Source
	before := *c
	length := min(size-c.Offset, archiveReadLimit+archiveRecordLimit)
	reader := bufio.NewReaderSize(io.NewSectionReader(f, c.Offset, length), archiveRecordLimit)
	var eof bool
	for c.Offset-before.Offset < archiveReadLimit {
		if err := ctx.Err(); err != nil {
			return false, false, err
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			eof = length == size-before.Offset && len(line) == 0
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			return false, false, errors.New("audit archive record exceeds the maximum length")
		}
		if err != nil {
			return false, false, err
		}
		if c.SkipPartial {
			c.SkipPartial = false
		} else if err := s.Events.accept(string(line[:len(line)-1]), s); err != nil {
			return false, false, err
		}
		c.Offset += int64(len(line))
	}
	if c.Offset == before.Offset {
		return false, eof, nil
	}
	var err error
	c.Anchor, err = archiveAnchor(f, c.Offset)
	if err != nil || !archiveAnchorMatches(f, before) {
		return false, false, errors.New("audit source changed during a capture read")
	}
	s.Events.LastRead = now.UnixMilli()
	return true, eof, nil
}
