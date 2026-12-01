package assets

import (
	"context"
	"strings"
	"testing"

	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
)

func expectNoServiceAlertGroups(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("ListServiceAlertGroupIDs").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"group_id"}))
}

func TestSaveServiceAlertGroups(t *testing.T) {
	const draft = `{"groups":[{"id":"mysql-basic","name":"Base","scope":"application","application_id":5},{"id":"mysql-repl","name":"Replication","scope":"application","application_id":5},{"id":"es","scope":"application","application_id":6}]}`
	for _, tc := range []struct {
		name  string
		ids   []string
		valid bool
	}{
		{"multiple groups for same app", []string{"mysql-basic", "mysql-repl"}, true},
		{"clear", []string{}, true},
		{"other application", []string{"es"}, false},
		{"duplicate", []string{"mysql-basic", "mysql-basic"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			mock.ExpectQuery("LockManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow([]byte(draft)))
			if tc.valid {
				mock.ExpectExec("DeleteServiceAlertGroups").WithArgs(int64(21)).WillReturnResult(sqlmock.NewResult(0, 1))
				for _, id := range tc.ids {
					mock.ExpectExec("AddServiceAlertGroup").WithArgs(int64(21), id).WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			err = saveServiceAlertGroups(context.Background(), db.New(sqlDB), 21, 5, true, &tc.ids)
			if (err == nil) != tc.valid || (!tc.valid && !strings.Contains(err.Error(), "重复、不存在或不属于此应用")) {
				t.Fatalf("save validation: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
