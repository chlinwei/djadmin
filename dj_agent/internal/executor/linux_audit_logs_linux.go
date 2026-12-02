//go:build linux

package executor

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type auditLogFile struct {
	id   auditFileID
	size int64
}

type auditLogSnapshot struct {
	config [32]byte
	logs   map[int]auditLogFile
	files  map[int]*os.File
}

func (s auditLogSnapshot) close() {
	for _, f := range s.files {
		f.Close()
	}
}

func (s auditLogSnapshot) input() io.Reader {
	var sources []io.Reader
	// Match ausearch rotation order without resolving the configured path again.
	for i := len(s.files) - 1; i >= 0; i-- {
		sources = append(sources, io.NewSectionReader(s.files[i], 0, s.logs[i].size))
	}
	return io.MultiReader(sources...)
}

func (s auditLogSnapshot) stillReadable(later auditLogSnapshot) bool {
	if s.config != later.config || len(s.logs) != len(later.logs) {
		return false
	}
	for i, log := range s.logs {
		newLog, ok := later.logs[i]
		if !ok || newLog.id != log.id || newLog.size < log.size {
			return false
		}
	}
	return true
}

func snapshotAuditLogs(ctx context.Context, retainFiles bool) (auditLogSnapshot, error) {
	var snapshot auditLogSnapshot
	content, err := readAuditdConfig()
	if err != nil {
		return snapshot, err
	}
	logFile, err := configuredAuditLogPath(content)
	if err != nil {
		return snapshot, err
	}
	snapshot.config = sha256.Sum256([]byte(content))
	if retainFiles {
		snapshot.files = make(map[int]*os.File)
	}
	snapshot.logs, err = openLocalAuditLogSet(ctx, logFile, snapshot.files)
	if err != nil {
		snapshot.close()
	}
	return snapshot, err
}

func readConfiguredAuditLog() (string, error) {
	content, err := readAuditdConfig()
	if err != nil {
		return "", err
	}
	return configuredAuditLogPath(content)
}

func readAuditdConfig() (string, error) {
	dir, err := openAuditDirectory("/etc/audit")
	if err != nil {
		return "", errors.New("cannot securely open auditd configuration directory")
	}
	defer dir.Close()
	config, stat, err := openAuditRegularAt(dir, "auditd.conf")
	if err != nil {
		return "", errors.New("cannot read auditd configuration")
	}
	content, err := readAuditBounded(config, 64*1024)
	config.Close()
	if err != nil || stat.Uid != 0 || stat.Mode&0o022 != 0 || stat.Nlink != 1 {
		return "", errors.New("auditd configuration is unreadable or unsafe")
	}
	return content, nil
}

func configuredAuditLogPath(config string) (string, error) {
	logFile := "/var/log/audit/audit.log"
	seen := false
	for line := range strings.SplitSeq(config, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		key, value, assigned := strings.Cut(line, "=")
		if strings.EqualFold(strings.TrimSpace(key), "log_file") {
			if seen || !assigned || !validAuditPath(strings.TrimSpace(value)) {
				return "", errors.New("auditd configured log path is ambiguous or unsupported")
			}
			logFile = strings.TrimSpace(value)
			seen = true
		}
	}
	return logFile, nil
}

func openLocalAuditLogSet(ctx context.Context, logFile string, files map[int]*os.File) (map[int]auditLogFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, _, err := walkAuditDirectory(path.Dir(logFile), auditLogDir)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			switch {
			case errors.Is(pe, os.ErrNotExist):
				return nil, fmt.Errorf("审计日志 %s：目录 %s 不存在，请核对 auditd 的 log_file 配置", logFile, pe.Path)
			case errors.Is(pe, os.ErrPermission):
				return nil, fmt.Errorf("审计日志 %s：Agent 无权访问目录 %s", logFile, pe.Path)
			case errors.Is(pe, unix.ENOTDIR), errors.Is(pe, unix.ELOOP):
				return nil, fmt.Errorf("审计日志 %s：%s 不是目录或是符号链接，请核对真实路径", logFile, pe.Path)
			}
		}
		return nil, fmt.Errorf("无法检查审计日志 %s：%w", logFile, err)
	}
	defer dir.Close()
	return inspectLocalAuditLogSet(ctx, dir, path.Base(logFile), files)
}

func openTrustedAuditLogAt(dir *os.File, name string) (*os.File, unix.Stat_t, error) {
	f, stat, err := openAuditRegularAt(dir, name)
	if err != nil {
		return nil, stat, errors.New("a configured audit log is unreadable or unsafe")
	}
	if stat.Uid != 0 || stat.Mode&0o022 != 0 || stat.Nlink != 1 {
		f.Close()
		return nil, stat, errors.New("a configured audit log is unsafe")
	}
	return f, stat, nil
}

func inspectLocalAuditLogSet(ctx context.Context, dir *os.File, base string, files map[int]*os.File) (map[int]auditLogFile, error) {
	const maxDirectoryEntries = 4096
	names, err := dir.Readdirnames(maxDirectoryEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > maxDirectoryEntries {
		return nil, errors.New("cannot enumerate all audit logs within limit")
	}
	logs := make(map[int]auditLogFile)
	largest := 0
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := 0
		if name != base {
			suffix, ok := strings.CutPrefix(name, base+".")
			if !ok {
				continue
			}
			n, err = strconv.Atoi(suffix)
			if err != nil || n <= 0 || strconv.Itoa(n) != suffix {
				continue // ausearch only reads contiguous, uncompressed .N rotations
			}
		}
		f, stat, err := openTrustedAuditLogAt(dir, name)
		if err != nil {
			return nil, err
		}
		if files == nil {
			f.Close()
		} else {
			files[n] = f
		}
		logs[n] = auditLogFile{auditID(stat), stat.Size}
		largest = max(largest, n)
	}
	if _, ok := logs[0]; !ok {
		return nil, errors.New("the configured current audit log is missing")
	}
	if largest != len(logs)-1 {
		return nil, errors.New("numbered audit logs have gaps; ausearch would return incomplete results")
	}
	return logs, nil
}
