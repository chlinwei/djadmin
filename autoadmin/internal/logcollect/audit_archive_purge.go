package logcollect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
)

func (handler *Handler) PurgeRuleAuditArchive(ctx context.Context, q *db.Queries, ruleID int64) error {
	// A reconciliation using an earlier view of the bindings may still
	// be provisioning a stream even though the rule now has no assignments.
	if !handler.auditArchivePurge.TryLock() {
		return apperror.New(409, "正在处理归档同步或删除，请稍后重试")
	}
	defer handler.auditArchivePurge.Unlock()
	unowned, err := q.CountLinuxAuditUnownedPurgeRoutes(ctx, ruleID)
	if err != nil {
		return err
	}
	if unowned != 0 {
		return apperror.New(409, "存在无法核实归属的归档流，未永久删除规则")
	}
	streams, err := q.ListLinuxAuditRulePurgeStreams(ctx, ruleID)
	if err != nil {
		return err
	}
	legacy, err := q.ListLinuxAuditRuleLegacyPurgeRoutes(ctx, ruleID)
	if err != nil {
		return err
	}
	if len(legacy) > 0 {
		keys, err := q.ListLinuxAuditRuleVersionKeys(ctx, ruleID)
		if err != nil {
			return err
		}
		for _, route := range legacy {
			if err := handler.purgeSharedAuditArchive(ctx, route, keys); err != nil {
				return fmt.Errorf("清理共享归档 %s: %w", route.Stream, err)
			}
		}
	}
	for _, stream := range streams {
		if err := handler.purgeOwnedAuditArchive(ctx, stream, ruleID); err != nil {
			return fmt.Errorf("清理规则归档 %s: %w", stream.Stream, err)
		}
	}
	return nil
}

func (handler *Handler) purgeOwnedAuditArchive(ctx context.Context, target db.ListLinuxAuditRulePurgeStreamsRow, ruleID int64) error {
	stream := target.Stream
	if !validAuditPurgeStream(stream) || !strings.HasSuffix(stream, "-r"+strconv.FormatInt(ruleID, 10)) {
		return errors.New("归档流名称与规则不匹配")
	}
	cluster, err := handler.loadElasticsearchClusterByID(ctx, target.ClusterID)
	if err != nil {
		return err
	}
	return handler.deleteOwnedAuditStream(ctx, cluster, stream, ruleAuditArchiveOwner(ruleID, target.EnvironmentID))
}

func (handler *Handler) deleteOwnedAuditStream(ctx context.Context, cluster elasticsearchCluster, stream string, owner map[string]string) error {
	exists, err := handler.auditArchiveStreamExists(ctx, cluster, stream)
	if err != nil {
		return err
	}
	owned, err := handler.checkRuleAuditTemplate(ctx, cluster, stream, owner)
	if err != nil {
		return err
	}
	if !owned {
		if !exists {
			return nil
		}
		return errors.New("归档流缺少可验证的规则归属")
	}
	// Keep an exact, data-free template so Filebeat retries buffered before
	// revocation cannot auto-create the same name under the generic template.
	if err := handler.putAuditArchiveResource(ctx, cluster, "_index_template/"+stream+"-template", gin.H{
		"index_patterns": []string{stream}, "priority": 300, "data_stream": gin.H{},
		"allow_auto_create": false, "_meta": owner,
	}); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	deleted, err := handler.elasticsearchRequest(ctx, cluster, http.MethodDelete, "_data_stream/"+stream, nil)
	if archivePurgeNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if deleted["acknowledged"] != true {
		return errors.New("Elasticsearch 未确认删除归档流")
	}
	return nil
}

func validAuditPurgeStream(stream string) bool {
	return auditArchiveStreamName.MatchString(stream) && strings.Contains(stream, "-host-audit-")
}

func archivePurgeNotFound(err error) bool {
	var upstream *elasticsearchHTTPError
	return errors.As(err, &upstream) && upstream.code == http.StatusNotFound
}

func (handler *Handler) purgeSharedAuditArchive(ctx context.Context, route db.ListLinuxAuditRuleLegacyPurgeRoutesRow, keys []string) error {
	if !validAuditPurgeStream(route.Stream) || strings.Contains(route.Stream, "--") || route.HostID < 1 {
		return errors.New("共享归档流身份无效")
	}
	cluster, err := handler.loadElasticsearchClusterByID(ctx, route.ClusterID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if !auditArchiveKey.MatchString(key) {
			return errors.New("审计键无效")
		}
		if err := handler.deleteSharedAuditEvents(ctx, cluster, route.Stream, strconv.FormatInt(route.HostID, 10), key); err != nil {
			return err
		}
	}
	return nil
}

