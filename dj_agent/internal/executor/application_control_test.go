package executor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func TestApplicationSystemdActionCommand_UserScope(t *testing.T) {
	currentUser, err := user.Current()
	if err != nil {
		t.Fatalf("failed to get current user: %v", err)
	}
	command, err := applicationSystemdActionCommand(context.Background(), map[string]any{
		"service_name": "tomcat", "systemd_scope": "user", "run_user": currentUser.Username,
	}, "start")
	if err != nil {
		t.Fatalf("build systemd start command: %v", err)
	}
	if len(command.Args) != 3 || command.Args[0] != "/bin/bash" || command.Args[1] != "-lc" || command.Args[2] != "systemctl --user start tomcat" {
		t.Fatalf("unexpected systemd command: %#v", command.Args)
	}
}

func TestControlApplication_RejectsUnknownAction(t *testing.T) {
	executor := New(2 * time.Second)
	result, err := executor.Run(context.Background(), protocol.Job{
		JobID: "application-control-invalid", Type: protocol.TaskTypeCustom, Action: actionControlApplication,
		Params: map[string]any{"control_type": "systemd", "control_action": "restart"},
	})
	if err != nil {
		t.Fatalf("builtin action should return a structured result: %v", err)
	}
	if result.Status != protocol.StatusFailed || result.Error == "" {
		t.Fatalf("unknown action must fail: %#v", result)
	}
}

func TestApplicationDockerControlCommand_Status(t *testing.T) {
	command, err := applicationDockerControlCommand(context.Background(), map[string]any{
		"docker_config": map[string]any{"container_name": "order-api"},
	}, "status")
	if os.Geteuid() != 0 {
		if err == nil || command != nil {
			t.Fatalf("non-root Docker control must be rejected: command=%#v error=%v", command, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("build docker status command: %v", err)
	}
	if len(command.Args) != 6 || command.Args[1] != "inspect" || command.Args[2] != "--type=container" || command.Args[5] != "order-api" {
		t.Fatalf("unexpected docker status command: %#v", command.Args)
	}
}

func TestParseContainerRuntime(t *testing.T) {
	exited := `{"id":"abcdef012345","state":"exited","health":null}`
	running := `{"id":"abcdef012346","state":"running","health":"unhealthy"}`
	oneOff := `{"id":"abcdef012347","state":"running","one_off":"True"}`
	for _, test := range []struct {
		output, service, status string
		count                   int
	}{
		{exited, "", "exited", 1},
		{exited + "\n" + oneOff, "mysql", "", 1},
		{exited + "\n" + running + "\n" + oneOff, "mysql", "mysql", 2},
	} {
		got, status, err := parseContainerRuntime([]byte(test.output), test.service)
		if err != nil || len(got) != test.count || status != test.status {
			t.Fatalf("status %q, count %d, error %v, expected %q with %d containers", status, len(got), err, test.status, test.count)
		}
	}
	if _, _, err := parseContainerRuntime([]byte("not json"), ""); err == nil {
		t.Fatal("invalid inspect response was accepted")
	}
}

func TestContainerRuntimeFormatWithOptionalDockerFields(t *testing.T) {
	format, err := template.New("inspect").Option("missingkey=error").Funcs(template.FuncMap{"json": func(value any) (string, error) {
		raw, err := json.Marshal(value)
		return string(raw), err
	}}).Parse(containerRuntimeFormat)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		configure func(state, config, inspect map[string]any)
		want      string
	}{
		{"omitted", nil, `"health":null`},
		{"explicit null", func(state, config, inspect map[string]any) {
			state["Health"], config["Labels"], inspect["NetworkSettings"] = nil, nil, nil
		}, `"health":null`},
		{"health present", func(state, config, inspect map[string]any) {
			state["Health"] = map[string]any{"Status": "unhealthy"}
			config["Labels"] = map[string]any{"unrelated": "label"}
			inspect["NetworkSettings"] = map[string]any{"IPAddress": "172.17.0.2"}
		}, `"health":"unhealthy"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := map[string]any{"Status": "running", "StartedAt": "2026-12-08T01:00:00Z"}
			config := map[string]any{"Image": "mysql:8.0", "Env": []string{"SECRET=not-for-status"}}
			inspect := map[string]any{
				"Id": "abcdef012345", "Name": "/mysql", "Image": "sha256:example", "RestartCount": 0,
				"Config": config, "State": state,
			}
			if test.configure != nil {
				test.configure(state, config, inspect)
			}
			var output strings.Builder
			if err := format.Execute(&output, inspect); err != nil {
				t.Fatal(err)
			}
			rows, status, err := parseContainerRuntime([]byte(output.String()), "")
			if err != nil || len(rows) != 1 || status != "running" ||
				!strings.Contains(output.String(), test.want) || strings.Contains(output.String(), "SECRET=") {
				t.Fatalf("unexpected inspect output %s: %v", &output, err)
			}
		})
	}
}

func TestApplicationControlResult_StatusPreservesNonzeroState(t *testing.T) {
	job := protocol.Job{JobID: "application-status", Type: protocol.TaskTypeCustom, Action: actionControlApplication}
	output, commandErr := exec.Command("/bin/sh", "-c", "printf inactive; exit 3").CombinedOutput()
	result := applicationControlResult(job, "status", time.Now(), output, commandErr)
	if result.Status != protocol.StatusSuccess || result.Stdout != "inactive" {
		t.Fatalf("inactive must be returned as an application state: %#v", result)
	}
}

func TestControlApplication_ExternalHAStatusRunsConfiguredCommand(t *testing.T) {
	currentUser, err := user.Current()
	if err != nil {
		t.Fatalf("failed to get current user: %v", err)
	}
	executor := New(2 * time.Second)
	result, err := executor.Run(context.Background(), protocol.Job{
		JobID: "external-ha-status", Type: protocol.TaskTypeCustom, Action: actionControlApplication,
		Params: map[string]any{
			"control_type": "external_ha", "control_action": "status", "run_user": currentUser.Username,
			"control_actions": map[string]any{
				"status": map[string]any{"command": "printf running"},
			},
		},
	})
	if err != nil {
		t.Fatalf("external HA status returned transport error: %v", err)
	}
	if result.Status != protocol.StatusSuccess || result.Stdout != "running" || result.ExitCode != 0 {
		t.Fatalf("external HA status must execute configured command: %#v", result)
	}
}
