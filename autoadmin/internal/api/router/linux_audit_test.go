package router

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
)

type auditRuleID int64

func (id auditRuleID) Match(value driver.Value) bool {
	return value == int64(id) || value == fmt.Sprintf("{%d}", id)
}

func TestLinuxAuditPermissionsAndQueryMethods(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tokens := identity.NewTokenManager("linux-audit-test", time.Hour)
	engine, err := New(pool, tokens, []string{"*"}, nil, "", "linux-audit-test")
	if err != nil {
		t.Fatal(err)
	}
	const view = "security:linux-audit:view"
	const assets = "assets:hosts:view"
	const prefix = "/sys/security/linux-audit"
	request := func(method, path string, permissions []string, body ...string) *httptest.ResponseRecorder {
		t.Helper()
		if method != http.MethodGet && strings.HasPrefix(path, "/rules/") && !(method == http.MethodPatch && path == "/rules/1/") {
			mock.ExpectExec("INSERT INTO audit_operation_log").WillReturnResult(sqlmock.NewResult(1, 1))
		}
		token, err := tokens.Issue(7, "operator", permissions)
		if err != nil {
			t.Fatal(err)
		}
		payload := "{}"
		if len(body) != 0 {
			payload = body[0]
		}
		req := httptest.NewRequest(method, prefix+path, strings.NewReader(payload))
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	check := func(rec *httptest.ResponseRecorder, want int) {
		t.Helper()
		var result response.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != want {
			t.Fatalf("want code %d, got HTTP %d: %s", want, rec.Code, rec.Body.String())
		}
	}
	deletePerms := []string{view, assets, "security:linux-audit:delete", "security:linux-audit:archive"}
	archiveUpdatePerms := []string{view, assets, "security:linux-audit:archive", "security:linux-audit:update"}
	tests := []struct {
		method, path string
		perms        []string
	}{
		{"GET", "/hosts/bad/inspect/", []string{view, assets}},
		{"GET", "/hosts/bad/events/", []string{view, assets, "security:linux-audit:events"}},
		{"GET", "/hosts/bad/archive/events/", []string{view, assets, "security:linux-audit:events"}},
		{"GET", "/hosts/1/archive/events/?keys=dj0123456789abcdef01234567&keys=dj0123456789abcdef01234567&from=2026-11-27T00:00:00Z&to=2026-11-27T01:00:00Z", []string{view, assets, "security:linux-audit:events"}},
		{"POST", "/rules/", []string{view, "security:linux-audit:create"}},
		{"PUT", "/rules/1/archive-tier/", archiveUpdatePerms},
		{"POST", "/rules/batch-delete/", deletePerms},
		{"POST", "/rules/1/apply/", []string{view, assets, "security:linux-audit:deploy"}},
		{"POST", "/rules/1/revoke/", []string{view, assets, "security:linux-audit:deploy"}},
		{"POST", "/rules/bad/sync-archive/", []string{view, assets, "security:linux-audit:archive"}},
	}
	if rec := request("PATCH", "/rules/1/", archiveUpdatePerms, `{"name":"renamed"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("rule definition remains writable: %d %s", rec.Code, rec.Body.String())
	}
	check(request("PUT", "/rules/1/archive-tier/", archiveUpdatePerms, `{"archive_tier":"7d","name":"renamed"}`), 400)
	for _, tt := range tests {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			for i := range tt.perms {
				check(request(tt.method, tt.path, slices.Delete(slices.Clone(tt.perms), i, i+1)), 403)
			}
			check(request(tt.method, tt.path, tt.perms), 400)
		})
	}
	mock.ExpectBegin()
	mock.ExpectQuery("LockLinuxAuditRule").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(4))
	mock.ExpectQuery("CountLinuxAuditAssignments").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("CountLinuxAuditUnownedPurgeRoutes").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("ListLinuxAuditRulePurgeStreams").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"cluster_id", "stream", "environment_id"}))
	mock.ExpectQuery("ListLinuxAuditRuleLegacyPurgeRoutes").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"cluster_id", "stream", "host_id"}))
	for _, query := range []string{"DeleteLinuxAuditRuleArchiveRoutes", "DeleteLinuxAuditRuleArchiveStreams",
		"DeleteLinuxAuditRuleTasks", "DeleteLinuxAuditRuleVersions", "DeleteLinuxAuditRule :exec"} {
		mock.ExpectExec(query).WithArgs(4).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()
	deleted := request("POST", "/rules/batch-delete/", deletePerms, `{"ids":[4]}`)
	check(deleted, 200)
	if !strings.Contains(deleted.Body.String(), `"id":4,"code":200,"ok":true`) {
		t.Fatalf("missing per-rule deletion result: %s", deleted.Body.String())
	}
	if rec := request("GET", "/archived-rules/", deletePerms); rec.Code != http.StatusNotFound {
		t.Fatalf("old archived-rule preview remains available: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request("POST", "/archived-rules/batch-delete/", deletePerms); rec.Code != http.StatusNotFound {
		t.Fatalf("old archived-rule delete remains available: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/hosts/1/archive/", "/archive/tiers/", "/hosts/1/events/", "/hosts/1/inspect/", "/hosts/1/archive/events/"} {
		if rec := request("POST", path, []string{view, assets, "security:linux-audit:events", "security:linux-audit:archive"}); rec.Code != http.StatusNotFound {
			t.Fatalf("POST %s unexpectedly routed: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	tierPerms := []string{view, assets, "security:linux-audit:archive"}
	for i := range tierPerms {
		check(request("GET", "/archive/tiers/", slices.Delete(slices.Clone(tierPerms), i, i+1)), 403)
	}
	mock.ExpectQuery("ListEnabledRetentionTiers").WillReturnRows(sqlmock.NewRows([]string{"code", "retention_value", "retention_unit", "daily_size_gb", "rollover_min_index_age"}))
	check(request("GET", "/archive/tiers/", tierPerms), 200)
	ruleColumns := []string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier", "rule_type", "rule_config"}
	mock.ExpectQuery("GetLinuxAuditRule").WithArgs(2).WillReturnRows(sqlmock.NewRows(ruleColumns).
		AddRow(2, false, 1, "dj0123456789abcdef01234568", "ownership changes", "", "", "7d", "permission", `{"preset":"file_ownership","path":"/etc/ssh","changes":"both"}`))
	mock.ExpectQuery("ListLinuxAuditAssignedHosts").WithArgs(auditRuleID(2)).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "ip", "archive_sync_status"}))
	mock.ExpectBegin()
	mock.ExpectCommit()
	check(request("POST", "/rules/2/sync-archive/", tierPerms), 200)
	mock.ExpectQuery("GetLinuxAuditRule").WithArgs(1).WillReturnRows(sqlmock.NewRows(ruleColumns).
		AddRow(1, false, 1, "dj0123456789abcdef01234567", "passwd", "/etc/passwd", "wa", "7d", "file", "{}"))
	mock.ExpectQuery("ListLinuxAuditAssignedHosts").WithArgs(auditRuleID(1)).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "ip", "archive_sync_status"}).
		AddRow(1, 7, "node-07", nil, "configured"))
	mock.ExpectBegin()
	mock.ExpectExec("SetLinuxAuditAssignmentArchiveSyncStatus").WithArgs("offline", 1, 7, "node-07", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	syncResult := request("POST", "/rules/1/sync-archive/", tierPerms)
	check(syncResult, 200)
	if !strings.Contains(syncResult.Body.String(), `"host_id":7,"name":"node-07","status":"offline"`) {
		t.Fatalf("sync did not report the disconnected host: %s", syncResult.Body.String())
	}
	mock.ExpectQuery("ListLinuxAuditRules").WillReturnRows(sqlmock.NewRows(ruleColumns))
	mock.ExpectQuery("CountLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	check(request("GET", "/rules/", []string{view}), 200)
	mock.ExpectQuery("GetLinuxAuditRule").WillReturnRows(sqlmock.NewRows(ruleColumns).
		AddRow(1, false, 1, "dj0123456789abcdef01234567", "passwd", "/etc/passwd", "wa", "", "file", "{}"))
	rec := request("GET", "/rules/1/", []string{view})
	check(rec, 200)
	if !strings.Contains(rec.Body.String(), `"tasks":[]`) || !strings.Contains(rec.Body.String(), `"rule_type":"file","rule_config":{}`) {
		t.Fatalf("unexpected detail for rule-only viewer: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
