package assets

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

func TestSubmitHostRetirementGuardsWithoutPublishing(t *testing.T) {
	for _, tc := range []struct {
		name, reference, wantErr string
		active                   bool
	}{
		{name: "existing active job", active: true},
		{name: "manual blocker", reference: "deployment", wantErr: "部署实例"},
		{name: "monitor permissions", reference: "monitor", wantErr: "monitor:execute"},
		{name: "collection permissions", reference: "log_target", wantErr: "monitor:log_collect:delete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			h := &Handler{service: &Service{repository: NewRepository(pool)}}
			h.scheduleHostRetirement = func(context.Context, int64) error {
				t.Fatal("duplicate, blocked or unauthorized jobs must not publish")
				return nil
			}
			mock.ExpectBegin()
			mock.ExpectQuery("LockHostForDeletion").WithArgs(7).
				WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name", "ip"}).AddRow(7, "host-7", "192.0.2.7"))
			latest := mock.ExpectQuery("GetLatestHostRetirement").WithArgs(7)
			if tc.active {
				latest.WillReturnRows(sqlmock.NewRows([]string{"batch_job_id", "status", "message", "job_status"}).AddRow(15, "running", "", "running"))
				mock.ExpectCommit()
			} else {
				latest.WillReturnError(sql.ErrNoRows)
				mock.ExpectQuery("ListHostDeleteReferences").WithArgs(sqlmock.AnyArg()).
					WillReturnRows(retirementReferences(tc.reference))
				mock.ExpectRollback()
			}
			id, err := h.submitHostRetirement(context.Background(), &identity.Claims{
				Username: "operator",
				Perms:    []string{"assets:hosts:delete", "monitor:view", "monitor:update", "monitor:delete", "monitor:log_collect:view", "monitor:log_collect:execute"},
			}, 7)
			if (tc.active && (id != 15 || err != nil)) || (!tc.active && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) {
				t.Fatalf("job id=%d, error=%v", id, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSubmitHostRetirementCommitsBeforePublishing(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h := &Handler{service: &Service{repository: NewRepository(pool)}}
	mock.ExpectBegin()
	mock.ExpectQuery("LockHostForDeletion").WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name", "ip"}).AddRow(7, "host-7", "192.0.2.7"))
	mock.ExpectQuery("GetLatestHostRetirement").WithArgs(7).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("ListHostDeleteReferences").WithArgs(sqlmock.AnyArg()).WillReturnRows(retirementReferences("log_target"))
	expectHostRetirementCreate(mock, 15)
	mock.ExpectExec("CreateLogBatchJobItem").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), 15, 7, 7, "host-7", "192.0.2.7").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	var published int64
	h.scheduleHostRetirement = func(_ context.Context, id int64) error {
		published = id
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		return errors.New("broker unavailable; reconciliation will resubmit")
	}
	id, err := h.submitHostRetirement(context.Background(), &identity.Claims{
		UserID: 17, Username: "operator",
		Perms: []string{"assets:hosts:delete", "monitor:view", "monitor:log_collect:view", "monitor:log_collect:delete", "monitor:log_collect:execute"},
	}, 7)
	if err != nil || id != 15 || published != id {
		t.Fatalf("job id=%d, published=%d, error=%v", id, published, err)
	}
}

func TestRunHostRetirementPreservesHostOnFailureAndRechecksReferences(t *testing.T) {
	for _, tc := range []struct {
		name, firstRef, finalRef, rollbackRef, wantErr string
		filebeatErr                                    error
		wantsUninstall, wantsDelete                    bool
	}{
		{name: "early block", firstRef: "deployment", wantErr: "部署实例"},
		{name: "unfinished legacy install history", firstRef: "install_active", wantErr: "监控安装/卸载作业 #25"},
		{name: "partial uninstall leaves host", firstRef: "log_target", filebeatErr: errors.New("主机离线"),
			wantErr: "监控目标已清理或无需清理；主机离线", wantsUninstall: true},
		{name: "late reference leaves host", firstRef: "monitor", finalRef: "ssh_audit", wantErr: "SSH 登录审计", wantsUninstall: true},
		{name: "cleaned host retains install history", firstRef: "install_history", finalRef: "install_history", wantsUninstall: true, wantsDelete: true},
		{name: "legacy deletion race uses fresh references", firstRef: "install_removal_pending", rollbackRef: "deployment",
			wantErr: "部署实例 #25", wantsUninstall: true, wantsDelete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			h := &Handler{service: &Service{repository: NewRepository(pool)}}
			var steps []string
			h.retireHostExporters = func(context.Context, int64) error { steps = append(steps, "exporters"); return nil }
			h.retireHostFilebeat = func(context.Context, int64) error { steps = append(steps, "filebeat"); return tc.filebeatErr }
			mock.ExpectQuery("GetHostTargetIdentity").WithArgs(7).
				WillReturnRows(sqlmock.NewRows([]string{"instance_name", "ip", "deleted"}).AddRow("host-7", "192.0.2.7", false))
			mock.ExpectQuery("ListHostDeleteReferences").WithArgs(sqlmock.AnyArg()).
				WillReturnRows(retirementReferences(tc.firstRef))
			if tc.wantsUninstall && tc.filebeatErr == nil {
				mock.ExpectQuery("ListHostDeleteReferences").WithArgs(sqlmock.AnyArg()).
					WillReturnRows(retirementReferences(tc.finalRef))
			}
			if tc.wantsDelete {
				mock.ExpectBegin()
				expectHostDeleteCleanup(mock, 7)
				deleteHost := mock.ExpectExec("DELETE FROM assets_host WHERE id").WithArgs(7)
				if tc.rollbackRef == "" {
					deleteHost.WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectCommit()
				} else {
					deleteHost.WillReturnError(&mysql.MySQLError{Number: 1451})
					mock.ExpectRollback()
					mock.ExpectQuery("ListHostDeleteReferences").WithArgs(sqlmock.AnyArg()).
						WillReturnRows(retirementReferences(tc.rollbackRef))
				}
			}
			err = h.RunHostRetirement(context.Background(), 7)
			if (tc.wantErr == "" && err != nil) || (tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) {
				t.Fatalf("retirement error=%v", err)
			}
			if (tc.wantsUninstall && strings.Join(steps, ",") != "exporters,filebeat") || (!tc.wantsUninstall && len(steps) != 0) {
				t.Fatalf("uninstall steps=%v", steps)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func retirementReferences(kind string) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"host_id", "kind", "reference_count", "example_id"})
	if kind != "" {
		rows.AddRow(7, kind, 1, 25)
	}
	return rows
}
