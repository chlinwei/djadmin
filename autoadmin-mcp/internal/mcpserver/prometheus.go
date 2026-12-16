package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	prometheusQueryTimeout   = "4s"
	maxPrometheusRangePoints = 1000
	maxPrometheusResultBytes = 128 << 10
)

type prometheusInstantInput struct {
	Query string `json:"query" jsonschema:"PromQL expression"`
	Time  string `json:"time,omitempty" jsonschema:"Evaluation time in RFC3339; defaults to now"`
}

type prometheusRangeInput struct {
	Query       string `json:"query" jsonschema:"PromQL expression"`
	Start       string `json:"start" jsonschema:"Range start in RFC3339 with time zone"`
	End         string `json:"end" jsonschema:"Range end in RFC3339 with time zone"`
	StepSeconds int    `json:"step_seconds" jsonschema:"Positive whole seconds between evaluations; select a step that yields at most 1000 evaluations"`
}

type prometheusQueryData struct {
	Status     string          `json:"status"`
	ResultType string          `json:"result_type"`
	Result     json.RawMessage `json:"result"`
	Warnings   []string        `json:"warnings"`
}

type prometheusResult struct {
	ResultType string   `json:"result_type"`
	Result     []any    `json:"result"`
	Warnings   []string `json:"warnings,omitempty"`
}

func (c *djadminClient) queryPrometheus(ctx context.Context, path, expression string, query url.Values) (*mcp.CallToolResult, prometheusResult, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return nil, prometheusResult{}, fmt.Errorf("query must contain a PromQL expression")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, prometheusResult{}, err
	}
	query.Set("query", expression)
	query.Set("timeout", prometheusQueryTimeout)
	endpoint := c.baseURL.JoinPath(path)
	endpoint.RawQuery = query.Encode()
	data, err := request[prometheusQueryData](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return nil, prometheusResult{}, fmt.Errorf("query djadmin Prometheus: %w", err)
	}
	if data.Status != "success" || data.ResultType == "" {
		return nil, prometheusResult{}, fmt.Errorf("invalid djadmin Prometheus result")
	}
	if len(data.Result) > maxPrometheusResultBytes {
		return nil, prometheusResult{}, fmt.Errorf("Prometheus result exceeds 128 KiB; narrow the selector, aggregate, or increase the range step")
	}
	var result []any
	if err := json.Unmarshal(data.Result, &result); err != nil || result == nil {
		return nil, prometheusResult{}, fmt.Errorf("invalid djadmin Prometheus result array")
	}
	return nil, prometheusResult{ResultType: data.ResultType, Result: result, Warnings: data.Warnings}, nil
}

func (c *djadminClient) prometheusInstant(ctx context.Context, _ *mcp.CallToolRequest, input prometheusInstantInput) (*mcp.CallToolResult, prometheusResult, error) {
	query := url.Values{}
	if input.Time != "" {
		at, err := time.Parse(time.RFC3339, input.Time)
		if err != nil {
			return nil, prometheusResult{}, fmt.Errorf("time must be RFC3339")
		}
		query.Set("time", at.UTC().Format(time.RFC3339Nano))
	}
	return c.queryPrometheus(ctx, "monitor/targets/prometheus/query/", input.Query, query)
}

func (c *djadminClient) prometheusRange(ctx context.Context, _ *mcp.CallToolRequest, input prometheusRangeInput) (*mcp.CallToolResult, prometheusResult, error) {
	start, startErr := time.Parse(time.RFC3339, input.Start)
	end, endErr := time.Parse(time.RFC3339, input.End)
	if startErr != nil || endErr != nil || !end.After(start) {
		return nil, prometheusResult{}, fmt.Errorf("provide an increasing RFC3339 time range")
	}
	if input.StepSeconds < 1 || int64(input.StepSeconds) > math.MaxInt64/int64(time.Second) {
		return nil, prometheusResult{}, fmt.Errorf("step_seconds is outside the supported positive duration range")
	}
	// Count inclusive evaluations at the same millisecond precision as Prometheus.
	wholeSeconds := (end.UnixMilli() - start.UnixMilli()) / 1000
	if wholeSeconds/int64(input.StepSeconds) >= maxPrometheusRangePoints {
		return nil, prometheusResult{}, fmt.Errorf("range exceeds %d evaluation points; shorten the range or increase step_seconds", maxPrometheusRangePoints)
	}
	return c.queryPrometheus(ctx, "monitor/targets/prometheus/query-range/", input.Query, url.Values{
		"start": {start.UTC().Format(time.RFC3339Nano)},
		"end":   {end.UTC().Format(time.RFC3339Nano)},
		"step":  {strconv.Itoa(input.StepSeconds)},
	})
}
