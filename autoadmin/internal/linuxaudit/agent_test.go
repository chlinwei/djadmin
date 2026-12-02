package linuxaudit

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/identity"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

const testKey = "dj0123456789abcdef01234567"

func TestRuleArchiveTierChangesDoNotCreateAuditKeyVersion(t *testing.T) {
	for _, tt := range []struct {
		name, tier string
		perms      []string
		code       int
	}{
		{"change", "7d", []string{"assets:hosts:view", "security:linux-audit:archive"}, 200},
		{"clear", "", []string{"assets:hosts:view", "security:linux-audit:archive"}, 200},
		{"missing archive permission", "7d", []string{"assets:hosts:view"}, 403},
		{"missing host permission", "7d", []string{"security:linux-audit:archive"}, 403},
		{"disabled tier", "disabled", []string{"assets:hosts:view", "security:linux-audit:archive"}, 400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}).
				AddRow(5, false, 1, testKey, "passwd", "/etc/passwd", "wa", "30d"))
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
			c.Set(identity.ClaimsContextKey, &identity.Claims{Username: "operator", Perms: tt.perms})
			c.Request = httptest.NewRequest(http.MethodPatch, "/rules/5/", strings.NewReader(
				`{"name":"passwd","path":"/etc/passwd","permissions":"wa","version":1,"archive_tier":"`+tt.tier+`"}`))
			NewHandler(pool, nil).Save(c)
			var result struct {
				Code int
				Data ruleView
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Code != tt.code ||
				tt.code == 200 && (result.Data.ArchiveTier != tt.tier || result.Data.AuditKey != testKey || result.Data.Version != 1) {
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
		mock.ExpectQuery("ListLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}).
			AddRow(5, false, 1, testKey, "first", "/etc/passwd", "wa", "").
			AddRow(2, false, 1, testKey, "second", "/etc/group", "w", ""))
		mock.ExpectQuery("CountLinuxAuditRules").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		claims := &identity.Claims{Username: "reader", Perms: []string{"security:linux-audit:view"}}
		if allow {
			claims.Perms = append(claims.Perms, "assets:hosts:view")
			mock.ExpectQuery("ListLinuxAuditAssignedHosts").WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name", "ip"}).
				AddRow(2, 8, "node-a", "10.0.0.8").AddRow(2, 9, "node-b", nil))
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
		if allow && (a == nil || len(a) != 0 || len(b) != 2 || b[0].IP != "10.0.0.8" || b[1].Name != "node-b") ||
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
		scope       int
		receipt     string
		wantHTTP    int
		wantPayload string
	}{
		{"unassigned key", 0, "", 200, `"code":404`},
		{"no matching events", 1, `{"linux_audit":{"version":1,"output":""}}`, 200, `"output":""`},
		{"missing output", 1, `{"linux_audit":{"version":1}}`, 502, `"data":null`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			mock.ExpectQuery("HasLinuxAuditEventScope").WithArgs(testKey, 2, "host-alpha").
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tt.scope))
			called := false
			handler := NewHandler(pool, testGateway(func(request *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				called = true
				var filter eventFilter
				err := json.Unmarshal([]byte(request.ParamsJson), &filter)
				if err != nil || request.Action != "linux_audit_search" || request.JobId == "" || filter.Key != testKey ||
					filter.From != "2026-11-27T00:00:00Z" || filter.To != "2026-11-27T01:00:00Z" {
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
			if called != (tt.scope != 0) || rec.Code != tt.wantHTTP || !strings.Contains(rec.Body.String(), tt.wantPayload) {
				t.Fatalf("agent called %t, HTTP %d: %s", called, rec.Code, rec.Body.String())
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
		{"verified", &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: `{"linux_audit":{"version":1,"applied":false}}`}, nil, "revoked"},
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
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}).
				AddRow(5, false, 1, testKey, "passwd", "/etc/passwd", "wa", ""))
			mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(mockTask(10, "applied"))
			mock.ExpectQuery("GetLinuxAuditAssignment").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name"}).AddRow(5, 2, "host-alpha"))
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
				if err != nil || request.Action != "linux_audit_revoke" || watch.Key != testKey || watch.Path != "/etc/passwd" || watch.ExpiresAt == "" {
					t.Fatalf("unscoped request: %+v, %v", request, err)
				}
				return tt.response, tt.gatewayErr
			}))
			status, err := h.deploy(context.Background(), 5, 2, 1, "operator", "revoke")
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
	mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id", "archived", "version", "audit_key", "name", "path", "permissions", "archive_tier"}).
		AddRow(5, false, 1, testKey, "passwd", "/etc/passwd", "wa", ""))
	mock.ExpectQuery("GetLatestLinuxAuditTask").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("GetLinuxAuditAssignment").WithArgs(5, 2).WillReturnRows(sqlmock.NewRows([]string{"rule_id", "host_id", "instance_name"}))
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
	if status, err := h.deploy(context.Background(), 5, 2, 1, "operator", "apply"); status != wantStatus || (err != nil) != (wantMessage != "") {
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
