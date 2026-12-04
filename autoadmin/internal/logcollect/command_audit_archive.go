package logcollect

import (
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
)

func commandAuditArchivePipeline(key string) gin.H {
	return gin.H{"processors": []gin.H{
		{"grok": gin.H{"field": "audit_archive_event", "patterns": []string{`^(?<audit_archive_epoch>[0-9]{1,14}\.[0-9]{3}):[0-9]{1,20}\z`}}},
		{"grok": gin.H{"field": "audit_archive_host_id", "patterns": []string{`^[1-9][0-9]{0,18}\z`}}},
		{"script": gin.H{"lang": "painless", "params": gin.H{"key": key}, "source": verifyCommandArchiveProjection}},
		{"date": gin.H{"field": "audit_archive_epoch", "formats": []string{"UNIX_MS"}}},
		{"set": gin.H{"field": "command_event.time", "copy_from": "@timestamp"}},
		{"remove": gin.H{"field": "audit_archive_epoch"}},
	}}
}

// This final pipeline cannot be bypassed with a different request pipeline.
// Only the projected event is accepted; its time comes from the kernel ID.
const verifyCommandArchiveProjection = `
if (ctx.audit_archive_key != params.key || (ctx.message != null && ctx.message != '') ||
    ctx.error != null || !(ctx.command_event instanceof Map)) {
  throw new IllegalArgumentException('invalid command audit envelope');
}
def e = ctx.command_event;
if (e.size() != 6 + (e.containsKey('exe') ? 1 : 0) + (e.containsKey('euid') ? 1 : 0) ||
    e.id != ctx.audit_archive_event || !(e.time instanceof String) ||
    !(e.auid instanceof Integer || e.auid instanceof Long) || e.auid < 0 || e.auid > 4294967295L ||
    (e.containsKey('euid') && (!(e.euid instanceof Integer || e.euid instanceof Long) || e.euid < 0 || e.euid >= 4294967295L)) ||
    !(e.pid instanceof Integer || e.pid instanceof Long) || e.pid < 1 || e.pid > 4294967295L ||
    (e.syscall != 'execve' && e.syscall != 'execveat') || !(e.success instanceof Boolean) ||
    (e.containsKey('exe') && (!(e.exe instanceof String) || !e.exe.startsWith('/') || e.exe.length() > 4096))) {
  throw new IllegalArgumentException('invalid command audit projection');
}
for (String field : new ArrayList(ctx.keySet())) {
  if (!field.startsWith('_') && field != '@timestamp' && field != 'audit_archive_epoch' &&
      field != 'audit_archive_host_id' && field != 'audit_archive_key' && field != 'audit_archive_event' &&
      field != 'command_event') {
    ctx.remove(field);
  }
}
String epoch = ctx.audit_archive_epoch;
int dot = epoch.indexOf('.');
ctx.audit_archive_epoch = epoch.substring(0, dot) + epoch.substring(dot + 1);
`

func validArchivePayload(hit auditArchiveRecord, stamp time.Time, command bool) bool {
	e := hit.Command
	if !command {
		return hit.Message != "" && e == nil
	}
	return hit.Message == "" && e != nil && e.ID == hit.Event && e.Time.Equal(stamp) &&
		e.PID != 0 && (e.Syscall == "execve" || e.Syscall == "execveat") &&
		(e.EUID == nil || *e.EUID != ^uint32(0)) &&
		(e.Exe == "" || len(e.Exe) <= 4096 && strings.HasPrefix(e.Exe, "/") && !strings.ContainsFunc(e.Exe, unicode.IsControl))
}
