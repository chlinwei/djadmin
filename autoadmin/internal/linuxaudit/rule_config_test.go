package linuxaudit

import (
	"context"
	"encoding/json"
	"testing"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/shared/apperror"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRuleConfig(t *testing.T) {
	for _, tt := range []struct {
		name, input, wantType, wantConfig string
	}{
		{"existing file payload", `{"path":"/etc/passwd","permissions":"wa"}`, "file", `{}`},
		{"directory", `{"rule_type":"directory","rule_config":{"permissions":"wa","path":"/etc/ssh"}}`, "directory", `{"path":"/etc/ssh","permissions":"wa"}`},
		{"command", `{"rule_type":"command","rule_config":{"preset":"privileged_exec"}}`, "command", `{"preset":"privileged_exec"}`},
		{"read watch", `{"path":"/etc/passwd","permissions":"r"}`, "file", `{}`},
		{"execute directory watch", `{"rule_type":"directory","rule_config":{"path":"/usr/bin","permissions":"x"}}`, "directory", `{"path":"/usr/bin","permissions":"x"}`},
		{"syscall filters", `{"rule_type":"syscall","rule_config":{"architecture":"aarch64","syscalls":["openat2","openat"],"auid":0,"exe":"/usr/bin/cat","success":false,"exit":-13}}`, "syscall",
			`{"architecture":"aarch64","syscalls":["openat","openat2"],"auid":0,"exe":"/usr/bin/cat","success":false,"exit":-13}`},
		{"syscall reject wildcard", `{"rule_type":"syscall","rule_config":{"architecture":"x86_64","syscalls":["all"]}}`, "", ""},
		{"syscall reject raw filters", `{"rule_type":"syscall","rule_config":{"architecture":"x86_64","syscalls":["mount"],"filters":["-F","uid=0"]}}`, "", ""},
		{"account files", `{"rule_type":"permission","rule_config":{"preset":"account_config","targets":["/etc/sudoers","/etc/passwd"]}}`, "permission", `{"preset":"account_config","targets":["/etc/passwd","/etc/sudoers"]}`},
		{"ownership", `{"rule_type":"permission","rule_config":{"preset":"file_ownership","path":"/etc/ssh","changes":"both"}}`, "permission", `{"preset":"file_ownership","path":"/etc/ssh","changes":"both"}`},
		{"ownership file", `{"rule_type":"permission","rule_config":{"preset":"file_ownership","path":"/tmp/a.txt","changes":"mode","target_type":"file"}}`, "permission", `{"preset":"file_ownership","path":"/tmp/a.txt","changes":"mode","target_type":"file"}`},
		{"ownership invalid target", `{"rule_type":"permission","rule_config":{"preset":"file_ownership","path":"/etc/ssh","changes":"both","target_type":null}}`, "", ""},
		{"missing syscall options", `{"rule_type":"syscall","rule_config":{}}`, "", ""},
		{"arbitrary syscall", `{"rule_type":"command","rule_config":{"preset":"privileged_exec","syscall":"execve"}}`, "", ""},
		{"duplicate field", `{"rule_type":"command","rule_config":{"preset":"arbitrary","preset":"privileged_exec"}}`, "", ""},
		{"null configuration", `{"path":"/etc/passwd","permissions":"wa","rule_config":null}`, "", ""},
		{"noncanonical path", `{"rule_type":"directory","rule_config":{"path":"/etc/../var","permissions":"wa"}}`, "", ""},
		{"root watch", `{"rule_type":"directory","rule_config":{"path":"/","permissions":"wa"}}`, "", ""},
		{"conflicting file fields", `{"rule_type":"directory","path":"/etc/ssh","rule_config":{"path":"/etc/ssh","permissions":"w"}}`, "", ""},
		{"arbitrary account file", `{"rule_type":"permission","rule_config":{"preset":"account_config","targets":["/etc/shadow"]}}`, "", ""},
		{"duplicate account target", `{"rule_type":"permission","rule_config":{"preset":"account_config","targets":["/etc/group","/etc/group"]}}`, "", ""},
		{"irrelevant preset field", `{"rule_type":"permission","rule_config":{"preset":"account_config","targets":["/etc/group"],"path":""}}`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := ruleInput{Name: "test"}
			if err := json.Unmarshal([]byte(tt.input), &input); err != nil {
				t.Fatal(err)
			}
			err := input.validate()
			if tt.wantType == "" {
				if app, ok := apperror.As(err); !ok || app.Code() != 400 {
					t.Fatalf("want invalid rule, got %v", err)
				}
			} else if err != nil || input.RuleType != tt.wantType || string(input.RuleConfig) != tt.wantConfig {
				t.Fatalf("unexpected normalized rule: %+v, %v", input, err)
			}
		})
	}
}

func TestDraftRuleCannotDispatch(t *testing.T) {
	for _, action := range []string{"apply", "revoke"} {
		t.Run(action, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			mock.ExpectQuery("GetHost").WithArgs(2).WillReturnRows(mockHost())
			mock.ExpectBegin()
			mock.ExpectQuery("LockLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5))
			mock.ExpectQuery("GetLinuxAuditRule").WithArgs(5).WillReturnRows(sqlmock.NewRows(ruleColumns).
				AddRow(5, false, 1, testKey, "test", "", "", "", "permission", `{"preset":"account_config","targets":["/etc/group"]}`))
			mock.ExpectRollback()
			h := NewHandler(pool, testGateway(func(*pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				t.Fatal("draft rule must not reach the Agent")
				return nil, nil
			}))
			_, err = h.deploy(context.Background(), 5, 2, 1, "operator", action, "")
			if app, ok := apperror.As(err); !ok || app.Code() != 409 {
				t.Fatalf("want dispatch rejected, got %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
