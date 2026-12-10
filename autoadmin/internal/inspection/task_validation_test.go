package inspection

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

// 断言用方言无关片段（不含占位符）：sqlc 生成的 SQL 两侧只差占位符风格（? / $n）。
const groupValidationQuery = `AS enabled_check_count`

const taskNameScopeQuery = `FROM inspection_task WHERE name`

func TestRunOnlyOperatorCannotStartCredentialTask(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("GetInspectionTaskRunState").WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "concurrency", "timeout_seconds", "enabled", "project_id", "environment_id"}).
			AddRow(5, "mixed", 1, 60, true, 11, 12))
	mock.ExpectQuery("ListInspectionTaskBindings").WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"binding_id", "group_id", "group_name", "category", "application_id", "enabled",
			"params", "mount_type", "project_id", "environment_id", "business_system_id", "instance_mode", "service_id", "param_values", "shared_env"}).
			AddRow(31, 6, "group", "general", nil, true, []byte(`[]`), "environment", 11, 12, nil, nil, nil, []byte(`{}`), []byte(`[{"name":"AUTH","credential":true}]`)))
	mock.ExpectRollback()
	claims := &identity.Claims{Username: "operator", Perms: []string{"inspection:tasks:run"}}
	id, _, err := (&Handler{db: database}).startRunWithClaim(context.Background(), 5, "manual", 1, claims.Username, nil, claims)
	if id != 0 || !errors.Is(err, apperror.ErrPermissionDenied) {
		t.Fatalf("run-only operator: execution=%d error=%v", id, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 挂载点绑定（bindings 输入）必须走挂载校验路径，而不是回落到静态范围校验。
func TestValidateTaskMultipleServiceBindings(t *testing.T) {
	for _, test := range []struct {
		name, secondParams, wantMessage      string
		secondApplication, secondEnvironment int64
	}{
		{"same group with different parameters", `{"port":{"value":"7002"}}`, "", 11, 5},
		{"identical binding", `{"port": { "value": "7001" }}`, "不能重复添加", 11, 5},
		{"wrong application", `{"port":{"value":"7002"}}`, "适用应用不匹配", 12, 5},
		{"wrong environment", `{"port":{"value":"7002"}}`, "不在任务所属的项目和环境内", 11, 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			testValidateTaskMultipleServiceBindings(t, test.secondParams, test.wantMessage, test.secondApplication, test.secondEnvironment)
		})
	}
}

func testValidateTaskMultipleServiceBindings(t *testing.T, secondParams, wantMessage string, secondApplication, secondEnvironment int64) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	group := int64(2)
	serviceID := int64(9)
	state := taskState{
		Scope: taskScope{1, 5},
		Name:  "task", InspectionName: "inspection", Concurrency: 10, TimeoutSeconds: 60,
		Bindings: []groupBindingInput{{
			Group: &group, MountType: mountService, ServiceID: &serviceID, InstanceMode: instanceAll,
			ParamValues: json.RawMessage(`{"port":{"value":"7001"}}`),
		}, {
			Group: &group, MountType: mountService, ServiceID: &serviceID, InstanceMode: instanceAll,
			ParamValues: json.RawMessage(secondParams),
		}},
	}
	// 同组内任务名唯一校验在挂载校验之前执行。
	mock.ExpectQuery(regexp.QuoteMeta(taskNameScopeQuery)).WithArgs("task", group, int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	expectTaskScopeExists(mock)
	mock.ExpectQuery(regexp.QuoteMeta(groupValidationQuery)).WithArgs(group).
		WillReturnRows(sqlmock.NewRows([]string{"enabled", "category", "application_id", "params", "shared_env", "check_count"}).
			AddRow(true, "application", 11, []byte(`[{"name":"port","required":true}]`), []byte(`[]`), 1))
	for index, applicationID := range []int64{11, secondApplication} {
		mock.ExpectQuery(regexp.QuoteMeta(`FROM assets_application_service WHERE id`)).WithArgs(serviceID).
			WillReturnRows(sqlmock.NewRows([]string{"application_id"}).AddRow(applicationID))
		if applicationID == 11 {
			expectServiceScope(mock, serviceID, []int64{5, secondEnvironment}[index])
		}
	}

	message, validationErr := validateTask(testGinContext(), db.New(database), &state, true, 0)
	if validationErr != nil || (wantMessage == "" && message != "") || !strings.Contains(message, wantMessage) {
		t.Fatalf("validation result = %q, %v", message, validationErr)
	}
	if len(state.GroupIDs) != 1 || state.GroupIDs[0] != group {
		t.Fatalf("GroupIDs = %v, want [%d]", state.GroupIDs, group)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("database expectations: %v", err)
	}
}

func TestValidateTaskRejectsMissingMountType(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer database.Close()

	group := int64(2)
	state := taskState{
		Scope: taskScope{1, 5},
		Name:  "task", InspectionName: "inspection", Concurrency: 10, TimeoutSeconds: 60,
		Bindings: []groupBindingInput{{Group: &group}},
	}
	// 同组内唯一校验在挂载校验之前执行。
	mock.ExpectQuery(regexp.QuoteMeta(taskNameScopeQuery)).WithArgs("task", group, int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	expectTaskScopeExists(mock)
	// 空 mount_type 在组查询之后拦截。
	mock.ExpectQuery(regexp.QuoteMeta(groupValidationQuery)).WithArgs(group).
		WillReturnRows(sqlmock.NewRows([]string{"enabled", "category", "application_id", "params", "shared_env", "check_count"}).AddRow(true, "application", 11, []byte(`[]`), []byte(`[]`), 1))
	if message, err := validateTask(testGinContext(), db.New(database), &state, true, 0); err != nil || !strings.Contains(message, "挂载范围无效") {
		t.Fatalf("missing mount_type validation = %q, %v", message, err)
	}
}

func TestUpdateTaskRollsBackWhenSecondBindingCannotBeSaved(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	mock.ExpectBegin()
	mock.ExpectQuery(`FROM inspection_task WHERE id = .* FOR UPDATE`).WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"name", "inspection_name", "group_id", "concurrency", "timeout_seconds", "cron_expression", "enabled", "project_id", "environment_id"}).
			AddRow("task", "", 2, 10, 60, "", true, 1, 5))
	mock.ExpectQuery("ListInspectionTaskBindings").WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"binding_id"}))
	mock.ExpectQuery(taskNameScopeQuery).WithArgs("task", int64(2), int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	expectTaskScopeExists(mock)
	for _, groupID := range []int64{2, 3} {
		mock.ExpectQuery(groupValidationQuery).WithArgs(groupID).
			WillReturnRows(sqlmock.NewRows([]string{"enabled", "category", "application_id", "params", "shared_env", "check_count"}).
				AddRow(true, "general", nil, []byte(`[]`), []byte(`[]`), 1))
	}
	mock.ExpectExec(`UPDATE inspection_task SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("ListInspectionTaskBindings").WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"binding_id"}))
	for _, result := range []error{nil, errors.New("binding insert failed")} {
		insert := mock.ExpectExec(`INSERT INTO inspection_task_group`)
		if result == nil {
			insert.WillReturnResult(sqlmock.NewResult(10, 1))
		} else {
			insert.WillReturnError(result)
		}
	}
	mock.ExpectRollback()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: "5"}}
	ctx.Request = httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"bindings":[
		{"group_id":2,"mount_type":"environment","project_id":1,"environment_id":5},
		{"group_id":3,"mount_type":"environment","project_id":1,"environment_id":5}
	]}`))
	(&Handler{db: database}).SaveTask(ctx)
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	var response struct{ Code int }
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || response.Code == 200 {
		t.Fatalf("failed write must not return success: %s, %v", recorder.Body, err)
	}
}

