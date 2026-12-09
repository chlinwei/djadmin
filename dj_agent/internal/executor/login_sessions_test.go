package executor

import "testing"

func TestParseCurrentLoginSessions(t *testing.T) {
	const heading = " 17:06:59 up 95 days,  2 users\nUSER TTY FROM LOGIN@ IDLE JCPU PCPU WHAT\n"
	const output = heading + "root pts/0 192.0.2.15 17:03 3.00s 0.07s 0.00s w\n" +
		"root pts/1 192.0.2.15 17:06 56.00s 0.03s 0.03s bash -c 'echo  hi'\n" +
		"user tty1  17:06 1.00s 0.03s 0.03s -bash\n"
	const who = "root pts/0 2026-12-08 17:03 (192.0.2.15)\nroot pts/1 2026-12-08 17:06 (192.0.2.15)\n"
	for _, allowed := range []bool{false, true} {
		rows, err := parseLoginSessions(output, who, allowed)
		if err != nil || len(rows) != 3 {
			t.Fatalf("want three sessions, got %d (%v)", len(rows), err)
		}
		if rows[0].LoginAt != "2026-12-08T17:03:00Z" || rows[1].TTY != "pts/1" ||
			rows[1].Source != "192.0.2.15" || rows[2].Source != "" || rows[2].LoginAt != "" {
			t.Fatalf("unexpected login fields: %+v", rows)
		}
		if allowed && rows[1].What != "bash -c 'echo  hi'" || !allowed && (rows[0].What != "" || rows[1].What != "") {
			t.Fatal("command was not preserved or was returned without permission")
		}
	}
	if rows, err := parseLoginSessions(heading, "", false); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("header-only output must be an empty observation, got %+v (%v)", rows, err)
	}
	if _, err := parseLoginSessions(heading+"unexpected line\n", "", false); err == nil {
		t.Fatal("malformed output must not report zero sessions")
	}
}
