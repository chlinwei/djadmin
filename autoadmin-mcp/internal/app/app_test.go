package app

import (
	"bufio"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	token := strings.Repeat("ab", 32)
	content := fmt.Sprintf(`{"api_url":"http://127.0.0.1:9000","username":"mcp-reader","password":"test-password","mcp_token":%q}`, token)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.APIURL != "http://127.0.0.1:9000" || config.Username != "mcp-reader" || config.Password != "test-password" || config.MCPToken != token {
		t.Fatal("configuration file values were not loaded")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("config readable by other users was accepted")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(content, token, "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("empty MCP token was accepted")
	}
}

func TestLoadConfigLogSources(t *testing.T) {
	for _, tt := range []struct {
		name    string
		sources string
		wantErr bool
	}{
		{"allowed source", `[{"cluster_id":3,"service_id":8,"log_name":"tomcat"}]`, false},
		{"empty allowlist", `[]`, false},
		{"invalid source", `[{"cluster_id":3,"service_id":8,"log_name":" tomcat"}]`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			content := fmt.Sprintf(`{"mcp_token":%q,"log_sources":%s}`, strings.Repeat("ab", 32), tt.sources)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			config, err := loadConfig(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadConfig error = %v", err)
			}
			if !tt.wantErr && config.LogSources == nil {
				t.Fatal("configured allowlist must not become nil")
			}
		})
	}
}

func TestDefaultPort(t *testing.T) {
	if os.Getenv("AUTOADMIN_MCP_TEST_HELP") == "1" {
		flag.CommandLine = flag.NewFlagSet("autoadmin-mcp", flag.ExitOnError)
		os.Args = []string{"autoadmin-mcp", "-help"}
		Run()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDefaultPort$")
	cmd.Env = append(os.Environ(), "AUTOADMIN_MCP_TEST_HELP=1")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "(default 19100)") {
		t.Fatalf("unexpected help output (error %v): %s", err, output)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME is used on Linux")
	}
	if os.Getenv("AUTOADMIN_MCP_TEST_DEFAULT_CONFIG") == "1" {
		flag.CommandLine = flag.NewFlagSet("autoadmin-mcp", flag.ExitOnError)
		os.Args = []string{"autoadmin-mcp"}
		Run()
		return
	}
	configDir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDefaultConfigPath$")
	cmd.Env = append(os.Environ(), "AUTOADMIN_MCP_TEST_DEFAULT_CONFIG=1", "XDG_CONFIG_HOME="+configDir)
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), filepath.Join(configDir, "autoadmin-mcp", "config.json")) {
		t.Fatalf("unexpected default config path (error %v): %s", err, output)
	}
}

func TestMCPListenHost(t *testing.T) {
	if os.Getenv("AUTOADMIN_MCP_TEST_LISTEN") == "1" {
		flag.CommandLine = flag.NewFlagSet("autoadmin-mcp", flag.ExitOnError)
		os.Args = []string{"autoadmin-mcp", "-config", os.Getenv("AUTOADMIN_MCP_TEST_CONFIG"), "-host", "0.0.0.0", "-port", os.Getenv("AUTOADMIN_MCP_TEST_PORT")}
		Run()
		return
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	content := fmt.Sprintf(`{"api_url":"http://127.0.0.1:9000","username":"mcp-reader","password":"test-password","mcp_token":%q}`, strings.Repeat("ab", 32))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPListenHost$")
	cmd.Env = append(os.Environ(), "AUTOADMIN_MCP_TEST_LISTEN=1", "AUTOADMIN_MCP_TEST_CONFIG="+path, fmt.Sprintf("AUTOADMIN_MCP_TEST_PORT=%d", port))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := make(chan string, 2)
	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	for _, expected := range []string{"WARNING:", fmt.Sprintf("listening on http://0.0.0.0:%d/mcp", port)} {
		select {
		case line := <-lines:
			if !strings.Contains(line, expected) {
				t.Fatalf("got log %q; want %q", line, expected)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for MCP listener")
		}
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/mcp", port))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request returned HTTP %d", response.StatusCode)
	}
}
