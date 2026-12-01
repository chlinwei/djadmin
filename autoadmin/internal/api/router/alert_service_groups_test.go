package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestServiceAlertGroupOptionsIsReadOnlyAndApplicationScoped(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tokens := identity.NewTokenManager("alert-options-test", time.Hour)
	engine, err := New(pool, tokens, []string{"*"}, nil, "", "alert-options-test")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method string, permissions ...string) *httptest.ResponseRecorder {
		t.Helper()
		token, err := tokens.Issue(7, "viewer", permissions)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/assets/application-services/alert-group-options/?application_id=5", nil)
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	if rec := request(http.MethodGet, "monitor:view"); !strings.Contains(rec.Body.String(), `"code":403`) {
		t.Fatalf("GET without asset view: %d %s", rec.Code, rec.Body)
	}
	if rec := request(http.MethodPost, "assets:applications:view"); rec.Code != http.StatusNotFound &&
		rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("POST options must not return results: %d %s", rec.Code, rec.Body)
	}
	mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow([]byte(
		`{"groups":[{"id":"mysql","name":"MySQL alerts","scope":"application","application_id":5},{"id":"es","name":"ES alerts","scope":"application","application_id":8},{"id":"host","name":"Host alerts","scope":"host"}]}`,
	)))
	rec := request(http.MethodGet, "assets:applications:view")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"results":[{"id":"mysql","name":"MySQL alerts"}]`) {
		t.Fatalf("read-only options: %d %s", rec.Code, rec.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
