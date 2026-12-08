package logcollect

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoadmin/internal/agent/pb"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestFilebeatMainDiffRunsReadOnlyActionAndRedactsReceipt(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	gateway := startTestAgent(t, func(frame *pb.ServerFrame) *pb.AgentFrame {
		request := frame.GetAutomationExecuteRequest()
		if request == nil {
			return nil
		}
		if request.Action != "inspect_filebeat_main_config" {
			t.Errorf("unexpected action %s", request.Action)
		}
		assertMainOutputOnly(t, request.ParamsJson)
		return testPathResponse(request, "success", `{"state":"drift","restart_required":true,"password":"secret",
			"changes":[{"field":"output.elasticsearch.credentials","current":"secret","expected":"managed","raw":"secret"},
			{"field":"output.elasticsearch.password","current":"secret","expected":"secret"}]}`, "")
	})
	mock.ExpectQuery("GetLogTargetForAction").WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows(
		[]string{"id", "host_id", "managed_enabled", "install_status", "instance_name", "ip", "os_type", "os_id_like", "os_version_id"}).
		AddRow(1, 42, true, "success", "host-01", "", "", "", ""))
	expectPathApplyCluster(mock)
	router := gin.New()
	router.GET("/:id/main-config-diff/", (&Handler{db: pool, gateway: gateway}).GetLogTargetMainConfigDiff)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/1/main-config-diff/", nil))
	result := recorder.Body.String()
	if !strings.Contains(result, `"code":200`) || !strings.Contains(result, `"data":{"state":"drift","changes":[{"field":"output.elasticsearch.credentials","current":"different","expected":"managed"}],"restart_required":true}`) ||
		strings.Contains(result, "secret") {
		t.Fatalf("invalid or unsafe diff: %s", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFilebeatMainApplyDoesNotSendOrRecordFragments(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	gateway := startTestAgent(t, func(frame *pb.ServerFrame) *pb.AgentFrame {
		request := frame.GetAutomationExecuteRequest()
		if request == nil {
			return nil
		}
		if request.Action != "apply_filebeat_main_config" {
			t.Errorf("unexpected action %s", request.Action)
		}
		assertMainOutputOnly(t, request.ParamsJson)
		return testPathResponse(request, "success", `{"restarted":true}`, "")
	})
	expectPathApplyCluster(mock)
	mock.ExpectExec("MarkLogTargetMainConfigRestarted").
		WithArgs(sqlmock.AnyArg(), int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	restarted, err := (&Handler{db: pool, gateway: gateway}).applyLogTargetMainConfig(t.Context(), logTargetRow{
		ID: 1, HostID: 42, HostName: "host-01",
	})
	if err != nil || !restarted {
		t.Fatalf("apply main: restarted=%t, error=%v", restarted, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func assertMainOutputOnly(t *testing.T, raw string) {
	t.Helper()
	var params map[string]json.RawMessage
	var output filebeatOutputParams
	if json.Unmarshal([]byte(raw), &params) != nil || len(params) != 1 ||
		json.Unmarshal(params["output"], &output) != nil || output.URL != "http://es:9200" {
		t.Error("Filebeat main action must pass only canonical output")
	}
}