func (handler *Handler) deleteSharedAuditEvents(ctx context.Context, cluster elasticsearchCluster, stream, host, key string) error {
	const batchSize = 128
	hostFilter := gin.H{"term": gin.H{"audit_archive_host_id": host}}
	keyFilter := gin.H{"term": gin.H{"audit_archive_key": key}}
	target := gin.H{"filter": []gin.H{hostFilter, keyFilter}}
	for {
		hits, err := handler.searchAuditArchivePage(ctx, cluster, stream, target, []string{"audit_archive_event"}, batchSize)
		if archivePurgeNotFound(err) {
			return nil
		}
		if err != nil || len(hits) == 0 {
			return err
		}
		events := make(map[string]bool, len(hits))
		ids := make([]string, 0, len(hits))
		for _, hit := range hits {
			if !auditArchiveEventID.MatchString(hit.Event) {
				return errors.New("历史归档缺少有效事件标识")
			}
			if !events[hit.Event] {
				ids = append(ids, hit.Event)
				events[hit.Event] = true
			}
		}
		eventFilter := func(values []string) gin.H { return gin.H{"terms": gin.H{"audit_archive_event": values}} }
		hasKey := gin.H{"exists": gin.H{"field": "audit_archive_key"}}
		otherKeys, err := handler.otherSharedAuditEvents(ctx, cluster, stream, gin.H{
			"filter": []gin.H{hostFilter, eventFilter(ids), hasKey}, "must_not": keyFilter,
		}, len(ids))
		if err != nil {
			return err
		}
		for _, event := range otherKeys {
			delete(events, event)
		}
		unshared := make([]string, 0, len(events))
		for _, id := range ids {
			if events[id] {
				unshared = append(unshared, id)
			}
		}
		// Delete unkeyed companions first, preserving entries shared with
		// other rules and leaving keyed records as a retry anchor.
		if len(unshared) > 0 {
			if _, err := handler.deleteSharedAuditDocs(ctx, cluster, stream, gin.H{
				"filter": []gin.H{hostFilter, eventFilter(unshared)}, "must_not": hasKey,
			}); err != nil {
				return err
			}
		}
		deleted, err := handler.deleteSharedAuditDocs(ctx, cluster, stream, gin.H{"filter": []gin.H{hostFilter, keyFilter, eventFilter(ids)}})
		if err != nil {
			return err
		}
		if deleted == 0 {
			return errors.New("共享归档删除未取得进展，请重试")
		}
	}
}

func (handler *Handler) otherSharedAuditEvents(ctx context.Context, cluster elasticsearchCluster, stream string, scope gin.H, size int) ([]string, error) {
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, stream+"/_search?allow_partial_search_results=false", gin.H{
		"query": gin.H{"bool": scope}, "size": 0,
		"aggs": gin.H{"events": gin.H{"terms": gin.H{"field": "audit_archive_event", "size": size}}},
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		TimedOut *bool `json:"timed_out"`
		Shards   struct {
			Failed *int `json:"failed"`
		} `json:"_shards"`
		Aggregations struct {
			Events struct {
				Omitted *int `json:"sum_other_doc_count"`
				Buckets []struct {
					Key string `json:"key"`
				} `json:"buckets"`
			} `json:"events"`
		} `json:"aggregations"`
	}
	buckets := &result.Aggregations.Events
	if json.Unmarshal(raw, &result) != nil || result.TimedOut == nil || *result.TimedOut ||
		result.Shards.Failed == nil || *result.Shards.Failed != 0 || buckets.Omitted == nil || *buckets.Omitted != 0 || buckets.Buckets == nil {
		return nil, errors.New("无法完整确认共享审计事件归属")
	}
	out := make([]string, 0, len(buckets.Buckets))
	for _, bucket := range buckets.Buckets {
		out = append(out, bucket.Key)
	}
	return out, nil
}

func (handler *Handler) deleteSharedAuditDocs(ctx context.Context, cluster elasticsearchCluster, stream string, scope gin.H) (int64, error) {
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, stream+"/_delete_by_query?refresh=true&wait_for_completion=true", gin.H{
		"query": gin.H{"bool": scope},
	})
	if err != nil {
		return 0, err
	}
	var result struct {
		TimedOut         *bool             `json:"timed_out"`
		Deleted          *int64            `json:"deleted"`
		VersionConflicts *int64            `json:"version_conflicts"`
		Failures         []json.RawMessage `json:"failures"`
	}
	if json.Unmarshal(raw, &result) != nil || result.TimedOut == nil || *result.TimedOut || result.Deleted == nil ||
		result.VersionConflicts == nil || *result.VersionConflicts != 0 || result.Failures == nil || len(result.Failures) != 0 {
		return 0, errors.New("Elasticsearch 未确认共享归档文档全部删除")
	}
	return *result.Deleted, nil
}
