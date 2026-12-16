package mcpserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostDiagnostics(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/login" {
			fmt.Fprint(w, `{"code":200,"data":{"token":"test-jwt"}}`)
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "test-jwt" {
			t.Errorf("invalid upstream request: %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/assets/projects/":
			fmt.Fprint(w, `{"code":200,"data":{"count":1,"results":[{"id":1,"code":"demo"}]}}`)
		case "/assets/business-environments/":
			fmt.Fprint(w, `{"code":200,"data":{"count":1,"results":[{"id":2,"code":"poc"}]}}`)
		case "/assets/service-dependencies/topology/":
			q := r.URL.Query()
			if q.Get("project") != "1" || q.Get("environment") != "2" {
				t.Errorf("invalid scope: %v", q)
			}
			fmt.Fprint(w, `{"code":200,"data":{"scope":{"project_id":1,"environment_id":2},"nodes":[
				{"id":8,"name":"backend","instances":[]},{"id":9,"name":"database","instances":[
				{"id":91,"host_id":81,"host_ip":"192.0.2.8"},{"id":92,"host_id":82,"host_ip":"192.0.2.80"}]}],
				"edges":[{"source_service_id":8,"target_service_id":9,"strength":"strong"},{"source_service_id":9,"target_service_id":8,"strength":"weak"}]}}`)
		case "/monitor/targets/":
			if r.URL.Query().Get("search") != "192.0.2.8" {
				t.Errorf("invalid target query: %s", r.URL)
			}
			fmt.Fprint(w, `{"code":200,"data":{"count":2,"results":[{"host_ip":"192.0.2.8","managed_enabled":true},{"host_ip":"192.0.2.80"}]}}`)
		case "/monitor/targets/prometheus/targets/":
			fmt.Fprint(w, `{"code":200,"data":{"status":"success","count":2,"warnings":["upstream warning"],"results":[
				{"instance":"custom-label","job":"exporter","health":"down","scrape_url":"http://192.0.2.8:9100/metrics?token=omit","last_scrape":"2026-12-10T06:00:00Z","last_error":"connection refused: secret=omit"},
				{"instance":"192.0.2.80:9100","health":"up"}]}}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	client, err := newDJAdminClient(api.URL, "mcp-reader", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("host impact uses incoming edges and exact IPs", func(t *testing.T) {
		_, got, err := client.hostServiceImpact(t.Context(), nil, hostImpactInput{IP: "192.0.2.8", topologyInput: topologyInput{Project: "demo", Environment: "poc"}})
		if err != nil || len(got.Services) != 1 || len(got.DirectDependents) != 1 {
			t.Fatalf("unexpected impact: %+v, %v", got, err)
		}
		service := got.Services[0]
		if service.ID != 9 || len(service.HostInstances) != 1 || service.HostInstances[0].ID != 91 ||
			len(service.OtherInstances) != 1 || service.OtherInstances[0].ID != 92 || got.DirectDependents[0].SourceService.ID != 8 {
			t.Fatalf("incorrect deployments or incoming dependency: %+v", got)
		}
	})
	t.Run("scrape status keeps registration and health separate", func(t *testing.T) {
		_, got, err := client.hostScrapeStatus(t.Context(), nil, scrapeStatusInput{IP: "192.0.2.8"})
		if err != nil || len(got.Registrations) != 1 || !got.Registrations[0].ManagedEnabled || len(got.ActiveTargets) != 1 || !got.HasWarnings {
			t.Fatalf("unexpected scrape status: %+v, %v", got, err)
		}
		target := got.ActiveTargets[0]
		if target.Health != "down" || target.ErrorSummary != "connection_refused" || target.LastScrape != "2026-12-10T06:00:00Z" {
			t.Fatalf("incorrect target health: %+v", target)
		}
	})
}
