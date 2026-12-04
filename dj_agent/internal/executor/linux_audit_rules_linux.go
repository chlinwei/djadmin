//go:build linux

package executor

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	auditRulesPath       = "/etc/audit/rules.d"
	auditFragmentLimit   = 1024 * 1024
	auditMaxFragments    = 1024
	fchmodat2AuditNumber = "452"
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
	missing  bool
}

func checkAuditTarget(p string, allowMissingParent bool) (auditTarget, error) {
	dir, trusted, err := walkAuditDirectory(path.Dir(p), auditWatchDir)
	var stat, parent unix.Stat_t
	missing := false
	if errors.Is(err, os.ErrNotExist) {
		if allowMissingParent {
			return auditTarget{}, nil
		}
		return auditTarget{}, errors.New("目标文件的父目录不存在，请先创建父目录")
	}
	if err == nil {
		defer dir.Close()
		err = unix.Fstatat(int(dir.Fd()), path.Base(p), &stat, unix.AT_SYMLINK_NOFOLLOW)
		missing = errors.Is(err, os.ErrNotExist)
		if err == nil || missing {
			err = unix.Fstat(int(dir.Fd()), &parent)
		}
	}
	switch {
	case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		return auditTarget{}, errors.New("路径中的父目录不是目录或是符号链接，请填写真实文件路径")
	case errors.Is(err, os.ErrPermission):
		return auditTarget{}, errors.New("Agent 无权检查目标路径，请检查父目录访问权限")
	case err != nil:
		return auditTarget{}, fmt.Errorf("检查目标文件失败：%w", err)
	case missing:
		return auditTarget{parentID: auditID(parent), trusted: trusted, missing: true}, nil
	case stat.Mode&unix.S_IFMT == unix.S_IFLNK:
		return auditTarget{}, errors.New("目标是符号链接，请选择要监控的真实文件")
	case stat.Mode&unix.S_IFMT != unix.S_IFREG:
		return auditTarget{}, errors.New("目标不是普通文件，请选择文件而非目录或设备")
	case stat.Nlink != 1:
		return auditTarget{}, fmt.Errorf("目标文件有 %d 个硬链接，目前仅支持硬链接数为 1 的普通文件", stat.Nlink)
	}
	return auditTarget{fileID: auditID(stat), parentID: auditID(parent), trusted: trusted}, nil
}

func checkAuditTree(p string, requireTrusted bool) (auditTarget, error) {
	// Ordinary directory watches are runtime-only; writable paths do not
	// become boot-time configuration or relax the sensitive presets.
	policy := auditWatchDir
	if requireTrusted {
		policy = auditStrictDir
	}
	dir, trusted, err := walkAuditDirectory(p, policy)
	if err != nil {
		return auditTarget{}, fmt.Errorf("检查审计目录失败：%w", err)
	}
	defer dir.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return auditTarget{}, fmt.Errorf("读取审计目录身份失败：%w", err)
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &fs); err != nil {
		return auditTarget{}, fmt.Errorf("识别审计目录文件系统失败：%w", err)
	}
	switch uint32(fs.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC:
	default:
		return auditTarget{}, errors.New("审计目录仅支持 ext 系列或 XFS 本地文件系统")
	}
	mounts, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return auditTarget{}, fmt.Errorf("读取审计目录挂载信息失败：%w", err)
	}
	defer mounts.Close()
	if err := checkAuditTreeMounts(mounts, p); err != nil {
		return auditTarget{}, err
	}
	return auditTarget{fileID: auditID(stat), trusted: trusted}, nil
}

