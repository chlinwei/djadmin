package auditevent

import (
	"reflect"
	"testing"
	"time"
)

func TestFileSummariesKeepEventBoundaries(t *testing.T) {
	raw := `node=local type=PATH msg=audit(1796267494.080:517): item=0 name="/tmp/" nametype=PARENT
node=local type=SYSCALL msg=audit(1796267494.084:518): arch=c000003e syscall=91 auid=4294967295 uid=0 ppid=876704 comm="vi" success=no
node=local type=PATH msg=audit(1796267494.080:517): item=1 name="/tmp/a.txt" nametype=NORMAL
node=other type=PATH msg=audit(1796267494.080:517): item=1 name="/other" nametype=NORMAL
node=local type=PATH msg=audit(1796267494.084:518): item=0 name=(null) nametype=NORMAL
node=local type=SYSCALL msg=audit(1796267494.080:517): arch=c000003e syscall=257 auid=0 a2=41 ppid=876704 pid=1003410 comm="vi" exe="/usr/bin/vim.basic" success=yes` + "\x1d" + `ARCH=x86_64 SYSCALL=openat AUID="root"
type=USER_AUTH msg=audit(1796267494.085:519): acct="root"`
	got := Summaries(raw)
	if len(got) != 2 || got[0].ID != "1796267494.080:517" || !got[0].Time.Equal(time.UnixMilli(1796267494080)) ||
		got[0].User != "root" || got[0].AUID == nil || *got[0].AUID != 0 || got[0].Process != "vi" || got[0].PID != 1003410 || got[0].Operation != "open_write" ||
		got[0].Exe != "/usr/bin/vim.basic" ||
		!reflect.DeepEqual(got[0].Paths, []string{"/tmp/a.txt"}) || got[0].Success == nil || !*got[0].Success {
		t.Fatalf("wrong first event: %+v", got)
	}
	if got[1].User != "" || got[1].AUID == nil || *got[1].AUID != ^uint32(0) || got[1].PID != 0 ||
		got[1].Exe != "" || got[1].Operation != "fchmod" || len(got[1].Paths) != 0 || got[1].Success == nil || *got[1].Success {
		t.Fatalf("missing audit fields were filled incorrectly: %+v", got[1])
	}
}

func TestFileSummariesDoNotUseProcessUIDForLogin(t *testing.T) {
	const prefix = `type=SYSCALL msg=audit(1796267494.080:517): uid=0 euid=0`
	for _, field := range []string{"", " auid=invalid", " auid=-1", " auid=unset"} {
		got := Summaries(prefix + field)
		if len(got) != 1 || got[0].User != "" {
			t.Fatalf("unexpected login identity for %q: %+v", field, got)
		}
		wantUnset := field == " auid=-1" || field == " auid=unset"
		if wantUnset && (got[0].AUID == nil || *got[0].AUID != ^uint32(0)) || !wantUnset && got[0].AUID != nil {
			t.Fatalf("incorrect login UID for %q: %+v", field, got[0])
		}
	}
}

func TestFileSummariesKeepEffectiveUIDSeparateFromLoginUID(t *testing.T) {
	raw := `type=SYSCALL msg=audit(1796267494.080:517): auid=0 uid=1011 euid=1011
type=SYSCALL msg=audit(1796267494.081:518): auid=1011 uid=1011 euid=0
type=SYSCALL msg=audit(1796267494.082:519): auid=0 uid=1011`
	got := Summaries(raw)
	if len(got) != 3 || got[0].AUID == nil || *got[0].AUID != 0 || got[0].EUID == nil || *got[0].EUID != 1011 ||
		got[1].AUID == nil || *got[1].AUID != 1011 || got[1].EUID == nil || *got[1].EUID != 0 || got[2].EUID != nil {
		t.Fatalf("login and effective identities must remain distinct: %+v", got)
	}
}

func TestFileSummariesDecodeUnquotedExecutable(t *testing.T) {
	got := Summaries(`type=SYSCALL msg=audit(1796267494.080:517): comm="tool" exe=2F746D702F6D7920746F6F6C`)
	if len(got) != 1 || got[0].Exe != "/tmp/my tool" {
		t.Fatalf("wrong executable in summary: %+v", got)
	}
}
