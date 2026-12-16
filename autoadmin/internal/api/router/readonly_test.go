package router

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
)

// Collect every registered read permission, so adding another :view/:list grant cannot
// silently exempt a new mutation from the non-admin readonly regression.
func registeredReadPermissions(t *testing.T) []string {
	t.Helper()
	source, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "router.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	permissions := []string{}
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(value, ":view") || strings.HasSuffix(value, ":list") {
			permissions = append(permissions, value)
		}
		return true
	})
	return permissions
}

func TestReadonlyCannotMutateAnyBusinessRoute(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	tokens := identity.NewTokenManager("readonly-test", time.Hour)
	engine, err := New(database, tokens, []string{"*"}, nil, "", "readonly-test")
	if err != nil {
		t.Fatal(err)
	}
	rawToken, err := tokens.Issue(7, "view", registeredReadPermissions(t))
	if err != nil {
		t.Fatal(err)
	}

	// Exceptions are deliberately exact routes, never prefixes. Adding another
	// self-service or validation endpoint requires reviewing its actual side effects.
	exceptions := map[string]string{
		"POST /sys/login":                                             "public login",
		"POST /user/changeAvatar":                                     "current user's avatar",
		"POST /sys/usercenter/updateUserInfo/":                        "current user's profile",
		"POST /sys/usercenter/updateUserPassword/":                    "current user's password with old-password verification",
		"POST /sys/usercenter/updateAlertMediaBindings/":              "current user's notification bindings",
		"PATCH /sys/usercenter/alertMediaBindings/:id/":               "current user's notification binding status",
		"POST /sys/automation/playbooks/validate/":                    "content validation, not remote execution",
		"POST /monitor/elasticsearch-clusters/:id/pipeline-simulate/": "pipeline simulation without publishing",
		"POST /monitor/media/template-preview/":                       "pure template rendering without saving or sending",
		"POST /monitor/vmalert/api/v2/alerts":                         "separate machine authentication",
	}
	parameters := regexp.MustCompile(`[:*][^/]+`)
	checked := 0
	for _, route := range engine.Routes() {
		isTerminal := strings.HasSuffix(route.Path, "/webssh/")
		if !isTerminal && route.Method != http.MethodPost && route.Method != http.MethodPut &&
			route.Method != http.MethodPatch && route.Method != http.MethodDelete {
			continue
		}
		if _, excepted := exceptions[route.Method+" "+route.Path]; excepted {
			continue
		}
		checked++
		t.Run(route.Method+" "+route.Path, func(t *testing.T) {
			if route.Method != http.MethodGet {
				mock.ExpectExec("INSERT INTO audit_operation_log").WillReturnResult(sqlmock.NewResult(1, 1))
			}
			path := parameters.ReplaceAllString(route.Path, "1")
			request := httptest.NewRequest(route.Method, path, strings.NewReader("{}"))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", rawToken)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			var envelope response.Envelope
			if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("expected permission response, got HTTP %d: %s", recorder.Code, recorder.Body.String())
			}
			if recorder.Code != http.StatusOK || envelope.Code != 403 {
				t.Fatalf("readonly reached business handler: HTTP %d code %d body %s", recorder.Code, envelope.Code, recorder.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
	if checked < 100 {
		t.Fatalf("unexpectedly narrow mutation coverage: %d routes", checked)
	}
	t.Logf("verified readonly denial on %d mutation/terminal routes", checked)
}

func TestActionPermissionsReachHandlersWithoutAdmin(t *testing.T) {
	tests := []struct {
		method, path string
		permissions  []string
	}{
		{http.MethodGet, "/assets/hosts/invalid/refresh-info/", []string{"assets:hosts:view"}},
		{http.MethodGet, "/assets/hosts/refresh-info/", []string{"assets:hosts:view"}},
		{http.MethodGet, "/assets/hosts/delete-references/", []string{"assets:hosts:delete"}},
		{http.MethodGet, "/assets/hosts/retirements/", []string{"assets:hosts:delete"}},
		{http.MethodPost, "/assets/hosts/batch-delete/", []string{"assets:hosts:delete"}},
		{http.MethodGet, "/assets/application-services/invalid/refresh-runtime-status/", []string{"assets:applications:update"}},
		{http.MethodGet, "/assets/application-deployments/refresh-runtime-status/", []string{"assets:applications:update"}},
		{http.MethodGet, "/assets/application-deployments/runtime-status/", []string{"assets:applications:view"}},
		{http.MethodGet, "/assets/hosts/invalid/webssh/", []string{"assets:hosts:execute"}},
		{http.MethodGet, "/ws/assets/hosts/invalid/webssh/", []string{"assets:hosts:execute"}},
		{http.MethodPatch, "/sys/scheduler/tasks/invalid/", []string{"system:scheduler:update"}},
		{http.MethodPost, "/sys/scheduler/tasks/invalid/run_now/", []string{"system:scheduler:execute"}},
		{http.MethodPatch, "/sys/configs/invalid/", []string{"sys:config:update"}},
		{http.MethodPost, "/sys/configs/invalid/reset-default/", []string{"sys:config:update"}},
		{http.MethodPost, "/monitor/packages/", []string{"monitor:view", "monitor:create"}},
		{http.MethodGet, "/monitor/maintenance-windows/", []string{"monitor:view", "monitor:maintenance:view"}},
		{http.MethodGet, "/monitor/maintenance-windows/detail/", []string{"monitor:view", "monitor:maintenance:view"}},
		{http.MethodGet, "/monitor/maintenance-windows/preview/", []string{"monitor:view", "monitor:maintenance:view"}},
		{http.MethodPost, "/monitor/maintenance-windows/create/", []string{"monitor:view", "monitor:maintenance:view", "monitor:maintenance:create"}},
		{http.MethodPost, "/monitor/maintenance-windows/update/", []string{"monitor:view", "monitor:maintenance:view", "monitor:maintenance:update"}},
		{http.MethodPost, "/monitor/maintenance-windows/cancel/", []string{"monitor:view", "monitor:maintenance:view", "monitor:maintenance:cancel"}},
		{http.MethodPost, "/monitor/maintenance-windows/end/", []string{"monitor:view", "monitor:maintenance:view", "monitor:maintenance:end"}},
		{http.MethodPost, "/monitor/maintenance-windows/batch-delete/", []string{"monitor:view", "monitor:maintenance:view", "monitor:maintenance:delete"}},
		{http.MethodPatch, "/monitor/targets/1/", []string{"monitor:view", "monitor:update"}},
		{http.MethodPost, "/monitor/packages/batch-delete/", []string{"monitor:view", "monitor:delete"}},
		{http.MethodPost, "/monitor/targets/batch-create/", []string{"monitor:view", "monitor:create", "monitor:execute"}},
		{http.MethodPost, "/monitor/targets/batch-delete/", []string{"monitor:view", "monitor:delete", "monitor:execute"}},
		{http.MethodPost, "/monitor/targets/batch-uninstall/", []string{"monitor:view", "monitor:update", "monitor:execute"}},
		{http.MethodPost, "/monitor/alert-rules/", []string{"monitor:view", "monitor:create"}},
		{http.MethodPost, "/monitor/alert-rule-groups/", []string{"monitor:view", "monitor:create"}},
		{http.MethodPatch, "/monitor/alert-rule-groups/test/", []string{"monitor:view", "monitor:update"}},
		{http.MethodPost, "/monitor/alert-rule-groups/batch-delete/", []string{"monitor:view", "monitor:delete"}},
		{http.MethodPatch, "/monitor/alert-rules/invalid/", []string{"monitor:view", "monitor:update"}},
		{http.MethodPatch, "/monitor/alert-rules/test/enabled/", []string{"monitor:view", "monitor:update"}},
		{http.MethodPost, "/monitor/alert-rules/validate/", []string{"monitor:view", "monitor:create"}},
		{http.MethodPost, "/monitor/alert-rules/test/validate/", []string{"monitor:view", "monitor:update"}},
		{http.MethodPost, "/monitor/alert-rules/batch-delete/", []string{"monitor:view", "monitor:delete"}},
		{http.MethodPost, "/monitor/alert-rules/publish/", []string{"monitor:view", "monitor:update", "monitor:execute"}},
		{http.MethodPost, "/monitor/vmalert/activate/", []string{"monitor:view", "monitor:update", "monitor:execute"}},
		{http.MethodPost, "/monitor/log-targets/batch-create/", []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:create", "monitor:log_collect:execute"}},
		{http.MethodPost, "/monitor/log-targets/batch-delete/", []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:delete", "monitor:log_collect:execute"}},
		{http.MethodPost, "/monitor/log-targets/batch-jobs/", []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:execute"}},
		{http.MethodGet, "/monitor/log-targets/invalid/main-config-diff/", []string{"monitor:view", "monitor:log_collect:view"}},
		{http.MethodPost, "/monitor/log-targets/invalid/apply-main-config/", []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:execute"}},
		{http.MethodPost, "/monitor/log-datastreams/cleanup/", []string{"monitor:view", "monitor:logs:delete"}},
		{http.MethodGet, "/sys/inspection/tasks/invalid/bindings/invalid/credentials/", []string{"inspection:view", "inspection:tasks:update", "inspection:credentials:authorize"}},
		{http.MethodPost, "/sys/inspection/tasks/invalid/bindings/invalid/credentials/", []string{"inspection:view", "inspection:tasks:update", "inspection:credentials:authorize"}},
	}

	for _, test := range tests {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			database, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			tokens := identity.NewTokenManager("action-test", time.Hour)
			engine, _, _, err := NewWithGateway(database, tokens, []string{"*"}, nil, "", "action-test", agent.NewGateway(nil, nil), LogBatchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for index := -1; index < len(test.permissions); index++ {
				permissions := append([]string(nil), test.permissions...)
				wantCode := 400
				wantStatus := http.StatusOK
				if strings.HasSuffix(test.path, "/webssh/") {
					wantStatus = http.StatusBadRequest
				}
				if index == -1 && test.path == "/monitor/maintenance-windows/" {
					mock.ExpectQuery("CountMaintenanceWindows").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
					mock.ExpectQuery("ListMaintenanceWindows").WillReturnRows(sqlmock.NewRows([]string{"id"}))
					wantCode = 200
				}
				if index >= 0 {
					permissions = append(permissions[:index], permissions[index+1:]...)
					wantCode = 403
					wantStatus = http.StatusOK
				}
				rawToken, err := tokens.Issue(7, "operator", permissions)
				if err != nil {
					t.Fatal(err)
				}
				if index == -1 && test.path == "/monitor/alert-rules/publish/" {
					mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).
						AddRow([]byte(`{"groups":[{"id":"g","name":"infra","interval_seconds":30}],"rules":[{"group":"infra","enabled":true}]}`)))
				}
				if test.method != http.MethodGet {
					mock.ExpectExec("INSERT INTO audit_operation_log").WillReturnResult(sqlmock.NewResult(1, 1))
				}
				// Malformed IDs/empty bodies safely prove that a complete permission
				// set passes authorization into validation, without doing real writes.
				request := httptest.NewRequest(test.method, test.path, nil)
				request.Header.Set("Authorization", rawToken)
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)
				var envelope response.Envelope
				if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
					t.Fatalf("decode: %v, body %s", err, recorder.Body.String())
				}
				if recorder.Code != wantStatus || envelope.Code != wantCode {
					t.Fatalf("permissions %v: HTTP %d code %d, want code %d; %s", permissions, recorder.Code, envelope.Code, wantCode, recorder.Body.String())
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestHostStatisticsRequiresHostViewPermission(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	tokens := identity.NewTokenManager("host-statistics-permission", time.Hour)
	engine, err := New(database, tokens, []string{"*"}, nil, "", "host-statistics-permission")
	if err != nil {
		t.Fatal(err)
	}
	rawToken, err := tokens.Issue(7, "operator", nil)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/assets/hosts/statistics/", nil)
	request.Header.Set("Authorization", rawToken)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	var envelope response.Envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode: %v, body %s", err, recorder.Body.String())
	}
	if recorder.Code != http.StatusOK || envelope.Code != 403 {
		t.Fatalf("without host view permission: HTTP %d code %d, want code 403", recorder.Code, envelope.Code)
	}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) AS total_hosts").
		WillReturnRows(sqlmock.NewRows([]string{"total_hosts", "recognized_os_hosts"}).AddRow(0, 0))
	mock.ExpectQuery("(?s)SELECT 'os' AS dimension.*UNION ALL.*SELECT 'agent' AS dimension").
		WillReturnRows(sqlmock.NewRows([]string{"dimension", "category", "version", "host_count"}))
	mock.ExpectQuery("ListHostStatisticsStatus").
		WillReturnRows(sqlmock.NewRows([]string{"instance_name", "agent_online_time", "collect_status", "collect_time",
			"group_id", "group_name", "environment_id", "environment_name"}))
	rawToken, err = tokens.Issue(7, "operator", []string{"assets:hosts:view"})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/assets/hosts/statistics/?group_id=3&environment=9", nil)
	request.Header.Set("Authorization", rawToken)
	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode: %v, body %s", err, recorder.Body.String())
	}
	if recorder.Code != http.StatusOK || envelope.Code != 200 {
		t.Fatalf("with host view permission: HTTP %d code %d, want code 200", recorder.Code, envelope.Code)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok || data["total_hosts"] != float64(0) {
		t.Fatalf("unexpected host statistics payload: %#v", envelope.Data)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestConfigReadRequiresReadPermission(t *testing.T) {
	for _, path := range []string{"/sys/configs/1/", "/sys/configs/by-key/sys.example.value/"} {
		for _, allowed := range []bool{false, true} {
			t.Run(path+"/allowed="+strconv.FormatBool(allowed), func(t *testing.T) {
				database, mock, err := sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				defer database.Close()
				tokens := identity.NewTokenManager("config-read-test", time.Hour)
				engine, err := New(database, tokens, []string{"*"}, nil, "", "config-read-test")
				if err != nil {
					t.Fatal(err)
				}
				permissions := []string{}
				wantCode := 403
				if allowed {
					permissions = append(permissions, "sys:config:list")
					wantCode = 200
					mock.ExpectQuery("FROM sys_config").WithArgs(sqlmock.AnyArg()).
						WillReturnRows(sqlmock.NewRows([]string{
							"id", "create_time", "update_time", "remark", "key", "value",
							"value_type", "name", "description", "is_readonly", "default_value",
						}).AddRow(1, time.Now().UTC(), time.Now().UTC(), nil, "sys.example.value", "true", "bool", "test", nil, false, "true"))
				}
				rawToken, err := tokens.Issue(7, "view", permissions)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("Authorization", rawToken)
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)
				var envelope response.Envelope
				if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				if recorder.Code != http.StatusOK || envelope.Code != wantCode {
					t.Fatalf("code %d, want %d: %s", envelope.Code, wantCode, recorder.Body.String())
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
