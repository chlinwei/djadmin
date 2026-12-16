package assets

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"autoadmin/internal/api/response"
	"autoadmin/internal/shared/apperror"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
)

func checkBatch(t *testing.T, recorder *httptest.ResponseRecorder, code, count int, itemCodes ...int) []response.BatchResult {
	t.Helper()
	var body struct {
		Code int
		Data struct {
			Count   int
			Results []response.BatchResult
		}
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != code || body.Data.Count != count || len(body.Data.Results) != len(itemCodes) {
		t.Fatalf("unexpected batch: %s", recorder.Body.String())
	}
	for i, code := range itemCodes {
		if item := body.Data.Results[i]; item.Code != code || item.OK != (code == 200) {
			t.Fatalf("unexpected item: %+v", item)
		}
	}
	return body.Data.Results
}

func TestBatchDeleteAssetsZeroRows(t *testing.T) {
	for _, table := range []string{"assets_application", "assets_credential"} {
		pool, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Close() })
		h := &Handler{service: &Service{repository: NewRepository(pool)}}
		handler := h.DeleteApplications
		atomic := table != "assets_application"
		if atomic {
			mock.ExpectBegin()
			handler = h.DeleteCredentials
		}
		for _, id := range []int64{1, 2} {
			if table == "assets_credential" {
				mock.ExpectQuery(`SELECT COUNT\(\*\) FROM assets_hostcredential`).WithArgs(id).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			}
			mock.ExpectExec("DELETE FROM " + table + " WHERE id").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 2-id))
		}
		if atomic {
			mock.ExpectRollback()
		}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"ids":[1,2]}`))
		handler(ctx)
		if atomic {
			checkBatch(t, recorder, apperror.CodeBatchFailed, 0, apperror.CodeBatchFailed, 404)
		} else {
			checkBatch(t, recorder, apperror.CodeBatchPartial, 1, 200, 404)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func expectHostDeleteCleanup(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("SELECT id, instance_name, ip FROM assets_host .*FOR UPDATE").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name", "ip"}).AddRow(id, "old-host", "192.0.2.1"))
	for _, table := range []string{"assets_hostcredential", "assets_hostsystem", "assets_hosthardware", "assets_hostdisk", "assets_hostruntime"} {
		mock.ExpectExec("DELETE FROM " + table + " WHERE host_id").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec("UPDATE assets_agent_job SET host_id = NULL .*finished_at IS NOT NULL").
		WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE automation_execution_host_log SET host_id = NULL .*j.status IN").
		WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DetachFinishedHostInstallHistory").WithArgs("old-host", "192.0.2.1", id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("GetRemainingHostInstallHistoryID").WithArgs(id).WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("UPDATE assets_webssh_session_log SET protected_host_id = NULL, host_name_snapshot = .*end_time IS NOT NULL").
		WithArgs("old-host", "192.0.2.1", id).WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestHostDeletionCommitsCleanupOrRollsBackOnNewBlocker(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(map[bool]string{false: "commit", true: "rollback"}[blocked], func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectBegin()
			expectHostDeleteCleanup(mock, 1)
			mock.ExpectExec("DELETE FROM assets_host WHERE id").WithArgs(int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
			expectHostDeleteCleanup(mock, 2)
			deleteSecond := mock.ExpectExec("DELETE FROM assets_host WHERE id").WithArgs(int64(2))
			if blocked {
				deleteSecond.WillReturnError(&mysql.MySQLError{Number: 1451})
				mock.ExpectRollback()
			} else {
				deleteSecond.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			err = NewRepository(pool).DeleteHosts(context.Background(), []int64{1, 2})
			if (blocked && !errors.Is(err, ErrDeleteProtected)) || (!blocked && err != nil) {
				t.Fatalf("delete hosts: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHostDeleteReferencesDistinguishesHostsAndReferenceKinds(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectQuery("WITH targets AS").WillReturnRows(
		sqlmock.NewRows([]string{"host_id", "kind", "reference_count", "example_id"}).
			AddRow(1, "credential", 1, 35).AddRow(2, "ssh_audit", 1, 2).AddRow(2, "webssh_history", 14, 92))
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("GET", "/?ids=1,2", nil)
	(&Handler{service: &Service{repository: NewRepository(pool)}}).HostDeleteReferences(ctx)
	var body struct {
		Code int
		Data struct {
			References []struct {
				HostID int64 `json:"host_id"`
				Kind   string
				Count  int64 `json:"reference_count"`
			}
		}
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	refs := body.Data.References
	if body.Code != 200 || len(refs) != 3 || refs[0].HostID != 1 || refs[0].Kind != "credential" ||
		refs[1].HostID != 2 || refs[1].Kind != "ssh_audit" || refs[2].Kind != "webssh_history" || refs[2].Count != 14 {
		t.Fatalf("unexpected preview: %s", recorder.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialCSVBatchLateFailureRollsBack(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectBegin()
	expectCredentialImport(mock, nil)
	expectCredentialImport(mock, errors.New("private SQL failure"))
	mock.ExpectRollback()

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "credentials.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, "username,auth_type,port\nfirst,1,22\nsecond,1,22\n"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("POST", "/", &body)
	ctx.Request.Header.Set("Content-Type", form.FormDataContentType())
	(&Handler{service: &Service{repository: NewRepository(pool)}}).BatchCreateCredentials(ctx)
	results := checkBatch(t, recorder, apperror.CodeBatchFailed, 0, apperror.CodeBatchFailed, apperror.CodeInternal)
	if results[0].ID != 2 || results[1].ID != 3 || results[0].Detail != nil || strings.Contains(recorder.Body.String(), "private SQL") {
		t.Fatalf("uncommitted ID or internal detail returned: %s", recorder.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
