package assets

import (
	"context"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestHostStatisticsIncludesUnknownsAndSortsDistribution(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) AS total_hosts").
		WillReturnRows(sqlmock.NewRows([]string{"total_hosts", "recognized_os_hosts"}).AddRow(5, 3))
	mock.ExpectQuery("(?s)SELECT 'os' AS dimension.*UNION ALL.*SELECT 'agent' AS dimension").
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

	service := &Service{repository: NewRepository(database)}
	got, err := service.HostStatistics(context.Background())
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
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
