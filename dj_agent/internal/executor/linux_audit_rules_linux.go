//go:build linux

package executor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	auditRulesPath     = "/etc/audit/rules.d"
	auditFragmentLimit = 1024 * 1024
	auditMaxFragments  = 1024
)

type auditFileID struct {
	device, inode uint64
}

func auditID(stat unix.Stat_t) auditFileID {
	return auditFileID{uint64(stat.Dev), uint64(stat.Ino)}
}

func openAuditDirectory(p string) (*os.File, error) {
	dir, _, err := walkAuditDirectory(p, auditStrictDir)
	return dir, err
}

type auditDirectoryPolicy uint8

const (
	auditStrictDir auditDirectoryPolicy = iota
	auditWatchDir
	auditLogDir
)

func (policy auditDirectoryPolicy) permits(stat unix.Stat_t, ancestor bool) bool {
	if policy == auditWatchDir {
		return true
	}
	mask := uint32(0o022)
	// Log search reads pinned files; a root-owned group-writable ancestor
	// (not the audit directory itself) is normal on syslog-managed hosts.
	if policy == auditLogDir && ancestor {
		mask = 0o002
	}
	return stat.Uid == 0 && uint32(stat.Mode)&mask == 0
}

func walkAuditDirectory(p string, policy auditDirectoryPolicy) (*os.File, bool, error) {
	flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return nil, false, err
	}
	trusted := true
	current := "/"
	for component := range strings.SplitSeq(strings.TrimPrefix(p, "/"), "/") {
		if component == "" {
			continue
		}
		current = path.Join(current, component)
		next, openErr := unix.Openat(fd, component, flags, 0)
		unix.Close(fd)
		if openErr != nil {
			return nil, false, &os.PathError{Op: "open", Path: current, Err: openErr}
		}
		fd = next
		var stat unix.Stat_t
		if err := unix.Fstat(fd, &stat); err != nil {
			unix.Close(fd)
			return nil, false, err
		}
		trusted = trusted && stat.Uid == 0 && stat.Mode&0o022 == 0
		if !policy.permits(stat, current != p) {
			unix.Close(fd)
			if policy == auditLogDir && current != p {
				return nil, false, fmt.Errorf("上层目录 %s 的 UID=%d，权限=%04o；要求 root 持有且其他用户不可写", current, stat.Uid, stat.Mode&0o7777)
			}
			return nil, false, fmt.Errorf("目录 %s 的 UID=%d，权限=%04o；要求 root 持有且用户组和其他用户不可写", current, stat.Uid, stat.Mode&0o7777)
		}
	}
	return os.NewFile(uintptr(fd), p), trusted, nil
}

type auditTarget struct {
	fileID   auditFileID
	parentID auditFileID
	trusted  bool
}

func checkAuditTarget(p string, allowMissing bool) (auditTarget, error) {
	dir, trusted, err := walkAuditDirectory(path.Dir(p), auditWatchDir)
	var stat, parent unix.Stat_t
	if err == nil {
		defer dir.Close()
		err = unix.Fstatat(int(dir.Fd()), path.Base(p), &stat, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			err = unix.Fstat(int(dir.Fd()), &parent)
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		if allowMissing {
			return auditTarget{}, nil
		}
		return auditTarget{}, errors.New("目标文件不存在，请在所选主机上确认文件路径")
	case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		return auditTarget{}, errors.New("路径中的父目录不是目录或是符号链接，请填写真实文件路径")
	case errors.Is(err, os.ErrPermission):
		return auditTarget{}, errors.New("Agent 无权检查目标路径，请检查父目录访问权限")
	case err != nil:
		return auditTarget{}, fmt.Errorf("检查目标文件失败：%w", err)
	case stat.Mode&unix.S_IFMT == unix.S_IFLNK:
		return auditTarget{}, errors.New("目标是符号链接，请选择要监控的真实文件")
	case stat.Mode&unix.S_IFMT != unix.S_IFREG:
		return auditTarget{}, errors.New("目标不是普通文件，请选择文件而非目录或设备")
	case stat.Nlink != 1:
		return auditTarget{}, fmt.Errorf("目标文件有 %d 个硬链接，目前仅支持硬链接数为 1 的普通文件", stat.Nlink)
	}
	return auditTarget{fileID: auditID(stat), parentID: auditID(parent), trusted: trusted}, nil
}

type auditRulesDirectory struct {
	*os.File
	owner uint32
}

func openAuditRules() (*auditRulesDirectory, error) {
	dir, err := openAuditDirectory(auditRulesPath)
	if err != nil {
		return nil, errors.New("cannot securely open audit rules.d")
	}
	return &auditRulesDirectory{File: dir, owner: 0}, nil
}

type auditOwnership uint8

const (
	auditUnowned auditOwnership = iota
	auditPersistent
	auditRuntimeOnly
)

func auditArtifact(req auditRequest, mode auditOwnership) (name, contents string) {
	if mode == auditRuntimeOnly {
		return ".djadmin-runtime-" + req.key,
			fmt.Sprintf("# Runtime-only ownership; not an audit rules file\n# -w %s -p %s -k %s\n", req.path, req.permissions, req.key)
	}
	return "70-djadmin-" + req.key + ".rules",
		fmt.Sprintf("# Managed by dj-agent: Linux audit v1\n-w %s -p %s -k %s\n", req.path, req.permissions, req.key)
}

func openAuditRegularAt(dir *os.File, name string) (*os.File, unix.Stat_t, error) {
	var stat unix.Stat_t
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, stat, err
	}
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return nil, stat, errors.New("not a readable regular file")
	}
	return os.NewFile(uintptr(fd), name), stat, nil
}

