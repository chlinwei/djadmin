package logcollect

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAuditArchiveRejectsExistingApplicationStream(t *testing.T) {
	const stream = "custom-host-audit-prod--passwd-9"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/_data_stream/"+stream {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(gin.H{"data_streams": []gin.H{{"name": stream, "template": "custom-template"}}})
	}))
	defer server.Close()
	err := (&Handler{}).ensureRuleAuditArchive(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 9, 2, testAuditArchiveKey, retentionTierRow{Code: "7d"})
	if err == nil || calls != 1 {
		t.Fatalf("reused existing app stream: calls=%d err=%v", calls, err)
	}
	if err := validateCleanupStreamName("custom", stream); err == nil {
		t.Fatal("ordinary cleanup accepted archive stream")
	}
}

func TestSearchAuditArchiveRejectsPartialResults(t *testing.T) {
	for _, tt := range []struct {
		response string
		wantErr  bool
	}{
		{`{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[{"_source":{"audit_archive_event":"1796199816.119:370193257","message":"type=PATH"}}]}}`, false},
		{`{"timed_out":true,"hits":{"hits":[]}}`, true},
		{`{"_shards":{"failed":1},"hits":{"hits":[]}}`, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/custom-host-audit-prod-7d/_search" || r.URL.Query().Get("allow_partial_search_results") != "false" {
				t.Errorf("invalid search scope: %s", r.URL)
			}

			var body json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.Contains(string(body), `"audit_archive_host_id":"8"`) {
				t.Errorf("missing host scope: %s %v", body, err)
			}
			_, _ = w.Write([]byte(tt.response))
		}))
		scope := []gin.H{{"term": gin.H{"audit_archive_host_id": "8"}}}
		rows, err := (&Handler{}).searchAuditArchive(context.Background(), elasticsearchCluster{Hosts: server.URL}, "custom-host-audit-prod-7d", scope, []string{"message"})
		server.Close()
		if (err != nil) != tt.wantErr || err == nil && (len(rows) != 1 || rows[0].Message != "type=PATH") {
			t.Fatalf("unexpected response: %+v %v", rows, err)
		}
	}
}

func TestAuditArchiveEventRecordsIncludesKeylessRecordsWithinHostScope(t *testing.T) {
	const stream = "custom-host-audit-prod-7d"
	const key = "dj0123456789abcdef01234567"
	const event = "1796199816.119:370193257"
	from := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
			r.URL.Path != "/"+stream+"/_search" ||
			!strings.Contains(string(body), `"term":{"audit_archive_host_id":"8"}`) ||
			!strings.Contains(string(body), `"gte":"`+from.Format(time.RFC3339)+`","lte":"`+to.Format(time.RFC3339)+`"`) {
			t.Errorf("search escaped host/time scope: %s %s", r.URL, body)
		}
		switch requests {
		case 1:
			if !strings.Contains(string(body), `"term":{"audit_archive_key":"`+key+`"}`) {
				t.Errorf("event lookup missing audit key: %s", body)
			}
			_, _ = w.Write([]byte(`{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[{"_source":{"audit_archive_event":"` + event + `"}}]}}`))
		case 2:
			if strings.Contains(string(body), `"audit_archive_key"`) ||
				!strings.Contains(string(body), `"terms":{"audit_archive_event":["`+event+`"]}`) {
				t.Errorf("record lookup must use event ID without key restriction: %s", body)
			}
			_, _ = w.Write([]byte(`{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[{"_source":{"audit_archive_event":"` + event + `","message":"type=SYSCALL"}},{"_source":{"audit_archive_event":"` + event + `","message":"type=PATH"}}]}}`))
		default:
			t.Errorf("unexpected search: %s", body)
		}
	}))
	defer server.Close()
	records, err := (&Handler{}).auditArchiveEventRecords(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 8, key, from, to)
	if err != nil || len(records) != 2 || records[1].Message != "type=PATH" {
		t.Fatalf("expected kernel and keyless PATH records: %+v %v", records, err)
	}
}

const testAuditArchiveKey = "dj0123456789abcdef01234567"

