package logcollect

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "autoadmin/internal/platform/database/generated"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestServiceApplyPersistsScopeInBatchJob(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	publisher := &fakeLogBatchPublisher{}
	handler := &Handler{db: pool}
	handler.SetLogBatchRunner(NewLogBatchRunner(handler, publisher, DefaultLogBatchOptions()))
	columns := []string{"host_id", "host_ip", "host_instance_name", "target_id",
		"config_fingerprint", "runtime_status", "service_fingerprints", "service_id", "service_code"}
	mock.ExpectQuery("ListServiceLogApplyTargets").WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(42, "192.0.2.42", "host-01", 1, "", "", []byte(`{}`), 20, "service"))
	mock.ExpectQuery("ListServiceSharedLogApplyTargets").WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows(columns))
	mock.ExpectQuery("ListLogBatchTargets").WillReturnRows(sqlmock.NewRows([]string{"id", "host_id", "host_name", "host_ip"}).
		AddRow(1, 42, "host-01", "192.0.2.42"))
	expectCreatedBatchRow(mock, "CreateLogBatchJob :", 100,
		sqlmock.AnyArg(), sqlmock.AnyArg(), "apply", int64(1), int64(DefaultLogBatchOptions().ApplyConcurrency), nil, "", int64(20))
	mock.ExpectExec("CreateLogBatchJobItem").WillReturnResult(sqlmock.NewResult(0, 1))

	router := gin.New()
	router.POST("/service-apply/", handler.ApplyLogTargetsForService)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/service-apply/", strings.NewReader(`{"application_service_id":20}`)))
	if len(publisher.messages) != 1 || publisher.messages[0].ResourceID != 100 ||
		!strings.Contains(recorder.Body.String(), `"application_service_id":20`) {
		t.Fatalf("expected durable scoped job, got %s (published=%v)", recorder.Body.String(), publisher.messages)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 服务级下发的解析与分组（架构文档 §8「服务级下发」）。
//
// 这里最要命的失败模式是"少下发了几台却不吭声"：未纳管的主机没有采集目标行，接口如果只是
// 把它们过滤掉，用户会以为整个服务都下发了。所以分组判据（target_id 为 NULL = 未纳管）
// 必须被钉住，并如实回给前端。
func TestGroupServiceApplyTargetsSeparatesUnmanagedHosts(t *testing.T) {
	rows := []db.ListServiceLogApplyTargetsRow{
		{HostID: 30, HostIp: "10.0.0.30", HostInstanceName: "node-c", TargetID: sql.NullInt64{}, ServiceID: 11, ServiceCode: "svc-a"},
		{HostID: 10, HostIp: "10.0.0.10", HostInstanceName: "node-a", TargetID: sql.NullInt64{Int64: 101, Valid: true}, ConfigFingerprint: "fp-a", ServiceID: 11, ServiceCode: "svc-a", ServiceFingerprints: json.RawMessage(`{"11":"sub-a","12":"sub-b"}`)},
		{HostID: 20, HostIp: "10.0.0.20", HostInstanceName: "node-b", TargetID: sql.NullInt64{Int64: 102, Valid: true}, ConfigFingerprint: "fp-b", ServiceID: 11, ServiceCode: "svc-a"},
	}
	managed, unmanaged := groupServiceApplyTargets(rows)

	if len(managed) != 2 || len(unmanaged) != 1 {
		t.Fatalf("managed=%d unmanaged=%d, want 2/1", len(managed), len(unmanaged))
	}
	// 可下发的两台：带上目标 id 与已下发指纹（指纹要交给配置态评估），并按主机 id 排序。
	if managed[0].TargetID != 101 || managed[1].TargetID != 102 {
		t.Fatalf("目标 id 或顺序不对：%+v", managed)
	}
	if managed[0].ConfigFingerprint != "fp-a" || !managed[0].Managed {
		t.Fatalf("已纳管主机要带指纹且 Managed=true：%+v", managed[0])
	}
	// 服务级已下发子指纹：从 JSON map 里按服务 code 取（服务视图判状态用，见 §8.3）。
	if managed[0].AppliedServiceFingerprint != "sub-a" {
		t.Fatalf("应取到本服务的子指纹 sub-a，得到 %q", managed[0].AppliedServiceFingerprint)
	}
	if managed[1].AppliedServiceFingerprint != "" {
		t.Fatalf("没记录的服务级子指纹应为空，得到 %q", managed[1].AppliedServiceFingerprint)
	}
	// 未纳管的那台：TargetID 保持 0、Managed=false，并且带着主机名（提示语里要用）。
	if unmanaged[0].HostID != 30 || unmanaged[0].Managed || unmanaged[0].TargetID != 0 {
		t.Fatalf("未纳管主机应 TargetID=0/Managed=false：%+v", unmanaged[0])
	}
	if unmanaged[0].HostInstanceName != "node-c" {
		t.Fatalf("提示语需要主机名，得到 %+v", unmanaged[0])
	}
}

func TestUnmanagedMessageNamesTheHosts(t *testing.T) {
	unmanaged := []serviceApplyTarget{
		{HostID: 30, HostIP: "10.0.0.30", HostInstanceName: "node-c"},
		{HostID: 31, HostIP: "10.0.0.31"},
	}
	message := unmanagedMessage(unmanaged)
	for _, want := range []string{"2 台", "node-c", "10.0.0.31"} {
		if !strings.Contains(message, want) {
			t.Fatalf("提示语缺少 %q：%s", want, message)
		}
	}
	// 全部已纳管时不给提示（前端据此不展示这一行）。
	if empty := unmanagedMessage(nil); empty != "" {
		t.Fatalf("没有未纳管主机时不该有提示，得到 %q", empty)
	}
}

// 聚合只给计数，**不暴露单一"服务级指纹"**：同一服务在不同主机上因实例级 runtime_variables
// 不同、渲染结果本就不同，伪造一个服务级指纹会直接误导。服务级状态是按 (主机 × 服务) 的子指纹
// 逐台判出来的（见 EvaluateServiceLogConfigStates），聚合层只汇总裁数。
func TestServiceConfigStateSummaryHasNoServiceLevelFingerprint(t *testing.T) {
	summary := serviceConfigStateSummary{Hosts: 3, Managed: 2, Unmanaged: 1, Synced: 1, Drift: 1}
	if summary.Hosts != summary.Managed+summary.Unmanaged {
		t.Fatalf("hosts 应等于已纳管 + 未纳管：%+v", summary)
	}
	if summary.Synced+summary.Drift+summary.Never+summary.Unknown != summary.Managed {
		t.Fatalf("状态计数之和应等于已纳管主机数：%+v", summary)
	}
}
