package logcollect

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	generated "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestBatchDeleteLogTargetQueuesManagedTarget(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	options := DefaultLogBatchOptions()
	publisher := &fakeLogBatchPublisher{}
	handler := &Handler{db: pool}
	handler.SetLogBatchRunner(NewLogBatchRunner(handler, publisher, options))
	router := gin.New()
	router.POST("/batch-delete/", handler.BatchDeleteLogTargets)
	router.POST("/batch-jobs/", handler.CreateLogBatchJob)
	request := func(path, body string) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		return recorder.Body.String()
	}
	if result := request("/batch-jobs/", `{"action":"delete","ids":[12]}`); !strings.Contains(result, `"code":400`) || len(publisher.messages) != 0 {
		t.Fatalf("generic batch endpoint must not permit deletion: %s", result)
	}

	mock.ExpectQuery("ListLogBatchTargets").WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host_id", "host_name", "host_ip"}).
			AddRow(12, 4, "host-a", "192.0.2.4"))
	expectCreatedBatchRow(mock, "CreateLogBatchJob :", 100, sqlmock.AnyArg(), sqlmock.AnyArg(),
		LogBatchActionDelete, int64(1), int64(options.InstallConcurrency), nil, "", nil)
	mock.ExpectExec("CreateLogBatchJobItem").WillReturnResult(sqlmock.NewResult(0, 1))
	if result := request("/batch-delete/", `{"ids":[12]}`); !strings.Contains(result, `"action":"delete"`) ||
		!strings.Contains(result, `"status":"pending"`) || len(publisher.messages) != 1 || publisher.messages[0].ResourceID != 100 {
		t.Fatalf("expected queued deletion, got %s", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveLogTargetWithoutUninstall(t *testing.T) {
	for _, tt := range []struct {
		name, status                            string
		dispatched, installed, removed, blocked bool
	}{
		{name: "never installed", status: "unknown", removed: true},
		{name: "previously uninstalled", status: "uninstalled", dispatched: true, removed: true},
		{name: "cancelled with pruned history", status: "unknown", dispatched: true},
		{name: "installed", status: "success", dispatched: true, installed: true},
		{name: "pending", status: "pending", dispatched: true, blocked: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLogTargetForRemoval").WithArgs(int64(12)).
				WillReturnRows(sqlmock.NewRows([]string{"agent_installed", "install_status", "last_dispatch_manual"}).
					AddRow(tt.installed, tt.status, tt.dispatched))
			if tt.blocked {
				mock.ExpectRollback()
			} else {
				mock.ExpectQuery("GetLatestLogTargetInstallHistory :").WithArgs(int64(12)).WillReturnError(sql.ErrNoRows)
				if tt.removed {
					if tt.dispatched {
						mock.ExpectQuery("HasActiveLogTargetAutomationJob").WithArgs(int64(12)).
							WillReturnRows(sqlmock.NewRows([]string{"active_job"}).AddRow(false))
					}
					mock.ExpectExec("DetachInstallHistoryFromLogTarget").WithArgs(int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("DeleteLogCollectionTarget").WithArgs(int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				mock.ExpectCommit()
			}
			removed, err := (&Handler{db: pool}).removeLogTargetWithoutUninstall(context.Background(), 12)
			if removed != tt.removed || (err != nil) != tt.blocked {
				t.Fatalf("removed=%v, err=%v", removed, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFinishLogTargetDeletionRequiresSuccessfulUninstall(t *testing.T) {
	for _, tt := range []struct {
		name, jobStatus, targetStatus string
		claimed                       int64
		remove                        bool
		deleteFails                   bool
	}{
		{name: "success", jobStatus: "success", targetStatus: "uninstalled", claimed: 1, remove: true},
		{name: "uninstall failed", jobStatus: "failed", targetStatus: "failed", claimed: 1},
		{name: "cancelled before completion", jobStatus: "success", targetStatus: "failed"},
		{name: "delete write fails", jobStatus: "success", targetStatus: "uninstalled", claimed: 1, remove: true, deleteFails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetJobResultSummary").WithArgs(int64(100)).
				WillReturnRows(sqlmock.NewRows([]string{"status", "result_summary"}).AddRow(tt.jobStatus, []byte(`{"message":"result"}`)))
			mock.ExpectBegin()
			historyStatus := "failed"
			if tt.jobStatus == "success" {
				historyStatus = "uninstalled"
			}
			mock.ExpectExec("FinishTargetInstallHistory").WithArgs(historyStatus, sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), int64(34)).WillReturnResult(sqlmock.NewResult(0, tt.claimed))
			if tt.claimed != 0 {
				var installed any
				if tt.remove {
					installed = false
				}
				mock.ExpectExec("FinishLogTargetInstallState").WithArgs(tt.targetStatus, sqlmock.AnyArg(), 0, installed,
					sqlmock.AnyArg(), int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if tt.remove {
				mock.ExpectExec("DetachInstallHistoryFromLogTarget").WithArgs(int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
				deletion := mock.ExpectExec("DeleteLogCollectionTarget").WithArgs(int64(12))
				if tt.deleteFails {
					deletion.WillReturnError(errors.New("delete blocked"))
				} else {
					deletion.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			expectedStatus := tt.targetStatus
			if tt.deleteFails {
				mock.ExpectRollback()
				expectedStatus = "failed"
			} else {
				mock.ExpectCommit()
			}
			status, message := (&Handler{db: pool}).runLogTargetInstall(context.Background(), logTargetInstallDispatch{
				row: logTargetRow{ID: 12}, jobID: 100, historyID: 34,
				action: "uninstall", desiredStatus: "uninstalled", removeTarget: true,
			})
			if status != expectedStatus || (message == "") != (tt.remove && !tt.deleteFails) {
				t.Fatalf("status=%s, message=%q", status, message)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeleteLogBatchItemContinuesAfterTargetWasRemoved(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectQuery("SELECT l.id, l.host_id, l.managed_enabled, l.install_status").
		WithArgs(int64(12)).WillReturnError(sql.ErrNoRows)
	runner := newLogBatchRunner(t, pool, &fakeLogBatchPublisher{}, 0)
	if err := runner.execute(context.Background(), LogBatchActionDelete, 0, generated.ListPendingLogBatchJobItemsRow{TargetID: 12}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFilebeatRemovalResumesConfirmedUninstall(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectQuery("GetPendingFilebeatRemoval").WithArgs(12).
		WillReturnRows(sqlmock.NewRows([]string{"id", "create_time", "job_id", "job_status"}).AddRow(34, time.Now(), 100, "success"))
	mock.ExpectQuery("GetJobResultSummary").WithArgs(100).
		WillReturnRows(sqlmock.NewRows([]string{"status", "result_summary"}).AddRow("success", []byte(`{}`)))
	mock.ExpectBegin()
	mock.ExpectExec("FinishTargetInstallHistory").
		WithArgs("uninstalled", "", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 34).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("FinishLogTargetInstallState").
		WithArgs("uninstalled", "", 0, false, sqlmock.AnyArg(), 12).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DetachInstallHistoryFromLogTarget").WithArgs(12).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DeleteLogCollectionTarget").WithArgs(12).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := (&Handler{db: pool}).uninstallAndRemoveLogTarget(context.Background(), logTargetRow{ID: 12}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