func TestRuleAuditArchiveSearchReturnsJoinedEventAndChecksEvidence(t *testing.T) {
	stream := "custom-host-audit-prod--passwd-9"
	event := "1796199816.119:370193257"
	stamp := time.UnixMilli(1796199816119).UTC()
	from, to := stamp.Add(-time.Minute), stamp.Add(time.Minute)
	message := "type=SYSCALL\ntype=PATH"
	for _, host := range []string{"8", "9"} {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			var body json.RawMessage
			if r.URL.Path != "/"+stream+"/_search" || json.NewDecoder(r.Body).Decode(&body) != nil ||
				!strings.Contains(string(body), `"term":{"audit_archive_key":"`+testAuditArchiveKey+`"}`) ||
				!strings.Contains(string(body), `"term":{"audit_archive_host_id":"8"}`) {
				t.Errorf("missing exact rule scope on %s: %s", r.URL, body)
			}
			_ = json.NewEncoder(w).Encode(gin.H{"timed_out": false, "_shards": gin.H{"failed": 0}, "hits": gin.H{
				"hits": []gin.H{{"_source": auditArchiveRecord{Event: event, Time: stamp.Format(time.RFC3339Nano),
					Message: message, HostID: host, Key: testAuditArchiveKey}}},
			}})
		}))
		rows, err := (&Handler{}).ruleAuditArchiveEventRecords(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 8, testAuditArchiveKey, from, to)
		server.Close()
		if requests != 1 || (host == "8" && (err != nil || len(rows) != 1 || rows[0].Message != message)) || (host == "9" && err == nil) {
			t.Fatalf("unexpected result for source host %s: %+v, %v (%d requests)", host, rows, err, requests)
		}
	}
}

func TestAuditArchiveProvisionsExactStreamAndSeparatePipeline(t *testing.T) {
	stream := "custom-host-audit-prod--passwd-9"
	var created bool
	var ownership json.RawMessage
	var policies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_data_stream/"+stream && r.Method == http.MethodGet && !created,
			r.URL.Path == "/_index_template/"+stream+"-template" && r.Method == http.MethodGet && ownership == nil:
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/_index_template/"+stream+"-template" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"index_templates":[{"index_template":` + string(ownership) + `}]}`))
		case r.URL.Path == "/_index_template/"+stream+"-template" && r.Method == http.MethodPut:
			var body json.RawMessage
			if (r.URL.Query().Get("create") == "true") != (ownership == nil) || json.NewDecoder(r.Body).Decode(&body) != nil ||
				!strings.Contains(string(body), `"index_patterns":["`+stream+`"]`) ||
				!strings.Contains(string(body), `"index.default_pipeline":"`+stream+`-parse"`) {
				t.Errorf("invalid exact template: %s %s", r.URL, body)
			}
			ownership = body
		case r.URL.Path == "/_ingest/pipeline/"+stream+"-parse" && r.Method == http.MethodPut:
			var body json.RawMessage
			if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(string(body), `"on_failure":[{"drop":{}}]`) ||
				!strings.Contains(string(body), testAuditArchiveKey) || !strings.Contains(string(body), `"field":"audit_archive_event"`) ||
				!strings.Contains(string(body), `"formats":["UNIX_MS"]`) {
				t.Errorf("pipeline did not validate the route and timestamp: %s", body)
			}
		case r.URL.Path == "/_ilm/policy/"+stream+"-retention" && r.Method == http.MethodPut:
			var body json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			policies = append(policies, string(body))
		case r.URL.Path == "/_data_stream/"+stream && r.Method == http.MethodPut:
			created = true
		case r.URL.Path == "/_data_stream/"+stream && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(gin.H{"data_streams": []gin.H{{"name": stream, "template": stream + "-template"}}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
		if r.Method == http.MethodPut {
			_, _ = w.Write([]byte(`{"acknowledged":true}`))
		}
	}))
	defer server.Close()
	for _, retention := range []int64{7, 30} {
		if err := (&Handler{}).ensureRuleAuditArchive(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 9, 2,
			testAuditArchiveKey, retentionTierRow{RetentionValue: retention}); err != nil {
			t.Fatal(err)
		}
	}
	if len(policies) != 2 || !strings.Contains(policies[0], `"min_age":"7d"`) || !strings.Contains(policies[1], `"min_age":"30d"`) {
		t.Fatalf("tier change did not update existing stream policy: %s", policies)
	}
}
