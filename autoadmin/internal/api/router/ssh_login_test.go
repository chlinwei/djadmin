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

func TestSSHLoginPermissionsAndMethods(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tokens := identity.NewTokenManager("ssh-login-test", time.Hour)
	engine, err := New(pool, tokens, []string{"*"}, nil, "", "ssh-login-test")
	if err != nil {
		t.Fatal(err)
	}
	read := []string{"security:linux-login:view", "assets:hosts:view"}
	write := append(slices.Clone(read), "security:linux-login:configure")
	request := func(method, path string, permissions []string) *httptest.ResponseRecorder {
		t.Helper()
		if method == http.MethodPut || method == http.MethodPost && strings.HasSuffix(path, "/enable/") {
			mock.ExpectExec("INSERT INTO audit_operation_log").WillReturnResult(sqlmock.NewResult(1, 1))
		}
		token, err := tokens.Issue(7, "operator", permissions)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/sys/security/linux-login"+path, strings.NewReader("{}"))
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	assertCode := func(rec *httptest.ResponseRecorder, want int) {
		t.Helper()
		var result response.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != want {
			t.Fatalf("want code %d, got HTTP %d: %s", want, rec.Code, rec.Body.String())
		}
	}
	for _, tt := range []struct {
		method, path string
		perms        []string
	}{
		{http.MethodGet, "/events/", read},
		{http.MethodGet, "/statistics/", read},
		{http.MethodGet, "/current-sessions/", read},
		{http.MethodGet, "/hosts/bad/settings/", read},
		{http.MethodPut, "/hosts/bad/settings/", write},
		{http.MethodPost, "/hosts/bad/enable/", write},
	} {
		for i := range tt.perms {
			assertCode(request(tt.method, tt.path, slices.Delete(slices.Clone(tt.perms), i, i+1)), 403)
		}
		assertCode(request(tt.method, tt.path, tt.perms), 400)
		if tt.method == http.MethodGet && request(http.MethodPost, tt.path, write).Code != http.StatusNotFound {
			t.Fatalf("POST unexpectedly routes to a query: %s", tt.path)
		}
	}
	for i := range read {
		assertCode(request(http.MethodGet, "/hosts/", slices.Delete(slices.Clone(read), i, i+1)), 403)
	}
	if request(http.MethodPost, "/hosts/", write).Code != http.StatusNotFound {
		t.Fatal("POST unexpectedly routes to the history-host query")
	}
	mock.ExpectQuery(`ListSSHLoginHistoryHosts[\s\S]*FROM ssh_login_settings s JOIN assets_host h ON h.id = s.host_id ORDER BY host_name, s.host_id`).
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "host_name", "host_ip"}).AddRow(7, "node", "192.0.2.7"))
	hosts := request(http.MethodGet, "/hosts/", read)
	assertCode(hosts, 200)
	if !strings.Contains(hosts.Body.String(), `"data":[{"host_id":7,"host_name":"node","host_ip":"192.0.2.7"}]`) {
		t.Fatalf("unexpected history host response: %s", hosts.Body.String())
	}
	mock.ExpectQuery("ListSSHLoginSettings").WillReturnRows(sqlmock.NewRows([]string{
		"host_id", "cluster_id", "index_prefix", "source", "tier_id", "enabled", "applied", "host_name",
	}))
	rec := request(http.MethodGet, "/events/?from=2026-12-03T00:00:00Z&to=2026-12-03T01:00:00Z", read)
	assertCode(rec, 200)
	if !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("unconfigured collection not reported: %s", rec.Body.String())
	}
	mock.ExpectQuery("ListSSHLoginSettings").WillReturnRows(sqlmock.NewRows([]string{
		"host_id", "cluster_id", "index_prefix", "source", "tier_id", "enabled", "applied", "host_name",
	}))
	rec = request(http.MethodGet, "/statistics/?from=2026-12-03T00:00:00Z&to=2026-12-03T01:00:00Z", read)
	assertCode(rec, 200)
	if !strings.Contains(rec.Body.String(), `"configured":false,"success":0,"failure":0,"trend":[],"source_ips":[],"hosts":[]`) {
		t.Fatalf("unexpected unconfigured statistics: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
