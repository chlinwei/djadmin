package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autoadmin/internal/identity"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func expectArchiveHost(mock sqlmock.Sqlmock, now time.Time) {
	mock.ExpectQuery("GetHost :one").WithArgs(8).WillReturnRows(sqlmock.NewRows([]string{
		"id", "create_time", "update_time", "remark", "status", "instance_id", "ip", "is_deleted_in_cloud",
		"cloud_account_id", "group_id", "instance_name", "collect_status", "collect_message", "collect_time",
		"agent_online", "agent_online_time", "webssh_default_username", "webssh_login_users", "environment_id",
		"group_name", "environment_name",
	}).AddRow(8, now, now, nil, "", nil, nil, false, nil, nil, "renamed-node", "", "", nil, false, nil, "", "", nil, "", ""))
}

func expectArchiveRule(mock sqlmock.Sqlmock, key, ruleType, config string) {
	mock.ExpectQuery(`GetLinuxAuditArchiveRuleType[\s\S]*t\.host_id = (\?|\$2) AND t\.action = 'apply'`).WithArgs(key, 8).
		WillReturnRows(sqlmock.NewRows([]string{"rule_type", "rule_config"}).AddRow(ruleType, config))
}

func TestAuditArchiveRejectsRawCommandEventsBeforeLookingUpRoutes(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	now := time.Now().UTC()
	expectArchiveHost(mock, now)
	expectArchiveRule(mock, testAuditArchiveKey, "command", `{"preset":"privileged_exec"}`)
	handler := &Handler{db: pool}
	_, err = handler.auditArchiveResult(context.Background(), 8, testAuditArchiveKey, now.Add(-time.Hour), now, "",
		fmt.Sprintf("%d.000:7", now.Unix()))
	if app, ok := apperror.As(err); !ok || app.Code() != 409 {
		t.Fatalf("want raw archive search denied, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCommandAuditArchivePageReadOnlyProjection(t *testing.T) {
	const stream = "custom-host-audit-prod--root-programs-r9"
	const event = "1795737600.001:7"
	stamp := time.UnixMilli(1795737600001).UTC()
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	euid := uint32(1011)
	var stored = &auditevent.CommandEvent{ID: event, Time: stamp, EUID: &euid, PID: 23, Syscall: "execveat", Exe: "/usr/bin/tool"}
	var mixed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Source []string `json:"_source"`
			Aggs   json.RawMessage
		}
		if r.URL.Path != "/"+stream+"/_search" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Errorf("unexpected archive search: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result := gin.H{"timed_out": false, "_shards": gin.H{"failed": 0}}
		if body.Aggs != nil {
			result["aggregations"] = gin.H{"events": gin.H{"buckets": []gin.H{{"key": archiveEventSortKey{Time: stamp.UnixMilli(), Event: event}}}}}
		} else {
			if strings.Join(body.Source, ",") != "audit_archive_event,@timestamp,audit_archive_host_id,audit_archive_key,command_event" {
				t.Errorf("unexpected response projection: %v", body.Source)
			}
			hit := gin.H{"audit_archive_event": event, "@timestamp": stamp, "audit_archive_host_id": "8",
				"audit_archive_key": testAuditArchiveKey, "command_event": stored}
			if mixed.Load() {
				hit["message"] = "unexpected raw record"
			}
			result["hits"] = gin.H{"hits": []gin.H{{"_source": hit}}}
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	handler := &Handler{db: pool}
	for _, invalid := range []bool{false, true} {
		mixed.Store(invalid)
		expectArchiveHost(mock, stamp)
		expectArchiveRule(mock, testAuditArchiveKey, "command", `{"preset":"privileged_exec"}`)
		mock.ExpectQuery("ListLinuxAuditArchiveRoutes").WithArgs(8, testAuditArchiveKey).
			WillReturnRows(sqlmock.NewRows([]string{"cluster_id", "stream", "rule_id"}).
				AddRow(2, "custom-host-audit-prod-legacy", 0).AddRow(3, stream, 9))
		mock.ExpectQuery("GetElasticsearchClusterConnection").WithArgs(3).WillReturnRows(sqlmock.NewRows(
			[]string{"id", "hosts", "username", "password", "verify_tls", "ca_cert", "index_prefix", "request_timeout", "enabled"}).
			AddRow(3, server.URL, "", "", false, "", "custom", 5, true))
		result, err := handler.auditArchiveResult(context.Background(), 8, testAuditArchiveKey, stamp.Add(-time.Hour), stamp.Add(time.Hour), "", "")
		if invalid {
			if err == nil {
				t.Fatal("mixed raw and structured hit passed validation")
			}
			continue
		}
		events, ok := result["events"].([]auditevent.CommandEvent)
		if err != nil || !ok || len(events) != 1 || !reflect.DeepEqual(events[0], *stored) || result["next_cursor"] != "" {
			t.Fatalf("unexpected command archive page: %+v, %v", result, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditArchivePaginationBeyondThousandEventsAtSameTimestamp(t *testing.T) {
	stamp := time.UnixMilli(1796267494080).UTC()
	var stored []archiveEventSortKey
	for i := 1051; i > 0; i-- {
		stored = append(stored, archiveEventSortKey{Time: stamp.UnixMilli(), Event: fmt.Sprintf("1796267494.080:%04d", i)})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Size int
			Aggs struct {
				Events struct {
					Composite struct {
						Size  int
						After *archiveEventSortKey
					}
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		composite := request.Aggs.Events.Composite
		if request.Size != 0 || composite.Size != 51 {
			t.Errorf("unbounded archive key request: %+v", request)
		}
		buckets := make([]gin.H, 0)
		for i, k := range stored {
			if r.URL.Path == "/second/_search" && i%2 == 0 || composite.After != nil && k.Event >= composite.After.Event {
				continue
			}
			buckets = append(buckets, gin.H{"key": k})
			if len(buckets) == composite.Size {
				break
			}
		}
		_ = json.NewEncoder(w).Encode(gin.H{"timed_out": false, "_shards": gin.H{"failed": 0},
			"aggregations": gin.H{"events": gin.H{"buckets": buckets}}})
	}))
	defer server.Close()
	handler := &Handler{}
	cluster := elasticsearchCluster{Hosts: server.URL}
	var after *archiveEventSortKey
	var index int
	for {
		var routes [][]archiveEventSortKey
		for _, stream := range []string{"first", "second"} {
			keys, err := handler.archivePageKeys(context.Background(), cluster, stream, 8, testAuditArchiveKey, stamp.Add(-time.Second), stamp, after, false)
			if err != nil {
				t.Fatal(err)
			}
			routes = append(routes, keys)
		}
		page, _, more := mergeArchivePage(routes)
		for _, key := range page {
			if index >= len(stored) || key != stored[index] {
				t.Fatalf("missed or repeated event at %d: %+v", index, key)
			}
			index++
		}
		if !more {
			break
		}
		after = &page[len(page)-1]
	}
	if index != len(stored) {
		t.Fatalf("got %d events out of %d", index, len(stored))
	}
}

func TestCombinedAuditArchivePagePreservesRuleTies(t *testing.T) {
	const commandKey = "dj222222222222222222222222"
	const rawStream = "custom-host-audit-prod--passwd-r9"
	const cmdStream = "custom-host-audit-prod--command-r10"
	const copyStream = "custom-host-audit-other--command-r10"
	const tie = "1796267494.080:001"
	stamp := time.UnixMilli(1796267494080).UTC()
	to := stamp.Truncate(time.Second).Add(time.Hour)
	from := to.Add(-366 * 24 * time.Hour)
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Source []string `json:"_source"`
			Query  struct {
				Bool struct {
					Filter []struct {
						Term  map[string]string   `json:"term"`
						Terms map[string][]string `json:"terms"`
					} `json:"filter"`
				} `json:"bool"`
			} `json:"query"`
			Aggs *struct {
				Events struct {
					Composite struct {
						After   *archiveEventSortKey
						Sources []map[string]json.RawMessage
					}
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		stream := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/_search")
		rule := commandKey
		if stream == rawStream {
			rule = testAuditArchiveKey
		} else if stream != cmdStream && stream != copyStream {
			t.Errorf("unexpected stream %s", stream)
		}
		var key, host string
		var selected []string
		for _, filter := range body.Query.Bool.Filter {
			if value := filter.Term["audit_archive_key"]; value != "" {
				key = value
			}
			if value := filter.Term["audit_archive_host_id"]; value != "" {
				host = value
			}
			selected = append(selected, filter.Terms["audit_archive_event"]...)
		}
		if key != rule || host != "8" {
			t.Errorf("unexpected Elasticsearch scope: rule=%q host=%q", key, host)
		}
		result := gin.H{"timed_out": false, "_shards": gin.H{"failed": 0}}
		if body.Aggs != nil {
			composite := body.Aggs.Events.Composite
			if len(composite.Sources) != 3 || composite.Sources[2]["rule"] == nil {
				t.Error("composite must include rule as the last tie-breaker")
			}
			buckets := make([]gin.H, 0)
			last := 1
			if key == testAuditArchiveKey {
				last = 50
			}
			if composite.After != nil {
				last++ // A late event ahead of the cursor must not enter this page.
			}
			for i := last; i >= 1; i-- {
				k := archiveEventSortKey{Time: stamp.UnixMilli(), Event: fmt.Sprintf("1796267494.080:%03d", i), Rule: key}
				if a := composite.After; a != nil && (k.Event > a.Event || k.Event == a.Event && k.Rule >= a.Rule) {
					continue
				}
				buckets = append(buckets, gin.H{"key": k})
			}
			result["aggregations"] = gin.H{"events": gin.H{"buckets": buckets}}
		} else {
			hits := make([]gin.H, 0, len(selected))
			for _, id := range selected {
				doc := auditArchiveRecord{Key: key, HostID: host, Time: stamp.Format(time.RFC3339Nano), Event: id}
				if key == commandKey {
					doc.Command = &auditevent.CommandEvent{ID: id, Time: stamp, PID: 7, Syscall: "execve"}
				} else {
					doc.Message = "type=SYSCALL msg=audit(" + id + "): arch=c000003e syscall=257"
				}
				hits = append(hits, gin.H{"_source": doc})
			}
			result["hits"] = gin.H{"hits": hits}
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	handler := &Handler{db: pool}
	engine := gin.New()
	engine.GET("/hosts/:hostId/archive/events/", func(c *gin.Context) {
		c.Set(identity.ClaimsContextKey, &identity.Claims{UserID: 7, Username: "operator"})
		handler.AuditArchiveEvents(c)
	})
	expectScopes := func() {
		expectArchiveHost(mock, stamp)
		expectArchiveRule(mock, testAuditArchiveKey, "file", "{}")
		mock.ExpectQuery("ListLinuxAuditArchiveRoutes").WithArgs(8, testAuditArchiveKey).
			WillReturnRows(sqlmock.NewRows([]string{"cluster_id", "stream", "rule_id"}).AddRow(3, rawStream, 9))
	}
	request := func(keys, cursor string, want int, start time.Time) ([]combinedArchiveEvent, string) {
		t.Helper()
		u := "/hosts/8/archive/events/?from=" + start.Format(time.RFC3339Nano) + "&to=" + to.Format(time.RFC3339Nano) + keys + "&cursor=" + cursor
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		var result struct {
			Code int
			Data struct {
				Events []combinedArchiveEvent
				Next   string `json:"next_cursor"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != want {
			t.Fatalf("want code %d, got %s (%v)", want, rec.Body, err)
		}
		return result.Data.Events, result.Data.Next
	}
	all := "&keys=" + testAuditArchiveKey + "&keys=" + commandKey
	request(all, "", 400, from.Add(-time.Nanosecond))
	expectScopes()
	mock.ExpectQuery("GetLinuxAuditArchiveRuleType").WithArgs(commandKey, 8).WillReturnError(sql.ErrNoRows)
	request(all, "", 404, from)
	var cursor string
	for i := range 2 {
		expectScopes()
		expectArchiveRule(mock, commandKey, "command", `{"preset":"privileged_exec"}`)
		mock.ExpectQuery("ListLinuxAuditArchiveRoutes").WithArgs(8, commandKey).
			WillReturnRows(sqlmock.NewRows([]string{"cluster_id", "stream", "rule_id"}).AddRow(3, cmdStream, 10).AddRow(3, copyStream, 10))
		mock.ExpectQuery("GetElasticsearchClusterConnection").WithArgs(3).WillReturnRows(sqlmock.NewRows(
			[]string{"id", "hosts", "username", "password", "verify_tls", "ca_cert", "index_prefix", "request_timeout", "enabled"}).
			AddRow(3, server.URL, "", "", false, "", "custom", 5, true))
		keys := all
		if i == 1 {
			keys = "&keys=" + commandKey + "&keys=" + testAuditArchiveKey
		}
		events, next := request(keys, cursor, 200, from)
		if i == 0 {
			if len(events) != 50 || events[49].Key != commandKey || events[49].Command == nil ||
				events[49].Command.ID != tie || events[49].Summary != nil || next == "" {
				t.Fatalf("missing structured event at page boundary: %+v", events)
			}
			request("&keys="+commandKey, next, 400, from)
		} else if len(events) != 1 || events[0].Key != testAuditArchiveKey || events[0].Summary == nil ||
			events[0].Summary.ID != tie || events[0].Command != nil || next != "" {
			t.Fatalf("cross-rule tie was lost or duplicated: %+v", events)
		}
		cursor = next
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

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
	err := (&Handler{}).ensureRuleAuditArchive(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 9, 2, testAuditArchiveKey, retentionTierRow{Code: "7d"}, false)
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
	records, err := (&Handler{}).auditArchiveEventRecords(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 8, key, from, to, nil)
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
		rows, err := (&Handler{}).ruleAuditArchiveEventRecords(context.Background(), elasticsearchCluster{Hosts: server.URL}, stream, 8, testAuditArchiveKey, from, to, nil, false)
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
		case r.Method == http.MethodGet && (r.URL.Path == "/_ingest/pipeline/"+ruleAuditOfficialPipeline ||
			r.URL.Path == "/_ingest/pipeline/"+ruleAuditRecordPipeline):
			_, _ = w.Write([]byte(`{}`))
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
				!strings.Contains(string(body), `"formats":["UNIX_MS"]`) || !strings.Contains(string(body), `"enrichment_separator":"\u001d"`) ||
				!strings.Contains(string(body), `"pipeline":{"name":"`+ruleAuditRecordPipeline+`"}`) {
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
			testAuditArchiveKey, retentionTierRow{RetentionValue: retention}, false); err != nil {
			t.Fatal(err)
		}
	}
	if len(policies) != 2 || !strings.Contains(policies[0], `"min_age":"7d"`) || !strings.Contains(policies[1], `"min_age":"30d"`) {
		t.Fatalf("tier change did not update existing stream policy: %s", policies)
	}
}