func checkAuditTreeMounts(mounts io.Reader, target string) error {
	reader := &io.LimitedReader{R: mounts, N: auditFragmentLimit + 1}
	scanner := bufio.NewScanner(reader)
	seen := false
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 || !strings.HasPrefix(fields[4], "/") {
			return errors.New("无法识别审计目录挂载信息")
		}
		seen = true
		// Target paths are ASCII without mountinfo escape characters.
		if strings.HasPrefix(fields[4], target+"/") {
			return errors.New("审计目录下存在独立挂载点，请缩小审计范围")
		}
	}
	if err := scanner.Err(); err != nil || reader.N == 0 || !seen {
		return errors.New("无法完整读取审计目录挂载信息")
	}
	return nil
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
	rules := make([]string, 0, max(1, len(req.accountTargets)))
	for _, part := range req.ruleParts() {
		rules = append(rules, strings.Join(part.mutationArgs(true), " "))
	}
	if mode == auditRuntimeOnly {
		return ".djadmin-runtime-" + req.key,
			"# Runtime-only ownership; not an audit rules file\n# " + strings.Join(rules, "\n# ") + "\n"
	}
	return "70-djadmin-" + req.key + ".rules",
		"# Managed by dj-agent: Linux audit v1\n" + strings.Join(rules, "\n") + "\n"
}

func (req auditRequest) ruleParts() []auditRequest {
	if len(req.accountTargets) == 0 {
		return []auditRequest{req}
	}
	parts := make([]auditRequest, 0, len(req.accountTargets))
	for _, target := range req.accountTargets {
		parts = append(parts, auditRequest{key: req.key, path: target, permissions: "wa", directory: target == "/etc/sudoers.d", accountPart: true})
	}
	return parts
}

func (req auditRequest) mutationArgs(apply bool) []string {
	if req.directory || req.command || req.syscall != nil || req.ownershipChanges != "" {
		option := "-d"
		if apply {
			option = "-a"
		}
		if req.command {
			return auditSyscallArgs(option, req.key, []string{"execve", "execveat"}, commandAuditFilters(req.commandPreset))
		}
		if req.syscall != nil {
			return auditSyscallArgs(option, req.key, req.syscall.names, req.syscall.filters)
		}
		if req.ownershipChanges != "" {
			return auditSyscallArgs(option, req.key, req.ownershipSyscalls(), req.ownershipFilters())
		}
		return []string{option, "always,exit", "-S", "all", "-F", "dir=" + req.path, "-F", "perm=" + req.permissions, "-F", "key=" + req.key}
	}
	option := "-W"
	if apply {
		option = "-w"
	}
	return []string{option, req.path, "-p", req.permissions, "-k", req.key}
}

