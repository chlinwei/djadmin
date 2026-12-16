package mcpserver

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scrapeStatusInput struct {
	IP string `json:"ip" jsonschema:"Exact IP address of the monitored host"`
}

type exporterManagement struct {
	HostIP         *string `json:"host_ip"`
	ExporterType   string  `json:"exporter_type"`
	ManagedEnabled bool    `json:"managed_enabled"`
	InstallStatus  string  `json:"install_status"`
	ScrapePort     uint32  `json:"scrape_port"`
}

type scrapeTarget struct {
	Instance     string `json:"instance"`
	Job          string `json:"job"`
	Health       string `json:"health"`
	LastScrape   string `json:"last_scrape"`
	ErrorSummary string `json:"error_summary,omitempty"`
}

type scrapeTargetData struct {
	scrapeTarget
	ScrapeURL string `json:"scrape_url"`
	LastError string `json:"last_error"`
}

type scrapeStatusResult struct {
	IP            string               `json:"ip"`
	Registrations []exporterManagement `json:"registrations"`
	ActiveTargets []scrapeTarget       `json:"active_targets"`
	HasWarnings   bool                 `json:"has_warnings"`
}

func matchesScrapeHost(ip netip.Addr, target scrapeTargetData) bool {
	if sameHostIP(ip, target.Instance) {
		return true
	}
	if host, _, err := net.SplitHostPort(target.Instance); err == nil && sameHostIP(ip, host) {
		return true
	}
	u, err := url.Parse(target.ScrapeURL)
	return err == nil && sameHostIP(ip, u.Hostname())
}

func scrapeErrorSummary(message string) string {
	// Prometheus errors can embed full scrape URLs, including credentials or query values.
	message = strings.ToLower(strings.TrimSpace(message))
	switch {
	case message == "":
		return ""
	case strings.Contains(message, "timeout"), strings.Contains(message, "deadline exceeded"):
		return "timeout"
	case strings.Contains(message, "connection refused"):
		return "connection_refused"
	case strings.Contains(message, "no such host"):
		return "name_resolution_failed"
	case strings.Contains(message, "http status"):
		return "unexpected_http_status"
	case strings.Contains(message, "x509:"), strings.Contains(message, "tls:"):
		return "tls_error"
	default:
		return "other_scrape_error"
	}
}

func (c *djadminClient) hostScrapeStatus(ctx context.Context, _ *mcp.CallToolRequest, input scrapeStatusInput) (*mcp.CallToolResult, scrapeStatusResult, error) {
	ip, err := parseHostIP(input.IP)
	if err != nil {
		return nil, scrapeStatusResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	token, err := c.login(ctx)
	if err != nil {
		return nil, scrapeStatusResult{}, err
	}
	search := url.Values{"search": {strings.TrimSpace(input.IP)}}
	registrations, err := readScope[exporterManagement](ctx, c, token, "monitor/targets/", search)
	if err != nil {
		return nil, scrapeStatusResult{}, err
	}
	targets, err := request[struct {
		listPage[scrapeTargetData]
		Status   string   `json:"status"`
		Warnings []string `json:"warnings"`
	}](ctx, c, http.MethodGet, c.baseURL.JoinPath("monitor/targets/prometheus/targets/"), nil, token)
	if err != nil {
		return nil, scrapeStatusResult{}, fmt.Errorf("read Prometheus scrape targets: %w", err)
	}
	if targets.Status != "success" || targets.Results == nil || targets.Count == nil || *targets.Count != int64(len(targets.Results)) {
		return nil, scrapeStatusResult{}, fmt.Errorf("invalid djadmin Prometheus target snapshot")
	}
	result := scrapeStatusResult{IP: ip.String(), Registrations: []exporterManagement{}, ActiveTargets: []scrapeTarget{}, HasWarnings: len(targets.Warnings) != 0}
	for _, row := range registrations {
		if row.HostIP != nil && sameHostIP(ip, *row.HostIP) {
			result.Registrations = append(result.Registrations, row)
		}
	}
	for _, row := range targets.Results {
		if matchesScrapeHost(ip, row) {
			target := row.scrapeTarget
			target.ErrorSummary = scrapeErrorSummary(row.LastError)
			result.ActiveTargets = append(result.ActiveTargets, target)
		}
	}
	return nil, result, nil
}
