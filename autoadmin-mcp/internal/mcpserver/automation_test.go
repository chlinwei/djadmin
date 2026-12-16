package mcpserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type automationTestTransport func(*http.Request) (*http.Response, error)

func (f automationTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func mockAutomationClient(t *testing.T, calls *[]string, read func(*http.Request) (int, string)) *djadminClient {
	t.Helper()
	client, err := newDJAdminClient("https://djadmin.invalid", "reader", "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	client.http.Transport = automationTestTransport(func(req *http.Request) (*http.Response, error) {
		*calls = append(*calls, req.Method+" "+req.URL.RequestURI())
		status, body := http.StatusOK, `{"code":200,"data":{"token":"reader-jwt"}}`
		if req.URL.Path != "/sys/login" {
			if req.Method != http.MethodGet || req.Header.Get("Authorization") != "reader-jwt" || req.Body != nil {
				t.Fatalf("expected a bodyless GET with reader JWT, got %s %s", req.Method, req.URL.Path)
			}
			status, body = read(req)
		} else if req.Method != http.MethodPost {
			t.Fatalf("login method: %s", req.Method)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return client
}

func assertAutomationRequests(t *testing.T, calls []string, expected ...string) {
	t.Helper()
	if !slices.Equal(calls, expected) {
		t.Fatalf("requests = %q; want %q", calls, expected)
	}
}

func TestAutomationHistoryUsesOnePageWithoutTimeBounds(t *testing.T) {
	var calls []string
	client := mockAutomationClient(t, &calls, func(*http.Request) (int, string) {
		return 200, `{"code":200,"data":{"count":51,"results":[{"id":27,"status":"failed",
			"create_time":"2026-12-10T09:00:00Z","task_name":"deployment",
			"extra_vars":{"token":"DO-NOT-EXPOSE"},"template_content_snapshot":"DO-NOT-EXPOSE",
			"inventory_snapshot":{"hosts":[{"host_id":4}]},"requested_username":"DO-NOT-EXPOSE",
			"result_summary":{"message":"DO-NOT-EXPOSE","failed":1}}]}}`
	})
	_, result, err := client.listAutomationJobs(t.Context(), nil, automationJobsInput{Status: "failed", Page: 2})
	if err != nil || result.Count != 51 || result.Page != 2 || !result.HasMore || len(result.Jobs) != 1 || result.Jobs[0].ID != 27 {
		t.Fatalf("unexpected history: %+v, %v", result, err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), "DO-NOT-EXPOSE") || strings.Contains(string(encoded), "inventory_snapshot") || strings.Contains(string(encoded), "result_summary") {
		t.Fatalf("unexpected JSON: %s, %v", encoded, err)
	}
	assertAutomationRequests(t, calls, "POST /sys/login", "GET /sys/automation/jobs/?page=2&page_size=25&status=failed")
}

func TestAutomationHistoryFiltersCreationTimeBeforePaging(t *testing.T) {
	for _, tt := range []struct {
		page, size int
		first      int64
		hasMore    bool
	}{
		{1, 25, 28, true},
		{2, 1, 1, false},
		{3, 0, 0, false},
	} {
		t.Run(fmt.Sprint(tt.page), func(t *testing.T) {
			var calls []string
			client := mockAutomationClient(t, &calls, func(req *http.Request) (int, string) {
				high, low := 28, 4
				if req.URL.Query().Get("page") == "2" {
					high, low = 3, 1
				}
				var jobs []string
				for id := high; id >= low; id-- {
					created := "2026-12-10T09:30:00Z"
					switch id {
					case 28:
						created = "2026-12-10T10:00:00Z"
					case 27:
						created = "2026-12-10T10:00:00.001Z"
					case 26:
						created = "2026-12-10T08:59:59Z"
					case 1:
						created = "2026-12-10T09:00:00Z"
					}
					jobs = append(jobs, fmt.Sprintf(`{"id":%d,"status":"pending","create_time":%q,"start_time":null}`, id, created))
				}
				return 200, fmt.Sprintf(`{"code":200,"data":{"count":28,"results":[%s]}}`, strings.Join(jobs, ","))
			})
			_, result, err := client.listAutomationJobs(t.Context(), nil, automationJobsInput{
				Status: "pending", Page: tt.page, CreatedAfter: "2026-12-10T17:00:00+08:00", CreatedBefore: "2026-12-10T10:00:00Z",
			})
			if err != nil || result.Count != 26 || result.Page != tt.page || result.HasMore != tt.hasMore || result.Jobs == nil || len(result.Jobs) != tt.size {
				t.Fatalf("unexpected time-filtered history: %+v, %v", result, err)
			}
			if tt.size > 0 && result.Jobs[0].ID != tt.first {
				t.Fatalf("first job = %d; want %d", result.Jobs[0].ID, tt.first)
			}
			assertAutomationRequests(t, calls, "POST /sys/login",
				"GET /sys/automation/jobs/?page=1&page_size=25&status=pending", "GET /sys/automation/jobs/?page=2&page_size=25&status=pending")
		})
	}
}

func TestAutomationHistoryRejectsInvalidOrUnboundedQueries(t *testing.T) {
	var calls []string
	client := mockAutomationClient(t, &calls, func(*http.Request) (int, string) {
		return 200, `{"code":200,"data":{"count":251,"results":[]}}`
	})
	for _, input := range []automationJobsInput{
		{Status: "all"}, {Page: -1}, {CreatedAfter: "2026-12-10"}, {CreatedBefore: "2026-12-10T10:00:00"},
		{CreatedAfter: "2026-12-10T10:00:01Z", CreatedBefore: "2026-12-10T10:00:00Z"},
	} {
		if _, _, err := client.listAutomationJobs(t.Context(), nil, input); err == nil {
			t.Errorf("accepted invalid input %+v", input)
		}
	}
	if _, _, err := client.getAutomationJobDetail(t.Context(), nil, automationJobDetailInput{}); err == nil {
		t.Error("accepted missing job_id")
	}
	assertAutomationRequests(t, calls)
	_, result, err := client.listAutomationJobs(t.Context(), nil, automationJobsInput{CreatedAfter: "2026-12-10T09:00:00Z"})
	if err == nil || !strings.Contains(err.Error(), "250") || result.Jobs != nil {
		t.Fatalf("expected scan limit without partial jobs; got %+v, %v", result, err)
	}
	assertAutomationRequests(t, calls, "POST /sys/login", "GET /sys/automation/jobs/?page=1&page_size=25")
}

func TestAutomationDetailAllowlistsSnapshotAndNumericOutcome(t *testing.T) {
	var calls []string
	client := mockAutomationClient(t, &calls, func(*http.Request) (int, string) {
		return 200, `{"code":200,"data":{"id":42,"status":"failed","create_time":"2026-12-10T09:00:00Z",
			"job_output":"DO-NOT-EXPOSE","template_content_snapshot":"DO-NOT-EXPOSE","requested_username":"DO-NOT-EXPOSE",
			"extra_vars":{"credentials":"DO-NOT-EXPOSE"},"result_summary":{"rc":2,"failed":1,"message":"DO-NOT-EXPOSE","stderr":"DO-NOT-EXPOSE"},
			"inventory_snapshot":{"selected_host_ids":[4,5],"hosts":[
				{"host_id":4,"host_name":"app-4","host_ip":"192.0.2.4","status":"DO-NOT-EXPOSE","password":"DO-NOT-EXPOSE"},
				{"host_id":5,"name":"app-5","ip":"192.0.2.5","stdout":"DO-NOT-EXPOSE"}]}}}`
	})
	_, result, err := client.getAutomationJobDetail(t.Context(), nil, automationJobDetailInput{JobID: 42})
	if err != nil || result.Job.ID != 42 || result.Job.Status != "failed" ||
		result.ReportedFailedCount == nil || *result.ReportedFailedCount != 1 || result.ExitCode == nil || *result.ExitCode != 2 ||
		!slices.Equal(result.TargetHosts, []automationJobHost{{4, "app-4", "192.0.2.4"}, {5, "app-5", "192.0.2.5"}}) {
		t.Fatalf("unexpected job detail: %+v, %v", result, err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), "DO-NOT-EXPOSE") {
		t.Fatalf("unexpected JSON: %s, %v", encoded, err)
	}
	assertAutomationRequests(t, calls, "POST /sys/login", "GET /sys/automation/jobs/42/")
}

func TestAutomationDetailDoesNotInventHostOutcomes(t *testing.T) {
	var calls []string
	client := mockAutomationClient(t, &calls, func(*http.Request) (int, string) {
		return 200, `{"code":200,"data":{"id":42,"status":"failed","create_time":"2026-12-10T09:00:00Z",
			"inventory_snapshot":null,"result_summary":{"message":"DO-NOT-EXPOSE"}}}`
	})
	_, result, err := client.getAutomationJobDetail(t.Context(), nil, automationJobDetailInput{JobID: 42})
	if err != nil || result.Job.Status != "failed" || result.TargetHosts != nil || result.ReportedFailedCount != nil || result.ExitCode != nil {
		t.Fatalf("expected only a job-level outcome: %+v, %v", result, err)
	}
	assertAutomationRequests(t, calls, "POST /sys/login", "GET /sys/automation/jobs/42/")
}

func TestAutomationDoesNotBypassUpstreamPermission(t *testing.T) {
	var calls []string
	client := mockAutomationClient(t, &calls, func(req *http.Request) (int, string) {
		if req.URL.Path == "/sys/automation/jobs/42/" {
			return 200, `{"code":403,"msg":"DO-NOT-EXPOSE","data":null}`
		}
		return 403, `{"msg":"DO-NOT-EXPOSE"}`
	})
	_, list, err := client.listAutomationJobs(t.Context(), nil, automationJobsInput{})
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "DO-NOT-EXPOSE") || list.Jobs != nil {
		t.Fatalf("expected history permission error; got %+v, %v", list, err)
	}
	_, detail, err := client.getAutomationJobDetail(t.Context(), nil, automationJobDetailInput{JobID: 42})
	if err == nil || !strings.Contains(err.Error(), "business code 403") || strings.Contains(err.Error(), "DO-NOT-EXPOSE") || detail.Job.ID != 0 {
		t.Fatalf("expected detail permission error; got %+v, %v", detail, err)
	}
	assertAutomationRequests(t, calls, "POST /sys/login", "GET /sys/automation/jobs/?page=1&page_size=25",
		"POST /sys/login", "GET /sys/automation/jobs/42/")
}
