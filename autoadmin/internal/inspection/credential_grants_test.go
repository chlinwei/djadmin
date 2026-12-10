package inspection

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestRevokeBindingCredentialsWithoutReviewVersion(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectExec(`UPDATE inspection_task_group SET credential_grant`).
		WithArgs([]byte(nil), int64(7), int64(71)).WillReturnResult(sqlmock.NewResult(0, 1))

	result := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(result)
	ctx.Params = gin.Params{{Key: "id", Value: "7"}, {Key: "bindingId", Value: "71"}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"references":{}}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	(&Handler{db: database}).AuthorizeBindingCredentials(ctx)
	if !strings.Contains(result.Body.String(), `"grant":null`) {
		t.Fatalf("expected revocation success, got %s", result.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionCredentialReviewPinsBindingAndCheckVersion(t *testing.T) {
	scope := taskScope{1, 2}
	binding := mountBinding{BindingID: 31, ParamValues: json.RawMessage(`{"PORT":{"value":"7001"}}`)}
	checks := []bindingCredentialCheck{{ID: 1, Name: "cluster", Config: map[string]any{"run_user": "esb"}}}
	version := func() string {
		t.Helper()
		value, err := bindingCredentialVersion(scope, binding, checks)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	approved := version()
	checks[0].ID++
	if version() != approved {
		t.Fatal("recreating an unchanged check row invalidated its approval")
	}
	for _, edit := range []func(){
		func() { checks[0].Config["run_user"] = "root" },
		func() { checks[0].Config["run_user"] = "esb" },
		func() { binding.ParamValues = json.RawMessage(`{"PORT":{"value":"7002"}}`) },
		func() { scope.environmentID++ },
		func() { binding.BindingID++ },
	} {
		edit()
		changed := version()
		if changed == approved {
			t.Fatal("an approval survived a change to the reviewed binding")
		}
		approved = changed
	}
}

func TestServiceGrantFollowsCurrentMembersAndProtectedGroupEdits(t *testing.T) {
	review := bindingCredentialReview{serviceID: 17, Version: "before", rendered: map[string]bool{}, inputsByPlan: map[string]string{}}
	addPlan := func(plan, host, command, port, user string) {
		t.Helper()
		config := map[string]any{"input_commands": []any{map[string]any{"exec": command}}}
		profile, err := credentialDigest(credentialInputs(config, runTarget{HostName: host, RunUser: user}, map[string]string{"PORT": port}))
		if err != nil {
			t.Fatal(err)
		}
		review.rendered[plan], review.inputsByPlan[plan] = true, profile
	}
	addPlan("first", "a", "redis-cli -p ${PORT} INFO", "7001", "redis")
	review.Grant = review.newGrant(map[string]int64{"AUTH": 5}, "operator")
	review.Version = "after"
	addPlan("new-host-edited-command", "b", "redis-cli -p ${PORT} PING", "7001", "redis")
	addPlan("new-macro", "b", "redis-cli -p ${PORT} PING", "7002", "redis")
	addPlan("other-user", "b", "redis-cli -p ${PORT} PING", "7001", "other")
	delete(review.rendered, "first")
	if err := review.validatePlan("new-host-edited-command"); err != nil {
		t.Fatal(err)
	}
	expectRejection := func(plan, reason string) {
		t.Helper()
		if err := review.validatePlan(plan); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("plan %s: got %v, want %s", plan, err, reason)
		}
	}
	expectRejection("first", "执行快照")
	expectRejection("new-macro", "外部参数组合")
	expectRejection("other-user", "外部参数组合")
	review.serviceID++
	expectRejection("new-host-edited-command", "逻辑服务不一致")
	review.Grant.ServiceID = 0
	expectRejection("new-host-edited-command", "旧版本授权")
	review.serviceID = 0
	expectRejection("new-host-edited-command", "版本授权与当前配置不符")
}

func TestSavedLiteralEditCarriesOnlyPreviouslyApprovedContext(t *testing.T) {
	config := map[string]any{"input_commands": []any{map[string]any{"exec": "redis-cli -p ${PORT} PING"}}}
	inputs := func(port, user string) map[string]string {
		return credentialInputs(config, runTarget{RunUser: user}, map[string]string{"PORT": port})
	}
	digest := func(values map[string]string) string {
		t.Helper()
		result, err := credentialDigest(values)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	approved := map[string]bool{digest(inputs("7001", "redis")): true}
	additions := map[string]bool{}
	previous := map[string]string{"param:${PORT}": "7001"}
	for _, user := range []string{"redis", "other"} {
		current := inputs("7002", user)
		if err := carryLiteralApproval(approved, additions, previous, current, digest(current)); err != nil {
			t.Fatal(err)
		}
	}
	if len(additions) != 1 || !additions[digest(inputs("7002", "redis"))] {
		t.Fatalf("fixed port edit must not authorize an unrelated external user change: %v", additions)
	}
}

func TestSaveAuthorizedServicePortPersistsApproval(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	old := mountBinding{MountType: mountService, ServiceID: nullInt64Of(9), BindingID: 70, ParamValues: json.RawMessage(`{"PORT":{"value":"7001"}}`)}
	next := json.RawMessage(`{"PORT":{"value":"7002"}}`)
	ctx := testGinContext()
	claims := &identity.Claims{Username: "operator", Perms: []string{"inspection:view", "inspection:tasks:update"}}
	ctx.Set(identity.ClaimsContextKey, claims)
	q := db.New(database)
	if err := approveSavedLiterals(ctx, q, 7, old, next); err != nil {
		t.Fatal(err)
	}
	claims.Perms = append(claims.Perms, CredentialAuthorizePermission)
	digest := func(port string) string {
		t.Helper()
		key, err := credentialDigest(map[string]string{"param:${PORT}": port, "default_run_user": "redis"})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	grant := bindingCredentialGrant{ServiceID: 9, Version: "initial", References: map[string]int64{"AUTH": 4}, Inputs: map[string]bool{digest("7001"): true}}
	raw := jsonBytes(grant)
	mock.ExpectQuery("LockInspectionBindingCredentialGrant").WithArgs(int64(7), int64(70)).
		WillReturnRows(sqlmock.NewRows([]string{"credential_grant"}).AddRow(raw))
	mock.ExpectQuery("GetInspectionTaskRunState").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "concurrency", "timeout_seconds", "enabled", "project_id", "environment_id"}).AddRow(7, "test", 1, 60, true, 1, 2))
	mock.ExpectQuery("ListInspectionTaskBindings").WillReturnRows(sqlmock.NewRows([]string{"binding_id", "group_id", "group_name", "category", "application_id", "enabled", "params", "mount_type", "project_id", "environment_id", "business_system_id", "instance_mode", "service_id", "param_values", "shared_env"}).
		AddRow(70, 3, "redis", "application", 8, true, []byte(`[{"name":"PORT"}]`), "service", nil, nil, nil, "all", 9, next, []byte(`[{"name":"AUTH","credential":true}]`)))
	mock.ExpectQuery("ListInspectionCredentialReviewChecks").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "config"}).AddRow(3, "ping", []byte(`{"environment":[{"name":"AUTH","shared":true}],"policy":"package baseline\nassertions contains a if { a := true }","input_commands":[{"key":"ping","exec":"redis-cli -p ${PORT} PING"}]}`)))
	mock.ExpectQuery("GetInspectionServiceBusinessChain").WillReturnRows(sqlmock.NewRows([]string{"service_id", "business_system_id", "business_system_name", "business_system_owner", "project_id", "project_name", "project_owner", "environment_id", "environment_name"}).AddRow(9, 5, "biz", "", 1, "p", "", 2, "test"))
	mock.ExpectQuery("ListMountServiceInstances").WillReturnRows(sqlmock.NewRows([]string{"deployment_id", "host_id", "host_id2", "host_name", "ip", "agent_online", "service_id", "application_id", "service_name", "instance_name", "app_home", "run_user", "work_directory", "version", "macro_values", "macro_definitions"}).AddRow(3, 10, 10, "host", "192.0.2.1", true, 9, 8, "redis", "r", "/", "redis", "/", "1", []byte(`{}`), []byte(`[]`)))
	mock.ExpectQuery("GetInspectionBindingCredentialGrant").WillReturnRows(sqlmock.NewRows([]string{"credential_grant"}).AddRow(raw))
	mock.ExpectQuery("ListInspectionApplicationPasswordOptions").WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(4, "app"))
	grant.Inputs[digest("7002")] = true
	mock.ExpectExec("SetInspectionBindingCredentialGrant").WithArgs([]byte(jsonBytes(grant)), int64(7), int64(70)).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := approveSavedLiterals(ctx, q, 7, old, next); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionCredentialReviewRequiresExactApplicationReferences(t *testing.T) {
	review := bindingCredentialReview{
		Slots:   []string{"APP_PASSWORD", "OTHER_PASSWORD"},
		Options: []db.ListInspectionApplicationPasswordOptionsRow{{ID: 15}},
	}
	for _, refs := range []map[string]int64{
		{"APP_PASSWORD": 15},
		{"APP_PASSWORD": 15, "OTHER_PASSWORD": 16},
		{"APP_PASSWORD": 15, "EXTRA_PASSWORD": 15},
	} {
		if review.acceptsReferences(refs) {
			t.Fatalf("invalid references accepted: %v", refs)
		}
	}
	if !review.acceptsReferences(map[string]int64{"APP_PASSWORD": 15, "OTHER_PASSWORD": 15}) {
		t.Fatal("two slots may explicitly reference the same option")
	}
}

