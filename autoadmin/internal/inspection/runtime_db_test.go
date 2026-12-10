package inspection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"database/sql/driver"

	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

// 这组测试钉住执行链路的裸 SQL 形状：曾经出现过 INSERT 列占位符错位
// （status 列被写成 trigger_type）导致执行永久卡死、且没有任何报错的问题。
// sqlmock 无法校验 schema（那是 migrate 的职责），但能钉住 SQL 模板与参数顺序，
// 防止手写 SQL 被改坏后无测试兜底。

func TestCreateExecutionInsertShape(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	task := runTask{
		ID: 5, Name: "task",
		Concurrency: 10, Timeout: 60,
		Bindings: []mountBinding{{
			runGroup: runGroup{
				ID: 1, Name: "group-a", Category: "application",
				Checks: []runCheck{{Name: "check-1", Severity: "critical"}},
			},
			MountType: mountService, ServiceID: sql.NullInt64{Int64: 9, Valid: true},
		}},
	}
	targets := []runTarget{{Name: "target-1", HostInstanceName: "host-01"}}

	// status/summary 恒为字面量（'pending' / '{}'），trigger_type 才是参数——占位符错位的回归锚点。
	// mountTargetName：服务名 + 业务链路（进入写事务前构建快照）
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT name FROM assets_application_service WHERE id`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("artemis"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT s.id AS service_id, b.id AS business_system_id`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"service_id", "business_system_id", "business_system_name", "business_system_owner", "project_id", "project_name", "project_owner", "environment_id", "environment_name"}).
			AddRow(9, 7, "cdm", "", 1, "kul", "", 1, "test"))
	mock.ExpectBegin()
	expectCreateReturnsID(mock, "INSERT INTO inspection_execution(", []driver.Value{
		int64(5), "manual", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
		int64(7), "ops", sqlmock.AnyArg(), sqlmock.AnyArg(),
	}, 201)
	expectCreateReturnsID(mock, "INSERT INTO inspection_target_execution(", []driver.Value{
		int64(201), nil, int64(0), "target-1", int64(0), "", "host-01", sqlmock.AnyArg(), sqlmock.AnyArg(),
	}, 301)
	mock.ExpectExec("UPDATE inspection_execution SET dispatch_snapshot").WithArgs(sqlmock.AnyArg(), int64(201)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE inspection_task SET last_run_time")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	executionID, err := (&Handler{db: database}).createExecution(context.Background(), task, targets, "manual", 7, "ops", nil)
	if err != nil {
		t.Fatalf("createExecution: %v", err)
	}
	if executionID != 201 {
		t.Fatalf("execution id = %d, want 201", executionID)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("database expectations: %v", err)
	}
}

func TestCreateExecutionRejectsEmptyGroups(t *testing.T) {
	database, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	// task.Groups 为空说明 prepareRunTask 没装载任何组——这不该走到落库。
	_, err = (&Handler{db: database}).createExecution(context.Background(), runTask{ID: 5}, []runTarget{{Name: "t"}}, "manual", 0, "", nil)
	if err == nil {
		t.Fatal("createExecution with no groups should fail")
	}
}

