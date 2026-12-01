package vmalert

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	DatasourceURLHeader = "X-Djadmin-Vmalert-Datasource"
	MaxArchive          = 192 << 20
	maxExpanded         = 512 << 20
	maxExecutableSize   = 64 << 20
)

var (
	ErrInvalidStoreDir = errors.New("VMALERT_STORE_DIR must be an absolute private directory")
	ErrWriteStore      = errors.New("cannot write vmalert storage")
)

func storeDir() (string, error) {
	dir := os.Getenv("VMALERT_STORE_DIR")
	if dir == "" {
		// Like media, resolve from the service working directory, but keep binaries outside media.
		return filepath.Abs("vmalert")
	}
	if !filepath.IsAbs(dir) {
		return "", ErrInvalidStoreDir
	}
	return dir, nil
}

func digestName(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && value == strings.ToLower(value)
}

func storeFile(dir, name string, mode os.FileMode, write func(*os.File) error) error {
	f, err := os.CreateTemp(dir, ".staging-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = errors.Join(write(f), f.Chmod(mode), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// Upload never extracts archive paths and never executes uploaded content.
// The digest identifies the stored binary; it does not verify its publisher.
func Upload(src io.Reader) (string, error) {
	dir, err := storeDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("%w: %w", ErrWriteStore, err)
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return "", fmt.Errorf("invalid vmutils gzip: %w", err)
	}
	defer gz.Close()
	expanded := &io.LimitedReader{R: gz, N: maxExpanded}
	tr := tar.NewReader(expanded)
	var digest string
	var executable []byte
	for {
		entry, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("invalid vmutils tar: %w", err)
		}
		if filepath.IsAbs(entry.Name) || filepath.Clean(entry.Name) != entry.Name || strings.HasPrefix(entry.Name, "../") {
			return "", errors.New("invalid archive path")
		}
		if entry.Name != "vmalert-prod" {
			continue
		}
		if digest != "" || entry.Typeflag != tar.TypeReg || entry.Size <= 0 || entry.Size > maxExecutableSize {
			return "", errors.New("invalid or duplicate vmalert-prod entry")
		}
		executable, err = io.ReadAll(tr)
		if err != nil {
			return "", err
		}
		digest = fmt.Sprintf("%x", sha256.Sum256(executable))
		machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
		file, err := elf.NewFile(bytes.NewReader(executable))
		if err != nil || machine == elf.EM_NONE || file.Machine != machine {
			return "", errors.New("vmalert install package does not match the host architecture")
		}
		file.Close()
	}
	if digest == "" {
		return "", errors.New("vmalert-prod not found in vmutils package")
	}
	padding, err := io.ReadAll(io.LimitReader(expanded, 1<<20))
	if err != nil {
		return "", fmt.Errorf("invalid vmutils gzip trailer: %w", err)
	}
	if expanded.N == 0 || len(padding) == 1<<20 || len(bytes.Trim(padding, "\x00")) != 0 {
		return "", errors.New("unexpected data after vmutils tar archive")
	}
	if err := storeFile(dir, digest, 0500, func(f *os.File) error {
		_, err := f.Write(executable)
		return err
	}); err != nil {
		return "", fmt.Errorf("%w: %w", ErrWriteStore, err)
	}
	return digest, nil
}

func readDigest(dir, name string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if !digestName(value) {
		return "", fmt.Errorf("invalid %s digest", name)
	}
	return value, nil
}

func Activate(digest string) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if !digestName(digest) {
		return errors.New("invalid vmalert binary digest")
	}
	if _, err := os.Stat(filepath.Join(dir, digest)); err != nil {
		return err
	}
	return writeDigest(dir, "requested", digest)
}

func writeDigest(dir, name, digest string) error {
	return storeFile(dir, name, 0600, func(f *os.File) error {
		_, err := f.WriteString(digest)
		return err
	})
}

type RuntimeStatus struct {
	StoreDir  string `json:"store_dir"`
	Requested string `json:"requested"`
	Running   string `json:"running"`
	Healthy   bool   `json:"healthy"`
	Failed    string `json:"failed"`
}

func Status(ctx context.Context) (RuntimeStatus, error) {
	dir, err := storeDir()
	if err != nil {
		return RuntimeStatus{}, err
	}
	status := RuntimeStatus{StoreDir: dir}
	for name, target := range map[string]*string{"requested": &status.Requested, "running": &status.Running, "failed": &status.Failed} {
		value, err := readDigest(dir, name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return status, err
		}
		*target = value
	}
	status.Healthy = status.Running != "" && healthy(ctx)
	return status, nil
}

func ReadURL() string {
	if value := os.Getenv("VMALERT_READ_URL"); value != "" {
		return strings.TrimRight(value, "/")
	}
	return "http://127.0.0.1:8880"
}

func healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReadURL()+"/health", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