func readAuditBounded(f *os.File, limit int) (string, error) {
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(b) > limit {
		return "", errors.New("audit file is unreadable or exceeds the size limit")
	}
	return string(b), nil
}

var auditFragmentName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.rules$`)

func (d *auditRulesDirectory) inspect(ctx context.Context, req auditRequest, applying bool) (auditOwnership, error) {
	fd, err := unix.Openat(int(d.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return auditUnowned, errors.New("cannot enumerate audit rules.d")
	}
	entries := os.NewFile(uintptr(fd), ".")
	defer entries.Close()
	names, err := entries.Readdirnames(auditMaxFragments + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > auditMaxFragments {
		return auditUnowned, errors.New("cannot enumerate all audit rule fragments within limit")
	}
	persistentName, persistentContents := auditArtifact(req, auditPersistent)
	runtimeName, runtimeContents := auditArtifact(req, auditRuntimeOnly)
	owned := auditUnowned
	totalLimit := auditFragmentLimit
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return auditUnowned, err
		}
		mode, expected := auditUnowned, ""
		switch name {
		case persistentName:
			mode, expected = auditPersistent, persistentContents
		case runtimeName:
			mode, expected = auditRuntimeOnly, runtimeContents
		}
		if mode == auditUnowned && (!strings.HasSuffix(name, ".rules") || strings.HasPrefix(name, ".")) {
			continue // augenrules only reads visible *.rules
		}
		if mode == auditUnowned && !auditFragmentName.MatchString(name) {
			return auditUnowned, errors.New("audit rules.d contains an unsupported fragment name")
		}
		f, stat, err := openAuditRegularAt(d.File, name)
		if err != nil {
			return auditUnowned, errors.New("audit rules.d contains an unreadable or unsafe fragment")
		}
		content, err := readAuditBounded(f, totalLimit)
		f.Close()
		if err != nil || stat.Uid != d.owner || stat.Mode&0o022 != 0 || stat.Nlink != 1 {
			return auditUnowned, errors.New("audit rules.d contains an unreadable or unsafe fragment")
		}
		totalLimit -= len(content)
		if mode != auditUnowned {
			if owned != auditUnowned || stat.Mode&0o7777 != 0o600 || content != expected {
				return auditUnowned, errors.New("platform audit ownership conflicts with an existing file")
			}
			owned = mode
			continue
		}
		if _, err := inspectAuditRules(strings.Split(content, "\n"), req, false, applying); err != nil {
			return auditUnowned, err
		}
	}
	return owned, nil
}

func (d *auditRulesDirectory) install(req auditRequest, mode auditOwnership, beforeCommit func() error) error {
	if err := beforeCommit(); err != nil {
		return err
	}
	name, content := auditArtifact(req, mode)
	// O_TMPFILE would exclude supported hosts/filesystems lacking it. Create a
	// non-.rules staging name, fsync, then commit with NOREPLACE in the pinned dir.
	temporary := ".dj-audit-stage-" + rand.Text()
	dir := int(d.Fd())
	fd, err := unix.Openat(dir, temporary, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return errors.New("cannot stage audit fragment; verify rules.d permissions")
	}
	f := os.NewFile(uintptr(fd), temporary)
	defer f.Close()
	defer unix.Unlinkat(dir, temporary, 0)
	if err := f.Chmod(0o600); err != nil {
		return errors.New("cannot secure staged audit fragment")
	}
	if _, err := f.WriteString(content); err != nil {
		return errors.New("cannot write staged audit fragment")
	}
	if err := f.Sync(); err != nil {
		return errors.New("cannot sync staged audit fragment")
	}
	if err := beforeCommit(); err != nil {
		return err
	}
	if err := unix.Renameat2(dir, temporary, dir, name, unix.RENAME_NOREPLACE); err != nil {
		return errors.New("cannot install audit fragment without replacing an existing file")
	}
	if err := d.Sync(); err != nil {
		return errors.New("audit fragment installed but directory sync failed")
	}
	return nil
}

func (d *auditRulesDirectory) remove(req auditRequest, mode auditOwnership, beforeCommit func() error) error {
	name, expected := auditArtifact(req, mode)
	f, stat, err := openAuditRegularAt(d.File, name)
	if err != nil {
		return errors.New("cannot verify owned audit fragment before removal")
	}
	defer f.Close()
	content, err := readAuditBounded(f, len(expected))
	if err != nil || stat.Uid != d.owner || stat.Mode&0o7777 != 0o600 || stat.Nlink != 1 || content != expected {
		return errors.New("cannot verify owned audit fragment before removal")
	}
	var current unix.Stat_t
	dir := int(d.Fd())
	if err := unix.Fstatat(dir, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil || auditID(current) != auditID(stat) {
		return errors.New("audit fragment was replaced before removal")
	}
	if err := beforeCommit(); err != nil {
		return err
	}
	if err := unix.Unlinkat(dir, name, 0); err != nil {
		return errors.New("cannot remove owned audit fragment")
	}
	if err := d.Sync(); err != nil {
		return errors.New("audit fragment removed but directory sync failed")
	}
	return nil
}

func auditPathOverlaps(a, b string) bool {
	a = path.Clean(a)
	return a == "/" || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func inspectAuditRules(rules []string, req auditRequest, runtime, applying bool) (bool, error) {
	found := false
	for _, line := range rules {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if runtime && exactAuditWatch(fields, req) {
			if found {
				return false, errors.New("duplicate exact runtime audit watch")
			}
			found = true
			continue
		}
		keyConflict, pathConflict, scoped, suppresses := false, false, false, false
		for i := 0; i < len(fields); i++ {
			f := fields[i]
			if strings.HasPrefix(f, "#") {
				break
			}
			for _, opt := range []string{"-w", "-W", "-k", "-F", "-a", "-A", "-d", "-e", "-R"} {
				v, ok := strings.CutPrefix(f, opt)
				if !ok {
					continue
				}
				if v == "" && i+1 < len(fields) {
					i++
					v = fields[i]
				}
				switch opt {
				case "-w", "-W":
					p := strings.Trim(v, `"'`)
					scoped = scoped || strings.HasPrefix(p, "/")
					pathConflict = pathConflict || auditPathOverlaps(p, req.path)
				case "-k":
					keyConflict = keyConflict || auditHasKey(v, req.key)
				case "-F":
					if key, val, ok := strings.Cut(v, "="); ok {
						val = strings.Trim(val, `"'`)
						switch key {
						case "key":
							keyConflict = keyConflict || auditHasKey(val, req.key)
						case "path", "dir":
							scoped = scoped || strings.HasPrefix(val, "/")
							pathConflict = pathConflict || auditPathOverlaps(val, req.path)
						}
					}
				case "-a", "-A":
					suppresses = suppresses || slices.Contains([]string{"never,task", "task,never", "never,exit", "exit,never"}, v)
				case "-e":
					if applying {
						mode, err := strconv.ParseUint(v, 0, 32)
						if err != nil || mode < 1 || mode > 2 {
							return false, errors.New("persistent audit configuration disables auditing or has an invalid enabled mode")
						}
					}
				case "-R":
					return false, errors.New("nested audit rule files cannot be safely reconciled")
				}
				break
			}
		}
		if keyConflict || applying && pathConflict {
			return false, errors.New("Linux audit key or file path conflicts with another rule")
		}
		if applying && suppresses && !scoped {
			return false, errors.New("an unscoped audit exclusion may suppress the file watch")
		}
	}
	return found, nil
}

func exactAuditWatch(f []string, req auditRequest) bool {
	if len(f) != 6 || f[0] != "-w" || f[1] != req.path {
		return false
	}
	var perms, key string
	for i := 2; i < len(f); i += 2 {
		switch f[i] {
		case "-p":
			perms = f[i+1]
		case "-k":
			key = f[i+1]
		}
	}
	return key == req.key && (perms == req.permissions || perms == "aw" && req.permissions == "wa")
}

func auditHasKey(value, key string) bool {
	return slices.Contains(strings.FieldsFunc(strings.Trim(value, `"'`), func(r rune) bool {
		return r == 1 || r == ','
	}), key)
}
