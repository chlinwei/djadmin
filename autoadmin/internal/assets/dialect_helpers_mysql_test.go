//go:build !postgres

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

// openSmokeDatabase 连真库（冒烟用例用）：mysql 侧连接。
func openSmokeDatabase(ctx context.Context, dsn string) (*sql.DB, error) {
	return database.Open(ctx, database.Configuration{
		MySQLDSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1, ConnMaxLifetime: time.Minute,
	})
}

// agentListTargetArgs 给出"按 host_ids 批量取主机"在该方言下的驱动参数个数：
// MySQL 的 IN (?,?) 展开成 N 个参数，PG 侧是单个数组参数（= ANY($1::bigint[])）。
// 具体值由 mock 返回的行断言，这里只钉住个数与 SQL 形态。
func agentListTargetArgs(count int) []driver.Value {
	if false {
		return []driver.Value{sqlmock.AnyArg()}
	}
	args := make([]driver.Value, 0, count)
	for index := 0; index < count; index++ {
		args = append(args, sqlmock.AnyArg())
	}
	return args
}

// clusterProfileCountArgs / clusterProfileListArgs 给出 ListProfiles 在该方言下的驱动参数。
// MySQL 侧 `? = 0` 复用同一个参数两次；两个 application_id 位置都必须非 nil（notNilArg）。
func clusterProfileCountArgs() []driver.Value {
	return []driver.Value{notNilArg{}, notNilArg{}, "%%"}
}

func clusterProfileListArgs(limit, offset int32) []driver.Value {
	return []driver.Value{notNilArg{}, notNilArg{}, "%%", int64(limit), int64(offset)}
}

// serviceDeploymentLinkArgs 给出"按 deployment_ids 取服务关联"在该方言下的驱动参数：
// MySQL 的 `IN (?)` 是一个位置参数，PG 侧是单个数组参数（`= ANY($1::bigint[])`，
// 驱动看到的是 "{20}" 这样的字符串），因此两侧不能共用一个 int64 断言。
func serviceDeploymentLinkArgs(deploymentID int64) []driver.Value {
	return []driver.Value{deploymentID}
}

func expectServiceIdentityCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectExec("INSERT INTO assets_application_service").
		WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectHostRetirementCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectExec("CreateLogBatchJob :").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "retire_host", 1, 1, 17, "operator", nil).
		WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectServiceMemberDeploymentCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectExec("INSERT INTO assets_application_deployment ").
		WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectDependencyInsert(mock sqlmock.Sqlmock, args []driver.Value, id int64, insertErr error) {
	expected := mock.ExpectExec("INSERT INTO assets_service_dependency ").WithArgs(args...)
	if insertErr != nil {
		expected.WillReturnError(insertErr)
		return
	}
	expected.WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectTemplatePortCreate(mock sqlmock.Sqlmock, id int64) {
	mock.ExpectExec("INSERT INTO assets_application_deployment_template").
		WillReturnResult(sqlmock.NewResult(id, 1))
}

func expectCredentialImport(mock sqlmock.Sqlmock, err error) {
	insert := mock.ExpectExec("INSERT INTO assets_credential")
	if err != nil {
		insert.WillReturnError(err)
	} else {
		insert.WillReturnResult(sqlmock.NewResult(11, 1))
	}
}