func TestRecoveredInspectionDoesNotCompileCredentialCommands(t *testing.T) {
	check := runCheck{Name: "cluster", Config: map[string]any{
		"input_commands": []any{map[string]any{"key": "cluster", "exec": "cluster status", "credential_env": []any{"APP_PASSWORD"}}},
	}}
	binding := mountBinding{BindingID: 31, runGroup: runGroup{Checks: []runCheck{check}}}
	task := runTask{Bindings: []mountBinding{binding}}
	target := runTarget{CheckSets: []checkSet{{BindingID: binding.BindingID}}}
	commands, _, results := buildCheckPlan(task, target, 1, nil)
	if len(commands) != 0 || len(results) != 1 || results[0].Status != "error" ||
		results[0].Message != credentialExecutionUnavailable {
		t.Fatalf("credential check was not blocked: %v, %v", commands, results)
	}
}

func TestInspectionCredentialCheckDoesNotBlockOtherChecks(t *testing.T) {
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
			AddRow(31, 6, "group", "general", nil, true, []byte(`[]`), "environment", 11, 12, nil, nil, nil, []byte(`{}`), []byte(`[{"name":"REDISCLI_AUTH","credential":true}]`)))
	mock.ExpectQuery("ListEnabledInspectionChecksForRun").WithArgs(int64(6)).
		WillReturnRows(sqlmock.NewRows([]string{"name", "config", "severity", "order"}).
			AddRow("cluster", []byte(`{"environment":[{"name":"REDISCLI_AUTH","shared":true}],"input_commands":[{"key":"cluster","exec":"redis-cli CLUSTER INFO"}]}`), "critical", 1).
			AddRow("disk", []byte(`{"input_commands":[{"key":"disk","exec":"df -P"}]}`), "critical", 2))
	mock.ExpectQuery("ListMountProjectEnvironmentHosts").WithArgs(int64(11), int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name", "ip", "agent_online"}).
			AddRow(51, "host-51", "192.0.2.10", true))
	mock.ExpectCommit()

	task, targets, message, err := (&Handler{db: database}).prepareRunTask(context.Background(), 5, true)
	if err != nil || message != "" || len(targets) != 1 {
		t.Fatalf("credential check prevented task preparation: targets=%v message=%q error=%v", targets, message, err)
	}
	plan, sent, results := buildCheckPlan(task, targets[0], 77, nil)
	if len(plan) != 1 || len(sent) != 1 || sent[0].Name != "disk" || plan[0]["name"] != "disk" {
		t.Fatalf("expected only the disk check in the agent plan: %v", plan)
	}
	if len(results) != 1 || results[0].Name != "cluster" || results[0].Status != "error" ||
		results[0].Message != credentialExecutionUnavailable || inspectionTargetPassed(results) {
		t.Fatalf("unexecuted check must show as an error: %v", results)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
