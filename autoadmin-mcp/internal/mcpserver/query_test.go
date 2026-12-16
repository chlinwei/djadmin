package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLogSearchReturnsLatest500Previews(t *testing.T) {
	latest := time.Date(2026, 12, 10, 6, 12, 0, 0, time.UTC)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/login" {
			fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
			return
		}
		q := r.URL.Query()
		offset, err := strconv.Atoi(q.Get("offset"))
		size := map[int]int{0: 200, 200: 200, 400: 100}[offset]
		if err != nil || size == 0 || q.Get("size") != strconv.Itoa(size) {
			t.Errorf("unexpected log page: %v", q)
			http.Error(w, "invalid page", http.StatusBadRequest)
			return
		}
		rows := make([]rawLog, 0, size)
		for i := offset; i < offset+size; i++ {
			at := latest.Add(-time.Duration(i) * time.Second)
			rows = append(rows, rawLog{Time: &at, Name: "tomcat", Message: "connection refused private-value"})
		}
		if err := json.NewEncoder(w).Encode(apiResponse[map[string]any]{
			Code: 200, Data: map[string]any{"count": 501, "results": rows},
		}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(api.Close)
	client, err := newDJAdminClient(api.URL, "mcp-reader", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := client.searchLogs(t.Context(), nil, logSearchInput{
		LogSource: LogSource{ClusterID: 3, ServiceID: 8, LogName: "tomcat"},
		Start:     "2026-12-10T06:00:00Z",
		End:       "2026-12-10T07:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ReportedCount != 501 || len(result.Previews) != 500 {
		t.Fatalf("got %d matches and %d previews, want 501 matches and 500 previews", result.ReportedCount, len(result.Previews))
	}
	for i, preview := range result.Previews {
		if !preview.Time.Equal(latest.Add(-time.Duration(i)*time.Second)) || preview.Preview != "connection refused [redacted]" {
			t.Fatalf("unexpected preview at index %d: %+v", i, preview)
		}
	}
}

func TestQueryToolsOverMCP(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/login" && r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
			return
		}
		q := r.URL.Query()
		if strings.HasPrefix(r.URL.Path, "/sys/inspection/executions/") && r.URL.Path != "/sys/inspection/executions/" {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" || len(q) != 0 {
				t.Errorf("invalid inspection detail request: %s %s", r.Method, r.URL)
			}
			switch r.URL.Path {
			case "/sys/inspection/executions/31/":
				fmt.Fprint(w, `{"code":200,"data":{"id":31,"task":null,"task_name":"巡检任务","status":"failed","trigger_type":"manual","create_time":"2026-12-10T08:00:00Z","start_time":null,"end_time":null,"task_snapshot":{"omit":true},"targets":[
					{"id":1,"target_name":"node","host_ip_snapshot":"192.0.2.8","instance_name_snapshot":"node-a","status":"failed","passed":false,"error_message":"","raw_result":{"omit":true},"results":[
						{"id":10,"check_key":"disk","check_type":"disk","name":"Disk usage","status":"fail","severity":"warning","group_name":"OS","message":"threshold exceeded","actual_value":{"omit":true}},
						{"id":11,"status":"error"},{"id":12,"status":"skipped"}]},
					{"id":2,"status":"failed","passed":false,"error_message":"dispatch failed","results":[]},
					{"id":3,"status":"success","passed":true,"results":[]},
					{"id":4,"status":"canceled","passed":null,"results":[]}
				]}}`)
			case "/sys/inspection/executions/404/":
				fmt.Fprint(w, `{"code":404,"msg":"巡检执行不存在"}`)
			default:
				t.Errorf("unexpected inspection detail path: %s", r.URL.Path)
				http.NotFound(w, r)
			}
			return
		}
		if r.URL.Path == "/monitor/current-alerts/" {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" || len(q) != 0 {
				t.Errorf("invalid current alerts request: %s %s", r.Method, r.URL)
			}
			fmt.Fprint(w, `{"code":200,"data":{"status":"success","count":1,"firing_count":1,"resolved_count":0,"warnings":["vmalert warning"],"results":[{"name":"DiskFull","severity":"warning","state":"firing","instance":"test-node","summary":"Disk usage high","rule_group":"disk","active_at":"2026-12-10T06:00:00Z","value":"95","history_id":42,"labels":{"internal":"omit"},"annotations":{"runbook_url":"omit"}}]}}`)
			return
		}
		if r.URL.Path == "/monitor/targets/prometheus/query/" || r.URL.Path == "/monitor/targets/prometheus/query-range/" {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" || q.Get("timeout") != "4s" {
				t.Errorf("invalid Prometheus request: %s %s", r.Method, r.URL)
			}
			if r.URL.Path == "/monitor/targets/prometheus/query/" {
				switch q.Get("query") {
				case `up{job="node"}`:
					if q.Has("time") {
						t.Errorf("unexpected instant query time: %v", q)
					}
					fmt.Fprint(w, `{"code":200,"data":{"status":"success","result_type":"vector","result":[{"metric":{"job":"node"},"value":[1700000000,"1"]}],"warnings":["upstream warning"]}}`)
				case "0/0":
					if q.Get("time") != "2026-12-10T06:00:00Z" {
						t.Errorf("invalid instant query time: %v", q)
					}
					fmt.Fprint(w, `{"code":200,"data":{"status":"success","result_type":"scalar","result":[1700000000,"NaN"]}}`)
				case "up{":
					fmt.Fprint(w, `{"code":400,"msg":"invalid expression"}`)
				case "up":
					fmt.Fprintf(w, `{"code":200,"data":{"status":"success","result_type":"vector","result":[{"metric":{"label":%q},"value":[1700000000,"1"]}]}}`, strings.Repeat("a", 128<<10))
				default:
					t.Errorf("unexpected instant query: %v", q)
					http.NotFound(w, r)
				}
			} else {
				if q.Get("query") != "up" || q.Get("start") != "2026-12-10T06:00:00Z" ||
					q.Get("end") != "2026-12-10T06:16:39Z" || q.Get("step") != "1" {
					t.Errorf("invalid range query parameters: %v", q)
				}
				fmt.Fprint(w, `{"code":200,"data":{"status":"success","result_type":"matrix","result":[{"metric":{},"values":[[1700000000,"1"],[1700000001,"0"]]}]}}`)
			}
			return
		}
		if r.URL.Path == "/assets/service-dependencies/topology/" {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" || q.Get("project") != "4" || q.Get("environment") != "5" {
				t.Errorf("invalid topology request: %s %s", r.Method, r.URL)
			}
			fmt.Fprint(w, `{"code":200,"data":{"scope":{"project_id":4,"environment_id":5},"nodes":[
				{"id":8,"name":"backend","code":"be","business_system_name":"TIB","enabled":true,"instances":[{"runtime_status_output":"omit"}]},
				{"id":9,"name":"database","code":"db","business_system_name":"TIB","enabled":true},
				{"id":10,"name":"standalone","code":"single","business_system_name":"TIB","enabled":false}],
				"edges":[{"source_service_id":8,"target_service_id":9,"interaction_type_name":"SQL","strength":"strong","fallback_plan":"omit"}]}}`)
			return
		}
		if r.URL.Path == "/monitor/elasticsearch-clusters/3/log-search/" {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" ||
				q.Get("application_service_id") != "8" || q.Get("log_name") != "tomcat" ||
				q.Get("start") != "2026-11-10T07:00:00Z" || q.Get("end") != "2026-12-10T07:00:00Z" ||
				q.Get("size") != "200" || q.Get("offset") != "0" {
				t.Errorf("invalid log request: %s %s", r.Method, r.URL)
			}
			fmt.Fprint(w, `{"code":200,"data":{"count":1,"results":[{"@timestamp":"2026-12-10T06:12:00Z","log_name":"tomcat",
				"log_level":"error","log_message":"Connection refused for user@example.test password=example-secret","message":"raw message to omit",
				"app_fields":{"access_key":"not-forwarded"}}]}}`)
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" || q.Get("page_size") != "25" {
			t.Errorf("invalid upstream request: %s %s", r.Method, r.URL)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var count int
		var rows string
		switch r.URL.Path {
		case "/monitor/alert-histories/":
			if q.Get("keyword") == "upstream-error" {
				fmt.Fprint(w, `{"code":502,"msg":"read failed"}`)
				return
			}
			if q.Get("page") != "2" || q.Get("keyword") != "test&node" || q.Get("state") != "resolved" ||
				q.Get("severity") != "warning" || q.Get("start_time") != "2026-12-10T06:00:00Z" ||
				q.Get("end_time") != "2026-12-10T07:00:00Z" {
				t.Errorf("invalid alert history filters: %v", q)
			}
			count, rows = 26, `[{"id":42,"alertname":"DiskFull","severity":"warning","state":"resolved","instance":"test-node","summary":"Disk usage high","rule_group":"disk","started_at":"2026-12-10T06:00:00Z","resolved_at":"2026-12-10T06:30:00Z","source":"prometheus","rule_snapshot":{"query":"omit"}}]`
		case "/assets/projects/":
			if q.Get("search") != "yilake" {
				t.Errorf("unexpected project lookup: %v", q)
			}
			count, rows = 2, `[{"id":3,"name":"yilake-demo"},{"id":4,"name":"Ilake display name","code":"yilake"}]`
		case "/assets/business-environments/":
			if q.Get("search") != "poc" {
				t.Errorf("unexpected environment lookup: %v", q)
			}
			count, rows = 1, `[{"id":5,"name":"poc"}]`
		case "/sys/inspection/executions/":
			if q.Get("page") != "1" || (q.Get("task") != "" && q.Get("task") != "8" && q.Get("task") != "9") {
				t.Errorf("unexpected inspection history query: %v", q)
			}
			count, rows = 1, `[{"id":31,"task":8,"task_name":"巡检任务","status":"failed","trigger_type":"manual",
				"create_time":"2026-12-10T08:00:00Z","start_time":"2026-12-10T08:01:00Z","end_time":"2026-12-10T08:02:00Z",
				"summary":{"internal":"omit"},"requested_username":"omit"}]`
			if !q.Has("task") {
				count, rows = 1, `[{"id":32,"task":null,"task_name":"已删除任务","status":"success","trigger_type":"manual",
					"create_time":"2026-12-10T08:00:00Z","start_time":null,"end_time":null}]`
			}
		case "/sys/inspection/tasks/":
			if q.Get("page") != "2" || q.Get("search") != "巡检" {
				t.Errorf("unexpected inspection query: %v", q)
			}
			count, rows = 26, `[{"id":8,"name":"巡检任务","project_name":"demo","environment_name":"test","enabled":true,
				"last_run_time":null,"next_run_time":"2026-12-11T00:00:00Z","groups":[{"shared_env":"omit"}]}]`
		case "/assets/hosts/":
			if q.Has("search") && (q.Get("page") != "2" || q.Get("search") != "host&name") {
				t.Errorf("unexpected host query: %v", q)
			}
			if !q.Has("search") && q.Get("page") != "1" && q.Get("page") != "2" {
				t.Errorf("unexpected unfiltered host page: %v", q)
			}
			count, rows = 51, `[{"id":8,"instance_name":"host&name","ip":"192.0.2.8","environment_name":"poc","webssh_login_users":"omit"}]`
		case "/assets/business-systems/":
			if q.Get("search") != "TIB" {
				t.Errorf("unexpected system query: %v", q)
			}
			count, rows = 2, `[{"id":1,"name":"TIB","project_code":"other"},{"id":2,"name":"TIB","project_code":"yilake"}]`
		case "/assets/application-services/":
			if q.Get("business_system") != "2" {
				t.Errorf("unexpected service query: %v", q)
			}
			count, rows = 2, `[{"id":12,"name":"db","environment":5,"environment_name":"poc"},
				{"id":13,"name":"redis","environment":6,"environment_name":"prod"}]`
		case "/assets/application-deployments/":
			if q.Get("application_service__business_system") != "2" || q.Get("application_service__environment") != "5" {
				t.Errorf("unexpected deployment query: %v", q)
			}
			// Host 99 is linked to the requested business in prod and a different business in poc.
			count, rows = 26, `[{"host":8,"host_ip":"192.0.2.8","application_service_ids":[12]}]`
			if q.Get("page") == "1" {
				rows = "[" + strings.Repeat(`{"host":99,"host_ip":"192.0.2.99","application_service_ids":[13,14]},`, 24) +
					`{"host":8,"host_ip":"192.0.2.8","application_service_ids":[12]}]`
			} else if q.Get("page") != "2" {
				t.Errorf("unexpected deployment page: %v", q)
			}
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"code":200,"data":{"count":%d,"results":%s}}`, count, rows)
	}))
	t.Cleanup(api.Close)
	token := strings.Repeat("ab", 32)
	handler, err := NewHandler(api.URL, "mcp-reader", "test-password", token, []LogSource{{ClusterID: 3, ServiceID: 8, LogName: "tomcat"}})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(handler)
	t.Cleanup(endpoint.Close)
	ctx := t.Context()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport(token)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	for _, test := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"autoadmin_host_search", map[string]any{"search": " host&name ", "page": 2}, `{"count":51,"has_more":true,"hosts":[{"environment_name":"poc","id":8,"instance_name":"host\u0026name","ip":"192.0.2.8"}],"page":2}`},
		{"autoadmin_host_search", map[string]any{}, `{"count":51,"has_more":true,"hosts":[{"environment_name":"poc","id":8,"instance_name":"host\u0026name","ip":"192.0.2.8"}],"page":1}`},
		{"autoadmin_host_search", map[string]any{"search": "   ", "page": 2}, `{"count":51,"has_more":true,"hosts":[{"environment_name":"poc","id":8,"instance_name":"host\u0026name","ip":"192.0.2.8"}],"page":2}`},
		{"autoadmin_deployment_hosts", map[string]any{"project": "yilake", "business_system": "TIB", "environment": "poc"}, `{"count":1,"hosts":[{"id":8,"ip":"192.0.2.8","services":["db"]}]}`},
		{"autoadmin_service_topology", map[string]any{"project": " yilake ", "environment": "poc"}, `{"edges":[{"interaction_type_name":"SQL","source_service_id":8,"strength":"strong","target_service_id":9}],"nodes":[{"business_system_name":"TIB","code":"be","enabled":true,"id":8,"name":"backend"},{"business_system_name":"TIB","code":"db","enabled":true,"id":9,"name":"database"},{"business_system_name":"TIB","code":"single","enabled":false,"id":10,"name":"standalone"}],"scope":{"environment_id":5,"project_id":4}}`},
		{"autoadmin_current_alerts", nil, `{"alerts":[{"active_at":"2026-12-10T06:00:00Z","history_id":42,"instance":"test-node","name":"DiskFull","rule_group":"disk","severity":"warning","state":"firing","summary":"Disk usage high","value":"95"}],"count":1,"firing_count":1,"resolved_count":0,"warnings":["vmalert warning"]}`},
		{"autoadmin_alert_history", map[string]any{"page": 2, "keyword": " test&node ", "state": "resolved", "severity": "warning", "start_time": "2026-12-10T14:00:00+08:00", "end_time": "2026-12-10T15:00:00+08:00"}, `{"alerts":[{"alertname":"DiskFull","id":42,"instance":"test-node","resolved_at":"2026-12-10T06:30:00Z","resolved_by_reconciliation":false,"rule_group":"disk","severity":"warning","source":"prometheus","started_at":"2026-12-10T06:00:00Z","state":"resolved","summary":"Disk usage high"}],"count":26,"has_more":false,"page":2}`},
		{"autoadmin_prometheus_query", map[string]any{"query": `up{job="node"}`}, `{"result":[{"metric":{"job":"node"},"value":[1700000000,"1"]}],"result_type":"vector","warnings":["upstream warning"]}`},
		{"autoadmin_prometheus_query", map[string]any{"query": "0/0", "time": "2026-12-10T14:00:00+08:00"}, `{"result":[1700000000,"NaN"],"result_type":"scalar"}`},
		{"autoadmin_prometheus_query_range", map[string]any{"query": "up", "start": "2026-12-10T14:00:00+08:00", "end": "2026-12-10T14:16:39+08:00", "step_seconds": 1}, `{"result":[{"metric":{},"values":[[1700000000,"1"],[1700000001,"0"]]}],"result_type":"matrix"}`},
		{"autoadmin_inspection_tasks", map[string]any{"search": " 巡检 ", "page": 2}, `{"count":26,"has_more":false,"page":2,"tasks":[{"enabled":true,"environment_name":"test","id":8,"last_run_time":null,"name":"巡检任务","next_run_time":"2026-12-11T00:00:00Z","project_name":"demo"}]}`},
		{"autoadmin_inspection_executions", map[string]any{"task_id": 8}, `{"count":1,"executions":[{"create_time":"2026-12-10T08:00:00Z","end_time":"2026-12-10T08:02:00Z","id":31,"start_time":"2026-12-10T08:01:00Z","status":"failed","task":8,"task_name":"巡检任务","trigger_type":"manual"}],"has_more":false,"page":1}`},
		{"autoadmin_inspection_executions", map[string]any{}, `{"count":1,"executions":[{"create_time":"2026-12-10T08:00:00Z","end_time":null,"id":32,"start_time":null,"status":"success","task":null,"task_name":"已删除任务","trigger_type":"manual"}],"has_more":false,"page":1}`},
		{"autoadmin_log_search", map[string]any{"cluster_id": 3, "service_id": 8, "log_name": "tomcat", "start": "2026-11-10T15:00:00+08:00", "end": "2026-12-10T15:00:00+08:00"}, `{"previews":[{"level":"ERROR","preview":"connection refused [redacted]","timestamp":"2026-12-10T06:12:00Z"}],"reported_count":1}`},
	} {
		t.Run(test.tool, func(t *testing.T) {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: test.tool, Arguments: test.args})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError {
				t.Fatalf("unexpected MCP error: %+v", result.Content)
			}
			got, err := json.Marshal(result.StructuredContent)
			if err != nil || string(got) != test.want {
				t.Fatalf("got %s (%v); want %s", got, err, test.want)
			}
		})
	}
	t.Run("inspection detail distinguishes target and check outcomes", func(t *testing.T) {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "autoadmin_inspection_execution_detail", Arguments: inspectionExecutionDetailInput{ExecutionID: 31}})
		if err != nil || result.IsError {
			t.Fatalf("unexpected MCP response: %+v, %v", result, err)
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var detail inspectionExecutionDetailResult
		if err := json.Unmarshal(raw, &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Execution.ID != 31 || detail.Execution.TaskID != nil || detail.TargetCount != 4 ||
			detail.PassedTargetCount != 1 || detail.FailedTargetCount != 2 || detail.FailedCheckCount != 2 {
			t.Fatalf("unexpected execution and counts: %s", raw)
		}
		if len(detail.Execution.Targets) != 4 || len(detail.Execution.Targets[0].Results) != 3 ||
			detail.Execution.Targets[0].HostIP != "192.0.2.8" || detail.Execution.Targets[0].Results[0].Message != "threshold exceeded" ||
			detail.Execution.Targets[1].ErrorMessage != "dispatch failed" || strings.Contains(string(raw), `"omit"`) {
			t.Fatalf("incorrect detail projection: %s", raw)
		}
	})
	for _, test := range []logSearchInput{
		{LogSource: LogSource{ClusterID: 3, ServiceID: 8, LogName: " "}, Start: "2026-12-10T06:00:00Z", End: "2026-12-10T07:00:00Z"},
		{LogSource: LogSource{ClusterID: 3, ServiceID: 8, LogName: "tomcat"}, Start: "2026-11-10T00:00:00Z", End: "2026-12-10T00:00:01Z"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "autoadmin_log_search", Arguments: test})
		if err != nil || !result.IsError {
			t.Fatalf("invalid log query was not rejected: %+v, %v", result, err)
		}
	}
	for _, test := range []struct {
		name string
		tool string
		args any
		want string
	}{
		{"too many evaluations", "autoadmin_prometheus_query_range", prometheusRangeInput{
			Query: "up", Start: "2026-12-10T06:00:00Z", End: "2026-12-10T06:16:40Z", StepSeconds: 1,
		}, "range exceeds 1000 evaluation points"},
		{"invalid step", "autoadmin_prometheus_query_range", prometheusRangeInput{
			Query: "up", Start: "2026-12-10T06:00:00Z", End: "2026-12-10T06:01:00Z", StepSeconds: 0,
		}, "step_seconds"},
		{"upstream rejection", "autoadmin_prometheus_query", prometheusInstantInput{Query: "up{"}, "business code 400"},
		{"oversized result", "autoadmin_prometheus_query", prometheusInstantInput{Query: "up"}, "exceeds 128 KiB"},
		{"reversed alert history range", "autoadmin_alert_history", alertHistoryInput{StartTime: "2026-12-10T07:00:00Z", EndTime: "2026-12-10T06:00:00Z"}, "end_time must not be before start_time"},
		{"invalid alert history time", "autoadmin_alert_history", alertHistoryInput{StartTime: "2026-12-10"}, "start_time must be RFC3339"},
		{"alert history upstream failure", "autoadmin_alert_history", alertHistoryInput{Keyword: "upstream-error"}, "business code 502"},
		{"invalid execution ID", "autoadmin_inspection_execution_detail", inspectionExecutionDetailInput{ExecutionID: 0}, "execution_id must be a positive integer"},
		{"execution not found", "autoadmin_inspection_execution_detail", inspectionExecutionDetailInput{ExecutionID: 404}, "business code 404"},
		{"negative task ID", "autoadmin_inspection_executions", map[string]any{"task_id": -1}, "task_id must be a positive integer"},
		{"execution outside task", "autoadmin_inspection_executions", map[string]any{"task_id": 9}, "outside the requested task"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: test.tool, Arguments: test.args})
			if err != nil {
				t.Fatal(err)
			}
			if !result.IsError || len(result.Content) != 1 {
				t.Fatalf("expected a tool error, got %+v", result)
			}
			message, ok := result.Content[0].(*mcp.TextContent)
			if !ok || !strings.Contains(message.Text, test.want) {
				t.Fatalf("expected error containing %q, got %+v", test.want, result.Content)
			}
		})
	}
	t.Run("reject zero task ID", func(t *testing.T) {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "autoadmin_inspection_executions", Arguments: map[string]any{"task_id": 0}})
		if err != nil {
			t.Fatal(err)
		}

		if !result.IsError {
			t.Fatal("nonpositive task ID was accepted")
		}
	})
}

func TestLogSearchRespectsConfiguredRestrictions(t *testing.T) {
	input := logSearchInput{
		LogSource: LogSource{ClusterID: 3, ServiceID: 8, LogName: "tomcat"},
		Start:     "2026-12-10T06:00:00Z",
		End:       "2026-12-10T07:00:00Z",
	}
	for _, sources := range [][]LogSource{
		{},
		{{ClusterID: 3, ServiceID: 9, LogName: "tomcat"}},
	} {
		client := djadminClient{logSources: sources}
		_, _, err := client.searchLogs(t.Context(), nil, input)
		if err == nil || !strings.Contains(err.Error(), "not approved") {
			t.Fatal("explicit log restrictions did not reject the source before contacting djadmin")
		}
	}
}
