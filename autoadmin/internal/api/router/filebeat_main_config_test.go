package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestFilebeatMainConfigRoutesUseExactMethods(t *testing.T) {
	pool, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tokens := identity.NewTokenManager("filebeat-method-test", time.Hour)
	engine, err := New(pool, tokens, []string{"*"}, nil, "", "filebeat-method-test")
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(7, "operator", []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:execute"})
	if err != nil {
		t.Fatal(err)
	}
	for path, allowed := range map[string]string{
		"/monitor/log-targets/:id/main-config-diff/":  http.MethodGet,
		"/monitor/log-targets/:id/apply-main-config/": http.MethodPost,
	} {
		count := 0
		for _, route := range engine.Routes() {
			if route.Path == path {
				count++
				if route.Method != allowed {
					t.Fatalf("%s leaked a %s route", path, route.Method)
				}
			}
		}
		if count != 1 {
			t.Fatalf("%s must have exactly one route, got %d", path, count)
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/monitor/log-targets/1/main-config-diff/", nil)
	request.Header.Set("Authorization", token)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("POST unexpectedly routes to main-config-diff (HTTP %d)", recorder.Code)
	}
}
