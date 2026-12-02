package router

import (
	"encoding/json"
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
	request := func(method, path string, permissions []string) *httptest.ResponseRecorder {
		t.Helper()
		if method != http.MethodGet && strings.HasPrefix(path, "/rules/") {
			mock.ExpectExec("INSERT INTO audit_operation_log").WillReturnResult(sqlmock.NewResult(1, 1))
		}
		token, err := tokens.Issue(7, "operator", permissions)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, prefix+path, strings.NewReader("{}"))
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
	tests := []struct {
		method, path string
		perms        []string
	}{
		{"GET", "/hosts/bad/inspect/", []string{view, assets}},
		{"GET", "/hosts/bad/events/", []string{view, assets, "security:linux-audit:events"}},
		{"GET", "/hosts/bad/archive/events/", []string{view, assets, "security:linux-audit:events"}},
		{"POST", "/rules/", []string{view, "security:linux-audit:create"}},
		{"PATCH", "/rules/1/", []string{view, "security:linux-audit:update"}},
		{"POST", "/rules/batch-delete/", []string{view, "security:linux-audit:delete"}},
		{"POST", "/rules/1/apply/", []string{view, assets, "security:linux-audit:deploy"}},
		{"POST", "/rules/1/revoke/", []string{view, assets, "security:linux-audit:deploy"}},
	}
	for _, tt := range tests {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			for i := range tt.perms {
				check(request(tt.method, tt.path, slices.Delete(slices.Clone(tt.perms), i, i+1)), 403)
			}
			check(request(tt.method, tt.path, tt.perms), 400)
		})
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
	mock.ExpectQuery("ListLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}))
	mock.ExpectQuery("CountLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	check(request("GET", "/rules/", []string{view}), 200)
	mock.ExpectQuery("GetLinuxAuditRule").WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}).
		AddRow(1, false, 1, "dj0123456789abcdef01234567", "passwd", "/etc/passwd", "wa", ""))
	rec := request("GET", "/rules/1/", []string{view})
	check(rec, 200)
	if !strings.Contains(rec.Body.String(), `"tasks":[]`) {
		t.Fatalf("detail exposed host history to rule-only viewer: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
