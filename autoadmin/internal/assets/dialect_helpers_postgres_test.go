//go:build postgres

// 按方言编译的测试辅助（与 internal/baseline、internal/inspection 的同名文件同一套路）。

package assets

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"time"

	"autoadmin/internal/platform/database"

	"github.com/DATA-DOG/go-sqlmock"
)

// openSmokeDatabase 连真库（冒烟用例用）：postgres 侧连接。
func openSmokeDatabase(ctx context.Context, dsn string) (*sql.DB, error) {
	return database.Open(ctx, database.Configuration{
		PostgresDSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1, ConnMaxLifetime: time.Minute,
	})
}

// agentListTargetArgs 给出"按 host_ids 批量取主机"在该方言下的驱动参数个数：
// MySQL 的 IN (?,?) 展开成 N 个参数，PG 侧是单个数组参数（= ANY($1::bigint[])）。
// 具体值由 mock 返回的行断言，这里只钉住个数与 SQL 形态。
func agentListTargetArgs(count int) []driver.Value {
	if true {
		return []driver.Value{sqlmock.AnyArg()}
	}
	args := make([]driver.Value, 0, count)
	for index := 0; index < count; index++ {
		args = append(args, sqlmock.AnyArg())
	}
	return args
}

// clusterProfileCountArgs / clusterProfileListArgs 给出 ListProfiles 在该方言下的驱动参数。
// PG 侧 `= 0` 只出现一次，且命名参数被排到位置参数（LIMIT/OFFSET）之后；
// application_id 位置必须非 nil（notNilArg）。
func clusterProfileCountArgs() []driver.Value {
	return []driver.Value{notNilArg{}, "%%"}
}

func clusterProfileListArgs(limit, offset int32) []driver.Value {
	return []driver.Value{int64(limit), int64(offset), notNilArg{}, "%%"}
}

// serviceDeploymentLinkArgs 见 MySQL 侧说明：PG 的数组参数形态与单个位置参数不同。
func serviceDeploymentLinkArgs(deploymentID int64) []driver.Value {
	return []driver.Value{sqlmock.AnyArg()}
}

func expectServiceIdentityCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("INSERT INTO assets_application_service").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

func expectHostRetirementCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("CreateLogBatchJob :").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "retire_host", 1, 1, 17, "operator", nil).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

func expectServiceMemberDeploymentCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("INSERT INTO assets_application_deployment ").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

func expectDependencyInsert(mock sqlmock.Sqlmock, args []driver.Value, id int64, insertErr error) {
	expected := mock.ExpectQuery("INSERT INTO assets_service_dependency ").WithArgs(args...)
	if insertErr != nil {
		expected.WillReturnError(insertErr)
		return
	}
	expected.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

func expectTemplatePortCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectQuery("INSERT INTO assets_application_deployment_template").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

func expectCredentialImport(mock sqlmock.Sqlmock, err error) {
	insert := mock.ExpectQuery("INSERT INTO assets_credential")
	if err != nil {
		insert.WillReturnError(err)
	} else {
		insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	}
}
