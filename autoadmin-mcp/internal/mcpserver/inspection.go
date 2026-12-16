package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type inspectionTasksInput struct {
	Search string `json:"search,omitempty" jsonschema:"Optional task or inspection group name search"`
	Page   int    `json:"page,omitempty" jsonschema:"Page number starting at 1; defaults to 1"`
}

type inspectionTask struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	ProjectName     string     `json:"project_name"`
	EnvironmentName string     `json:"environment_name"`
	Enabled         bool       `json:"enabled"`
	LastRunTime     *time.Time `json:"last_run_time"`
	NextRunTime     *time.Time `json:"next_run_time"`
}

type inspectionTasksResult struct {
	Count   int64            `json:"count"`
	Page    int              `json:"page"`
	HasMore bool             `json:"has_more"`
	Tasks   []inspectionTask `json:"tasks"`
}

func (c *djadminClient) listInspectionTasks(ctx context.Context, _ *mcp.CallToolRequest, input inspectionTasksInput) (*mcp.CallToolResult, inspectionTasksResult, error) {
	page, err := normalizeListPage(input.Page)
	if err != nil {
		return nil, inspectionTasksResult{}, err
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, inspectionTasksResult{}, err
	}
	filters := url.Values{}
	if search := strings.TrimSpace(input.Search); search != "" {
		filters.Set("search", search)
	}
	result, err := readPage[inspectionTask](ctx, c, token, "sys/inspection/tasks/", filters, page)
	if err != nil {
		return nil, inspectionTasksResult{}, err
	}
	return nil, inspectionTasksResult{
		Count: *result.Count, Page: page, HasMore: int64(page)*listPageSize < *result.Count, Tasks: result.Results,
	}, nil
}

type inspectionExecutionsInput struct {
	TaskID *int64 `json:"task_id,omitempty" jsonschema:"Optional positive inspection task ID from autoadmin_inspection_tasks"`
	Page   int    `json:"page,omitempty" jsonschema:"Page number starting at 1; defaults to 1"`
}

type inspectionExecution struct {
	ID          int64      `json:"id"`
	TaskID      *int64     `json:"task"`
	TaskName    string     `json:"task_name"`
	Status      string     `json:"status"`
	TriggerType string     `json:"trigger_type"`
	CreateTime  time.Time  `json:"create_time"`
	StartTime   *time.Time `json:"start_time"`
	EndTime     *time.Time `json:"end_time"`
}

type inspectionExecutionsResult struct {
	Count      int64                 `json:"count"`
	Page       int                   `json:"page"`
	HasMore    bool                  `json:"has_more"`
	Executions []inspectionExecution `json:"executions"`
}

func (c *djadminClient) listInspectionExecutions(ctx context.Context, _ *mcp.CallToolRequest, input inspectionExecutionsInput) (*mcp.CallToolResult, inspectionExecutionsResult, error) {
	if input.TaskID != nil && *input.TaskID < 1 {
		return nil, inspectionExecutionsResult{}, fmt.Errorf("task_id must be a positive integer")
	}
	page, err := normalizeListPage(input.Page)
	if err != nil {
		return nil, inspectionExecutionsResult{}, err
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, inspectionExecutionsResult{}, err
	}
	filters := url.Values{}
	if input.TaskID != nil {
		filters.Set("task", strconv.FormatInt(*input.TaskID, 10))
	}
	result, err := readPage[inspectionExecution](ctx, c, token, "sys/inspection/executions/", filters, page)
	if err != nil {
		return nil, inspectionExecutionsResult{}, err
	}
	for _, execution := range result.Results {
		if input.TaskID != nil && (execution.TaskID == nil || *execution.TaskID != *input.TaskID) {
			return nil, inspectionExecutionsResult{}, fmt.Errorf("djadmin returned execution history outside the requested task")
		}
	}
	return nil, inspectionExecutionsResult{
		Count: *result.Count, Page: page, HasMore: int64(page)*listPageSize < *result.Count, Executions: result.Results,
	}, nil
}

type inspectionExecutionDetailInput struct {
	ExecutionID int64 `json:"execution_id" jsonschema:"Execution ID from autoadmin_inspection_executions (not the task ID)"`
}

type inspectionCheck struct {
	ID        int64  `json:"id"`
	CheckKey  string `json:"check_key"`
	CheckType string `json:"check_type"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Severity  string `json:"severity"`
	GroupName string `json:"group_name"`
	Message   string `json:"message"`
}

type inspectionExecutionTarget struct {
	ID           int64             `json:"id"`
	TargetName   string            `json:"target_name"`
	HostIP       string            `json:"host_ip_snapshot"`
	InstanceName string            `json:"instance_name_snapshot"`
	Status       string            `json:"status"`
	Passed       *bool             `json:"passed"`
	ErrorMessage string            `json:"error_message"`
	Results      []inspectionCheck `json:"results"`
}

type inspectionExecutionDetail struct {
	ID          int64                       `json:"id"`
	TaskID      *int64                      `json:"task"`
	TaskName    string                      `json:"task_name"`
	Status      string                      `json:"status"`
	TriggerType string                      `json:"trigger_type"`
	CreateTime  time.Time                   `json:"create_time"`
	StartTime   *time.Time                  `json:"start_time"`
	EndTime     *time.Time                  `json:"end_time"`
	Targets     []inspectionExecutionTarget `json:"targets"`
}

type inspectionExecutionDetailResult struct {
	Execution         inspectionExecutionDetail `json:"execution"`
	TargetCount       int                       `json:"target_count"`
	PassedTargetCount int                       `json:"passed_target_count"`
	FailedTargetCount int                       `json:"failed_target_count"`
	FailedCheckCount  int                       `json:"failed_check_count"`
}

func (c *djadminClient) getInspectionExecutionDetail(ctx context.Context, _ *mcp.CallToolRequest, input inspectionExecutionDetailInput) (*mcp.CallToolResult, inspectionExecutionDetailResult, error) {
	if input.ExecutionID < 1 {
		return nil, inspectionExecutionDetailResult{}, fmt.Errorf("execution_id must be a positive integer")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, inspectionExecutionDetailResult{}, err
	}
	endpoint := c.baseURL.JoinPath("sys/inspection/executions", strconv.FormatInt(input.ExecutionID, 10)+"/")
	execution, err := request[inspectionExecutionDetail](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return nil, inspectionExecutionDetailResult{}, fmt.Errorf("read inspection execution detail: %w", err)
	}
	if execution.ID != input.ExecutionID || execution.Targets == nil {
		return nil, inspectionExecutionDetailResult{}, fmt.Errorf("invalid djadmin inspection execution detail for execution_id %d", input.ExecutionID)
	}
	result := inspectionExecutionDetailResult{Execution: execution, TargetCount: len(execution.Targets)}
	for _, target := range execution.Targets {
		if target.Results == nil {
			return nil, inspectionExecutionDetailResult{}, fmt.Errorf("missing check results for inspection target %d", target.ID)
		}
		switch target.Status {
		case "success":
			result.PassedTargetCount++
		case "failed":
			result.FailedTargetCount++
		}
		// A failed target can contain multiple failed checks, or no checks if dispatch failed.
		for _, check := range target.Results {
			if check.Status == "fail" || check.Status == "error" {
				result.FailedCheckCount++
			}
		}
	}
	return nil, result, nil
}
