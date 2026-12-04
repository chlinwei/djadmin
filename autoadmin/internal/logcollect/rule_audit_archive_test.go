package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"autoadmin/internal/agent/pb"
	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
)

type archiveTestGateway struct {
	generation uint64
	calls      []ruleAuditArchiveRequest
	reply      string
}

func (gateway *archiveTestGateway) ReadySessionGenerations() map[string]uint64 {
	return map[string]uint64{"node": gateway.generation}
}

func (gateway *archiveTestGateway) ExecuteOnSession(ctx context.Context, instance string, generation uint64, job *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
	if instance != "node" || generation != gateway.generation || job.Action != "configure_rule_audit_archive" || job.Type != "custom" {
		return nil, errors.New("wrong Agent or action")
	}
	var request ruleAuditArchiveRequest
	if err := json.Unmarshal([]byte(job.ParamsJson), &request); err != nil {
		return nil, err
	}
	deadline, err := time.Parse(time.RFC3339Nano, request.ExpiresAt)
	if err != nil || time.Until(deadline) <= 0 || time.Until(deadline) > auditArchiveBudget || job.TimeoutSeconds != 40 ||
		request.HostID != "8" || request.Routes == nil || (len(request.Routes) == 0) != (request.Output == "") {
		return nil, errors.New("wrong desired-state wire format")
	}
	if receiptDeadline, ok := ctx.Deadline(); !ok || !receiptDeadline.Equal(deadline.Add(auditArchiveReceiptGrace)) {
		return nil, errors.New("receipt wait must outlast the Agent expiry")
	}
	gateway.calls = append(gateway.calls, request)
	return &pb.AutomationExecuteResponse{Status: "success", ResultDataJson: gateway.reply}, nil
}

const confirmedRuleArchive = `{"linux_audit":{"version":1,"archive_configured":true}}`

var desiredAuditColumns = []string{"rule_id", "name", "audit_key", "environment_id", "environment_code",
	"tier_code", "retention_value", "retention_unit", "daily_size_gb", "rollover_min_index_age",
	"assigned_instance", "current_instance", "selected_tier", "rule_type", "rule_config", "path", "permissions"}

