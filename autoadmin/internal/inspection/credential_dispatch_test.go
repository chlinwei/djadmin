package inspection

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestInspectionCredentialInjectionDoesNotModifySnapshot(t *testing.T) {
	var config map[string]any
	if err := json.Unmarshal([]byte(`{"input_commands":[
		{"key":"cluster","exec":"redis-cli CLUSTER INFO","credential_env":["REDISCLI_AUTH"],"env":{"LC_ALL":"C"}},
		{"key":"other","exec":"df -P"}
	]}`), &config); err != nil {
		t.Fatal(err)
	}
	check := runCheck{Name: "Redis cluster", Config: config}
	original := string(jsonBytes(check))
	compiled := compileAgentCheck(runTarget{}, check, 0, 1, nil)
	if err := injectCommandCredentials(compiled, map[string]int64{"REDISCLI_AUTH": 17}, func(id int64) (string, error) {
		if id != 17 {
			t.Fatalf("unexpected credential reference %d", id)
		}
		return "fixture-secret", nil
	}); err != nil {
		t.Fatal(err)
	}
	commands := compiled["config"].(gin.H)["input_commands"].([]any)
	want := `{"env":{"LC_ALL":"C","REDISCLI_AUTH":"fixture-secret"},"exec":"redis-cli CLUSTER INFO","key":"cluster"}`
	if got := string(jsonBytes(commands[0])); got != want {
		t.Fatalf("unexpected command payload: %s", got)
	}
	if got := string(jsonBytes(commands[1])); got != `{"exec":"df -P","key":"other"}` {
		t.Fatalf("password leaked to an unrelated command: %s", got)
	}
	if got := string(jsonBytes(check)); got != original {
		t.Fatalf("persistable config was modified: %s", got)
	}
}

func TestInspectionCredentialApprovalPinsRenderedTargets(t *testing.T) {
	const command = `{"input_commands":[{"key":"cluster","exec":"redis-cli -p ${PORT} CLUSTER INFO","credential_env":["REDISCLI_AUTH"]}]}`
	var config map[string]any
	if err := json.Unmarshal([]byte(command), &config); err != nil {
		t.Fatal(err)
	}
	check := runCheck{Name: "Redis cluster", Config: config}
	target := runTarget{HostID: 3, HostInstanceName: "redis-03", HostIP: "192.0.2.3"}
	digest := func(target runTarget, port string, execution int64) string {
		t.Helper()
		compiled := compileAgentCheck(target, check, 0, execution, map[string]string{"PORT": port})
		reviewed, err := reviewedCredentialCheck(target, compiled)
		if err != nil {
			t.Fatal(err)
		}
		value, err := credentialDigest(reviewed)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	authorized := digest(target, "7001", 1)
	if digest(target, "7001", 2) != authorized || digest(target, "7002", 1) == authorized {
		t.Fatal("execution ID or rendered parameters affected the wrong approval boundary")
	}
	target.HostIP = "192.0.2.4"
	if digest(target, "7001", 1) == authorized {
		t.Fatal("approval reused for a different host address")
	}
}

func TestInspectionCredentialRedactionCoversNestedAgentOutput(t *testing.T) {
	secret := "fixture\nsecret"
	dispatch := credentialDispatch{injected: true, values: map[int64]string{1: secret}}
	results := []checkResult{{Status: "fail", Message: secret, Actual: map[string]any{"output": []any{secret}}}}
	message := dispatch.redact(results, secret)
	if message != "[REDACTED]" || strings.Contains(string(jsonBytes(results)), `fixture\nsecret`) || results[0].Status != "fail" {
		t.Fatal("credential remained in the results or the assertion status was changed")
	}
}
