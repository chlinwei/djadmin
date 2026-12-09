package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/gin-gonic/gin"
)

var auditArchiveSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var auditArchiveKey = regexp.MustCompile(`^dj[0-9a-f]{24}$`)
var auditArchiveStreamName = regexp.MustCompile(`^[a-z0-9]+(?:-{1,2}[a-z0-9]+)*$`)
var auditArchiveEventID = regexp.MustCompile(`^[0-9]{1,14}\.[0-9]{3}:[0-9]{1,20}$`)

const auditArchiveMaxRange = 366 * 24 * time.Hour // Include a full past year across leap day.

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

func (handler *Handler) ensureRuleAuditArchive(ctx context.Context, cluster elasticsearchCluster, stream string, ruleID, environmentID int64, key string, tier retentionTierRow, command bool) error {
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
	properties := gin.H{
		"@timestamp":            gin.H{"type": "date"},
		"audit_archive_host_id": gin.H{"type": "keyword"}, "audit_archive_event": gin.H{"type": "keyword"},
		"audit_archive_key": gin.H{"type": "keyword"},
	}
	settings := gin.H{"index.lifecycle.name": policy}
	var pipelineID string
	var pipeline gin.H
	if command {
		pipelineID = stream + "-command-parse"
		settings["index.final_pipeline"] = pipelineID
		properties["command_event"] = gin.H{"type": "object", "enabled": false}
		pipeline = commandAuditArchivePipeline(key)
	} else {
		if err := handler.ensureRuleAuditOfficialPipelines(ctx, cluster); err != nil {
			return err
		}
		pipelineID = stream + "-parse"
		settings["index.default_pipeline"] = pipelineID
		properties["message"] = gin.H{"type": "text", "index": false}
		pipeline = ruleAuditArchivePipeline(key)
	}
	template := gin.H{"index_patterns": []string{stream}, "priority": 300, "data_stream": gin.H{},
		"_meta":    owner,
		"template": gin.H{"mappings": gin.H{"dynamic": false, "properties": properties}, "settings": settings}}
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

func ruleAuditArchivePipeline(key string) gin.H {
	// Verify the kernel SYSCALL key without letting ingest overwrite the
	// supplied identity. Painless exposes the String overload of indexOf.
	reject := func(name string, config gin.H) gin.H {
		config["on_failure"] = []gin.H{{"drop": gin.H{}}}
		return gin.H{name: config}
	}
	processors := []gin.H{
		{"drop": gin.H{"if": "ctx.audit_archive_key != '" + key + "'", "tag": "reject_wrong_key"}},
		reject("grok", gin.H{"field": "audit_archive_event", "patterns": []string{`^(?<audit_archive_epoch>[0-9]{1,14}\.[0-9]{3}):[0-9]{1,20}\z`}}),
		reject("grok", gin.H{"field": "audit_archive_host_id", "patterns": []string{`^[1-9][0-9]{0,18}\z`}}),
		reject("script", gin.H{"lang": "painless", "params": gin.H{
			"key": key, "newline": "\n", "enrichment_separator": "\x1d", "tab": "\t",
		}, "source": verifyRuleAuditMessage}),
		reject("date", gin.H{"field": "audit_archive_epoch", "formats": []string{"UNIX_MS"}}),
		{"remove": gin.H{"field": "audit_archive_epoch"}},
	}
	// Reject bad identities before parsing; an adapter failure must not
	// silently discard an otherwise valid archive event.
	return gin.H{"processors": append(processors, ruleAuditOfficialProcessors()...)}
}

const verifyRuleAuditMessage = `
if (!(ctx.message instanceof String)) { throw new IllegalArgumentException('missing audit records'); }
String marker = ' msg=audit(' + ctx.audit_archive_event + '):';
String keyField = 'key="' + params.key + '"';
String enrichmentSeparator = params.enrichment_separator;
String tab = params.tab;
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
    int enrichment = line.indexOf(enrichmentSeparator);
    String raw = (enrichment < 0 ? line : line.substring(0, enrichment)).trim();
    if (matched || !(raw.endsWith(' ' + keyField) || raw.endsWith(tab + keyField))) {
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
	Event   string                   `json:"audit_archive_event"`
	Time    string                   `json:"@timestamp"`
	Message string                   `json:"message"`
	Key     string                   `json:"audit_archive_key"`
	HostID  string                   `json:"audit_archive_host_id"`
	Command *auditevent.CommandEvent `json:"command_event"`
}

func (handler *Handler) searchAuditArchive(ctx context.Context, cluster elasticsearchCluster, stream string, scope []gin.H, source []string) ([]auditArchiveRecord, error) {
	hits, err := handler.searchAuditArchivePage(ctx, cluster, stream, gin.H{"filter": scope}, source, auditArchiveMaxHits+1)
	if len(hits) > auditArchiveMaxHits {
		return nil, apperror.New(400, "归档结果超过上限，请缩小时间范围")
	}
	return hits, err
}

func (handler *Handler) searchAuditArchivePage(ctx context.Context, cluster elasticsearchCluster, stream string, scope gin.H, source []string, size int) ([]auditArchiveRecord, error) {
	body := gin.H{"query": gin.H{"bool": scope}, "_source": source, "size": size}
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
	out := make([]auditArchiveRecord, 0, len(result.Hits.Records))
	for _, hit := range result.Hits.Records {
		if hit.Source.Event == "" {
			return nil, errors.New("归档记录缺少事件编号，请检查归档解析")
		}
		out = append(out, hit.Source)
	}
	return out, nil
}

func (handler *Handler) ruleAuditArchiveEventRecords(ctx context.Context, cluster elasticsearchCluster, stream string, id int64, key string, from, to time.Time, events []string, command bool) ([]auditArchiveRecord, error) {
	hostID := strconv.FormatInt(id, 10)
	scope := []gin.H{
		{"term": gin.H{"audit_archive_host_id": hostID}},
		{"term": gin.H{"audit_archive_key": key}},
		{"range": gin.H{"@timestamp": gin.H{"gte": from.UTC(), "lte": to.UTC()}}},
	}
	if len(events) != 0 {
		scope = append(scope, gin.H{"terms": gin.H{"audit_archive_event": events}})
	}
	source := []string{"audit_archive_event", "@timestamp", "audit_archive_host_id", "audit_archive_key"}
	if command {
		source = append(source, "command_event")
	} else {
		source = append(source, "message")
	}
	hits, err := handler.searchAuditArchive(ctx, cluster, stream, scope, source)
	if err != nil {
		return nil, err
	}
	for _, hit := range hits {
		stamp, err := time.Parse(time.RFC3339Nano, hit.Time)
		if err != nil || stamp.Before(from) || stamp.After(to) || !auditArchiveEventID.MatchString(hit.Event) ||
			hit.HostID != hostID || hit.Key != key || !validArchivePayload(hit, stamp, command) {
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

func (handler *Handler) auditArchiveEventRecords(ctx context.Context, cluster elasticsearchCluster, stream string, id int64, key string, from, to time.Time, selected []string) ([]auditArchiveRecord, error) {
	host := gin.H{"term": gin.H{"audit_archive_host_id": strconv.FormatInt(id, 10)}}
	window := gin.H{"range": gin.H{"@timestamp": gin.H{"gte": from.UTC(), "lte": to.UTC()}}}
	scope := []gin.H{host, window, {"term": gin.H{"audit_archive_key": key}}}
	if len(selected) != 0 {
		scope = append(scope, gin.H{"terms": gin.H{"audit_archive_event": selected}})
	}
	hits, err := handler.searchAuditArchive(ctx, cluster, stream, scope, []string{"audit_archive_event"})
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
	key, hasKey := c.GetQuery("key")
	keys := c.QueryArray("keys")
	cursor, event := c.Query("cursor"), c.Query("event")
	from, first := time.Parse(time.RFC3339, c.Query("from"))
	to, last := time.Parse(time.RFC3339, c.Query("to"))
	combined := len(keys) != 0
	if id < 1 || first != nil || last != nil || !to.After(from) ||
		(combined && (hasKey || event != "" || !validCombinedAuditKeys(keys))) ||
		(!combined && !auditArchiveKey.MatchString(key)) {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	if to.Sub(from) > auditArchiveMaxRange {
		response.Error(c, apperror.New(400, "归档审计日志查询范围不得超过 366 天"))
		return
	}
	ctx := c.Request.Context()
	claims, ok := identity.ClaimsFromContext(c)
	if !ok {
		response.Error(c, apperror.ErrTokenInvalid)
		return
	}
	var result gin.H
	var err error
	if combined {
		slices.Sort(keys)
		result, err = handler.auditArchiveList(ctx, id, keys, from, to, cursor, true)
	} else {
		keys = []string{key}
		result, err = handler.auditArchiveResult(ctx, id, key, from, to, cursor, event)
	}
	slog.InfoContext(ctx, "Linux audit archive queried", "actor", claims.Username, "host_id", id, "audit_keys", keys, "from", from, "to", to, "success", err == nil)
	if err != nil {
		response.Error(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, result)
}

type auditArchiveProfile struct {
	ruleType string
	preset   string
}

func (handler *Handler) auditArchiveRoutes(ctx context.Context, id int64, key string, raw bool) ([]db.ListLinuxAuditArchiveRoutesRow, auditArchiveProfile, error) {
	var profile auditArchiveProfile
	q := db.New(handler.db)
	// Archived events and routes use the asset ID; task names are historical Agent identities.
	rule, err := q.GetLinuxAuditArchiveRuleType(ctx, db.GetLinuxAuditArchiveRuleTypeParams{AuditKey: key, HostID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, profile, apperror.New(404, "该主机没有对应的规则下发历史")
	}
	if err != nil {
		return nil, profile, err
	}
	ruleType := rule.RuleType
	profile = auditArchiveProfile{ruleType: ruleType, preset: auditevent.PermissionPreset(rule.RuleConfig)}
	if raw && !auditevent.SupportsRawEvents(ruleType) {
		return nil, profile, apperror.New(409, "该规则类型不支持查询原始审计事件")
	}
	if !auditevent.SupportsArchive(ruleType) || ruleType == auditevent.PermissionRuleType && profile.preset == "" {
		return nil, profile, apperror.New(409, "该规则类型或预设不支持查询归档事件")
	}
	routes, err := q.ListLinuxAuditArchiveRoutes(ctx, db.ListLinuxAuditArchiveRoutesParams{HostID: id, AuditKey: key})
	if err != nil {
		return nil, profile, err
	}
	if ruleType == auditevent.CommandRuleType || ruleType == auditevent.PermissionRuleType {
		// Host-level legacy streams never carried these typed rules.
		routes = slices.DeleteFunc(routes, func(route db.ListLinuxAuditArchiveRoutesRow) bool { return route.RuleID == 0 })
	}
	if len(routes) == 0 {
		return nil, profile, apperror.New(404, "该主机未配置过审计归档")
	}
	if len(routes) > 20 {
		return nil, profile, apperror.New(409, "该主机的历史归档流过多，请联系管理员")
	}
	for _, route := range routes {
		if !auditArchiveStreamName.MatchString(route.Stream) || !strings.Contains(route.Stream, "-host-audit-") {
			return nil, profile, errors.New("无效的归档流归属")
		}
	}
	return routes, profile, nil
}
