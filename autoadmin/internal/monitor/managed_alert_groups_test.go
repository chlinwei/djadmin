package monitor

import (
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/api/response"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

type managedDraftArgument func(managedAlertDraft) bool

func (check managedDraftArgument) Match(value driver.Value) bool {
	raw, ok := value.([]byte)
	if !ok {
		return false
	}
	draft, err := decodeManagedAlertDraft(raw)
	return err == nil && check(draft)
}

func TestManagedAlertGroupDraftChanges(t *testing.T) {
	stored := []byte(`{"groups":[{"id":"infra-id","name":"infra","interval_seconds":30},{"id":"empty-id","name":"spare","interval_seconds":60}],"rules":[{"id":"rule-id","group":"infra","interval_seconds":30,"enabled":false}]}`)
	for _, tc := range []struct {
		name, id, body string
		method         string
		wantCode       int
		check          managedDraftArgument
		applicationID  int64
	}{
		{name: "create empty group", method: http.MethodPost, body: `{"name":"new","interval_seconds":120}`, wantCode: 200,
			check: func(draft managedAlertDraft) bool {
				group, ok := draft.groupByName("new")
				return ok && group.ID != "" && group.IntervalSeconds == 120 && len(draft.Rules) == 1
			}},
		{name: "rename and change interval", id: "infra-id", method: http.MethodPatch, body: `{"name":"renamed","interval_seconds":45}`, wantCode: 200,
			check: func(draft managedAlertDraft) bool {
				group, ok := draft.groupByName("renamed")
				return ok && group.ID == "infra-id" && group.IntervalSeconds == 45 && len(draft.Rules) == 1 &&
					draft.Rules[0].ID == "rule-id" && draft.Rules[0].Group == "renamed" && !draft.Rules[0].Enabled
			}},
		{name: "assign an application without choosing services", id: "infra-id", method: http.MethodPatch,
			body: `{"name":"infra","interval_seconds":30,"scope":"application","application_id":42}`, wantCode: 200,
			applicationID: 42, check: func(draft managedAlertDraft) bool {
				group, ok := draft.groupByName("infra")
				return ok && group.Scope == alertScopeApplication && group.ApplicationID == 42 &&
					len(draft.Rules) == 1 && len(draft.Rules[0].ServiceIDs) == 0
			}},
		{name: "reject duplicate name", method: http.MethodPost, body: `{"name":"infra","interval_seconds":60}`, wantCode: 400},
		{name: "reject deleting occupied group even with only disabled rules", body: `{"ids":["infra-id","empty-id"]}`, wantCode: 400},
		{name: "delete empty group", body: `{"ids":["empty-id"]}`, wantCode: 200,
			check: func(draft managedAlertDraft) bool {
				return len(draft.Groups) == 1 && draft.Groups[0].ID == "infra-id" && len(draft.Rules) == 1
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, mock, _ := notificationTestHandler(t)
			if tc.applicationID > 0 {
				mock.ExpectQuery("GetApplication :one").WithArgs(tc.applicationID).
					WillReturnRows(sqlmock.NewRows(make([]string, 13)).
						AddRow(tc.applicationID, time.Time{}, time.Time{}, nil, "MySQL", "", "mysql", "", true, "", 0, 0, 0))
			}
			mock.ExpectBegin()
			mock.ExpectQuery("LockManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(stored))
			if tc.check != nil {
				mock.ExpectExec("UpdateManagedAlertDraft").WithArgs(tc.check).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			if tc.method == "" {
				c.Request = httptest.NewRequest(http.MethodPost, "/monitor/alert-rule-groups/batch-delete/", strings.NewReader(tc.body))
				handler.DeleteManagedAlertGroups(c)
			} else {
				c.Request = httptest.NewRequest(tc.method, "/monitor/alert-rule-groups/", strings.NewReader(tc.body))
				c.AddParam("id", tc.id)
				handler.SaveManagedAlertGroup(c)
			}
			var body response.Envelope
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK || body.Code != tc.wantCode {
				t.Fatalf("unexpected group response: %d %s", recorder.Code, recorder.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
