package app

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/autoadmin-mcp/internal/mcpserver"
)

type serverConfig struct {
	APIURL     string                `json:"api_url"`
	Username   string                `json:"username"`
	Password   string                `json:"password"`
	MCPToken   string                `json:"mcp_token"`
	LogSources []mcpserver.LogSource `json:"log_sources"`
}

func loadConfig(path string) (serverConfig, error) {
	var config serverConfig
	f, err := os.Open(path)
	if err != nil {
		return serverConfig{}, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return serverConfig{}, fmt.Errorf("stat config: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return serverConfig{}, fmt.Errorf("config must be a regular file with no group or other permissions (chmod 600)")
	}
	decoder := json.NewDecoder(f)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return serverConfig{}, fmt.Errorf("invalid config JSON; expected api_url, username, password, mcp_token and optional log_sources")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return serverConfig{}, fmt.Errorf("config must contain exactly one JSON object")
	}
	if token, err := hex.DecodeString(config.MCPToken); err != nil || len(token) != 32 {
		return serverConfig{}, fmt.Errorf("mcp_token must be 32 random bytes encoded as hex")
	}
	for _, source := range config.LogSources {
		if !source.Valid() {
			return serverConfig{}, fmt.Errorf("each log_sources entry requires positive cluster_id and service_id and a nonblank exact log_name")
		}
	}
	return config, nil
}

func Run() {
	path := flag.String("config", "", "JSON config path (default: autoadmin-mcp/config.json in the user config directory)")
	host := flag.String("host", "127.0.0.1", "HTTP listen address (use 0.0.0.0 to expose all IPv4 interfaces)")
	port := flag.Int("port", 19100, "HTTP port")
	flag.Parse()
	if strings.TrimSpace(*host) == "" {
		log.Fatal("host must not be empty")
	}
	if *port < 1 || *port > 65535 {
		log.Fatal("port must be between 1 and 65535")
	}
	if *path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		*path = filepath.Join(dir, "autoadmin-mcp", "config.json")
	}
	config, err := loadConfig(*path)
	if err != nil {
		log.Fatal(err)
	}
	handler, err := mcpserver.NewHandler(config.APIURL, config.Username, config.Password, config.MCPToken, config.LogSources)
	if err != nil {
		log.Fatal(err)
	}

	// Non-loopback HTTP exposes bearer credentials, so external binding is opt-in.
	if ip := net.ParseIP(*host); ip == nil || !ip.IsLoopback() {
		log.Print("WARNING: HTTP on a non-loopback address exposes MCP bearer tokens in transit")
	}
	server := &http.Server{
		Addr:              net.JoinHostPort(*host, strconv.Itoa(*port)),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
	}
	network := "tcp"
	if ip := net.ParseIP(*host); ip != nil {
		if ip.To4() != nil {
			network = "tcp4"
		} else {
			network = "tcp6"
		}
	}
	listener, err := net.Listen(network, server.Addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("autoadmin-mcp listening on http://%s/mcp", listener.Addr())
	log.Fatal(server.Serve(listener))
}