func auditSyscallArgs(option, key string, calls, filters []string) []string {
	// auditctl resolves syscall names using the preceding architecture field.
	args := []string{option, "always,exit", "-F", filters[0], "-S", strings.Join(calls, ",")}
	for _, filter := range filters[1:] {
		args = append(args, "-F", filter)
	}
	return append(args, "-F", "key="+key)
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
	if !path.IsAbs(a) || !path.IsAbs(b) {
		return false
	}
	a = path.Clean(a)
	return a == "/" || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func inspectAuditRules(rules []string, req auditRequest, runtime, applying bool) (bool, error) {
	present, err := inspectAuditRuleSet(rules, req.ruleParts(), runtime, applying)
	return err == nil && !slices.Contains(present, false), err
}

func inspectAuditRuleSet(rules []string, parts []auditRequest, runtime, applying bool) ([]bool, error) {
	present := make([]bool, len(parts))
	for _, line := range rules {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		matched := false
		if runtime {
			for i, part := range parts {
				if exactRuntimeAuditRule(fields, part) {
					if present[i] {
						return nil, errors.New("duplicate exact runtime audit watch")
					}
					present[i], matched = true, true
					break
				}
			}
		}
		if !matched {
			for _, part := range parts {
				if err := checkAuditRuleConflict(fields, part, applying); err != nil {
					return nil, err
				}
			}
		}
	}
	return present, nil
}

func exactRuntimeAuditRule(fields []string, req auditRequest) bool {
	// auditctl can render an explicit directory filter as -w; mutation
	// still requires typed ownership and uses -F dir.
	if req.command {
		return exactCommandAuditRule(fields, req.key, req.commandPreset)
	}
	if req.syscall != nil {
		return exactAuditSyscallRule(fields, req.key, req.syscall.names, req.syscall.filters...)
	}
	if req.ownershipChanges != "" {
		return exactAuditSyscallRule(fields, req.key, req.ownershipSyscalls(), req.ownershipFilters()...)
	}
	return exactAuditWatch(fields, req) || req.directory && exactAuditTree(fields, req)
}

func (req auditRequest) ownershipFilters() []string {
	field := "path="
	if req.directory {
		field = "dir="
	}
	return []string{"arch=b64", field + req.path}
}

func (req auditRequest) ownershipSyscalls() []string {
	var calls []string
	if req.ownershipChanges != "owner" {
		if runtime.GOARCH == "amd64" {
			calls = append(calls, "chmod")
		}
		// 452 is fchmodat2 on both ABIs; older libaudit accepts numeric IDs
		// but may not yet resolve the syscall name.
		calls = append(calls, "fchmod", "fchmodat", fchmodat2AuditNumber)
	}
	if req.ownershipChanges != "mode" {
		if runtime.GOARCH == "amd64" {
			calls = append(calls, "chown", "lchown")
		}
		calls = append(calls, "fchown", "fchownat")
	}
	return calls
}

func checkAuditRuleConflict(fields []string, req auditRequest, applying bool) error {
	keyConflict, pathConflict, scoped, suppresses, exitFilter := false, false, false, false, false
	hasSyscall, execOnly, execOverlap, dataPermissions := false, true, false, false
	syscallOverlap := false
	var managedKey, excludesEvents bool
	var numericFchmodat2, nativeArch bool
	recordKeys := func(value string) {
		for _, key := range strings.FieldsFunc(strings.Trim(value, `"'`), func(r rune) bool {
			return r == 1 || r == ','
		}) {
			keyConflict = keyConflict || key == req.key
			managedKey = managedKey || auditKeyPattern.MatchString(key)
		}
	}
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if strings.HasPrefix(f, "#") {
			break
		}
		for _, opt := range []string{"-w", "-W", "-k", "-F", "-a", "-A", "-d", "-e", "-R", "-q", "-t", "-S", "-p"} {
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
				pathConflict = pathConflict || !req.command && auditPathOverlaps(p, req.path)
			case "-p":
				dataPermissions = nonExecAuditPermissions(v)
			case "-S":
				hasSyscall = true
				for name := range strings.SplitSeq(v, ",") {
					isExec := name == "execve" || name == "execveat"
					execOnly = execOnly && isExec
					numericFchmodat2 = numericFchmodat2 || name == fchmodat2AuditNumber
					execOverlap = execOverlap || isExec || name == "" || name == "all" ||
						name != fchmodat2AuditNumber && name[0] >= '0' && name[0] <= '9'
					if req.syscall != nil {
						syscallOverlap = syscallOverlap || name == "" || name == "all" ||
							name[0] >= '0' && name[0] <= '9' || slices.Contains(req.syscall.names, name)
					}
				}
			case "-k":
				recordKeys(v)
			case "-F":
				if key, val, ok := strings.Cut(v, "="); ok {
					val = strings.Trim(val, `"'`)
					switch key {
					case "arch":
						nativeArch = val == "b64" && nativeAuditSyscallsSupported()
					case "key":
						recordKeys(val)
					case "path", "dir":
						scoped = scoped || strings.HasPrefix(val, "/")
						pathConflict = pathConflict || !req.command && auditPathOverlaps(val, req.path)
					case "perm":
						dataPermissions = nonExecAuditPermissions(val)
					}
				}
			case "-a", "-A":
				suppresses = suppresses || slices.Contains([]string{"never,task", "task,never", "never,exit", "exit,never"}, v)
				exitFilter = exitFilter || slices.Contains([]string{"always,exit", "exit,always", "never,exit", "exit,never"}, v)
				excludesEvents = excludesEvents || slices.Contains([]string{"never,exclude", "exclude,never", "never,filesystem", "filesystem,never"}, v)
			case "-q", "-t":
				if req.directory && applying {
					return errors.New("existing audit mount rules prevent verification of directory scope")
				}
			case "-e":
				if applying {
					mode, err := strconv.ParseUint(v, 0, 32)
					if err != nil || mode < 1 || mode > 2 {
						return errors.New("persistent audit configuration disables auditing or has an invalid enabled mode")
					}
				}
			case "-R":
				return errors.New("nested audit rule files cannot be safely reconciled")
			}
			break
		}
	}
	// Scope conflict checks to the reserved key namespace. A key alone never
	// authorizes mutation; exact runtime and artifact ownership checks do that.
	if !managedKey {
		return nil
	}
	if applying && excludesEvents && (req.directory || req.command || req.accountPart || req.syscall != nil || req.ownershipChanges != "") {
		return errors.New("an audit exclusion may suppress typed audit events")
	}
	if keyConflict || applying && pathConflict {
		return errors.New("Linux audit key or target path conflicts with another rule")
	}
	if req.syscall != nil {
		if len(req.syscall.names) == 1 && req.syscall.names[0] == "mount" && isPathPermissionWatch(fields) {
			return nil
		}
		if applying && (suppresses && !exitFilter || (exitFilter || scoped) && (!hasSyscall || syscallOverlap)) {
			return errors.New("an existing audit rule or watch may intercept a selected syscall")
		}
		return nil
	}
	if applying && !req.command && suppresses && !scoped && !(req.directory && hasSyscall && execOnly) {
		return errors.New("an unscoped audit exclusion may suppress the file watch")
	}
	if (req.directory || req.accountPart || req.ownershipChanges != "") && applying && exitFilter && !scoped &&
		!(hasSyscall && execOnly) {
		return errors.New("an unscoped exit filter may take precedence over the typed path rule")
	}
	if (req.command || req.permissions == "x") && applying && (suppresses && !exitFilter ||
		(exitFilter || scoped) && (!hasSyscall || execOverlap || numericFchmodat2 && !nativeArch) && !dataPermissions &&
			(!req.command || !disjointCommandAuditRule(fields, req))) {
		return errors.New("an existing audit rule may intercept command executions")
	}
	return nil
}