func TestRuleAuditArchiveReconcilesLegacyHostAndReconnect(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	handler := &Handler{db: pool}
	gateway := &archiveTestGateway{generation: 1, reply: `{"linux_audit":{"version":1}}`}
	emptySweep := func() {
		t.Helper()
		mock.ExpectQuery("ListLinuxAuditArchiveHosts").WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name"}).AddRow(8, "node"))
		mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnRows(sqlmock.NewRows(desiredAuditColumns))
		handler.reconcileRuleAuditArchives(context.Background(), gateway)
	}
	state := func() ruleAuditArchiveState {
		value, _ := handler.auditArchiveStates.Load(int64(8))
		return value.(ruleAuditArchiveState)
	}
	emptySweep()
	if !state().refreshAt.IsZero() || state().retryAt.IsZero() {
		t.Fatal("success status without archive receipt was cached")
	}
	host := db.ListLinuxAuditArchiveHostsRow{ID: 8, InstanceName: sql.NullString{String: "node", Valid: true}}
	syncNow := func() error {
		_, err := handler.syncRuleAuditHost(context.Background(), gateway, db.New(pool), host, gateway.generation, true, nil, nil)
		return err
	}
	if err := syncNow(); !errors.Is(err, errAuditArchiveBusy) || len(gateway.calls) != 1 {
		t.Fatalf("manual request bypassed the automatic request expiry fence: %v", err)
	}
	handler.auditArchiveStates.Delete(int64(8)) // let the unconfirmed request expire
	gateway.reply = confirmedRuleArchive
	emptySweep()
	emptySweep()
	gateway.generation++
	emptySweep()
	if len(gateway.calls) != 3 || state().generation != 2 || state().refreshAt.IsZero() {
		t.Fatalf("want empty cutoff, retry and reconnect (but no duplicate), got %+v and %+v", gateway.calls, state())
	}
	mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnRows(sqlmock.NewRows(desiredAuditColumns))
	if err := syncNow(); err != nil || len(gateway.calls) != 4 {
		t.Fatalf("manual sync must dispatch despite a recent confirmation: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRuleAuditArchiveDispatchesFullStateThenClears(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const secondKey = "djfedcba9876543210fedcba98"
	desired := []db.ListDesiredLinuxAuditArchivesRow{
		{RuleID: 9, Name: "passwd", AuditKey: testAuditArchiveKey, EnvironmentID: 2, EnvironmentCode: "prod", TierCode: "7d",
			RetentionValue: 7, RetentionUnit: "d", DailySizeGb: 1, SelectedTier: "7d", RuleType: "file", RuleConfig: "{}"},
		{RuleID: 12, Name: "ssh", AuditKey: secondKey, EnvironmentID: 2, EnvironmentCode: "prod", TierCode: "30d",
			RetentionValue: 30, RetentionUnit: "d", DailySizeGb: 1, SelectedTier: "30d", RuleType: "directory", RuleConfig: `{"path":"/etc/ssh","permissions":"wa"}`},
		{RuleID: 13, Name: "root programs", AuditKey: "dj111111111111111111111111", EnvironmentID: 2, EnvironmentCode: "prod", TierCode: "30d",
			RetentionValue: 30, RetentionUnit: "d", DailySizeGb: 1, SelectedTier: "30d", RuleType: "command", RuleConfig: `{"preset":"privileged_exec"}`},
		{RuleID: 14, Name: "file ownership", AuditKey: "dj222222222222222222222222", EnvironmentID: 2, EnvironmentCode: "prod", TierCode: "30d",
			RetentionValue: 30, RetentionUnit: "d", DailySizeGb: 1, SelectedTier: "30d", RuleType: "permission", RuleConfig: `{"preset":"file_ownership","path":"/etc/ssh","changes":"both"}`},
	}
	prepare := func() *sqlmock.Rows {
		rows := sqlmock.NewRows(desiredAuditColumns)
		for _, row := range desired {
			rows.AddRow(row.RuleID, row.Name, row.AuditKey, row.EnvironmentID, row.EnvironmentCode, row.TierCode, row.RetentionValue,
				row.RetentionUnit, row.DailySizeGb, row.RolloverMinIndexAge, "node", "node", row.SelectedTier, row.RuleType, row.RuleConfig, row.Path, row.Permissions)
		}
		return rows
	}
	q := db.New(pool)
	gateway := &archiveTestGateway{generation: 7, reply: confirmedRuleArchive}
	hostRows := func() {
		mock.ExpectQuery("ListLinuxAuditArchiveHosts").WillReturnRows(sqlmock.NewRows([]string{"id", "instance_name"}).AddRow(8, "node"))
	}
	var streams sync.Map
	wantRoutes := make([]ruleAuditRoute, 0, len(desired))
	hostRows()
	mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnRows(prepare())
	for _, row := range desired {
		stream, err := ruleAuditStreamName("custom", "prod", row.Name, row.RuleID)
		if err != nil {
			t.Fatal(err)
		}
		streams.Store(row, func() (string, error) { return stream, nil })
		route := ruleAuditRoute{Key: row.AuditKey, Stream: stream}
		if row.RuleID == 12 {
			route.Directory = &ruleAuditDirectory{Path: "/etc/ssh", Permissions: "wa"}
		} else if row.RuleID == 13 {
			route.Command = "privileged_exec"
		} else if row.RuleID == 14 {
			route.Permission = json.RawMessage(row.RuleConfig)
		}
		wantRoutes = append(wantRoutes, route)
		mock.ExpectExec("RecordLinuxAuditArchiveRoute").WithArgs(8, 3, stream, row.RuleID).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnRows(prepare())
	hosts, err := q.ListLinuxAuditArchiveHosts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{db: pool}
	host := hosts[0]
	loadCluster := func() (elasticsearchCluster, error) {
		return elasticsearchCluster{ID: 3, Hosts: "http://127.0.0.1:9200", IndexPrefix: "custom"}, nil
	}
	state, err := handler.reconcileRuleAuditHost(context.Background(), gateway, q, host, 7, ruleAuditArchiveState{}, loadCluster, &streams)
	if err != nil || len(gateway.calls) != 1 || !reflect.DeepEqual(gateway.calls[0].Routes, wantRoutes) {
		t.Fatalf("expected full desired list, got %+v, %v", gateway.calls, err)
	}
	mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnError(errors.New("store unavailable"))
	if _, err := handler.reconcileRuleAuditHost(context.Background(), gateway, q, host, 7, state, loadCluster, &streams); err == nil || len(gateway.calls) != 1 {
		t.Fatalf("a failed read must not dispatch empty configuration: %+v, %v", gateway.calls, err)
	}
	mock.ExpectQuery("ListDesiredLinuxAuditArchives").WithArgs(8, "node").WillReturnRows(sqlmock.NewRows(desiredAuditColumns))
	if _, err := handler.reconcileRuleAuditHost(context.Background(), gateway, q, host, 7, state, loadCluster, &streams); err != nil ||
		len(gateway.calls) != 2 || len(gateway.calls[1].Routes) != 0 || gateway.calls[1].Output != "" {
		t.Fatalf("cleared tier must dispatch empty desired state: %+v, %v", gateway.calls, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRuleAuditArchiveStreamIDsSeparateEnvironmentsAndIdenticalNames(t *testing.T) {
	got := make(map[string]bool)
	for _, env := range []string{"prod", "test"} {
		for _, id := range []int64{9, 10} {
			stream, err := ruleAuditStreamName("custom", env, "Password Access", id)
			if err != nil || got[stream] || !strings.HasPrefix(stream, "custom-host-audit-"+env+"--password-access-") {
				t.Fatalf("unexpected or colliding stream: %q, %v", stream, err)
			}
			got[stream] = true
		}
	}
}
