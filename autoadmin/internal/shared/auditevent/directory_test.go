package auditevent

import (
	"strings"
	"testing"
)

func TestDirectoryRenameDoesNotGuessMissingOrAmbiguousEndpoints(t *testing.T) {
	const call = `type=SYSCALL msg=audit(1796267494.080:517): arch=c000003e syscall=316 items=4 success=yes`
	const source = `type=PATH msg=audit(1796267494.080:517): item=2 name="old name" nametype=DELETE`
	const destination = `type=PATH msg=audit(1796267494.080:517): item=3 name="/etc/outside/new" nametype=CREATE`
	const parent0 = `type=PATH msg=audit(1796267494.080:517): item=0 name="/etc/watch" nametype=PARENT`
	const parent1 = `type=PATH msg=audit(1796267494.080:517): item=1 name="/etc/outside" nametype=PARENT`
	for _, tt := range []struct {
		name       string
		lines      []string
		incomplete bool
	}{
		{"out of order records across audit boundary", []string{destination, parent1, call, source, parent0}, false},
		{"missing destination", []string{call, parent0, parent1, source}, true},
		{"duplicate item cannot replace missing index", []string{call, parent0, parent1, source, source}, true},
		{"overwritten destination adds a DELETE record", []string{strings.Replace(call, "items=4", "items=5", 1), parent0, parent1, source, destination,
			`type=PATH msg=audit(1796267494.080:517): item=4 name="/etc/outside/new" nametype=DELETE`}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := strings.Join(tt.lines, "\n")
			got := SummariesForRawRule(raw, DirectoryRuleType, "")
			if len(got) != 1 || got[0].Directory == nil {
				t.Fatalf("want one directory event: %+v", got)
			}
			d := got[0].Directory
			if d.Action != "rename" || d.Incomplete != tt.incomplete || len(d.PathRecords) != len(tt.lines)-1 {
				t.Fatalf("unexpected rename details: %+v", d)
			}
			if tt.incomplete {
				for _, path := range d.PathRecords {
					if path.Role != "" {
						t.Fatalf("assigned an unsupported role: %+v", path)
					}
				}
			} else if d.PathRecords[2].Path != "old name" || d.PathRecords[2].Role != "source" ||
				d.PathRecords[3].Path != "/etc/outside/new" || d.PathRecords[3].Role != "destination" {
				t.Fatalf("rename endpoints lost: %+v", d.PathRecords)
			}
			if file := SummariesForRawRule(raw, FileRuleType, ""); file[0].Directory != nil {
				t.Fatalf("file contract gained directory details: %+v", file)
			}
		})
	}
}

func TestDirectoryActionsUseEvidenceAndKeepKernelResult(t *testing.T) {
	for _, tt := range []struct {
		arch, syscall, args, nameType, action string
	}{
		{"c000003e", "257", "a2=41", "NORMAL", "write_request"},
		{"c000003e", "257", "a2=41", "CREATE", "create"},
		{"c00000b7", "34", "", "CREATE", "create"},
		{"c00000b7", "35", "", "DELETE", "delete"},
		{"c000003e", "90", "", "NORMAL", "attribute_change"},
		{"c000003e", "437", "a2=41", "NORMAL", ""},
		{"40000003", "34", "", "CREATE", ""},
	} {
		t.Run(tt.arch+"/"+tt.syscall+"/"+tt.nameType, func(t *testing.T) {
			raw := "type=SYSCALL msg=audit(1796267494.080:517): arch=" + tt.arch + " syscall=" + tt.syscall +
				" items=1 success=no " + tt.args + "\n" +
				`type=PATH msg=audit(1796267494.080:517): item=0 name="/etc/watched" nametype=` + tt.nameType
			got := SummariesForRawRule(raw, DirectoryRuleType, "")
			if len(got) != 1 || got[0].Directory == nil || got[0].Directory.Action != tt.action ||
				got[0].Directory.Incomplete || got[0].Success == nil || *got[0].Success {
				t.Fatalf("unexpected directory event: %+v", got)
			}
		})
	}
}
