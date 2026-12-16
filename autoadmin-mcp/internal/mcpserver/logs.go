package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	logPreviewLimit = 500
	logPageSize     = 200
	maxLogWindow    = 30 * 24 * time.Hour
)

type LogSource struct {
	ClusterID int64  `json:"cluster_id" jsonschema:"Elasticsearch cluster ID"`
	ServiceID int64  `json:"service_id" jsonschema:"Logical service ID"`
	LogName   string `json:"log_name" jsonschema:"Exact log name"`
}

func (source LogSource) Valid() bool {
	return source.ClusterID > 0 && source.ServiceID > 0 && source.LogName != "" && strings.TrimSpace(source.LogName) == source.LogName
}

type logSearchInput struct {
	LogSource
	Start string `json:"start" jsonschema:"Start time in RFC3339 including time zone"`
	End   string `json:"end" jsonschema:"End time in RFC3339 including time zone; at most 30 days after start"`
}

type rawLog struct {
	Time       *time.Time `json:"@timestamp"`
	Level      string     `json:"log_level"`
	Name       string     `json:"log_name"`
	Message    string     `json:"message"`
	LogMessage string     `json:"log_message"`
}

type logPreview struct {
	Time    time.Time `json:"timestamp"`
	Level   string    `json:"level"`
	Preview string    `json:"preview"`
}

type logSearchResult struct {
	ReportedCount int64        `json:"reported_count"`
	Previews      []logPreview `json:"previews"`
}

func (c *djadminClient) searchLogs(ctx context.Context, _ *mcp.CallToolRequest, input logSearchInput) (*mcp.CallToolResult, logSearchResult, error) {
	if !input.LogSource.Valid() {
		return nil, logSearchResult{}, fmt.Errorf("provide positive cluster_id and service_id and a nonblank exact log_name")
	}
	// An omitted allowlist uses djadmin permissions; an explicit empty list disables log queries.
	if c.logSources != nil && !slices.Contains(c.logSources, input.LogSource) {
		return nil, logSearchResult{}, fmt.Errorf("log source is not approved for MCP access")
	}
	start, startErr := time.Parse(time.RFC3339, input.Start)
	end, endErr := time.Parse(time.RFC3339, input.End)
	if startErr != nil || endErr != nil || !end.After(start) || end.Sub(start) > maxLogWindow {
		return nil, logSearchResult{}, fmt.Errorf("provide an increasing RFC3339 time range of at most 30 days")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	token, err := c.login(ctx)
	if err != nil {
		return nil, logSearchResult{}, err
	}
	endpoint := c.baseURL.JoinPath("monitor/elasticsearch-clusters", strconv.FormatInt(input.ClusterID, 10), "log-search/")
	filters := url.Values{
		"application_service_id": {strconv.FormatInt(input.ServiceID, 10)},
		"log_name":               {input.LogName},
		"start":                  {start.UTC().Format(time.RFC3339Nano)},
		"end":                    {end.UTC().Format(time.RFC3339Nano)},
	}
	result := logSearchResult{Previews: []logPreview{}}
	for offset := 0; offset < logPreviewLimit; offset += logPageSize {
		size := min(logPageSize, logPreviewLimit-offset)
		filters.Set("size", strconv.Itoa(size))
		filters.Set("offset", strconv.Itoa(offset))
		endpoint.RawQuery = filters.Encode()
		logs, err := request[listPage[rawLog]](ctx, c, http.MethodGet, endpoint, nil, token)
		if err != nil {
			return nil, logSearchResult{}, fmt.Errorf("query djadmin historical logs at offset %d: %w", offset, err)
		}
		if logs.Count == nil || *logs.Count < int64(offset) || logs.Results == nil ||
			int64(len(logs.Results)) != min(int64(size), *logs.Count-int64(offset)) {
			return nil, logSearchResult{}, fmt.Errorf("invalid djadmin log search page at offset %d", offset)
		}
		if offset == 0 {
			result.ReportedCount = *logs.Count
		} else if *logs.Count != result.ReportedCount {
			return nil, logSearchResult{}, fmt.Errorf("djadmin log count changed during pagination; retry the query")
		}
		for _, entry := range logs.Results {
			if entry.Name != input.LogName || entry.Time == nil || entry.Time.Before(start) || entry.Time.After(end) {
				return nil, logSearchResult{}, fmt.Errorf("djadmin returned logs outside the requested name or time window")
			}
			message := entry.LogMessage
			if message == "" {
				message = entry.Message
			}
			result.Previews = append(result.Previews, logPreview{entry.Time.UTC(), safeLogLevel(entry.Level), maskLogPreview(message)})
		}
		if int64(len(result.Previews)) == result.ReportedCount {
			break
		}
	}
	return nil, result, nil
}

func safeLogLevel(level string) string {
	switch level := strings.ToUpper(level); level {
	case "TRACE", "DEBUG", "INFO", "NOTICE", "WARN", "WARNING", "ERROR", "FATAL", "CRITICAL", "SEVERE":
		return level
	default:
		return "UNKNOWN"
	}
}

func maskLogPreview(message string) string {
	var out []string
	for token := range strings.FieldsSeq(message) {
		// Emit only fixed vocabulary, not arbitrary strings that may contain secret values or instructions.
		word := strings.ToLower(strings.Trim(token, ".,:;()[]"))
		switch word {
		case "error", "warning", "exception", "timeout", "timed", "out", "connection", "refused", "reset",
			"failed", "failure", "denied", "unavailable", "started", "stopped", "restart", "shutdown",
			"database", "network", "request", "response", "retry", "exhausted", "memory", "disk":
			out = append(out, word)
		default:
			if len(out) == 0 || out[len(out)-1] != "[redacted]" {
				out = append(out, "[redacted]")
			}
		}
		if len(out) == 24 {
			break
		}
	}
	return strings.Join(out, " ")
}
