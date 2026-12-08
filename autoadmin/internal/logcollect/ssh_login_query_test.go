package logcollect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func sshLoginTestQuery() url.Values {
	return url.Values{"from": {"2026-12-01T08:00:00+08:00"}, "to": {"2026-12-02T00:00:00Z"}}
}

func TestSSHLoginFilters(t *testing.T) {
	tests := []struct{ field, value string }{
		{"from", ""},
		{"to", "2026-12-02"},
		{"to", "2027-12-02T00:00:00.001Z"},
		{"to", "2026-12-01T00:00:00Z"},
		{"host_id", ""},
		{"host_id", "-1"},
		{"host_id", "+1"},
		{"host_id", "0x1"},
		{"host_id", "9223372036854775808"},
		{"source_ip", "192.0.2.0/24"},
		{"source_ip", "fe80::2%eth0"},
		{"outcome", "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.field+"="+tt.value, func(t *testing.T) {
			query := sshLoginTestQuery()
			query.Set(tt.field, tt.value)
			if _, err := parseSSHLoginFilter(query); err == nil {
				t.Fatal("invalid query was accepted")
			}
		})
	}
	query := sshLoginTestQuery()
	query.Set("to", "2027-12-02T00:00:00Z")
	query.Set("host_id", "42")
	query.Set("source_ip", "2001:0DB8::0001")
	query.Set("account", "Ops *")
	query.Set("outcome", "failure")
	filter, err := parseSSHLoginFilter(query)
	if err != nil || filter.HostID != 42 || filter.SourceIP != "2001:db8::1" || filter.Account != "Ops *" || filter.Outcome != "failure" ||
		filter.From.Location() != time.UTC || filter.To.Sub(filter.From) != 366*24*time.Hour {
		t.Fatalf("filter = %+v, err = %v", filter, err)
	}
}

type sshLoginTestPage struct {
	sshLoginPage
	Count                            int64
	PageNumber, PageSize, TotalPages int
}

func querySSHLoginTest(t *testing.T, handler *Handler, query url.Values, wantCode int) sshLoginTestPage {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/sys/security/linux-login/events/?"+query.Encode(), nil)
	handler.SSHLoginEvents(c)
	var envelope struct {
		Code int
		Data sshLoginTestPage
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil || envelope.Code != wantCode || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("query response status=%d body=%s err=%v", rec.Code, rec.Body.String(), err)
	}
	return envelope.Data
}

func sshLoginTestSettings() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"host_id", "cluster_id", "index_prefix", "source", "tier_id", "enabled", "applied", "host_name"})
}

