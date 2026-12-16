package mcpserver

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type djadminClient struct {
	baseURL    *url.URL
	username   string
	password   string
	http       *http.Client
	logSources []LogSource
}

func newDJAdminClient(rawURL, username, password string) (*djadminClient, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("api_url must be a base URL without credentials, query, or fragment")
	}
	host := u.Hostname()
	loopback := strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, fmt.Errorf("api_url requires HTTPS except on loopback")
	}
	if strings.TrimSpace(username) == "" || password == "" || strings.EqualFold(strings.TrimSpace(username), "admin") {
		return nil, fmt.Errorf("set username and password for a non-admin account")
	}
	return &djadminClient{baseURL: u, username: username, password: password, http: &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

type apiResponse[T any] struct {
	Code int `json:"code"`
	Data T   `json:"data"`
}

func request[T any](ctx context.Context, c *djadminClient, method string, endpoint *url.URL, body io.Reader, token string) (T, error) {
	var result apiResponse[T]
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return result.Data, fmt.Errorf("build djadmin request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		// djadmin expects the raw JWT, not a Bearer token.
		req.Header.Set("Authorization", token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return result.Data, fmt.Errorf("call djadmin: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result.Data, fmt.Errorf("djadmin returned HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return result.Data, fmt.Errorf("invalid djadmin JSON response")
	}
	if result.Code != 200 {
		return result.Data, fmt.Errorf("djadmin returned business code %d", result.Code)
	}
	return result.Data, nil
}

type loginData struct {
	Token string `json:"token"`
}

type serviceListData struct {
	Count *int64 `json:"count"`
}

type serviceCount struct {
	Count int64 `json:"count"`
}

func (c *djadminClient) login(ctx context.Context) (string, error) {
	credentials, err := json.Marshal(map[string]string{"username": c.username, "password": c.password})
	if err != nil {
		return "", fmt.Errorf("encode djadmin credentials: %w", err)
	}
	login, err := request[loginData](ctx, c, http.MethodPost, c.baseURL.JoinPath("sys", "login"), bytes.NewReader(credentials), "")
	if err != nil {
		return "", fmt.Errorf("djadmin login: %w", err)
	}
	if strings.TrimSpace(login.Token) == "" {
		return "", fmt.Errorf("djadmin login response is missing a token")
	}
	return login.Token, nil
}

func (c *djadminClient) countServices(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, serviceCount, error) {
	token, err := c.login(ctx)
	if err != nil {
		return nil, serviceCount{}, err
	}
	listURL := c.baseURL.JoinPath("assets", "application-services/")
	listURL.RawQuery = "page=1&page_size=1"
	list, err := request[serviceListData](ctx, c, http.MethodGet, listURL, nil, token)
	if err != nil {
		return nil, serviceCount{}, fmt.Errorf("count djadmin logical services: %w", err)
	}
	if list.Count == nil || *list.Count < 0 {
		return nil, serviceCount{}, fmt.Errorf("djadmin service list response is missing a valid count")
	}
	return nil, serviceCount{Count: *list.Count}, nil
}

func newMCPHandler(client *djadminClient, token string) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "autoadmin-mcp", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_service_status",
		Description: "Use first for 'which services are down, abnormal or running across projects?', '所有项目哪些服务有问题', '哪些实例异常或停止', or '服务是否正常运行'. Returns all linked deployment instances with their last saved runtime status, project, service, check time and masked diagnostic. No active probe. stopped means stopped; error means check failed, not necessarily stopped; unknown, stale, unchecked and disabled are not confirmed healthy. Running is not proof of business health. service_tree_abnormal counts saved stopped/error even when stale or unchecked, matching the UI; stale overlaps other counts. Includes services without instances and unlinked deployment count. Fails if inventory or snapshots are incomplete.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.serviceStatus)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_service_count",
		Description: "Return the current total number of logical service records in djadmin; includes disabled services and does not measure runtime health.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.countServices)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_service_topology",
		Description: "Get service nodes and directed dependency edges for a project and environment. Source depends on target. Includes isolated services; does not probe hosts.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.serviceTopology)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_service_impact",
		Description: "Find services deployed on a host IP in a project and environment, their other instances, and direct dependents. Dependencies indicate possible impact, not an outage.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.hostServiceImpact)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_search",
		Description: "List djadmin hosts, optionally filtering by hostname or IP. Returns one page of up to 25 hosts; use page and has_more to retrieve all results.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.searchHosts)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_snapshot",
		Description: "Read a host's last collected system, CPU, memory and disk snapshot by host ID, including collection time. Does not refresh or execute commands.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.hostSnapshot)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_performance",
		Description: "Query one named host performance chart over a time range by host ID. Covers CPU, memory, load, swap, disk, inode, disk I/O, network, TCP and system metrics. Empty series do not mean zero.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.hostPerformance)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_service_tree",
		Description: "Read a host's project, business system, environment, service and deployment relationships, including unlinked deployments and inconsistencies.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.hostServiceTree)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_deployment_hosts",
		Description: "List unique hosts with deployments linked to a djadmin project and business system, optionally filtered by logical service environment. Does not probe hosts.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.deploymentHosts)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_inspection_tasks",
		Description: "List djadmin inspection tasks, optionally searching by task or inspection group name. Returns one page of up to 25 tasks. Does not run tasks.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.listInspectionTasks)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_inspection_executions",
		Description: "List historical inspection executions, optionally filtered by task ID, newest first. Returns one page of up to 25 records. Does not run tasks or retrieve check details.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.listInspectionExecutions)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_inspection_execution_detail",
		Description: "Read one inspection execution by ID, including per-target check results and separate failed target and check counts.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.getInspectionExecutionDetail)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_log_search",
		Description: "Search djadmin application logs by cluster, logical service and exact log name in a bounded time range. Returns up to 500 masked diagnostic previews, never raw logs.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.searchLogs)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_prometheus_query",
		Description: "Run a read-only PromQL instant query through djadmin Explore.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.prometheusInstant)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_prometheus_query_range",
		Description: "Run a read-only PromQL range query through djadmin Explore, with up to 1000 evaluation points per series.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.prometheusRange)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_host_scrape_status",
		Description: "Check exporter registrations and active Prometheus scrape health for a host IP; this does not query metric samples.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.hostScrapeStatus)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_current_alerts",
		Description: "Read the current alert snapshot from djadmin, including pending and firing alerts.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.listCurrentAlerts)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_alert_history",
		Description: "Read paginated alert history from djadmin, newest alert start time first.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.listAlertHistory)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_alert_notification_chain",
		Description: "Read notification policy, suppression and delivery outcomes for an alert history ID without recipient details.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.getAlertNotificationChain)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_automation_jobs",
		Description: "List automation job history with optional status and creation time filters.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.listAutomationJobs)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "autoadmin_automation_job_detail",
		Description: "Read one automation job's recorded target hosts and available failure summary, without logs or execution.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, client.getAutomationJobDetail)

	mux := http.NewServeMux()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	expected := []byte("Bearer " + token)
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), expected) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "MCP authentication required", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	return mux
}

func NewHandler(apiURL, username, password, token string, sources []LogSource) (http.Handler, error) {
	client, err := newDJAdminClient(apiURL, username, password)
	if err != nil {
		return nil, err
	}
	client.logSources = sources
	return newMCPHandler(client, token), nil
}
