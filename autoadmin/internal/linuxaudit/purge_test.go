package linuxaudit

import (
	"context"
	"errors"
	"testing"

	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestPurgeRuleRequiresRevocationAndKeepsMetadataOnArchiveFailure(t *testing.T) {
	storageErr := errors.New("archive storage unavailable")
	for _, tt := range []struct {
		name        string
		assignments int
		storageErr  error
		wantSuccess bool
	}{
		{name: "rule with a binding is rejected", assignments: 1},
		{name: "failed archive cleanup rolls back", storageErr: storageErr},
		{name: "confirmed cleanup deletes dependencies", wantSuccess: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(4))
			mock.ExpectQuery("CountLinuxAuditAssignments").WithArgs(4).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tt.assignments))
			if tt.wantSuccess {
				for _, op := range []string{"DeleteLinuxAuditRuleArchiveRoutes", "DeleteLinuxAuditRuleArchiveStreams",
					"DeleteLinuxAuditRuleTasks", "DeleteLinuxAuditRuleVersions", "DeleteLinuxAuditRule"} {
					mock.ExpectExec(op).WithArgs(4).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			called := false
			err = NewHandler(pool, nil).purgeRule(t.Context(), 4, func(_ context.Context, _ *db.Queries, id int64) error {
				called = true
				if id != 4 {
					t.Errorf("cleaned wrong rule: %d", id)
				}
				return tt.storageErr
			})
			if called != (tt.assignments == 0) || (err == nil) != tt.wantSuccess || tt.storageErr != nil && !errors.Is(err, tt.storageErr) {
				t.Fatalf("cleanup called=%v; err=%v", called, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
