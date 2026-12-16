package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServiceStatusOverMCP(t *testing.T) {
	now := time.Now().UTC()
	incomplete := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/login" && r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/assets/business-systems/":
			fmt.Fprint(w, `{"code":200,"data":{"count":2,"results":[{"id":1,"name":"TIB","project_name":"p1"},{"id":2,"name":"TIB","project_name":"p2"}]}}`)
		case "/assets/application-services/":
			fmt.Fprint(w, `{"code":200,"data":{"count":3,"results":[{"id":1,"name":"app1","business_system":1,"environment_name":"test","enabled":true},{"id":2,"name":"app2","business_system":2,"environment_name":"prod","enabled":true},{"id":3,"name":"no-instance","business_system":2,"enabled":false}]}}`)
		case "/assets/application-deployments/":
			fmt.Fprint(w, `{"code":200,"data":{"count":6,"results":[{"id":1,"instance_name":"shared","enabled":true,"host_ip":"192.0.2.1","application_service_ids":[1,2]},{"id":2,"enabled":true,"application_service_ids":[1]},{"id":3,"enabled":true,"application_service_ids":[2]},{"id":4,"enabled":true,"application_service_ids":[2]},{"id":5,"enabled":false,"application_service_ids":[2]},{"id":6,"application_service_ids":[]}]}}`)
		case "/assets/application-deployments/runtime-status/":
			if r.URL.Query().Get("ids") != "1,2,3,4,5" {
				t.Errorf("unexpected IDs: %s", r.URL.RawQuery)
			}
			items := []map[string]any{
				{"id": 1, "runtime_status": "stopped", "last_status_check_time": now.Format(time.RFC3339Nano), "runtime_status_output": "error secret-token"},
				{"id": 2, "runtime_status": "error", "last_status_check_time": now.Format(time.RFC3339Nano)},
				{"id": 3, "runtime_status": "running", "last_status_check_time": now.Add(-4 * time.Minute).Format(time.RFC3339Nano)},
				{"id": 4, "runtime_status": "running", "last_status_check_time": now.Format(time.RFC3339Nano)},
				{"id": 5, "runtime_status": "stopped", "last_status_check_time": nil},
			}
			if incomplete {
				items = items[:4]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"results": items}})
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	client, err := newDJAdminClient(api.URL, "reader", "password")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("ab", 32)
	endpoint := httptest.NewServer(newMCPHandler(client, token))
	defer endpoint.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: endpoint.URL + "/mcp", DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: bearerTransport(token)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range tools.Tools {
		if tool.Name == "autoadmin_service_status" {
			found = strings.Contains(tool.Description, "所有项目哪些服务有问题") &&
				strings.Contains(tool.Description, "error means check failed") &&
				tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		}
	}
	if !found {
		t.Fatal("status discovery metadata is missing the service problem intent or semantics")
	}
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "autoadmin_service_status", Arguments: map[string]any{}})
	if err != nil || result.IsError {
		t.Fatalf("status call failed: %+v %v", result, err)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var got serviceStatusResult
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	want := statusSummary{Total: 5, Running: 1, Stopped: 1, Error: 1, Unknown: 2, Stale: 1, ServiceTreeAbnormal: 3}
	if got.Summary != want || got.UnlinkedCount != 1 || len(got.ServicesNoInstance) != 1 {
		t.Fatalf("unexpected summary: %+v", got)
	}
	if len(got.Instances[0].Services) != 2 || got.Instances[0].Services[1].Project != "p2" ||
		got.Instances[0].Diagnostic != "error [redacted]" || strings.Contains(string(encoded), "secret-token") || !got.Instances[2].Stale {
		t.Fatalf("unexpected instances: %+v", got.Instances)
	}
	incomplete = true
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "autoadmin_service_status", Arguments: map[string]any{}})
	if err != nil || !result.IsError {
		t.Fatalf("incomplete snapshots must fail: %+v %v", result, err)
	}
}
