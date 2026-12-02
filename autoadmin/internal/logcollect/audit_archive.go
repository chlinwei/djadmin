package logcollect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
)

var auditArchiveSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var auditArchiveKey = regexp.MustCompile(`^dj[0-9a-f]{24}$`)
var auditArchiveStreamName = regexp.MustCompile(`^[a-z0-9]+(?:-{1,2}[a-z0-9]+)*$`)
var auditArchiveEventID = regexp.MustCompile(`^[0-9]{1,14}\.[0-9]{3}:[0-9]{1,20}$`)

func isAuditArchiveStream(prefix, name string) bool {
	return strings.HasPrefix(name, prefix+"-host-audit-")
}

func (handler *Handler) AuditArchiveTiers(c *gin.Context) {
	rows, err := db.New(handler.db).ListEnabledRetentionTiers(c.Request.Context())
	if err != nil {
		response.Error(c, err)
		return
	}
	options := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		options = append(options, gin.H{"code": row.Code, "label": row.Code + " · " +
			retentionPeriodText(retentionTierRow{RetentionValue: int64(row.RetentionValue), RetentionUnit: row.RetentionUnit})})
	}
	response.Success(c, options)
}

func (handler *Handler) auditArchiveStreamExists(ctx context.Context, cluster elasticsearchCluster, stream string) (bool, error) {
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodGet, "_data_stream/"+stream, nil)
	if err != nil {
		var upstream *elasticsearchHTTPError
		if errors.As(err, &upstream) && upstream.code == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	var result struct {
		Streams []struct{ Name, Template string } `json:"data_streams"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Streams) != 1 ||
		result.Streams[0].Name != stream || result.Streams[0].Template != stream+"-template" {
		return false, apperror.New(409, "同名数据流不属于 Linux 审计归档，未修改存储配置")
	}
	return true, nil
}

func ruleAuditArchiveOwner(ruleID, environmentID int64) map[string]string {
	return map[string]string{
		"owner": "djadmin-linux-audit-rule", "rule_id": strconv.FormatInt(ruleID, 10),
		"environment_id": strconv.FormatInt(environmentID, 10),
	}
}

func (handler *Handler) checkRuleAuditTemplate(ctx context.Context, cluster elasticsearchCluster, stream string, owner map[string]string) (bool, error) {
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodGet, "_index_template/"+stream+"-template", nil)
	if err != nil {
		var upstream *elasticsearchHTTPError
		if errors.As(err, &upstream) && upstream.code == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	var template struct {
		Entries []struct {
			Template struct {
				Meta     map[string]string `json:"_meta"`
				Patterns []string          `json:"index_patterns"`
			} `json:"index_template"`
		} `json:"index_templates"`
	}
	if json.Unmarshal(raw, &template) != nil || len(template.Entries) != 1 ||
		len(template.Entries[0].Template.Patterns) != 1 || template.Entries[0].Template.Patterns[0] != stream {
		return false, errors.New("归档索引模板归属无效")
	}
	for field, expected := range owner {
		if template.Entries[0].Template.Meta[field] != expected {
			return false, apperror.New(409, "同名模板不属于该规则和环境")
		}
	}
	return true, nil
}

func (handler *Handler) ensureRuleAuditArchive(ctx context.Context, cluster elasticsearchCluster, stream string, ruleID, environmentID int64, key string, tier retentionTierRow) error {
	if !auditArchiveStreamName.MatchString(stream) || !strings.Contains(stream, "-host-audit-") || !auditArchiveKey.MatchString(key) {
		return errors.New("invalid Linux audit archive identity")
	}
	owner := ruleAuditArchiveOwner(ruleID, environmentID)
	exists, err := handler.auditArchiveStreamExists(ctx, cluster, stream)
	if err != nil {
		return err
	}
	templateExists, err := handler.checkRuleAuditTemplate(ctx, cluster, stream, owner)
	if err != nil {
		return err
	}
	if exists && !templateExists {
		return errors.New("现有归档流缺少索引模板")
	}
	templatePath := "_index_template/" + stream + "-template"
	policy := stream + "-retention"
	// Match this exact stream at higher priority than the application-log
	// template. Audit records must not pass through the application field guard.
	mappings := gin.H{"dynamic": false, "properties": gin.H{
		"@timestamp": gin.H{"type": "date"}, "message": gin.H{"type": "text", "index": false},
		"audit_archive_host_id": gin.H{"type": "keyword"}, "audit_archive_event": gin.H{"type": "keyword"},
		"audit_archive_key": gin.H{"type": "keyword"},
	}}
	// Verify the Agent metadata without letting ingest grok overwrite the supplied
	// key or event ID. The kernel SYSCALL key must agree with the exact route key.
	pipelineID := stream + "-parse"
	pipeline := gin.H{"processors": []gin.H{
		{"drop": gin.H{"if": "ctx.audit_archive_key != '" + key + "'", "tag": "reject_wrong_key"}},
		{"grok": gin.H{"field": "audit_archive_event", "patterns": []string{`^(?<audit_archive_epoch>[0-9]{1,14}\.[0-9]{3}):[0-9]{1,20}\z`}}},
		{"grok": gin.H{"field": "audit_archive_host_id", "patterns": []string{`^[1-9][0-9]{0,18}\z`}}},
		{"script": gin.H{"lang": "painless", "params": gin.H{"key": key, "newline": "\n"}, "source": verifyRuleAuditMessage}},
		{"date": gin.H{"field": "audit_archive_epoch", "formats": []string{"UNIX_MS"}}},
		{"remove": gin.H{"field": "audit_archive_epoch"}},
	}, "on_failure": []gin.H{{"drop": gin.H{}}}}
	template := gin.H{"index_patterns": []string{stream}, "priority": 300, "data_stream": gin.H{},
		"_meta":    owner,
		"template": gin.H{"mappings": mappings, "settings": gin.H{"index.lifecycle.name": policy, "index.default_pipeline": pipelineID}}}
	if !templateExists {
		// Reserve this exact name before touching other resources. Two
		// different rule/environment pairs must never share a colliding name.
		templatePath += "?create=true"
	}
	for _, resource := range []struct {
		path string
		body any
	}{
		{templatePath, template},
		{"_ilm/policy/" + policy, buildILMPolicyBody(cluster.IndexPrefix, tier)},
		{"_ingest/pipeline/" + pipelineID, pipeline},
	} {
		if err := handler.putAuditArchiveResource(ctx, cluster, resource.path, resource.body); err != nil {
			return err
		}
	}
	if !exists {
		createErr := handler.putAuditArchiveResource(ctx, cluster, "_data_stream/"+stream, nil)
		// Concurrent provisioning may create the same stream first.
		confirmed, verifyErr := handler.auditArchiveStreamExists(ctx, cluster, stream)
		if verifyErr != nil || !confirmed {
			return errors.Join(createErr, verifyErr, errors.New("未确认审计归档流已创建"))
		}
	}
	return nil
}

const verifyRuleAuditMessage = `
if (!(ctx.message instanceof String)) { throw new IllegalArgumentException('missing audit records'); }
String marker = ' msg=audit(' + ctx.audit_archive_event + '):';
String keyField = 'key="' + params.key + '"';
String node = null;
boolean matched = false;
for (String line : ctx.message.splitOnToken(params.newline)) {
  int typeStart = line.startsWith('node=') ? line.indexOf(' ') + 1 : 0;
  int typeEnd = line.indexOf(' ', typeStart);
  if (!line.startsWith('type=', typeStart) || typeEnd <= typeStart + 5 || !line.startsWith(marker, typeEnd)) {
    throw new IllegalArgumentException('audit record identity mismatch');
  }
  String currentNode = line.substring(0, typeStart);
  if (node == null) { node = currentNode; }
  else if (node != currentNode) { throw new IllegalArgumentException('audit node mismatch'); }
  if (line.substring(typeStart, typeEnd) == 'type=SYSCALL') {
    int enrichment = line.indexOf(29);
    String raw = (enrichment < 0 ? line : line.substring(0, enrichment)).trim();
    int start = raw.length() - keyField.length();
    if (matched || start < 1 || !raw.endsWith(keyField) || (raw.charAt(start - 1) != 32 && raw.charAt(start - 1) != 9)) {
      throw new IllegalArgumentException('audit rule key mismatch');
    }
    matched = true;
  }
}
if (!matched) { throw new IllegalArgumentException('missing keyed audit syscall'); }
String epoch = ctx.audit_archive_epoch;
int dot = epoch.indexOf('.');
ctx.audit_archive_epoch = epoch.substring(0, dot) + epoch.substring(dot + 1);
`

func (handler *Handler) putAuditArchiveResource(ctx context.Context, cluster elasticsearchCluster, path string, body any) error {
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPut, path, body)
	if err != nil {
		return err
	}
	var result struct{ Acknowledged bool }
	if json.Unmarshal(raw, &result) != nil || !result.Acknowledged {
		return fmt.Errorf("unconfirmed Elasticsearch audit archive write: %s", path)
	}
	return nil
}

const auditArchiveMaxHits = 1000

type auditArchiveRecord struct {
	Event   string `json:"audit_archive_event"`
	Time    string `json:"@timestamp"`
	Message string `json:"message"`
	Key     string `json:"audit_archive_key"`
	HostID  string `json:"audit_archive_host_id"`
}

func (handler *Handler) searchAuditArchive(ctx context.Context, cluster elasticsearchCluster, stream string, scope []gin.H, source []string) ([]auditArchiveRecord, error) {
	body := gin.H{"query": gin.H{"bool": gin.H{"filter": scope}}, "_source": source, "size": auditArchiveMaxHits + 1}
	payload, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, stream+"/_search?allow_partial_search_results=false", body)
	if err != nil {
		return nil, err
	}
	var result struct {
		TimedOut *bool `json:"timed_out"`
		Shards   *struct {
			Failed *int `json:"failed"`
		} `json:"_shards"`
		Hits struct {
			Records []struct {
				Source auditArchiveRecord `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(payload, &result); err != nil || result.TimedOut == nil || *result.TimedOut ||
		result.Shards == nil || result.Shards.Failed == nil || *result.Shards.Failed != 0 || result.Hits.Records == nil {
		return nil, errors.New("归档查询未返回完整结果，请重试")
	}
	if len(result.Hits.Records) > auditArchiveMaxHits {
		return nil, apperror.New(400, "归档结果超过上限，请缩小时间范围")
	}
	out := make([]auditArchiveRecord, 0, len(result.Hits.Records))
	for _, hit := range result.Hits.Records {
		if hit.Source.Event == "" {
			return nil, errors.New("归档记录缺少事件编号，请检查归档解析")
		}
		out = append(out, hit.Source)
	}
	return out, nil
}

func (handler *Handler) ruleAuditArchiveEventRecords(ctx context.Context, cluster elasticsearchCluster, stream string, id int64, key string, from, to time.Time) ([]auditArchiveRecord, error) {
	hostID := strconv.FormatInt(id, 10)
	hits, err := handler.searchAuditArchive(ctx, cluster, stream, []gin.H{
		{"term": gin.H{"audit_archive_host_id": hostID}},
		{"term": gin.H{"audit_archive_key": key}},
		{"range": gin.H{"@timestamp": gin.H{"gte": from.UTC(), "lte": to.UTC()}}},
	}, []string{"audit_archive_event", "@timestamp", "message", "audit_archive_host_id", "audit_archive_key"})
	if err != nil {
		return nil, err
	}
	for _, hit := range hits {
		stamp, err := time.Parse(time.RFC3339Nano, hit.Time)
		if err != nil || stamp.Before(from) || stamp.After(to) || !auditArchiveEventID.MatchString(hit.Event) ||
			hit.HostID != hostID || hit.Key != key || hit.Message == "" {
			return nil, errors.New("审计归档记录缺少有效的主机、规则或事件证据")
		}
		epoch, _, _ := strings.Cut(hit.Event, ":")
		ms, err := strconv.ParseInt(strings.ReplaceAll(epoch, ".", ""), 10, 64)
		if err != nil || !stamp.Equal(time.UnixMilli(ms)) {
			return nil, errors.New("审计归档时间与事件编号不一致")
		}
	}
	return hits, nil
}

func (handler *Handler) auditArchiveEventRecords(ctx context.Context, cluster elasticsearchCluster, stream string, id int64, key string, from, to time.Time) ([]auditArchiveRecord, error) {
	host := gin.H{"term": gin.H{"audit_archive_host_id": strconv.FormatInt(id, 10)}}
	window := gin.H{"range": gin.H{"@timestamp": gin.H{"gte": from.UTC(), "lte": to.UTC()}}}
	hits, err := handler.searchAuditArchive(ctx, cluster, stream,
		[]gin.H{host, window, {"term": gin.H{"audit_archive_key": key}}}, []string{"audit_archive_event"})
	if err != nil || len(hits) == 0 {
		return hits, err
	}
	events := make([]string, 0, len(hits))
	for _, hit := range hits {
		events = append(events, hit.Event)
	}
	// PATH, CWD and PROCTITLE records share the event ID but do not carry a key.
	return handler.searchAuditArchive(ctx, cluster, stream,
		[]gin.H{host, window, {"terms": gin.H{"audit_archive_event": events}}},
		[]string{"audit_archive_event", "@timestamp", "message"})
}

func (handler *Handler) AuditArchiveEvents(c *gin.Context) {
	id := parseID(c.Param("hostId"))
	key := c.Query("key")
	from, first := time.Parse(time.RFC3339, c.Query("from"))
	to, last := time.Parse(time.RFC3339, c.Query("to"))
	if id < 1 || !auditArchiveKey.MatchString(key) || first != nil || last != nil || !to.After(from) || to.Sub(from) > 24*time.Hour {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	ctx := c.Request.Context()
	claims, ok := identity.ClaimsFromContext(c)
	if !ok {
		response.Error(c, apperror.ErrTokenInvalid)
		return
	}
	output, err := handler.auditArchiveOutput(ctx, id, key, from, to)
	slog.InfoContext(ctx, "Linux audit archive queried", "actor", claims.Username, "host_id", id, "audit_key", key, "from", from, "to", to, "success", err == nil)
	if err != nil {
		response.Error(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"output": output})
}

func (handler *Handler) auditArchiveOutput(ctx context.Context, id int64, key string, from, to time.Time) (string, error) {
	q := db.New(handler.db)
	host, err := q.GetHost(ctx, id)
	if err != nil {
		return "", err
	}
	matches, err := q.HasLinuxAuditEventScope(ctx, db.HasLinuxAuditEventScopeParams{AuditKey: key, HostID: id, HostName: host.InstanceName.String})
	if err != nil {
		return "", err
	}
	if matches == 0 {
		return "", apperror.New(404, "该主机没有对应的规则下发历史")
	}
	routes, err := q.ListLinuxAuditArchiveRoutes(ctx, db.ListLinuxAuditArchiveRoutesParams{HostID: id, AuditKey: key})
	if err != nil {
		return "", err
	}
	if len(routes) == 0 {
		return "", apperror.New(404, "该主机未配置过审计归档")
	}
	if len(routes) > 20 {
		return "", apperror.New(409, "该主机的历史归档流过多，请联系管理员")
	}
	var records []auditArchiveRecord
	for _, route := range routes {
		if !auditArchiveStreamName.MatchString(route.Stream) || !strings.Contains(route.Stream, "-host-audit-") {
			return "", errors.New("无效的归档流归属")
		}
		cluster, err := handler.loadElasticsearchClusterByID(ctx, route.ClusterID)
		if err != nil {
			return "", err
		}
		search := handler.auditArchiveEventRecords
		if route.RuleID != 0 {
			search = handler.ruleAuditArchiveEventRecords
		}
		hits, err := search(ctx, cluster, route.Stream, id, key, from, to)
		if err != nil {
			return "", err
		}
		records = append(records, hits...)
		if len(records) > auditArchiveMaxHits {
			return "", apperror.New(400, "归档结果超过上限，请缩小时间范围")
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Time != records[j].Time {
			return records[i].Time < records[j].Time
		}
		return records[i].Event < records[j].Event
	})
	var output strings.Builder
	for _, record := range records {
		if record.Message == "" {
			return "", errors.New("归档中缺少审计原文")
		}
		if output.Len()+len(record.Message)+1 > 128*1024 {
			return "", apperror.New(400, "归档结果超过上限，请缩小时间范围")
		}
		output.WriteString(record.Message)
		output.WriteByte('\n')
	}
	return output.String(), nil
}
