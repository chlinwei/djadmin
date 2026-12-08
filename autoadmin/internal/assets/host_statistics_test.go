package assets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestHostStatisticsDrilldownFiltersBeforePagination(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	now := time.Unix(1, 0)
	rows := sqlmock.NewRows(strings.Fields(`id create_time update_time remark status instance_id ip is_deleted_in_cloud
			cloud_account_id group_id instance_name collect_status collect_message collect_time agent_online agent_online_time
			webssh_default_username webssh_login_users environment_id group_name environment_name system_hostname system_agent_version
			system_os_type system_os_version system_kernel_version cpu_cores cpu_model memory_gb disk_total_gb architecture`))
	for id, status := range []string{"failed", "success", "failed"} {
		// The persisted online bit is stale; there is no live gateway session.
		rows.AddRow(id+1, now, now, nil, "", nil, nil, false, nil, 3, "node", status, "", now, true,
			now, "", "[]", 9, "app", "prod", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	}
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery("ListHosts").WillReturnRows(rows)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet,
		"/assets/hosts/?page=2&size=1&group_id=3&environment=9&agent_status=disconnected&collection_status=failed", nil)
	NewHandler(&Service{repository: NewRepository(database)}, nil, "").ListHosts(c)

	var reply struct {
		Code int
		Data struct {
			Results []Host
			Count   int
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Code != 200 ||
		reply.Data.Count != 2 || len(reply.Data.Results) != 1 || reply.Data.Results[0].ID != 3 {
		t.Fatalf("want second disconnected host with failed collection and count 2: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestHostStatisticsIncludesUnknownsAndSortsDistribution(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) AS total_hosts").
		WillReturnRows(sqlmock.NewRows([]string{"total_hosts", "recognized_os_hosts"}).AddRow(5, 3))
	mock.ExpectQuery("(?s)SELECT 'os' AS dimension.*h.group_id.*h.environment_id.*UNION ALL.*SELECT 'agent' AS dimension.*h.group_id.*h.environment_id").
		WillReturnRows(sqlmock.NewRows([]string{"dimension", "category", "version", "host_count"}).
			AddRow("os", "ubuntu", "22.04", 2).
			AddRow("os", "未知", "未识别版本", 2).
			AddRow("os", "rocky", "9", 1).
			AddRow("kernel", "内核版本", "6.8.0-1", 3).
			AddRow("kernel", "内核版本", "未知", 2).
			AddRow("architecture", "CPU 架构", "x86_64", 4).
			AddRow("architecture", "CPU 架构", "未知", 1).
			AddRow("agent", "Agent 版本", "1.2.3", 3).
			AddRow("agent", "Agent 版本", "未知", 2))
	now := time.Unix(1, 0)
	mock.ExpectQuery("ListHostStatisticsStatus").
		WillReturnRows(sqlmock.NewRows([]string{
			"instance_name", "agent_online_time", "collect_status", "collect_time",
			"group_id", "group_name", "environment_id", "environment_name",
		}).
			AddRow(" live ", nil, "success", now, 3, "app", 9, "prod").
			AddRow("disconnected", now, "failed", now, 3, "app", 9, "prod").
			AddRow(nil, nil, "", nil, 3, "app", 9, "prod").
			AddRow("live", now, "failed", nil, 3, "app", 9, "prod").
			AddRow("old", now, "success", now, 3, "app", 9, "prod").
			AddRow("other-group", nil, "failed", nil, 4, "db", 9, "prod").
			AddRow("other-env", nil, "failed", nil, 3, "app", 10, "test"))

	service := &Service{repository: NewRepository(database)}
	got, err := service.HostStatistics(context.Background(), 3, 9, func(name string) bool { return name == "live" })
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalHosts != 5 || got.RecognizedOSHosts != 3 {
		t.Fatalf("summary = (%d, %d), want (5, 3)", got.TotalHosts, got.RecognizedOSHosts)
	}
	if len(got.OSVersions) != 3 || got.OSVersions[0].Name != "ubuntu" || got.OSVersions[0].Count != 2 ||
		got.OSVersions[1].Name != "未知" || got.OSVersions[2].Name != "rocky" {
		t.Fatalf("OS distribution does not preserve unknowns and descending counts: %#v", got.OSVersions)
	}
	if !reflect.DeepEqual(got.Kernels, []HostStatisticsItem{
		{Name: "6.8.0-1", Count: 3},
		{Name: "未知", Count: 2},
	}) {
		t.Fatalf("kernel distribution = %#v", got.Kernels)
	}
	if got.Architectures[0].Count != 4 || got.AgentVersions[0].Count != 3 {
		t.Fatalf("expected architecture and agent version counts: %#v", got)
	}
	if !reflect.DeepEqual(got.AgentStatus, map[string]int64{"online": 2, "disconnected": 2, "never_connected": 1}) {
		t.Fatalf("agent status = %#v", got.AgentStatus)
	}
	if !reflect.DeepEqual(got.CollectionStatus, map[string]int64{"collected": 2, "failed": 2, "never_collected": 1}) {
		t.Fatalf("collection status = %#v", got.CollectionStatus)
	}
	if !reflect.DeepEqual(got.Groups, []HostStatisticsOption{{ID: 3, Name: "app"}, {ID: 4, Name: "db"}}) ||
		!reflect.DeepEqual(got.Environments, []HostStatisticsOption{{ID: 9, Name: "prod"}, {ID: 10, Name: "test"}}) {
		t.Fatalf("options should include values outside the scope: %#v, %#v", got.Groups, got.Environments)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