func isPathPermissionWatch(fields []string) bool {
	// Linux audit permission matching does not classify mount as r, w, x or a.
	if (len(fields) != 4 && len(fields) != 6) || fields[0] != "-w" || !path.IsAbs(fields[1]) {
		return false
	}
	var permissions, key string
	for i := 2; i < len(fields); i += 2 {
		switch {
		case fields[i] == "-p" && permissions == "":
			permissions = fields[i+1]
		case fields[i] == "-k" && key == "":
			key = fields[i+1]
		default:
			return false
		}
	}
	return permissions != "" && strings.Trim(permissions, "rwxa") == "" && (len(fields) == 4 || key != "")
}

func exactAuditTree(fields []string, req auditRequest) bool {
	if len(fields) != 8 && len(fields) != 10 || fields[0] != "-a" ||
		fields[1] != "always,exit" && fields[1] != "exit,always" {
		return false
	}
	var dir, perm, key string
	all := false
	for i := 2; i < len(fields); i += 2 {
		if fields[i] == "-S" && fields[i+1] == "all" && !all {
			all = true
			continue
		}
		if fields[i] == "-k" && key == "" {
			key = fields[i+1]
			continue
		}
		if fields[i] != "-F" {
			return false
		}
		name, value, _ := strings.Cut(fields[i+1], "=")
		if value == "" {
			return false
		}
		switch {
		case name == "dir" && dir == "":
			dir = value
		case name == "perm" && perm == "":
			perm = value
		case name == "key" && key == "":
			key = value
		default:
			return false
		}
	}
	return dir == req.path && key == req.key && auditPermissionsMatch(perm, req.permissions)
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
	return key == req.key && auditPermissionsMatch(perms, req.permissions)
}

func auditPermissionsMatch(got, expected string) bool {
	return got == expected || got == "aw" && expected == "wa"
}
