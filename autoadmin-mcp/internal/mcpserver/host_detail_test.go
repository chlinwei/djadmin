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

func TestHostDetailTools(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/login" && r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/assets/hosts/935/":
			fmt.Fprint(w, `{"code":200,"data":{"id":935,"instance_name":"node","ip":"192.0.2.9","environment":1,"environment_name":"test","remark":"database","agent_online":true,
				"last_collect_time":"2026-12-11T03:00:00Z","webssh_default_username":"do-not-return",
				"system":{"hostname":"node","os_type":"Linux"},"hardware":{"cpu_cores":12,"memory_gb":31.1},
				"runtime":{"cpu_usage_percent":15.5,"memory_usage_percent":60.0,"collected_at":"2026-12-11T03:00:00Z",
					"cpu_times":{"us":2.5,"id":80},"memory":{"used":"19Gi","total":"31Gi","secret":"do-not-return"},
					"disk_io":{"/dev/sda":{"read_speed":"1MiB/s","write_speed":"2MiB/s","private":"do-not-return"}}},
				"disks":[{"device":"/dev/sda","mount_point":"/","size_gb":100,"used_gb":50}],
				"monitors":[{"name":"node_exporter","enabled":true,"port":9200,"install_message":"do-not-return"}]}}`)
		case "/assets/hosts/936/":
			fmt.Fprint(w, `{"code":200,"data":{"id":936,"ip":"192.0.2.10","runtime":null,"system":null,"hardware":null,"disks":[],"monitors":[]}}`)
		case "/assets/application-deployments/":
			fmt.Fprint(w, `{"code":200,"data":{"count":3,"results":[
				{"id":11,"host":935,"instance_name":"node-app","application_service_ids":[21,22,99]},
				{"id":12,"host":935,"instance_name":"unlinked","application_service_ids":[]},
				{"id":13,"host":936,"instance_name":"other","application_service_ids":[21]}]}}`)
		case "/assets/application-services/":
			fmt.Fprint(w, `{"code":200,"data":{"count":2,"results":[
				{"id":21,"name":"app","business_system":31,"environment":1},
				{"id":22,"name":"wrong-env","business_system":31,"environment":2}]}}`)
		case "/assets/business-systems/":
			fmt.Fprint(w, `{"code":200,"data":{"count":1,"results":[{"id":31,"name":"TIB","project":41,"project_name":"yilake"}]}}`)
		case "/monitor/targets/prometheus/query-range/":
			q := r.URL.Query()
			if q.Get("query") != `100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{instance="192.0.2.9:9200",mode="idle"}[5m])))` ||
				q.Get("start") != "2026-12-11T02:00:00Z" || q.Get("end") != "2026-12-11T03:00:00Z" || q.Get("step") != "30" {
				t.Errorf("unexpected query: %v", q)
			}
			fmt.Fprint(w, `{"code":200,"data":{"status":"success","result_type":"matrix","result":[{"metric":{"instance":"192.0.2.9:9200"},"values":[[1765422000,"12.5"]]}],"warnings":["test warning"]}}`)
		default:
			t.Errorf("unexpected URL: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	client, err := newDJAdminClient(api.URL, "mcp-reader", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("ab", 32)
	endpoint := httptest.NewServer(newMCPHandler(client, token))
	defer endpoint.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: endpoint.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport(token)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	call := func(t *testing.T, name string, args map[string]any) (*mcp.CallToolResult, string) {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return result, string(data)
	}
	t.Run("snapshot preserves metrics and filters private fields", func(t *testing.T) {
		result, data := call(t, "autoadmin_host_snapshot", map[string]any{"host_id": 935})
		if result.IsError || !strings.Contains(data, `"cpu_usage_percent":15.5`) || !strings.Contains(data, `"read_speed":"1MiB/s"`) ||
			!strings.Contains(data, `"collected_at":"2026-12-11T03:00:00Z"`) || !strings.Contains(data, `"remark":"database"`) ||
			!strings.Contains(data, `"agent_online":true`) || strings.Contains(data, "do-not-return") {
			t.Fatalf("unexpected snapshot: %s %+v", data, result.Content)
		}
		result, data = call(t, "autoadmin_host_snapshot", map[string]any{"host_id": 936})
		if result.IsError || !strings.Contains(data, `"runtime":null`) {
			t.Fatalf("missing snapshot should remain null: %s", data)
		}
		result, _ = call(t, "autoadmin_host_snapshot", map[string]any{"host_id": 0})
		if !result.IsError {
			t.Fatal("invalid host ID was accepted")
		}
	})
	t.Run("service tree includes unlinked and inconsistent relationships", func(t *testing.T) {
		result, data := call(t, "autoadmin_host_service_tree", map[string]any{"host_id": 935})
		if result.IsError || !strings.Contains(data, `"deployment_count":2`) || !strings.Contains(data, `"service_count":1`) ||
			!strings.Contains(data, `"project_name":"yilake"`) || !strings.Contains(data, `"instance_name":"unlinked"`) ||
			!strings.Contains(data, `"reason":"environment_mismatch"`) || !strings.Contains(data, `"reason":"service_not_found"`) {
			t.Fatalf("unexpected service tree: %s %+v", data, result.Content)
		}
	})
	t.Run("performance uses host IP and exporter port", func(t *testing.T) {
		args := map[string]any{"host_id": 935, "metric": "cpu", "start": "2026-12-11T02:00:00Z", "end": "2026-12-11T03:00:00Z", "step_seconds": 30}
		result, data := call(t, "autoadmin_host_performance", args)
		if result.IsError || !strings.Contains(data, `"result_type":"matrix"`) || !strings.Contains(data, `"test warning"`) {
			t.Fatalf("unexpected performance result: %s %+v", data, result.Content)
		}
		args["metric"] = "not-a-metric"
		result, _ = call(t, "autoadmin_host_performance", args)
		if !result.IsError {
			t.Fatal("unknown metric was accepted")
		}
		args["metric"] = "cpu"
		args["host_id"] = 936
		result, _ = call(t, "autoadmin_host_performance", args)
		if !result.IsError {
			t.Fatal("host without enabled exporter was accepted")
		}
	})
}