func Run(ctx context.Context) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if os.Geteuid() == 0 {
		return errors.New("vmalert supervisor must run as an unprivileged user")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "supervisor.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock vmalert supervisor: %w", err)
	}
	ruleURL, notifier, tokenFile := os.Getenv("VMALERT_RULE_URL"), os.Getenv("VMALERT_NOTIFIER_URL"), os.Getenv("VMALERT_NOTIFIER_TOKEN_FILE")
	if ruleURL == "" || notifier == "" || tokenFile == "" {
		return errors.New("VMALERT_RULE_URL, VMALERT_NOTIFIER_URL and VMALERT_NOTIFIER_TOKEN_FILE are required")
	}
	listen := os.Getenv("VMALERT_LISTEN_ADDR")
	if listen == "" {
		listen = "127.0.0.1:8880"
	}
	lastGood, err := readDigest(dir, "last-good")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := clearRunning(dir); err != nil {
		return err
	}
	// Only startup consumes the datasource setting; rule polling must not restart evaluation.
	datasource, err := refreshRules(ctx, dir, ruleURL, tokenFile, true)
	if err != nil {
		return err
	}
	args := []string{"-rule=" + filepath.Join(dir, "rules.yaml"), "-datasource.url=" + datasource, "-notifier.url=" + notifier,
		"-notifier.bearerTokenFile=" + tokenFile, "-httpListenAddr=" + listen, "-configCheckInterval=15s"}
	for _, flag := range []struct{ env, name string }{{"VMALERT_REMOTE_WRITE_URL", "remoteWrite.url"}, {"VMALERT_REMOTE_READ_URL", "remoteRead.url"}} {
		if value := os.Getenv(flag.env); value != "" {
			args = append(args, "-"+flag.name+"="+value)
		}
	}
	validation, err := listenForValidation(dir)
	if err != nil {
		return fmt.Errorf("listen for vmalert rule validation: %w", err)
	}
	defer validation.Close()
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := refreshRules(ctx, dir, ruleURL, tokenFile, false); err != nil && ctx.Err() == nil {
					slog.Error("refresh published vmalert rules; keep last fetched rules", "error", err)
				}
			}
		}
	}()
	var rejected string
	for ctx.Err() == nil {
		requested, err := readDigest(dir, "requested")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		target := requested
		if target == rejected {
			target = lastGood
		}
		if target != "" {
			ready, err := supervise(ctx, dir, target, requested, args)
			if err != nil {
				slog.Error("vmalert child exited", "digest", target, "error", err)
			}
			if ready {
				lastGood = target
			} else if target != lastGood {
				rejected = target
				if err := writeDigest(dir, "failed", target); err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

func refreshRules(ctx context.Context, dir, endpoint, tokenFile string, startup bool) (string, error) {
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return "", errors.New("published rule feed unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/yaml") {
		return "", fmt.Errorf("invalid rule feed response: HTTP %d", res.StatusCode)
	}
	var datasource string
	if startup {
		datasource = res.Header.Get(DatasourceURLHeader)
		u, err := url.Parse(datasource)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return "", errors.New("rule feed did not provide a valid monitor.prometheus.base_url; check the API version and Prometheus setting")
		}
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return "", err
	}
	if len(raw) > limit || len(bytes.TrimSpace(raw)) == 0 {
		return "", errors.New("invalid published rule feed size")
	}
	return datasource, storeFile(dir, "rules.yaml", 0600, func(f *os.File) error {
		_, err := f.Write(raw)
		return err
	})
}

func clearRunning(dir string) error {
	err := os.Remove(filepath.Join(dir, "running"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func verifiedBinary(dir, target string) (string, error) {
	if !digestName(target) {
		return "", errors.New("invalid vmalert binary digest")
	}
	binary := filepath.Join(dir, target)
	raw, err := os.ReadFile(binary)
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != target {
		return "", errors.New("stored vmalert binary digest mismatch")
	}
	return binary, nil
}

func supervise(ctx context.Context, dir, target, requested string, args []string) (ready bool, err error) {
	binary, err := verifiedBinary(dir, target)
	if err != nil {
		return false, err
	}
	if healthy(ctx) {
		return false, errors.New("vmalert health address already in use")
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(childCtx, binary, args...)
	// Do not inherit API secrets, DB credentials or execution-related environment from autoadmin.
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
		err = errors.Join(err, clearRunning(dir))
	}()
	deadline := time.Now().Add(20 * time.Second)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			done = nil
			return ready, fmt.Errorf("vmalert stopped: %v", err)
		case <-ctx.Done():
			return ready, nil
		case <-ticker.C:
			next, err := readDigest(dir, "requested")
			if err != nil {
				return ready, err
			}
			if next != requested {
				return ready, nil
			}
			if !ready {
				if healthy(ctx) {
					if err := writeDigest(dir, "last-good", target); err != nil {
						return false, err
					}
					if err := writeDigest(dir, "running", target); err != nil {
						return false, err
					}
					ready = true
				} else if time.Now().After(deadline) {
					return false, errors.New("vmalert did not become healthy")
				}
			}
		}
	}
}
