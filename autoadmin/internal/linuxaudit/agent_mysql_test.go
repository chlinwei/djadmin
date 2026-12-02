//go:build !postgres

package linuxaudit

import "github.com/DATA-DOG/go-sqlmock"

func expectTaskInsert(mock sqlmock.Sqlmock, action string) {
	mock.ExpectExec("CreateLinuxAuditTask").WithArgs(taskArgs(action)...).WillReturnResult(sqlmock.NewResult(11, 1))
}