func TestSSHLoginNoSettingForSelectedHost(t *testing.T) {
	mock, handler, _ := newESVerifyFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("unconfigured filter reached Elasticsearch")
		w.WriteHeader(http.StatusInternalServerError)
	})
	(*mock).ExpectQuery(`name: ListSSHLoginSettings`).WillReturnRows(sshLoginTestSettings().
		AddRow(7, 1, "recorded", "journald", 2, true, true, "other"))
	query := sshLoginTestQuery()
	query.Set("host_id", "42")
	page := querySSHLoginTest(t, handler, query, 200)
	if page.Configured || page.Events == nil || len(page.Events) != 0 || page.Count != 0 {
		t.Fatalf("page = %+v", page)
	}
	if err := (*mock).ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHLoginHistoryPaginationUsesPinnedScope(t *testing.T) {
	mock, handler, clusterURL := newESVerifyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/recorded-ssh-login-t*/_search" ||
			r.URL.Query().Get("allow_partial_search_results") != "false" {
			t.Errorf("unexpected ES request: %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode ES request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var query struct {
			Bool struct{ Filter []map[string]any }
		}
		_ = json.Unmarshal(body["query"], &query)
		want := []map[string]any{
			{"range": map[string]any{"@timestamp": map[string]any{"gte": "2026-12-01T00:00:00Z", "lte": "2026-12-02T00:00:00Z"}}},
			{"term": map[string]any{"event.action": "ssh_login"}},
			{"terms": map[string]any{"djadmin_ssh_host_id": []any{"42"}}},
			{"terms": map[string]any{"event.outcome": []any{"success", "failure"}}},
			{"term": map[string]any{"user.name": "Ops*"}},
			{"term": map[string]any{"source.ip": "2001:db8::1"}},
		}
		if !reflect.DeepEqual(query.Bool.Filter, want) {
			t.Errorf("query scope = %s", body["query"])
		}
		if string(body["from"]) != "9990" || string(body["size"]) != "10" ||
			string(body["track_total_hits"]) != "true" || string(body["sort"]) != `[{"@timestamp":"desc"},{"_doc":"asc"}]` {
			t.Errorf("incorrect search window: %v", body)
		}
		fmt.Fprint(w, `{"timed_out":false,"_shards":{"failed":0},"hits":{"total":{"value":10001,"relation":"eq"},"hits":[`)
		for i := range 10 {
			if i != 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprint(w, `{"_source":{"@timestamp":"2026-12-01T01:00:00Z","djadmin_ssh_host_id":"42",`+
				`"host":{"name":"stale_es_name"},"event":{"original":"raw log"},"user":{"name":"Ops*"},"source":{"ip":"2001:db8::1","port":4242},`+
				`"system":{"auth":{"ssh":{"method":"publickey"}}},"process":{"pid":987}}}`)
		}
		fmt.Fprint(w, `]}}`)
	})

	expectSettings := func(name string) {
		(*mock).ExpectQuery(`name: ListSSHLoginSettings`).WillReturnRows(sshLoginTestSettings().
			AddRow(42, 1, "recorded", "journald", 9, false, false, name).
			AddRow(7, 1, "recorded", "authlog", 3, true, true, "not selected"))
	}
	query := sshLoginTestQuery()
	query.Set("host_id", "42")
	query.Set("account", "Ops*")
	query.Set("source_ip", "2001:0db8::1")
	query.Set("pageNumber", "335")
	query.Set("pageSize", "30")
	querySSHLoginTest(t, handler, query, 400)
	query.Set("pageNumber", "334")
	expectSettings("current name")
	expectLogFormatCluster(*mock, clusterURL) // Cluster connection's current prefix is "logs", not "recorded".
	page := querySSHLoginTest(t, handler, query, 200)
	if !page.Configured || len(page.Events) != 10 || page.Count != 10000 || page.MatchedCount != 10001 ||
		page.PageNumber != 334 || page.PageSize != 30 || page.TotalPages != 334 {
		t.Fatalf("unexpected last accessible page: %+v", page)
	}
	if e := page.Events[0]; e.HostID != 42 || e.HostName != "current name" || e.Account != "Ops*" || e.SourceIP != "2001:db8::1" ||
		e.Method != "publickey" || e.PID == nil || *e.PID != 987 || e.SourcePort == nil || *e.SourcePort != 4242 || e.Original != "raw log" {
		t.Fatalf("event = %+v", e)
	}

	if err := (*mock).ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHLoginStatisticsUsesHistoricalScopeAndFullCounts(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 1, 0, time.UTC)
	mock, handler, endpoint := newESVerifyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode statistics search: %v", err)
			return
		}
		q := string(body["query"])
		if r.URL.Path != "/recorded-ssh-login-t*/_search" || r.URL.Query().Get("allow_partial_search_results") != "false" ||
			string(body["size"]) != "0" || !strings.Contains(q, `"djadmin_ssh_host_id":["42"]`) ||
			!strings.Contains(q, `"user.name":"ops"`) || !strings.Contains(q, `"source.ip":"192.0.2.1"`) ||
			!strings.Contains(q, `"event.outcome":["success","failure"]`) {
			t.Errorf("unexpected aggregation request: %s %v", r.URL, body)
		}
		fmt.Fprintf(w, `{"timed_out":false,"_shards":{"failed":0},"aggregations":{
		  "success":{"doc_count":10001},"failure":{"doc_count":5,
		   "source_ips":{"buckets":[{"key":"192.0.2.1","doc_count":5}]},
		   "hosts":{"buckets":[{"key":"42","doc_count":5}]}},
		  "trend":{"buckets":[{"key":%d,"doc_count":10006,"success":{"doc_count":10001}}]}}}`,
			from.Truncate(time.Minute).UnixMilli())
	})
	(*mock).ExpectQuery("ListSSHLoginSettings").WillReturnRows(sshLoginTestSettings().
		AddRow(42, 1, "recorded", "authlog", 3, false, false, "history-node").
		AddRow(7, 1, "recorded", "authlog", 3, true, true, "other"))
	expectLogFormatCluster(*mock, endpoint)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/statistics/?"+url.Values{
		"from": {from.Format(time.RFC3339)}, "to": {from.Add(time.Hour).Format(time.RFC3339)},
		"account": {"ops"}, "source_ip": {"192.0.2.1"}, "host_id": {"42"}, "outcome": {"failure"},
	}.Encode(), nil)
	handler.SSHLoginStatistics(c)
	var result struct {
		Code int
		Data sshLoginStatistics
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != 200 {
		t.Fatalf("statistics response: %s (%v)", rec.Body.String(), err)
	}
	want := sshLoginStatistics{
		Configured: true, Success: 10001, Failure: 5,
		Trend:     []sshLoginTrendBucket{{from, from.Truncate(time.Minute).Add(time.Minute - time.Millisecond), 10001, 5}},
		SourceIPs: []sshLoginRank{{"192.0.2.1", "192.0.2.1", 5}},
		Hosts:     []sshLoginRank{{"42", "history-node", 5}},
	}
	if !reflect.DeepEqual(result.Data, want) {
		t.Fatalf("statistics = %+v, want %+v", result.Data, want)
	}
	if err := (*mock).ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHLoginHistoryNoIndexOrIncompleteSearch(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"no matching index", 200, `{"timed_out":false,"_shards":{"failed":0},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`},
		{"shard failure", 502, `{"timed_out":false,"_shards":{"failed":1},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`},
		{"unexpected host id", 502, `{"timed_out":false,"_shards":{"failed":0},"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"@timestamp":"2026-12-01T01:00:00Z","djadmin_ssh_host_id":"99"}}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, handler, clusterURL := newESVerifyFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/recorded-ssh-login-t*/_search" || r.URL.Query().Get("allow_no_indices") != "true" {
					t.Errorf("unexpected ES request: %s %s", r.Method, r.URL)
				}
				fmt.Fprint(w, tc.body)
			})
			(*mock).ExpectQuery(`name: ListSSHLoginSettings`).WillReturnRows(sshLoginTestSettings().
				AddRow(42, 1, "recorded", "journald", 3, true, false, "configured-host"))
			expectLogFormatCluster(*mock, clusterURL)
			page := querySSHLoginTest(t, handler, sshLoginTestQuery(), tc.code)
			if tc.code == 200 && (!page.Configured || page.Events == nil || len(page.Events) != 0 || page.Count != 0) {
				t.Fatalf("unexpected empty page: %+v", page)
			}
			if err := (*mock).ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
