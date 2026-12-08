package assets

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/agent/pb"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDeploymentControlExecutionContext(t *testing.T) {
	started := time.Now()
	ctx, cancel := deploymentControlExecutionContext(context.Background(), "status")
	deadline, ok := ctx.Deadline()
	if !ok || deadline.Before(started.Add(125*time.Second)) || deadline.After(time.Now().Add(125*time.Second)) {
		t.Fatalf("status checks need a 125s reply deadline, got %v, %v", deadline, ok)
	}
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("execution context did not release: %v", ctx.Err())
	}
	for _, action := range []string{"start", "stop"} {
		ctx, cancel := deploymentControlExecutionContext(context.Background(), action)
		if _, ok := ctx.Deadline(); ok {
			t.Errorf("%s unexpectedly acquired a status-check deadline", action)
		}
		cancel()
	}
	parent, cancelParent := context.WithTimeout(context.Background(), time.Second)
	defer cancelParent()
	child, cancelChild := deploymentControlExecutionContext(parent, "status")
	defer cancelChild()
	want, _ := parent.Deadline()
	got, _ := child.Deadline()
	if !got.Equal(want) {
		t.Fatalf("caller deadline was extended: got %v, want %v", got, want)
	}
	cancelParent()
	if !errors.Is(child.Err(), context.Canceled) {
		t.Fatalf("caller cancellation was lost: %v", child.Err())
	}
}

func deploymentControlRows(templates ...int64) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{
		"instance_name", "template_id", "control_type", "run_user", "work_directory",
		"app_home", "service_name", "systemd_scope", "macro_definitions", "deployment_instance_name", "macro_values", "runtime_variables",
	})
	for _, template := range templates {
		rows.AddRow("host-105", template, "systemd", "root", "", "", "artemis", "system", []byte(`[]`), "artemis-105", []byte(`{}`), []byte(`{}`))
	}
	return rows
}

func expectDeploymentControlRows(mock sqlmock.Sqlmock, templates ...int64) {
	mock.ExpectQuery("SELECT id FROM assets_application_deployment").
		WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(20)))
	mock.ExpectQuery("SELECT COALESCE").
		WithArgs(int64(20)).WillReturnRows(deploymentControlRows(templates...))
}

