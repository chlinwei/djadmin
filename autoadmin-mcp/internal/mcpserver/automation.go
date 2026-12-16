package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const automationJobsPath = "sys/automation/jobs/"

type automationJobsInput struct {
	Status        string `json:"status,omitempty" jsonschema:"Exact status: pending, running, success, failed, or cancelled"`
	CreatedAfter  string `json:"created_after,omitempty" jsonschema:"Earliest job creation time (inclusive, RFC3339)"`
	CreatedBefore string `json:"created_before,omitempty" jsonschema:"Latest job creation time (inclusive, RFC3339)"`
	Page          int    `json:"page,omitempty" jsonschema:"Page number starting at 1; defaults to 1"`
}

type automationJob struct {
	ID              int64      `json:"id"`
	TaskID          *int64     `json:"task_id"`
	TaskName        string     `json:"task_name"`
	Status          string     `json:"status"`
	Source          string     `json:"source"`
	TriggerType     string     `json:"trigger_type"`
	CreateTime      time.Time  `json:"create_time"`
	StartTime       *time.Time `json:"start_time"`
	EndTime         *time.Time `json:"end_time"`
	DurationSeconds *float64   `json:"duration_seconds"`
}

type automationJobsResult struct {
	Count   int64           `json:"count"`
	Page    int             `json:"page"`
	HasMore bool            `json:"has_more"`
	Jobs    []automationJob `json:"jobs"`
}

func knownAutomationJobStatus(status string) bool {
	switch status {
	case "pending", "running", "success", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func parseAutomationJobBound(name, value string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("%s must be RFC3339", name)
	}
	return &parsed, nil
}

func (c *djadminClient) listAutomationJobs(ctx context.Context, _ *mcp.CallToolRequest, input automationJobsInput) (*mcp.CallToolResult, automationJobsResult, error) {
	page, err := normalizeListPage(input.Page)
	if err != nil {
		return nil, automationJobsResult{}, err
	}
	filters := url.Values{}
	if input.Status != "" {
		if !knownAutomationJobStatus(input.Status) {
			return nil, automationJobsResult{}, fmt.Errorf("status must be pending, running, success, failed, or cancelled")
		}
		filters.Set("status", input.Status)
	}
	after, err := parseAutomationJobBound("created_after", input.CreatedAfter)
	if err != nil {
		return nil, automationJobsResult{}, err
	}
	before, err := parseAutomationJobBound("created_before", input.CreatedBefore)
	if err != nil {
		return nil, automationJobsResult{}, err
	}
	if after != nil && before != nil && before.Before(*after) {
		return nil, automationJobsResult{}, fmt.Errorf("created_before must not be before created_after")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, automationJobsResult{}, err
	}
	var rows []automationJob
	var count int64
	filterTime := after != nil || before != nil
	if !filterTime {
		data, err := readPage[automationJob](ctx, c, token, automationJobsPath, filters, page)
		if err != nil {
			return nil, automationJobsResult{}, err
		}
		rows, count = data.Results, *data.Count
	} else {
		// The list API filters status but not time and sorts by ID, not time.
		// Scan the bounded candidate set before paginating so counts are exact.
		rows, err = readScope[automationJob](ctx, c, token, automationJobsPath, filters)
		if err != nil {
			return nil, automationJobsResult{}, err
		}
	}
	matches := make([]automationJob, 0, len(rows))
	for _, job := range rows {
		if job.ID < 1 || job.CreateTime.IsZero() || !knownAutomationJobStatus(job.Status) || (input.Status != "" && job.Status != input.Status) {
			return nil, automationJobsResult{}, fmt.Errorf("invalid djadmin automation job history")
		}
		if (after == nil || !job.CreateTime.Before(*after)) && (before == nil || !job.CreateTime.After(*before)) {
			matches = append(matches, job)
		}
	}
	if filterTime {
		count = int64(len(matches))
		first := min(int64(page-1)*listPageSize, count)
		last := min(first+listPageSize, count)
		matches = matches[first:last]
	}
	return nil, automationJobsResult{Count: count, Page: page, HasMore: int64(page)*listPageSize < count, Jobs: matches}, nil
}

type automationJobDetailInput struct {
	JobID int64 `json:"job_id" jsonschema:"Positive job ID from automation history (not the task ID)"`
}

type automationJobHost struct {
	ID   int64  `json:"host_id"`
	Name string `json:"host_name"`
	IP   string `json:"host_ip"`
}

type automationJobDetailData struct {
	automationJob
	InventorySnapshot struct {
		Hosts []struct {
			automationJobHost
			Name string `json:"name"`
			IP   string `json:"ip"`
		} `json:"hosts"`
	} `json:"inventory_snapshot"`
	ResultSummary struct {
		Failed   *int64 `json:"failed"`
		ExitCode *int64 `json:"rc"`
	} `json:"result_summary"`
}

type automationJobDetailResult struct {
	Job                 automationJob       `json:"job"`
	TargetHosts         []automationJobHost `json:"target_hosts"`
	ReportedFailedCount *int64              `json:"reported_failed_count,omitempty"`
	ExitCode            *int64              `json:"exit_code,omitempty"`
}

func (c *djadminClient) getAutomationJobDetail(ctx context.Context, _ *mcp.CallToolRequest, input automationJobDetailInput) (*mcp.CallToolResult, automationJobDetailResult, error) {
	if input.JobID < 1 {
		return nil, automationJobDetailResult{}, fmt.Errorf("job_id must be a positive integer")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, automationJobDetailResult{}, err
	}
	endpoint := c.baseURL.JoinPath(automationJobsPath, strconv.FormatInt(input.JobID, 10)+"/")
	data, err := request[automationJobDetailData](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return nil, automationJobDetailResult{}, fmt.Errorf("read automation job detail: %w", err)
	}
	if data.ID != input.JobID || data.CreateTime.IsZero() || !knownAutomationJobStatus(data.Status) {
		return nil, automationJobDetailResult{}, fmt.Errorf("invalid djadmin automation job detail")
	}
	result := automationJobDetailResult{Job: data.automationJob}
	if data.InventorySnapshot.Hosts != nil {
		result.TargetHosts = make([]automationJobHost, 0, len(data.InventorySnapshot.Hosts))
	}
	for _, entry := range data.InventorySnapshot.Hosts {
		host := entry.automationJobHost
		if host.ID < 1 {
			return nil, automationJobDetailResult{}, fmt.Errorf("invalid djadmin automation job host snapshot")
		}
		// Agent install/update snapshots use name/ip rather than host_name/host_ip.
		if host.Name == "" {
			host.Name = entry.Name
		}
		if host.IP == "" {
			host.IP = entry.IP
		}
		result.TargetHosts = append(result.TargetHosts, host)
	}
	// status-summary assigns the whole inventory to a bucket based on job status.
	// Only report a numeric outcome explicitly recorded by the executor.
	if failed := data.ResultSummary.Failed; failed != nil && *failed >= 0 {
		result.ReportedFailedCount = failed
	}
	result.ExitCode = data.ResultSummary.ExitCode
	return nil, result, nil
}
