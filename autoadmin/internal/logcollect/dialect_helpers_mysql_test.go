//go:build !postgres

// 按方言编译的测试辅助（与 internal/monitor、internal/inspection、internal/assets 的同名文件同一套路）。

package logcollect

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"time"

	"autoadmin/internal/platform/database"

	"github.com/DATA-DOG/go-sqlmock"
)

func expectCreatedConflictService(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectExec("INSERT INTO assets_application_service \\(").
		WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectCreatedBatchRow(mock sqlmock.Sqlmock, query string, id int64, args ...driver.Value) {
	mock.ExpectExec(query).WithArgs(args...).WillReturnResult(sqlmock.NewResult(id, 1))
}

// openSmokeDatabase 连真库（冒烟用例用；未设 DSN 时调用方自行 t.Skip）。
func openSmokeDatabase(ctx context.Context, dsn string) (*sql.DB, error) {
	return database.Open(ctx, database.Configuration{
		MySQLDSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1, ConnMaxLifetime: time.Minute,
	})
}
