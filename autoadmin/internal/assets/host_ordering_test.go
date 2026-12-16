package assets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/shared/pagination"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestHostListHonorsLargePageSize(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(37))
	rows := sqlmock.NewRows(strings.Fields(`id create_time update_time remark status instance_id ip is_deleted_in_cloud
		cloud_account_id group_id instance_name collect_status collect_message collect_time agent_online agent_online_time
		webssh_default_username webssh_login_users environment_id group_name environment_name system_hostname system_agent_version
		system_os_type system_os_version system_kernel_version cpu_cores cpu_model memory_gb disk_total_gb architecture`))
	for id := 37; id > 0; id-- {
		rows.AddRow(id, time.Unix(0, 0), time.Unix(0, 0), nil, "", nil, nil, false, nil, nil, nil, "", "", nil,
			false, nil, "", "[]", nil, "", "", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	}
	mock.ExpectQuery("ListHosts").
		WithArgs(0, 0, false, 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), "", "", 100, 0).
		WillReturnRows(rows)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/assets/hosts/?page=1&size=100", nil)
	NewHandler(&Service{repository: NewRepository(database)}, nil, "").ListHosts(c)

	var reply struct {
		Code int
		Data struct {
			Results    []Host
			Count      int
			PageSize   int
			TotalPages int
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Code != 200 ||
		reply.Data.Count != 37 || len(reply.Data.Results) != 37 || reply.Data.PageSize != 100 || reply.Data.TotalPages != 1 {
		t.Fatalf("want 37 hosts on one page of size 100: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestHostOrderingReachesSQLBeforePagination(t *testing.T) {
	for _, ordering := range []string{"", "create_time", "-create_time"} {
		t.Run(ordering, func(t *testing.T) {
			database, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			mock.ExpectQuery("SELECT COUNT").
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(25))
			mock.ExpectQuery(`(?s)ORDER BY.*CASE WHEN.*create_time.*ASC.*CASE WHEN.*create_time.*DESC.*h.id DESC LIMIT`).
				WithArgs(int64(0), int64(0), false, int64(0), int64(0),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
					ordering, ordering, int32(10), int32(10)).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			page := pagination.Page{Number: 2, Size: 10, Offset: 10}
			_, count, err := NewRepository(database).ListHosts(context.Background(), "", 0, 0, page, ordering)
			if err != nil {
				t.Fatal(err)
			}
			if count != 25 {
				t.Fatalf("count = %d, want 25", count)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHostListUngroupedFiltersBeforePagination(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	mock.ExpectQuery(`SELECT COUNT\(\*\).*h.group_id IS NULL`).
		WithArgs(0, 0, true, 9, 9, "%node%", "%node%", "%node%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(25))
	mock.ExpectQuery(`-- name: ListHosts.*h.group_id IS NULL.*LIMIT`).
		WithArgs(0, 0, true, 9, 9, "%node%", "%node%", "%node%", "", "", 10, 20).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/assets/hosts/?group_id=ungrouped&environment=9&search=node&page=3&size=10", nil)
	NewHandler(&Service{repository: NewRepository(database)}, nil, "").ListHosts(c)

	var reply struct {
		Code int
		Data struct{ Count, PageNumber int }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Code != 200 ||
		reply.Data.Count != 25 || reply.Data.PageNumber != 3 {
		t.Fatalf("want count and third page for ungrouped hosts: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
