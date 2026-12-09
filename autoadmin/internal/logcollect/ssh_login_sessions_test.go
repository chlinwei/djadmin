package logcollect

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCurrentLoginSessionCommandRedaction(t *testing.T) {
	const receipt = `{"sessions":[{"user":"root","tty":"pts/0","source":"192.0.2.1","what":"bash -l"}]}`
	for _, allowed := range []bool{false, true} {
		rows, err := decodeCurrentLoginSessions(receipt, allowed)
		if err != nil || len(rows) != 1 {
			t.Fatalf("decode result: %v", err)
		}
		raw, err := json.Marshal(rows)
		if err != nil || strings.Contains(string(raw), `"what":"bash -l"`) != allowed {
			t.Fatalf("wrong command visibility: %s (%v)", raw, err)
		}
	}
	if _, err := decodeCurrentLoginSessions(`{"sessions":null}`, false); err == nil {
		t.Fatal("missing observation must not be accepted as empty")
	}
	if rows, err := decodeCurrentLoginSessions(`{"sessions":[]}`, false); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty observation: %v (%v)", rows, err)
	}
}

func TestCurrentLoginSessionHostIDs(t *testing.T) {
	for _, raw := range []string{"", "0", "1,1", "1,2,3,4,5,6,7,8,9,10,11"} {
		if _, err := loginSessionHostIDs(raw); err == nil {
			t.Errorf("invalid host scope accepted: %q", raw)
		}
	}
}
