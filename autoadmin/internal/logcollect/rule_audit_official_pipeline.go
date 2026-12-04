package logcollect

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	ruleAuditOfficialAsset    = "/opt/filebeat/module/auditd/log/ingest/pipeline.yml"
	ruleAuditOfficialSHA256   = "1f069e6997540e50043cf8e8c2c0d6676cd2f94db97c145ca1f03c4407f32662"
	ruleAuditOfficialPipeline = "filebeat-8.13.0-auditd-log-pipeline"
	ruleAuditRecordPipeline   = "djadmin-linux-auditd-record-8.13.0"
	ruleAuditParsedRecords    = "audit_archive_records"
)

func (handler *Handler) ensureRuleAuditOfficialPipelines(ctx context.Context, cluster elasticsearchCluster) error {
	path := "_ingest/pipeline/" + ruleAuditOfficialPipeline
	if err := handler.ensureRuleAuditPipeline(ctx, cluster, path, func() (any, error) {
		return readPinnedFilebeatPipeline(ruleAuditOfficialAsset, ruleAuditOfficialSHA256, "auditd/log")
	}); err != nil {
		return err
	}
	return handler.ensureRuleAuditPipeline(ctx, cluster, "_ingest/pipeline/"+ruleAuditRecordPipeline, func() (any, error) {
		return ruleAuditOfficialRecordPipeline(), nil
	})
}

func (handler *Handler) ensureRuleAuditPipeline(ctx context.Context, cluster elasticsearchCluster, path string, body func() (any, error)) error {
	if _, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodGet, path, nil); err != nil {
		var upstream *elasticsearchHTTPError
		if !errors.As(err, &upstream) || upstream.code != http.StatusNotFound {
			return err
		}
		payload, err := body()
		if err != nil {
			return err
		}
		return handler.putAuditArchiveResource(ctx, cluster, path, payload)
	}
	return nil
}

const ruleAuditOriginalField = "djadmin_auditd_original"
const ruleAuditRecordField = "djadmin_auditd_record"

// Keep the event envelope away from processors that expect and mutate the
// root of a single Filebeat document. The original source is restored intact.
const saveRuleAuditEnvelope = `
Map original = new HashMap();
for (String key : new ArrayList(ctx.keySet())) {
  if (!key.startsWith('_')) { original.put(key, ctx.remove(key)); }
}
ctx[params.original] = original;
ctx[params.records] = Arrays.asList(((String)original.message).splitOnToken(params.newline));
`

const captureOfficialAuditRecord = `
Map record = new HashMap();
for (String key : new ArrayList(ctx.keySet())) {
  if (!key.startsWith('_') && key != params.original && key != params.records) {
    record.put(key, ctx.remove(key));
  }
}
ctx[params.record] = record;
`

const restoreRuleAuditEnvelope = `
def records = ctx.remove(params.records);
ctx.putAll(ctx.remove(params.original));
ctx[params.records] = records;
`

func ruleAuditOfficialRecordPipeline() gin.H {
	return gin.H{"description": "djadmin: parse one Linux audit record with Filebeat auditd/log", "processors": []gin.H{
		{"set": gin.H{"field": "message", "copy_from": "_ingest._value"}},
		{"gsub": gin.H{"field": "message", "pattern": `\x1d.*$`, "replacement": ""}},
		{"pipeline": gin.H{"name": ruleAuditOfficialPipeline}},
		{"script": gin.H{"lang": "painless", "source": captureOfficialAuditRecord, "params": gin.H{
			"original": ruleAuditOriginalField, "records": ruleAuditParsedRecords, "record": ruleAuditRecordField,
		}}},
		{"set": gin.H{"field": "_ingest._value", "copy_from": ruleAuditRecordField}},
		{"remove": gin.H{"field": ruleAuditRecordField}},
	}}
}

func ruleAuditOfficialProcessors() []gin.H {
	params := gin.H{"original": ruleAuditOriginalField, "records": ruleAuditParsedRecords, "newline": "\n"}
	return []gin.H{
		{"script": gin.H{"lang": "painless", "source": saveRuleAuditEnvelope, "params": params}},
		{"foreach": gin.H{"field": ruleAuditParsedRecords, "processor": gin.H{"pipeline": gin.H{"name": ruleAuditRecordPipeline}}}},
		{"script": gin.H{"lang": "painless", "source": restoreRuleAuditEnvelope, "params": params}},
	}
}
