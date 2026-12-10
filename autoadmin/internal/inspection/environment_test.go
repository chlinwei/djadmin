package inspection

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"autoadmin/internal/identity"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestGroupEditorCannotRemoveCredentialDeclarationWithoutAuthorization(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM inspection_group WHERE id = .* FOR UPDATE`).WithArgs(int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"name", "description", "enabled", "category", "application_id", "params", "shared_env"}).
			AddRow("Redis", "", true, "general", nil, []byte(`[]`), []byte(`[{"name":"AUTH","credential":true}]`)))
	mock.ExpectRollback()

	result := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(result)
	ctx.Params = gin.Params{{Key: "id", Value: "2"}}
	ctx.Request = httptest.NewRequest(http.MethodPatch, "/sys/inspection/groups/2/", strings.NewReader(`{"shared_env":[]}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set(identity.ClaimsContextKey, &identity.Claims{Username: "operator", Perms: []string{"inspection:groups:update"}})
	(&Handler{db: database}).SaveGroup(ctx)
	if !strings.Contains(result.Body.String(), "无权限访问") {
		t.Fatalf("expected permission denial, got %s", result.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckEnvironmentOnlyReachesCommandsInThatCheck(t *testing.T) {
	shared, err := decodeSharedEnvironment(json.RawMessage(`[
		{"name":"AUTH","credential":true},{"name":"LANG","value":"C"},{"name":"UNUSED","credential":true}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(`{
		"environment":[{"name":"AUTH","shared":true},{"name":"LANG","shared":true},{"name":"EMPTY","value":""}],
		"input_commands":[{"key":"a","exec":"a"},{"key":"b","exec":"b"}],
		"input_files":[{"key":"c","path":"/tmp/c"}]
	}`), &config); err != nil {
		t.Fatal(err)
	}
	rendered, err := renderCheckEnvironment(config, shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range rendered["input_commands"].([]any) {
		cmd := raw.(map[string]any)
		if !reflect.DeepEqual(cmd["env"], map[string]any{"LANG": "C", "EMPTY": ""}) ||
			!reflect.DeepEqual(cmd["credential_env"], []any{"AUTH"}) {
			t.Fatalf("unexpected command environment: %v", cmd)
		}
	}
	if _, found := rendered["environment"]; found || hasCredentialInput(config) {
		t.Fatal("storage config was mutated or check-level definitions were sent to the Agent")
	}
	other := map[string]any{"input_commands": []any{map[string]any{"exec": "other"}}}
	unrelated, err := renderCheckEnvironment(other, shared)
	if err != nil || hasCredentialInput(unrelated) || !reflect.DeepEqual(unrelated, other) {
		t.Fatalf("unrelated check inherited variables: %v, %v", unrelated, err)
	}
	if !reflect.DeepEqual(rendered["input_files"], config["input_files"]) {
		t.Fatal("file input was modified")
	}
}

func TestInvalidCheckEnvironmentIsRejected(t *testing.T) {
	for _, tc := range []struct{ configuration, want string }{
		{`{"environment":[{"name":"MISSING","shared":true}],"input_commands":[{"exec":"a"}]}`, "不存在"},
		{`{"environment":[{"name":"PORT","shared":true,"value":"7001"}],"input_commands":[{"exec":"a"}]}`, "无效"},
		{`{"environment":[{"name":"PORT","credential":true}],"input_commands":[{"exec":"a"}]}`, "只能填写"},
		{`{"environment":[{"name":"PORT","value":"7001"},{"name":"PORT","value":"7002"}],"input_commands":[{"exec":"a"}]}`, "重复"},
		{`{"environment":[{"name":"PORT","value":"7001"}],"input_files":[{"path":"/tmp/a"}]}`, "必须含采集命令"},
		{`{"input_commands":[{"exec":"a","credential_env":["AUTH"]}]}`, "不能配置在采集条目"},
	} {
		var config map[string]any
		if err := json.Unmarshal([]byte(tc.configuration), &config); err != nil {
			t.Fatal(err)
		}
		if _, err := renderCheckEnvironment(config, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("invalid config %s: got %v, expected %q", tc.configuration, err, tc.want)
		}
	}
}
