package logcollect

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestDeleteOwnedAuditStreamRequiresOwnershipAndBlocksRecreation(t *testing.T) {
	const stream = "logs-host-audit-prod--passwd-r4"
	for _, owner := range []string{"4", "5"} {
		t.Run(owner, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				switch r.Method + " " + r.URL.Path {
				case "GET /_data_stream/" + stream:
					_, _ = io.WriteString(w, `{"data_streams":[{"name":"`+stream+`","template":"`+stream+`-template"}]}`)
				case "GET /_index_template/" + stream + "-template":
					_, _ = io.WriteString(w, `{"index_templates":[{"index_template":{"index_patterns":["`+stream+`"],"_meta":{"owner":"djadmin-linux-audit-rule","rule_id":"`+owner+`","environment_id":"7"}}}]}`)
				case "PUT /_index_template/" + stream + "-template":
					body, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(body), `"allow_auto_create":false`) {
						t.Error("missing stale Filebeat write barrier")
					}
					_, _ = io.WriteString(w, `{"acknowledged":true}`)
				case "DELETE /_data_stream/" + stream:
					_, _ = io.WriteString(w, `{"acknowledged":true}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			err := (&Handler{}).deleteOwnedAuditStream(t.Context(), elasticsearchCluster{Hosts: server.URL}, stream, ruleAuditArchiveOwner(4, 7))
			want := []string{"GET /_data_stream/" + stream, "GET /_index_template/" + stream + "-template"}
			if owner == "4" {
				want = append(want, "PUT /_index_template/"+stream+"-template", "DELETE /_data_stream/"+stream)
			}
			if !slices.Equal(calls, want) || (err == nil) != (owner == "4") {
				t.Fatalf("calls=%v err=%v", calls, err)
			}
		})
	}
}

func TestDeleteSharedAuditEventsPreservesOtherRules(t *testing.T) {
	const stream = "logs-host-audit-prod-standard"
	const key = "dj0123456789abcdef01234567"
	const unshared = "1790000000.001:1"
	const shared = "1790000000.002:2"
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/"+stream+"/") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		switch len(bodies) {
		case 1:
			_, _ = io.WriteString(w, `{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[{"_source":{"audit_archive_event":"`+unshared+`"}},{"_source":{"audit_archive_event":"`+shared+`"}}]}}`)
		case 2:
			_, _ = io.WriteString(w, `{"timed_out":false,"_shards":{"failed":0},"aggregations":{"events":{"sum_other_doc_count":0,"buckets":[{"key":"`+shared+`"}]}}}`)
		case 3, 4:
			if !strings.HasSuffix(r.URL.Path, "/_delete_by_query") {
				t.Error("expected document deletion, not shared stream deletion")
			}
			_, _ = io.WriteString(w, `{"timed_out":false,"deleted":1,"version_conflicts":0,"failures":[]}`)
		case 5:
			_, _ = io.WriteString(w, `{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[]}}`)
		default:
			t.Error("unexpected extra request")
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	err := (&Handler{}).deleteSharedAuditEvents(t.Context(), elasticsearchCluster{Hosts: server.URL}, stream, "781", key)
	if err != nil || len(bodies) != 5 {
		t.Fatalf("requests=%d err=%v", len(bodies), err)
	}
	if !strings.Contains(bodies[2], `"audit_archive_host_id":"781"`) || !strings.Contains(bodies[2], unshared) ||
		strings.Contains(bodies[2], shared) || !strings.Contains(bodies[2], `"must_not":{"exists":{"field":"audit_archive_key"}}`) {
		t.Fatalf("incorrect unkeyed companion scope: %s", bodies[2])
	}
	if !strings.Contains(bodies[3], `"audit_archive_key":"`+key+`"`) || !strings.Contains(bodies[3], shared) {
		t.Fatalf("incorrect keyed event scope: %s", bodies[3])
	}
}
