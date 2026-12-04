package linuxaudit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/identity"
	"autoadmin/internal/shared/apperror"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

const testKey = "dj0123456789abcdef01234567"

var ruleColumns = []string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier", "rule_type", "rule_config"}

func TestRuleDetailVersionKeysRequireHostAndEventView(t *testing.T) {
	const oldKey = "dj111111111111111111111111"
	for _, tt := range []struct {
		name        string
		host, event bool
	}{
		{"both", true, true},
		{"host only", true, false},
		{"event only", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
				AddRow(5, false, 2, testKey, "passwd", "/etc/passwd", "wa", "", "file", "{}"))
			claims := &identity.Claims{Username: "reader", Perms: []string{"security:linux-audit:view"}}
			if tt.host {
				claims.Perms = append(claims.Perms, "assets:hosts:view")
				mock.ExpectQuery("ListLinuxAuditTasks").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{
					"host_id", "host_name", "audit_key", "action", "status", "error_message", "started_at", "finished_at",
				}))
			}
			if tt.event {
				claims.Perms = append(claims.Perms, "security:linux-audit:events")
			}
			var want []string
			if tt.host && tt.event {
				want = []string{oldKey, testKey}
				mock.ExpectQuery("ListLinuxAuditRuleVersionKeys").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"audit_key"}).AddRow(oldKey).AddRow(testKey))
				mock.ExpectQuery("ListLinuxAuditAssignedHosts").WillReturnRows(sqlmock.NewRows([]string{
					"rule_id", "host_id", "instance_name", "ip", "archive_sync_status",
				}).AddRow(5, 7, "node-07", "10.0.0.7", "configured"))
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Params = gin.Params{{Key: "id", Value: "5"}}
			c.Set(identity.ClaimsContextKey, claims)
			c.Request = httptest.NewRequest(http.MethodGet, "/rules/5/?include=assigned_hosts", nil)
			NewHandler(pool, nil).Get(c)
			var result struct {
				Code int
				Data struct {
					VersionKeys   []string       `json:"version_keys"`
					AssignedHosts []assignedHost `json:"assigned_hosts"`
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != 200 || !slices.Equal(result.Data.VersionKeys, want) {
				t.Fatalf("unexpected rule detail: %s", rec.Body.String())
			}
			hosts := result.Data.AssignedHosts
			if (tt.host && tt.event && (len(hosts) != 1 || hosts[0].ID != 7)) ||
				(!(tt.host && tt.event) && hosts != nil) {
				t.Fatalf("unexpected binding access: %s", rec.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRuleArchiveTierChangesDoNotCreateAuditKeyVersion(t *testing.T) {
	for _, tt := range []struct {
		name, tier string
		archived   bool
		code       int
	}{
		{"change", "7d", false, 200},
		{"clear", "", false, 200},
		{"historical rule is read only", "7d", true, 409},
		{"disabled tier", "disabled", false, 400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
				AddRow(5, tt.archived, 3, testKey, "passwd", "/etc/passwd", "wa", "30d", "file", "{}"))
			if tt.code == 200 {
				if tt.tier != "" {
					mock.ExpectQuery("GetEnabledLinuxAuditArchiveTier").WithArgs(tt.tier).WillReturnRows(sqlmock.NewRows([]string{"code"}).AddRow(tt.tier))
				}
				mock.ExpectExec("SetLinuxAuditRuleArchiveTier").WithArgs(tt.tier, 5).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				if tt.code == 400 {
					mock.ExpectQuery("GetEnabledLinuxAuditArchiveTier").WithArgs(tt.tier).WillReturnRows(sqlmock.NewRows([]string{"code"}))
				}
				mock.ExpectRollback()
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Params = gin.Params{{Key: "id", Value: "5"}}
			c.Request = httptest.NewRequest(http.MethodPut, "/rules/5/archive-tier/", strings.NewReader(`{"archive_tier":"`+tt.tier+`"}`))
			NewHandler(pool, nil).UpdateArchiveTier(c)
			var result struct {
				Code int
				Data ruleView
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != tt.code ||
				tt.code == 200 && (result.Data.ArchiveTier != tt.tier || result.Data.AuditKey != testKey ||
					result.Data.Version != 3 || result.Data.Path != "/etc/passwd") {
				t.Fatalf("unexpected save response: %s", rec.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRuleListCurrentAssignmentsRequireHostView(t *testing.T) {
	for _, allow := range []bool{false, true} {
		pool, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectQuery("ListLinuxAuditRules").WillReturnRows(sqlmock.NewRows(ruleColumns).
			AddRow(5, false, 1, testKey, "first", "/etc/passwd", "wa", "", "file", "{}").
			AddRow(2, false, 1, testKey, "second", "/etc/group", "w", "", "file", "{}"))
		mock.ExpectQuery("CountLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		claims := &identity.Claims{Username: "reader", Perms: []string{"security:linux-audit:view"}}
		if allow {
			claims.Perms = append(claims.Perms, "assets:hosts:view")
			mock.ExpectQuery("ListLinuxAuditAssignedHosts").WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "ip", "archive_sync_status"}).
				AddRow(2, 8, "node-a", "10.0.0.8", "failed").AddRow(2, 9, "node-b", nil, ""))
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/rules/", nil)
		c.Set(identity.ClaimsContextKey, claims)
		NewHandler(pool, nil).List(c)
		var result struct {
			Data struct{ Results []ruleListItem }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || len(result.Data.Results) != 2 {
			t.Fatalf("unexpected list: %s", rec.Body.String())
		}
		a, b := result.Data.Results[0].AssignedHosts, result.Data.Results[1].AssignedHosts
		if allow && (a == nil || len(a) != 0 || len(b) != 2 || b[0].IP != "10.0.0.8" || b[0].ArchiveSyncStatus != "failed" ||
			b[1].Name != "node-b" || b[1].ArchiveSyncStatus != "") ||
			!allow && (a != nil || b != nil) {
			t.Fatalf("host view=%t: %s", allow, rec.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		pool.Close()
	}
}

type testGateway func(*pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error)

func (testGateway) IsOnline(instance string) bool { return instance == "host-alpha" }
func (execute testGateway) Execute(_ context.Context, _ string, request *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
	return execute(request)
}

func TestSearchFilterNormalizesTimezoneAndBoundsRange(t *testing.T) {
	filter, err := searchFilter(testKey, "2026-11-27T00:00:00.500+08:00", "2026-11-28T00:00:00+08:00")
	if err != nil || filter.From != "2026-11-26T16:00:00.5Z" || filter.To != "2026-11-27T16:00:00Z" {
		t.Fatalf("unexpected filter %+v: %v", filter, err)
	}
	for _, invalid := range []struct{ key, to string }{
		{"--input", "2026-11-27T01:00:00Z"},
		{testKey, "2026-11-28T00:00:01Z"},
		{testKey, "2026-11-27T00:00:00Z"},
	} {
		if _, err := searchFilter(invalid.key, "2026-11-27T00:00:00Z", invalid.to); err == nil {
			t.Fatalf("accepted invalid search %+v", invalid)
		}
	}
}

func TestEventsOnlyAskAgentForMatchingHostHistory(t *testing.T) {
	for _, tt := range []struct {
		name        string
		ruleType    string
		receipt     string
		wantHTTP    int
		wantPayload string
		wantCall    bool
	}{
		{"unassigned key", "", "", 200, `"code":404`, false},
		{"unknown rule type has no query path", "unknown", "", 200, `"code":409`, false},
		{"command refuses legacy raw receipt", "command", `{"linux_audit":{"version":1,"output":"secret-argument"}}`, 502, `"data":null`, true},
		{"command returns only typed fields", "command", `{"linux_audit":{"version":1,"command_events":[{"id":"1795737600.001:7","time":"2026-11-27T00:00:00.001Z","auid":1001,"euid":0,"pid":23,"syscall":"execve","success":true,"args":["secret-argument"]}]}}`, 200, `"euid":0`, true},
		{"empty command result", "command", `{"linux_audit":{"version":1,"command_events":[]}}`, 200, `"events":[]`, true},
		{"no matching events", "file", `{"linux_audit":{"version":1,"output":""}}`, 200, `"output":""`, true},
		{"truncated raw result retains rows", "file", `{"linux_audit":{"version":1,"truncated":true,"output":"type=SYSCALL msg=audit(1795737600.000:7): arch=c000003e syscall=257 items=1 success=yes"}}`, 200, `"truncated":true`, true},
		{"truncated command result", "command", `{"linux_audit":{"version":1,"truncated":true,"command_events":[{"id":"1795737600.001:7","time":"2026-11-27T00:00:00.001Z","syscall":"execve"}]}}`, 200, `"truncated":true`, true},
		{"missing output", "file", `{"linux_audit":{"version":1}}`, 502, `"data":null`, true},
		{"directory events", "directory", `{"linux_audit":{"version":1,"output":"type=SYSCALL msg=audit(1795737600.000:7): arch=c000003e syscall=83 items=1 success=yes\ntype=PATH msg=audit(1795737600.000:7): item=0 name=\"/etc/test\" nametype=CREATE"}}`, 200, `"directory":{"action":"create"`, true},
		{"account configuration events", "permission", `{"linux_audit":{"version":1,"output":"type=SYSCALL msg=audit(1795737600.000:7): arch=c000003e syscall=257 items=1 success=no\ntype=PATH msg=audit(1795737600.000:7): item=0 name=\"/etc/passwd\" nametype=NORMAL"}}`, 200, `"permission":{"preset":"account_config"}`, true},
		{"ownership events", "permission", `{"linux_audit":{"version":1,"output":"type=SYSCALL msg=audit(1795737600.000:7): arch=c00000b7 syscall=54 success=no"}}`, 200, `"permission":{"preset":"file_ownership","change":"owner"}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			scope := mock.ExpectQuery("GetLinuxAuditEventRuleType").WithArgs(testKey, 2, "host-alpha")
			if tt.ruleType == "" {
				scope.WillReturnError(sql.ErrNoRows)
			} else {
				config := "{}"
				if tt.name == "account configuration events" {
					config = `{"preset":"account_config","targets":["/etc/passwd"]}`
				} else if tt.name == "ownership events" {
					config = `{"preset":"file_ownership","path":"/etc/ssh","changes":"both"}`
				} else if tt.ruleType == "command" {
					config = `{"preset":"privileged_exec"}`
				} else if tt.ruleType == "directory" {
					config = `{"path":"/etc/ssh","permissions":"wa"}`
				}
				scope.WillReturnRows(sqlmock.NewRows([]string{"rule_type", "rule_config", "permissions"}).AddRow(tt.ruleType, config, ""))
			}
			called := false
			handler := NewHandler(pool, testGateway(func(request *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				called = true
				var filter eventFilter
				err := json.Unmarshal([]byte(request.ParamsJson), &filter)
				wantType := ""
				if tt.ruleType == "command" {
					wantType = "command"
				}
				if err != nil || request.Action != "linux_audit_search" || request.JobId == "" || filter.Key != testKey ||
					filter.From != "2026-11-27T00:00:00Z" || filter.To != "2026-11-27T01:00:00Z" || filter.RuleType != wantType {
					t.Fatalf("unexpected search request: %+v, %v", request, err)
				}
				return &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: tt.receipt}, nil
			}))
			engine := gin.New()
			engine.GET("/hosts/:hostId/events/", func(c *gin.Context) {
				c.Set(identity.ClaimsContextKey, &identity.Claims{UserID: 7, Username: "operator"})
				handler.Events(c)
			})
			req := httptest.NewRequest(http.MethodGet, "/hosts/2/events/?key="+testKey+"&from=2026-11-27T00:00:00Z&to=2026-11-27T01:00:00Z", nil)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if called != tt.wantCall || rec.Code != tt.wantHTTP || !strings.Contains(rec.Body.String(), tt.wantPayload) ||
				strings.Contains(rec.Body.String(), "secret-argument") {
				t.Fatalf("agent called %t, HTTP %d: %s", called, rec.Code, rec.Body.String())
			}
			if strings.Contains(tt.receipt, `"truncated":true`) && !strings.Contains(rec.Body.String(), `"events":[{`) {
				t.Fatalf("truncated result lost its events: %s", rec.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRevokeReleasesAssignmentOnlyAfterAgentVerification(t *testing.T) {
	for _, tt := range []struct {
		name        string
		response    *pb.AutomationExecuteResponse
		gatewayErr  error
		finalStatus string
	}{
		{"verified", &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: `{"linux_audit":{"version":1,"applied":false,"archive_cleaned":true}}`}, nil, "revoked"},
		{"missing cleanup receipt", &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: `{"linux_audit":{"version":1,"applied":false}}`}, nil, "unknown"},
		{"cleanup failed", &pb.AutomationExecuteResponse{Status: "failed", ErrorMessage: "local audit archive cleanup was not confirmed"}, nil, "failed"},
		{"no receipt", &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: `{"linux_audit":{"version":1}}`}, nil, "unknown"},
		{"disconnected", nil, errors.New("agent disconnected"), "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
				AddRow(5, false, 1, testKey, "passwd", "/etc/passwd", "wa", "", "file", "{}"))
			mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(mockTask(10, "applied"))
			mock.ExpectQuery("GetLinuxAuditAssignment").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "archive_sync_status"}).AddRow(5, 2, "host-alpha", ""))
			oldKey := "dj111111111111111111111111"
			mock.ExpectQuery("ListLinuxAuditRuleVersionKeys").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"audit_key"}).AddRow(oldKey).AddRow(testKey))
			expectTaskInsert(mock, "revoke")
			mock.ExpectCommit()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(mockTask(11, "running"))
			if tt.finalStatus == "revoked" {
				mock.ExpectExec("DeleteLinuxAuditAssignment").WithArgs(5, 2).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectExec("FinishLinuxAuditTask").WithArgs(tt.finalStatus, sqlmock.AnyArg(), sqlmock.AnyArg(), 11).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			h := NewHandler(pool, testGateway(func(request *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				var watch watchRequest
				err := json.Unmarshal([]byte(request.ParamsJson), &watch)
				if err != nil || request.Action != "linux_audit_revoke" || watch.Key != testKey || watch.Path != "/etc/passwd" || watch.ExpiresAt == "" ||
					!slices.Equal(watch.ArchiveKeys, []string{oldKey, testKey}) {
					t.Fatalf("unscoped request: %+v, %v", request, err)
				}
				return tt.response, tt.gatewayErr
			}))
			status, err := h.deploy(context.Background(), 5, 2, 1, "operator", "revoke", "")
			if status != tt.finalStatus || (err == nil) != (tt.finalStatus == "revoked") {
				t.Fatalf("status %q, err %v", status, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInitialApplyRecordsVerifiedRunMode(t *testing.T) {
	for _, tt := range []struct {
		name, agentStatus, data, status, message string
	}{
		{"persistent", "success", `{"linux_audit":{"version":1,"applied":true,"runtime_only":false}}`, "applied", ""},
		{"runtime only", "success", `{"linux_audit":{"version":1,"applied":true,"runtime_only":true}}`, "applied_runtime", ""},
		{"mode unverified", "success", `{"linux_audit":{"version":1,"applied":true}}`, "unknown", "Agent 未确认规则的预期状态"},
		{"preflight rejected", "failed", `{"linux_audit":{"version":1,"no_change":true}}`, "failed", "immutable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testInitialApply(t, tt.agentStatus, tt.data, tt.status, tt.message)
		})
	}
}

func TestUnsupportedAgentBlocksDirectoryApplyBeforeRecordingAssignment(t *testing.T) {
	for _, tt := range []struct{ name, probe string }{
		{"old Agent", `{"linux_audit":{"version":1}}`},
		{"unsupported", `{"linux_audit":{"version":1,"directory_supported":false}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			calls := 0
			h := NewHandler(pool, testGateway(func(r *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				calls++
				if r.Action != "linux_audit_inspect" || r.ParamsJson != "{}" {
					t.Fatalf("unexpected probe or mutation: %+v", r)
				}
				return &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: tt.probe}, nil
			}))
			_, err = h.deploy(context.Background(), 5, 2, 1, "operator", "apply", directoryRuleType)
			if app, ok := apperror.As(err); !ok || app.Code() != 409 || !strings.Contains(app.Message(), "目标 Agent 不支持目录审计") || calls != 1 {
				t.Fatalf("want unsupported Agent blocked after one read-only probe, calls=%d, error=%v", calls, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTypedAuditDispatchRecordsOnlyVerifiedState(t *testing.T) {
	for _, tt := range []struct {
		ruleType, action, receipt, status, message string
	}{
		{"directory", "apply", `{"linux_audit":{"version":1,"applied":true,"runtime_only":true}}`, "applied_runtime", ""},
		{"directory", "apply", `{"linux_audit":{"version":1,"applied":true,"runtime_only":false}}`, "unknown", "Agent 未确认规则的预期状态"},
		{"directory", "revoke", `{"linux_audit":{"version":1,"applied":false,"archive_cleaned":true}}`, "revoked", ""},
		{"command", "apply", `{"linux_audit":{"version":1,"applied":true,"runtime_only":true}}`, "applied_runtime", ""},
		{"command", "revoke", `{"linux_audit":{"version":1,"applied":false,"archive_cleaned":true}}`, "revoked", ""},
		{"permission", "apply", `{"linux_audit":{"version":1,"applied":true,"runtime_only":true}}`, "applied_runtime", ""},
		{"permission", "revoke", `{"linux_audit":{"version":1,"applied":false,"archive_cleaned":true}}`, "revoked", ""},
	} {
		t.Run(tt.ruleType+"/"+tt.status, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			config := `{"path":"/etc/ssh","permissions":"a"}`
			if tt.ruleType == "command" {
				config = `{"preset":"privileged_exec"}`
			} else if tt.ruleType == "permission" {
				config = `{"preset":"account_config","targets":["/etc/group","/etc/passwd"]}`
			}
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
				AddRow(5, false, 1, testKey, "typed rule", "", "", "", tt.ruleType, config))
			mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnError(sql.ErrNoRows)
			assignment := mock.ExpectQuery("GetLinuxAuditAssignment").WithArgs(5, 2)
			if tt.action == "apply" {
				assignment.WillReturnError(sql.ErrNoRows)
				mock.ExpectExec("CreateLinuxAuditAssignment").WithArgs(5, 2, "host-alpha").WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				assignment.WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "archive_sync_status"}).AddRow(5, 2, "host-alpha", ""))
				mock.ExpectQuery("ListLinuxAuditRuleVersionKeys").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"audit_key"}).AddRow(testKey))
			}
			expectTaskInsert(mock, tt.action)
			mock.ExpectCommit()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(mockTask(11, "running"))
			if tt.status == "revoked" {
				mock.ExpectExec("DeleteLinuxAuditAssignment").WithArgs(5, 2).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectExec("FinishLinuxAuditTask").WithArgs(tt.status, tt.message, sqlmock.AnyArg(), 11).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			calls := 0
			h := NewHandler(pool, testGateway(func(r *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				calls++
				if calls == 1 && r.Action == "linux_audit_inspect" {
					return &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: `{"linux_audit":{"version":1,"directory_supported":true,"command_supported":true,"account_audit_supported":true}}`}, nil
				}
				var watch watchRequest
				if err := json.Unmarshal([]byte(r.ParamsJson), &watch); err != nil || r.Action != "linux_audit_"+tt.action ||
					watch.Key != testKey || watch.RuleType != tt.ruleType ||
					tt.ruleType == "directory" && (watch.Path != "/etc/ssh" || watch.Permissions != "a" || watch.Preset != "") ||
					tt.ruleType == "command" && (watch.Path != "" || watch.Permissions != "" || watch.Preset != "privileged_exec") ||
					tt.ruleType == "permission" && (watch.RuleConfig == nil || watch.RuleConfig.Preset != "account_config" ||
						!slices.Equal(watch.RuleConfig.Targets, []string{"/etc/group", "/etc/passwd"}) || watch.Path != "" || watch.Permissions != "") ||
					watch.ExpiresAt == "" || slices.Contains(watch.ArchiveKeys, testKey) != (tt.action == "revoke") {
					t.Fatalf("unexpected typed audit dispatch: %+v, %v", r, err)
				}
				return &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: tt.receipt}, nil
			}))
			status, err := h.deploy(context.Background(), 5, 2, 1, "operator", tt.action, tt.ruleType)
			if status != tt.status || (err != nil) != (tt.message != "") || calls != 2 {
				t.Fatalf("status=%s calls=%d error=%v", status, calls, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOwnershipFileRequiresExplicitAgentCapability(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
	mock.ExpectBegin()
	mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
		AddRow(5, false, 1, testKey, "mode", "", "", "", "permission",
			`{"preset":"file_ownership","path":"/tmp/a.txt","changes":"mode","target_type":"file"}`))
	mock.ExpectRollback()
	h := NewHandler(pool, testGateway(func(r *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
		if r.Action != "linux_audit_inspect" {
			t.Fatalf("older Agent must not receive %q", r.Action)
		}
		return &pb.AutomationExecuteResponse{Status: "success",
			ResultDataJson: `{"linux_audit":{"version":1,"ownership_audit_supported":true}}`}, nil
	}))
	_, err = h.deploy(context.Background(), 5, 2, 1, "operator", "apply", "permission")
	if app, ok := apperror.As(err); !ok || app.Code() != 409 || !strings.Contains(app.Message(), "不支持单文件权限变更") {
		t.Fatalf("want explicit unsupported Agent error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func testInitialApply(t *testing.T, agentStatus, data, wantStatus, wantMessage string) {
	t.Helper()
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
	mock.ExpectBegin()
	mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
		AddRow(5, false, 1, testKey, "passwd", "/etc/passwd", "wa", "", "file", "{}"))
	mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("GetLinuxAuditAssignment").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "archive_sync_status"}))
	mock.ExpectExec("CreateLinuxAuditAssignment").WithArgs(5, 2, "host-alpha").WillReturnResult(sqlmock.NewResult(0, 1))
	expectTaskInsert(mock, "apply")
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(mockTask(11, "running"))
	if agentStatus == "failed" {
		mock.ExpectExec("DeleteLinuxAuditAssignment").WithArgs(5, 2).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec("FinishLinuxAuditTask").WithArgs(wantStatus, wantMessage, sqlmock.AnyArg(), 11).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	h := NewHandler(pool, testGateway(func(*pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
		return &pb.AutomationExecuteResponse{Status: agentStatus, ErrorMessage: wantMessage, ResultDataJson: data}, nil
	}))
	if status, err := h.deploy(context.Background(), 5, 2, 1, "operator", "apply", ""); status != wantStatus || (err != nil) != (wantMessage != "") {
		t.Fatalf("status %q, err %v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func mockHost() *sqlmock.Rows {
	now := time.Now().UTC()
	return sqlmock.NewRows([]string{"id", "create_time", "update_time", "remark", "status", "instance_id", "ip", "is_deleted_in_cloud",
		"cloud_account_id", "group_id", "instance_name", "collect_status", "collect_message", "collect_time", "agent_online",
		"agent_online_time", "webssh_default_username", "webssh_login_users", "environment_id", "group_name", "environment_name"}).
		AddRow(2, now, now, nil, "", nil, nil, false, nil, nil, "host-alpha", "", "", nil, true, nil, "root", "", nil, "", "")
}

func mockTask(id int64, status string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "rule_id", "version", "host_id", "host_name", "action", "status", "error_message", "actor", "started_at", "finished_at"}).
		AddRow(id, 5, 1, 2, "host-alpha", "revoke", status, "", "operator", time.Now().UTC(), nil)
}

func taskArgs(action string) []driver.Value {
	return []driver.Value{5, 1, 2, "host-alpha", action, "operator", sqlmock.AnyArg()}
}