func TestDeploymentControlRejectsConflictingTemplates(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectBegin()
	expectDeploymentControlRows(mock, 16, 17, 10)
	mock.ExpectRollback()
	_, _, err = NewRepository(database).deploymentControl(context.Background(), 20)
	if !errors.Is(err, ErrDeploymentTemplateConflict) {
		t.Fatalf("expected explicit template conflict, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentControlAllowsSharedIdenticalTemplate(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mock.ExpectBegin()
	expectDeploymentControlRows(mock, 10, 10)
	mock.ExpectQuery("SELECT action,command,timeout_seconds,success_exit_codes").
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"action", "command", "timeout_seconds", "success_exit_codes"}))
	mock.ExpectCommit()
	host, params, err := NewRepository(database).deploymentControl(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	if host != "host-105" || params["service_name"] != "artemis" {
		t.Fatalf("unexpected control context: %s %+v", host, params)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentControlSendsContainerTarget(t *testing.T) {
	for _, test := range []struct {
		controlType, table, key string
		rows                    *sqlmock.Rows
		want                    map[string]any
	}{
		{"docker", "assets_docker_control_config", "docker_config",
			sqlmock.NewRows(strings.Fields("id create_time update_time remark container_name docker_host expected_image expected_image_tag")).
				AddRow(1, time.Now(), time.Now(), nil, "djadmin_test", "", "", ""),
			map[string]any{"container_name": "djadmin_test"}},
		{"docker_compose", "assets_docker_compose_control_config", "compose_config",
			sqlmock.NewRows(strings.Fields("id create_time update_time remark project_name service_name compose_file_path working_directory env_file expected_image expected_image_tag")).
				AddRow(1, time.Now(), time.Now(), nil, "test", "mysql", "/srv/test/compose.yml", "/srv/test", "", "", ""),
			map[string]any{"project_name": "test", "service_name": "mysql", "compose_file_path": "/srv/test/compose.yml", "working_directory": "/srv/test"}},
		{"docker", "assets_docker_control_config", "docker_config",
			sqlmock.NewRows(strings.Fields("id create_time update_time remark container_name docker_host expected_image expected_image_tag")), nil},
	} {
		t.Run(test.controlType+map[bool]string{true: "/missing"}[test.want == nil], func(t *testing.T) {
			database, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id FROM assets_application_deployment").
				WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(20)))
			mock.ExpectQuery("SELECT COALESCE").WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows(strings.Fields(
				"instance_name template_id control_type run_user work_directory app_home service_name systemd_scope macro_definitions deployment_instance_name macro_values runtime_variables")).
				AddRow("host-105", 10, test.controlType, "", "", "", "", "system", []byte(`[]`), "deployment-label", []byte(`{}`), []byte(`{}`)))
			mock.ExpectQuery("SELECT action,command,timeout_seconds,success_exit_codes").WithArgs(int64(10)).
				WillReturnRows(sqlmock.NewRows(strings.Fields("action command timeout_seconds success_exit_codes")))
			mock.ExpectQuery("FROM " + test.table).WithArgs(int64(10)).WillReturnRows(test.rows)
			if test.want == nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}

			_, params, err := NewRepository(database).deploymentControl(context.Background(), 20)
			if test.want == nil {
				if err == nil || !strings.Contains(err.Error(), "缺少 Docker 控制配置") {
					t.Fatalf("want missing config diagnostic, got %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				payload, err := json.Marshal(params)
				if err != nil {
					t.Fatal(err)
				}
				var received map[string]any
				if err := json.Unmarshal(payload, &received); err != nil || !reflect.DeepEqual(received[test.key], test.want) {
					t.Fatalf("unexpected Agent payload %s: %v", payload, err)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSaveServiceValidatesDeploymentTemplateWithinTransaction(t *testing.T) {
	for _, replaceMembers := range []bool{false, true} {
		for _, conflict := range []bool{false, true} {
			t.Run(map[bool]string{false: "template-edit", true: "member-edit"}[replaceMembers]+
				map[bool]string{false: "/shared", true: "/conflict"}[conflict], func(t *testing.T) {
				database, mock, err := sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				defer database.Close()
				mock.ExpectBegin()
				expectServiceSaveFence(mock, 18)
				mock.ExpectExec("UPDATE assets_application_service").WillReturnResult(sqlmock.NewResult(0, 1))
				input := ApplicationServiceInput{DeploymentTemplate: 10, LogRetentionTier: new(int64(3))}
				if replaceMembers {
					members := []ServiceMemberInput{{Deployment: 20}}
					input.MemberConfigs = &members
					mock.ExpectExec("DELETE FROM assets_application_service_deployment").WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("INSERT INTO assets_application_service_deployment").WillReturnResult(sqlmock.NewResult(1, 1))
				}
				mock.ExpectQuery("SELECT deployment_id FROM assets_application_service_deployment").
					WithArgs(int64(18)).
					WillReturnRows(sqlmock.NewRows([]string{"deployment_id"}).AddRow(int64(20)))
				otherTemplate := int64(10)
				if conflict {
					otherTemplate = 16
				}
				expectDeploymentControlRows(mock, 10, otherTemplate)
				if conflict {
					mock.ExpectRollback()
				} else {
					expectNoServiceAlertGroups(mock, 18)
					mock.ExpectCommit()
				}
				_, err = NewRepository(database).SaveApplicationService(context.Background(), 18, input, nil)
				if conflict && !errors.Is(err, ErrDeploymentTemplateConflict) {
					t.Fatalf("expected template conflict, got %v", err)
				}
				if !conflict && err != nil {
					t.Fatal(err)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestDeploymentSystemdRuntimeStatus(t *testing.T) {
	for _, test := range []struct {
		name   string
		status string
		code   int32
		output string
		want   string
	}{
		{"active", "success", 0, "active\n", "running"},
		{"inactive", "success", 3, "inactive\n", "stopped"},
		{"failed-unit", "success", 3, "failed\n", "stopped"},
		{"missing-unit", "success", 4, "unknown\n", "error"},
		{"bus-error", "success", 1, "", "error"},
		{"permission-error", "success", 3, "Failed to connect to bus", "error"},
		{"execution-failed", "failed", 0, "", "error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := deploymentControlRuntimeStatus("status", map[string]any{"control_type": "systemd"}, &pb.AutomationExecuteResponse{
				Status: test.status, ExitCode: test.code, Stdout: test.output,
			})
			if got != test.want {
				t.Fatalf("got %s, want %s", got, test.want)
			}

		})
	}
}

func TestDeploymentContainerRuntimeStatus(t *testing.T) {
	for _, test := range []struct {
		controlType, output, want string
		exitCode                  int32
	}{
		{"docker", "running\n", "running", 0},
		{"docker", "exited\n", "stopped", 0},
		{"docker", "No such object", "error", 1},
		{"docker_compose", "mysql\n", "running", 0},
		{"docker_compose", "warning about configuration\n", "stopped", 0},
		{"docker_compose", "permission denied", "error", 1},
	} {
		params := map[string]any{"control_type": test.controlType, "compose_config": map[string]string{"service_name": "mysql"}}
		got := deploymentControlRuntimeStatus("status", params, &pb.AutomationExecuteResponse{
			Status: "success", Stdout: test.output, ExitCode: test.exitCode,
		})
		if got != test.want {
			t.Errorf("%s output %q (exit %d): got %s, want %s", test.controlType, test.output, test.exitCode, got, test.want)
		}
	}
}

func TestContainerRuntimeSnapshotKeepsOnlyObservableFields(t *testing.T) {
	got, err := containerRuntimeSnapshot(`{"container_runtime":[{"id":"abcdef012345","name":"/mysql","state":"exited","health":null,"env":["PASSWORD=hidden"]}]}`)
	if err != nil || strings.Contains(string(got), "PASSWORD") || !strings.Contains(string(got), `"name":"mysql"`) || !strings.Contains(string(got), `"health":null`) {
		t.Fatalf("unexpected sanitized snapshot %s: %v", got, err)
	}
	if empty, err := containerRuntimeSnapshot(`{"container_runtime":[]}`); err != nil || string(empty) != "[]" {
		t.Fatalf("a checked service without containers must return an empty array: %s: %v", empty, err)
	}
	if _, err := containerRuntimeSnapshot(`{"container_runtime":[{"name":"mysql"}]}`); err == nil {
		t.Fatal("incomplete snapshot was accepted")
	}
}

func TestDeploymentDuplicateNameError(t *testing.T) {
	err := duplicateError(errors.New("duplicate key violates unique constraint unique_host_application_instance"))
	if !errors.Is(err, ErrDeploymentNameDuplicate) {
		t.Fatalf("expected actionable deployment name error, got %v", err)
	}
}
