package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type alertFields struct {
	Severity  string `json:"severity"`
	State     string `json:"state"`
	Instance  string `json:"instance"`
	Summary   string `json:"summary"`
	RuleGroup string `json:"rule_group"`
}

type currentAlert struct {
	alertFields
	Name      string `json:"name"`
	ActiveAt  string `json:"active_at"`
	Value     string `json:"value"`
	HistoryID *int64 `json:"history_id"`
}

type currentAlertsData struct {
	listPage[currentAlert]
	Status        string   `json:"status"`
	FiringCount   int64    `json:"firing_count"`
	ResolvedCount int64    `json:"resolved_count"`
	Warnings      []string `json:"warnings"`
}

type currentAlertsResult struct {
	Count         int64          `json:"count"`
	FiringCount   int64          `json:"firing_count"`
	ResolvedCount int64          `json:"resolved_count"`
	Alerts        []currentAlert `json:"alerts"`
	Warnings      []string       `json:"warnings,omitempty"`
}

func (c *djadminClient) listCurrentAlerts(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, currentAlertsResult, error) {
	token, err := c.login(ctx)
	if err != nil {
		return nil, currentAlertsResult{}, err
	}
	data, err := request[currentAlertsData](ctx, c, http.MethodGet, c.baseURL.JoinPath("monitor/current-alerts/"), nil, token)
	if err != nil {
		return nil, currentAlertsResult{}, fmt.Errorf("read current alerts: %w", err)
	}
	if data.Status != "success" || data.Results == nil || data.Count == nil || *data.Count != int64(len(data.Results)) {
		return nil, currentAlertsResult{}, fmt.Errorf("invalid djadmin current alerts snapshot")
	}
	return nil, currentAlertsResult{
		Count: *data.Count, FiringCount: data.FiringCount, ResolvedCount: data.ResolvedCount,
		Alerts: data.Results, Warnings: data.Warnings,
	}, nil
}

type alertHistoryInput struct {
	Page      int    `json:"page,omitempty" jsonschema:"Page number starting at 1; defaults to 1"`
	State     string `json:"state,omitempty" jsonschema:"Alert state, for example firing or resolved"`
	Severity  string `json:"severity,omitempty" jsonschema:"Exact alert severity"`
	Keyword   string `json:"keyword,omitempty" jsonschema:"Search alert name or instance (host or IP)"`
	StartTime string `json:"start_time,omitempty" jsonschema:"Earliest alert start time in RFC3339"`
	EndTime   string `json:"end_time,omitempty" jsonschema:"Latest alert start time in RFC3339"`
}

type historicalAlert struct {
	alertFields
	ID                       int64      `json:"id"`
	Alertname                string     `json:"alertname"`
	StartedAt                time.Time  `json:"started_at"`
	ResolvedAt               *time.Time `json:"resolved_at"`
	ResolvedByReconciliation bool       `json:"resolved_by_reconciliation"`
	Source                   string     `json:"source"`
}

type alertHistoryResult struct {
	Count   int64             `json:"count"`
	Page    int               `json:"page"`
	HasMore bool              `json:"has_more"`
	Alerts  []historicalAlert `json:"alerts"`
}

func (c *djadminClient) listAlertHistory(ctx context.Context, _ *mcp.CallToolRequest, input alertHistoryInput) (*mcp.CallToolResult, alertHistoryResult, error) {
	page, err := normalizeListPage(input.Page)
	if err != nil {
		return nil, alertHistoryResult{}, err
	}
	filters := url.Values{}
	for key, value := range map[string]string{"state": input.State, "severity": input.Severity, "keyword": input.Keyword} {
		if value = strings.TrimSpace(value); value != "" {
			filters.Set(key, value)
		}
	}
	var start, end time.Time
	for _, bound := range []struct {
		key, value string
		parsed     *time.Time
	}{
		{"start_time", input.StartTime, &start},
		{"end_time", input.EndTime, &end},
	} {
		if bound.value == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, bound.value)
		if err != nil {
			return nil, alertHistoryResult{}, fmt.Errorf("%s must be RFC3339", bound.key)
		}
		*bound.parsed = parsed
		filters.Set(bound.key, parsed.UTC().Format(time.RFC3339Nano))
	}
	if input.StartTime != "" && input.EndTime != "" && end.Before(start) {
		return nil, alertHistoryResult{}, fmt.Errorf("end_time must not be before start_time")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, alertHistoryResult{}, err
	}
	data, err := readPage[historicalAlert](ctx, c, token, "monitor/alert-histories/", filters, page)
	if err != nil {
		return nil, alertHistoryResult{}, err
	}
	return nil, alertHistoryResult{
		Count: *data.Count, Page: page, HasMore: int64(page)*listPageSize < *data.Count, Alerts: data.Results,
	}, nil
}
