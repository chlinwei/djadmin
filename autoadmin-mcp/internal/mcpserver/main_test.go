package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPRejectsUnauthorizedRequests(t *testing.T) {
	handler := newMCPHandler(&djadminClient{}, strings.Repeat("ab", 32))
	for _, header := range []string{"", "Bearer " + strings.Repeat("ff", 32)} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", header)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("unauthorized request returned HTTP %d", rec.Code)
		}
	}
}

type bearerTransport string

func (token bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(req)
}

func TestServiceCountOverMCP(t *testing.T) {
	tests := []struct {
		name     string
		listBody string
		want     int64
		wantErr  bool
	}{
		{"total not page length", `{"code":200,"data":{"count":42,"results":[{"name":"private-service"}]}}`, 42, false},
		{"valid zero", `{"code":200,"data":{"count":0}}`, 0, false},
		{"missing count", `{"code":200,"data":{}}`, 0, true},
		{"business failure", `{"code":301,"data":{"count":0}}`, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/sys/login":
					var credentials map[string]string
					if err := json.NewDecoder(r.Body).Decode(&credentials); err != nil || credentials["username"] != "mcp-reader" || credentials["password"] != "test-password" {
						t.Error("wrong djadmin login credentials")
						http.Error(w, "bad login", http.StatusUnauthorized)
						return
					}
					fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
				case r.Method == http.MethodGet && r.URL.Path == "/assets/application-services/":
					if r.Header.Get("Authorization") != "test-jwt" || r.URL.RawQuery != "page=1&page_size=1" {
						t.Errorf("wrong authorization or pagination: %v", r.URL.Query())
						http.Error(w, "bad query", http.StatusBadRequest)
						return
					}
					fmt.Fprint(w, tt.listBody)
				default:
					t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(api.Close)
			client, err := newDJAdminClient(api.URL, "mcp-reader", "test-password")
			if err != nil {
				t.Fatal(err)
			}
			token := strings.Repeat("ab", 32)
			endpoint := httptest.NewServer(newMCPHandler(client, token))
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
			tools, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, tool := range tools.Tools {
				names[tool.Name] = true
			}
			wantNames := []string{
				"autoadmin_service_status",
				"autoadmin_service_count", "autoadmin_service_topology", "autoadmin_host_search", "autoadmin_deployment_hosts",
				"autoadmin_host_snapshot", "autoadmin_host_performance", "autoadmin_host_service_tree",
				"autoadmin_inspection_tasks", "autoadmin_inspection_executions", "autoadmin_inspection_execution_detail", "autoadmin_log_search",
				"autoadmin_prometheus_query", "autoadmin_prometheus_query_range", "autoadmin_current_alerts", "autoadmin_alert_history",
				"autoadmin_host_service_impact", "autoadmin_host_scrape_status", "autoadmin_alert_notification_chain",
				"autoadmin_automation_jobs", "autoadmin_automation_job_detail",
			}
			if len(names) != len(wantNames) {
				t.Fatalf("unexpected tools: %+v", tools.Tools)
			}
			for _, name := range wantNames {
				if !names[name] {
					t.Fatalf("missing tool: %s", name)
				}
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "autoadmin_service_count"})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError != tt.wantErr {
				t.Fatalf("IsError = %t; want %t: %+v", result.IsError, tt.wantErr, result.Content)
			}
			if tt.wantErr {
				if result.StructuredContent != nil {
					t.Fatalf("failed call returned data: %+v", result.StructuredContent)
				}
				return
			}
			data, ok := result.StructuredContent.(map[string]any)
			number, countOK := data["count"].(json.Number)
			count, countErr := number.Int64()
			if !ok || len(data) != 1 || !countOK || countErr != nil || count != tt.want {
				t.Fatalf("unexpected structured content: %#v", result.StructuredContent)
			}
		})
	}
}