func TestUnchangedTaskSaveKeepsExistingBindings(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectQuery("ListInspectionTaskBindings").WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"binding_id", "group_id", "group_name", "category", "application_id", "enabled",
			"params", "mount_type", "project_id", "environment_id", "business_system_id", "instance_mode", "service_id", "param_values", "shared_env"}).
			AddRow(47, 69, "redis", "application", 8, true, []byte(`[]`), "service", nil, nil, nil, "all", 9,
				[]byte(`{"PORT": {"value": "7001"}}`), []byte(`[]`)))
	var submitted []groupBindingInput
	if err := json.Unmarshal([]byte(`[{"group_id":69,"mount_type":"service","service_id":9,"instance_mode":"all","param_values":{"PORT":{"value":"7001"}}}]`), &submitted); err != nil {
		t.Fatal(err)
	}
	if err := saveTaskGroups(testGinContext(), db.New(database), 5, submitted, true); err != nil {
		t.Fatalf("unchanged save attempted to replace an authorized binding: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveTaskBindingsPreservesIdentityOnlyWithinOriginalScope(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		id, service                int64
		sameScope, replace, reject bool
	}{
		{"edit parameters", 70, 9, true, false, false},
		{"change service", 70, 10, true, true, false},
		{"change task environment", 70, 9, false, true, false},
		{"foreign or deleted binding", 71, 9, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			mock.ExpectQuery("ListInspectionTaskBindings").WithArgs(int64(5)).
				WillReturnRows(sqlmock.NewRows([]string{"binding_id", "group_id", "group_name", "category", "application_id", "enabled",
					"params", "mount_type", "project_id", "environment_id", "business_system_id", "instance_mode", "service_id", "param_values", "shared_env"}).
					AddRow(70, 2, "redis", "application", 8, true, []byte(`[]`), "service", nil, nil, nil, "all", 9, []byte(`{}`), []byte(`[]`)))
			params := json.RawMessage(`{"PORT":{"value":"7002"}}`)
			switch {
			case tc.reject:
			case tc.replace:
				mock.ExpectExec("DeleteInspectionBinding").WithArgs(int64(5), int64(70)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("CreateInspectionTaskGroup").WillReturnResult(sqlmock.NewResult(72, 1))
			default:
				// Insert another row before the edited binding: its saved order changes, not its ID or grant.
				mock.ExpectExec("CreateInspectionTaskGroup").WillReturnResult(sqlmock.NewResult(72, 1))
				mock.ExpectExec("UpdateInspectionBindingSettings").WithArgs(int32(1), "all", []byte(params), int64(5), int64(70)).
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
			submitted := []groupBindingInput{{BindingID: tc.id, Group: ptrInt64(2), MountType: "service", ServiceID: &tc.service, InstanceMode: "all", ParamValues: params}}
			if !tc.replace && !tc.reject {
				submitted = append([]groupBindingInput{{Group: ptrInt64(3), MountType: "service", ServiceID: ptrInt64(11)}}, submitted...)
			}
			err = saveTaskGroups(testGinContext(), db.New(database), 5, submitted, tc.sameScope)
			if (err != nil) != tc.reject {
				t.Fatalf("unexpected save result: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStartRunRejectsServiceMovedOutsideTaskScopeBeforeDispatch(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, name, concurrency, timeout_seconds, enabled, project_id, environment_id FROM inspection_task`).
		WithArgs(int64(5)).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "concurrency", "timeout_seconds", "enabled", "project_id", "environment_id"}).
		AddRow(5, "task", 10, 60, true, 1, 5))
	mock.ExpectQuery(`SELECT tg.id AS binding_id, tg.group_id`).
		WithArgs(int64(5)).WillReturnRows(sqlmock.NewRows([]string{"binding_id", "group_id", "group_name", "category", "application_id", "enabled", "params", "mount_type", "project_id", "environment_id", "business_system_id", "instance_mode", "service_id", "param_values", "shared_env"}).
		AddRow(8, 2, "group", "general", nil, true, []byte(`[]`), "service", nil, nil, nil, nil, 9, []byte(`{}`), []byte(`[]`)))
	expectServiceScope(mock, 9, 6)
	mock.ExpectRollback()
	id, message, err := (&Handler{db: database}).startRunWithClaim(context.Background(), 5, "manual", 0, "", nil, nil)
	if id != 0 || err != nil || !strings.Contains(message, "不在任务所属的项目和环境内") {
		t.Fatalf("startRun = %d, %q, %v", id, message, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectTaskScopeExists(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM assets_project p`).WithArgs(int64(5), int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
}

func expectServiceScope(mock sqlmock.Sqlmock, serviceID, environmentID int64) {
	mock.ExpectQuery(`SELECT s.id AS service_id, b.id AS business_system_id`).WithArgs(serviceID).
		WillReturnRows(sqlmock.NewRows([]string{"service_id", "business_system_id", "business_system_name", "business_system_owner", "project_id", "project_name", "project_owner", "environment_id", "environment_name"}).
			AddRow(serviceID, 3, "应用业务", "", 1, "项目", "", environmentID, "环境"))
}

func testGinContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(nil)
	return context
}
