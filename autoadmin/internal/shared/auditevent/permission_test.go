package auditevent

import "testing"

func TestOwnershipAuditSummaryUsesNativeSyscallEvidence(t *testing.T) {
	for _, tt := range []struct {
		fields, operation, change string
	}{
		{"arch=c000003e syscall=452", "fchmodat2", "mode"},
		{"arch=c00000b7 syscall=54", "fchownat", "owner"},
		{"arch=40000003 syscall=54", "", ""},
	} {
		const head = "type=SYSCALL msg=audit(1795737600.000:7): "
		const path = "\ntype=PATH msg=audit(1795737600.000:7): item=0 name=\"/etc/test\" nametype=NORMAL"
		got := SummariesForRawRule(head+tt.fields+" success=no\x1dSYSCALL=chmod"+path, PermissionRuleType, FileOwnershipPreset)
		if len(got) != 1 || got[0].Permission == nil || got[0].Permission.Change != tt.change ||
			got[0].Operation != tt.operation || got[0].Success == nil || *got[0].Success ||
			len(got[0].Paths) != 1 || got[0].Paths[0] != "/etc/test" {
			t.Fatalf("%s: unexpected summary %+v", tt.fields, got)
		}
	}
}
