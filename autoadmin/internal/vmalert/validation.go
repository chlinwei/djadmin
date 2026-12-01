package vmalert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	validationSocket  = "validate.sock"
	maxValidationYAML = 16 << 10
	maxDiagnostic     = 8 << 10
)

type RuleRejection struct {
	Diagnostic string
}

func (*RuleRejection) Error() string { return "vmalert rejected the rule" }

func ValidateRule(ctx context.Context, rule []byte) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	dialer := &net.Dialer{}
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", filepath.Join(dir, validationSocket))
		},
	}
	client := &http.Client{Transport: transport, Timeout: 9 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://vmalert/validate", bytes.NewReader(rule))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusUnprocessableEntity:
		detail, err := io.ReadAll(io.LimitReader(res.Body, maxDiagnostic))
		if err != nil {
			return fmt.Errorf("read vmalert rule diagnostic: %w", err)
		}
		return &RuleRejection{Diagnostic: string(detail)}
	default:
		return fmt.Errorf("vmalert validation service: HTTP %d", res.StatusCode)
	}
}

func listenForValidation(dir string) (*http.Server, error) {
	path := filepath.Join(dir, validationSocket)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		// The supervisor holds its exclusive lock before removing a stale socket.
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("POST /validate", validationHandler(dir))
	server := &http.Server{Handler: mux, ReadTimeout: 3 * time.Second, WriteTimeout: 8 * time.Second}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve vmalert rule validation", "error", err)
		}
	}()
	return server, nil
}

func validationHandler(dir string) http.HandlerFunc {
	slot := make(chan struct{}, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		rule, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxValidationYAML))
		if err != nil || len(rule) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		target, err := readDigest(dir, "running")
		if err != nil || !healthy(ctx) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var rejection *RuleRejection
		switch err := dryRun(ctx, dir, target, rule); {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.As(err, &rejection):
			http.Error(w, rejection.Diagnostic, http.StatusUnprocessableEntity)
		default:
			slog.WarnContext(ctx, "run vmalert rule validation", "error", err)
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}
}

func dryRun(ctx context.Context, dir, target string, rule []byte) error {
	binary, err := verifiedBinary(dir, target)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".validate-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(rule)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	// No inherited environment, datasource, or notifier: only parse the private draft file.
	cmd := exec.CommandContext(ctx, binary, "-dryRun", "-rule="+file.Name())
	cmd.Env = []string{}
	cmd.Dir = dir
	var stderr diagnosticBuffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() > 0 {
			return &RuleRejection{Diagnostic: ruleDiagnostic(stderr.buf.String(), file.Name())}
		}
		return fmt.Errorf("vmalert dry run: %w", err)
	}
	return nil
}

type diagnosticBuffer struct{ buf bytes.Buffer }

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	n := len(p)
	_, _ = b.buf.Write(p[:min(n, maxDiagnostic-b.buf.Len())])
	return n, nil
}

func ruleDiagnostic(stderr, filename string) string {
	// Only return the fatal message, not startup logs or the server's draft path.
	for _, line := range strings.Split(stderr, "\n") {
		fields := strings.SplitN(line, "\t", 4)
		if len(fields) == 4 && fields[1] == "fatal" {
			return strings.TrimSpace(strings.NewReplacer(filename, "规则草稿", filepath.Base(filename), "规则草稿").Replace(fields[3]))
		}
	}
	return ""
}