func TestScheduledInspectionRollsBackWhenExecutionInsertFails(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	due := time.Date(2026, 11, 20, 2, 0, 0, 0, time.UTC)
	next := due.Add(time.Minute)
	claim := &db.ClaimDueInspectionTaskParams{
		ID: 5, Now: sql.NullTime{Time: due, Valid: true},
		NextRunTime: sql.NullTime{Time: next, Valid: true}, UpdateTime: due,
	}
	injected := errors.New("injected insert failure")

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE inspection_task SET next_run_time").
		WithArgs(next, due, int64(5), due).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectCreateFailure(mock, "INSERT INTO inspection_execution(", injected)
	mock.ExpectRollback()

	handler := &Handler{db: database}
	id, err := handler.createExecution(context.Background(), runTask{ID: 5}, nil, "scheduled", 0, "scheduler", claim)
	if id != 0 || !errors.Is(err, injected) {
		t.Fatalf("execution = %d, err = %v; want rolled-back insert", id, err)
	}

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE inspection_task SET next_run_time").
		WithArgs(next, due, int64(5), due).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	id, err = handler.createExecution(context.Background(), runTask{ID: 5}, nil, "scheduled", 0, "scheduler", claim)
	if id != 0 || err != nil {
		t.Fatalf("duplicate claim: execution = %d, err = %v", id, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionStartupPreservesUndispatchedTargets(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectQuery("FROM inspection_execution WHERE status IN").
		WillReturnRows(sqlmock.NewRows([]string{"id", "dispatch_snapshot"}).
			AddRow(19, []byte(`{"Task":{"ID":4},"Targets":[{"ID":27,"HostInstanceName":"vm-1"}]}`)))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE inspection_execution SET status = 'pending' WHERE").
		WithArgs(int64(19)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE inspection_target_execution SET status = 'failed'.*status = 'running'").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), int64(19), false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	handler := &Handler{db: database}
	if _, err := handler.RecoverDispatches(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A terminal target cannot be re-sent; no operational Agent gateway is present.
	mock.ExpectExec("UPDATE inspection_target_execution SET status = 'running'.*status = 'pending'").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(27)).WillReturnResult(sqlmock.NewResult(0, 0))
	handler.executeTarget(context.Background(), context.Background(), 19, runTask{ID: 4}, runTarget{ID: 27})
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListExecutionResultsMapsGroupColumns(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	// 方言无关片段：两侧生成的这条查询只差占位符风格（? / $n）。
	query := regexp.QuoteMeta("FROM inspection_result r JOIN inspection_target_execution t ON t.id = r.target_id")
	mock.ExpectQuery(query).WithArgs(int64(201)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "target_id", "check_key", "check_type", "name", "status", "severity", "group_id", "group_name", "binding_id", "expected_value", "actual_value", "message"}).
			AddRow(1, 301, "inspection:201:0", "opa", "check-1", "fail", "critical", 1, "group-a", 10, []byte("null"), []byte("null"), "failed").
			AddRow(2, 301, "inspection:201:1", "opa", "check-2", "pass", "warning", nil, "", nil, []byte("null"), []byte("null"), ""))

	results, err := (&Handler{db: database}).listExecutionResults(context.Background(), 201)
	if err != nil {
		t.Fatalf("listExecutionResults: %v", err)
	}
	if len(results[301]) != 2 {
		t.Fatalf("results for target 301 = %d, want 2", len(results[301]))
	}
	if results[301][0].GroupID == nil || *results[301][0].GroupID != 1 || results[301][0].GroupName != "group-a" {
		t.Fatalf("first result group = %v/%q, want 1/group-a", results[301][0].GroupID, results[301][0].GroupName)
	}
	if results[301][1].GroupID != nil || results[301][1].GroupName != "" {
		t.Fatalf("second result group = %v/%q, want nil/empty", results[301][1].GroupID, results[301][1].GroupName)
	}
	if first, historical := results[301][0].BindingID, results[301][1].BindingID; first == nil || *first != 10 || historical != nil {
		t.Fatalf("unexpected current/historical binding IDs: %v/%v", first, historical)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("database expectations: %v", err)
	}
}

func TestFlattenChecksCarriesGroup(t *testing.T) {
	groups := []runGroup{
		{ID: 1, Name: "general", Checks: []runCheck{{Name: "a"}, {Name: "b"}}},
		{ID: 2, Name: "app", Checks: []runCheck{{Name: "c"}}},
	}
	checks := flattenChecks(groups)
	if len(checks) != 3 {
		t.Fatalf("flattened checks = %d, want 3", len(checks))
	}
	if checks[0].GroupID != 1 || checks[0].Group != "general" || checks[2].GroupID != 2 || checks[2].Group != "app" {
		t.Fatalf("group attribution wrong: %+v", checks)
	}
	// 序列化后要能还原（检查计划/结果回查依赖 JSON 往返）。
	raw, err := json.Marshal(checks[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back runCheck
	if json.Unmarshal(raw, &back) != nil || back.GroupID != 1 {
		t.Fatalf("json round trip lost group: %s", raw)
	}
}

func TestBusinessChainSnapshotOmitsEmptyLevels(t *testing.T) {
	chain := businessChainSnapshot(
		sql.NullInt64{Int64: 3, Valid: true}, sql.NullInt64{Int64: 7, Valid: true}, sql.NullInt64{},
		"proj", "owner-a", "system", "owner-b", "",
	)
	if chain == nil {
		t.Fatal("chain should not be nil")
	}
	if project, ok := chain["project"].(gin.H); !ok || project["name"] != "proj" {
		t.Fatalf("project chain wrong: %v", chain)
	}
	if system, ok := chain["business_system"].(gin.H); !ok || system["owner"] != "owner-b" {
		t.Fatalf("business_system chain wrong: %v", chain)
	}
	if _, exists := chain["environment"]; exists {
		t.Fatal("empty environment level should be omitted")
	}
	if businessChainSnapshot(sql.NullInt64{}, sql.NullInt64{}, sql.NullInt64{}, "", "", "", "", "") != nil {
		t.Fatal("fully empty chain should be nil")
	}
}

func TestInspectionTargetPassedRequiresPassOrSkipRegardlessOfSeverity(t *testing.T) {
	for _, tc := range []struct {
		name string
		item checkResult
		want bool
	}{
		{"warning assertion failure", checkResult{Status: "fail", Severity: "warning"}, false},
		{"warning execution error", checkResult{Status: "error", Severity: "warning"}, false},
		{"critical assertion failure", checkResult{Status: "fail", Severity: "critical"}, false},
		{"warning check passed", checkResult{Status: "pass", Severity: "warning"}, true},
		{"warning check skipped", checkResult{Status: "skipped", Severity: "warning"}, true},
		{"unknown status", checkResult{Status: "", Severity: "warning"}, false},
		{"critical check skipped", checkResult{Status: "skipped", Severity: "critical"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := []checkResult{{Status: "pass", Severity: "critical"}, tc.item}
			if got := inspectionTargetPassed(results); got != tc.want {
				t.Fatalf("inspectionTargetPassed(%+v) = %v, want %v", results, got, tc.want)
			}
		})
	}
}

// 手写 SQL 的可空 JSON 列必须 COALESCE 回退 'null' 字面量（jsontext.Value 不接受
// driver NULL，曾导致执行详情接口 500）。形状断言防再次漏写。
func TestListExecutionResultsSQLCoalescesNullableJSON(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	// 方言无关片段：两侧生成的这条查询只差占位符风格（? / $n）。
	query := regexp.QuoteMeta("FROM inspection_result r JOIN inspection_target_execution t ON t.id = r.target_id")
	mock.ExpectQuery(query).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "target_id", "check_key", "check_type", "name", "status", "severity", "group_id", "group_name", "binding_id", "expected_value", "actual_value", "message"}).
			AddRow(1, 2, "k", "opa", "n", "error", "critical", nil, "", nil, []byte("null"), []byte("null"), "plan error"))

	results, err := (&Handler{db: database}).listExecutionResults(context.Background(), 1)
	if err != nil {
		t.Fatalf("listExecutionResults: %v", err)
	}
	if len(results[2]) != 1 {
		t.Fatalf("results = %d, want 1", len(results[2]))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("database expectations: %v", err)
	}
}
