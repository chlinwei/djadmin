//go:build postgres

package linuxaudit

import "github.com/DATA-DOG/go-sqlmock"

func expectTaskInsert(mock sqlmock.Sqlmock, action string) {
	mock.ExpectQuery("CreateLinuxAuditTask").WithArgs(taskArgs(action)...).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
}
