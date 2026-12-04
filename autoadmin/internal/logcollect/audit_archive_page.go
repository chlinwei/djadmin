package logcollect

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/gin-gonic/gin"
)

const (
	auditArchivePageSize   = 50
	combinedAuditMaxKeys   = 8
	combinedAuditMaxRoutes = 24
)

func validCombinedAuditKeys(keys []string) bool {
	if len(keys) == 0 || len(keys) > combinedAuditMaxKeys {
		return false
	}
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if !auditArchiveKey.MatchString(k) || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

type archiveEventSortKey struct {
	Time  int64  `json:"stamp"`
	Event string `json:"event"`
	Rule  string `json:"rule,omitempty"`
}

func (k archiveEventSortKey) valid(from, to time.Time) bool {
	stamp, ok := auditevent.Time(k.Event)
	return ok && auditArchiveEventID.MatchString(k.Event) && k.Time == stamp.UnixMilli() && !stamp.Before(from) && !stamp.After(to)
}

type archiveEventCursor struct {
	Scope string              `json:"scope"`
	After archiveEventSortKey `json:"after"`
}

func (handler *Handler) archivePageKeys(ctx context.Context, cluster elasticsearchCluster, stream string, id int64, key string, from, to time.Time, after *archiveEventSortKey, combined bool) ([]archiveEventSortKey, error) {
	// Composite buckets collapse duplicate indexed copies and expose the same
	// timestamp/event ordering in every historical stream and cluster.
	sources := []gin.H{
		{"stamp": gin.H{"date_histogram": gin.H{"field": "@timestamp", "fixed_interval": "1ms", "order": "desc"}}},
		{"event": gin.H{"terms": gin.H{"field": "audit_archive_event", "order": "desc"}}},
	}
	if combined {
		// The requested key is fixed by the filter, but still must be in the
		// composite order so equal event IDs in different rules cross pages safely.
		sources = append(sources, gin.H{"rule": gin.H{"terms": gin.H{"field": "audit_archive_key", "order": "desc"}}})
	}
	composite := gin.H{"size": auditArchivePageSize + 1, "sources": sources}
	if after != nil {
		composite["after"] = after
	}
	body := gin.H{"size": 0, "track_total_hits": false, "query": gin.H{"bool": gin.H{"filter": []gin.H{
		{"term": gin.H{"audit_archive_host_id": strconv.FormatInt(id, 10)}},
		{"term": gin.H{"audit_archive_key": key}},
		{"range": gin.H{"@timestamp": gin.H{"gte": from.UTC(), "lte": to.UTC()}}},
	}}}, "aggs": gin.H{"events": gin.H{"composite": composite}}}
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, stream+"/_search?allow_partial_search_results=false", body)
	if err != nil {
		return nil, err
	}
	var result struct {
		TimedOut     *bool                 `json:"timed_out"`
		Shards       struct{ Failed *int } `json:"_shards"`
		Aggregations struct {
			Events struct {
				Buckets []struct{ Key archiveEventSortKey } `json:"buckets"`
			} `json:"events"`
		} `json:"aggregations"`
	}
	buckets := &result.Aggregations.Events.Buckets
	if err := json.Unmarshal(raw, &result); err != nil || result.TimedOut == nil || *result.TimedOut ||
		result.Shards.Failed == nil || *result.Shards.Failed != 0 || *buckets == nil || len(*buckets) > auditArchivePageSize+1 {
		return nil, errors.New("归档查询未返回完整结果，请重试")
	}
	keys := make([]archiveEventSortKey, 0, len(*buckets))
	for _, bucket := range *buckets {
		if !bucket.Key.valid(from, to) || combined && bucket.Key.Rule != key || !combined && bucket.Key.Rule != "" ||
			after != nil && compareArchiveKeys(bucket.Key, *after) <= 0 ||
			len(keys) != 0 && compareArchiveKeys(bucket.Key, keys[len(keys)-1]) <= 0 {
			return nil, errors.New("审计归档记录缺少有效的事件编号或时间")
		}
		keys = append(keys, bucket.Key)
	}
	return keys, nil
}

func mergeArchivePage(perRoute [][]archiveEventSortKey) ([]archiveEventSortKey, map[archiveEventSortKey]int, bool) {
	owners := make(map[archiveEventSortKey]int)
	var keys []archiveEventSortKey
	for route, bucket := range perRoute {
		for _, k := range bucket {
			if _, exists := owners[k]; !exists {
				owners[k] = route
				keys = append(keys, k)
			}
		}
	}
	slices.SortFunc(keys, compareArchiveKeys)
	return keys[:min(len(keys), auditArchivePageSize)], owners, len(keys) > auditArchivePageSize
}

func compareArchiveKeys(a, b archiveEventSortKey) int {
	if a.Time != b.Time {
		return cmp.Compare(b.Time, a.Time)
	}
	if a.Event != b.Event {
		return cmp.Compare(b.Event, a.Event)
	}
	return cmp.Compare(b.Rule, a.Rule)
}

func (handler *Handler) archiveRouteRecords(ctx context.Context, cluster elasticsearchCluster, route db.ListLinuxAuditArchiveRoutesRow, id int64, key string, from, to time.Time, events []string, command bool) ([]auditArchiveRecord, error) {
	if route.RuleID == 0 {
		return handler.auditArchiveEventRecords(ctx, cluster, route.Stream, id, key, from, to, events)
	}
	return handler.ruleAuditArchiveEventRecords(ctx, cluster, route.Stream, id, key, from, to, events, command)
}

func (handler *Handler) auditArchiveResult(ctx context.Context, id int64, key string, from, to time.Time, cursor, event string) (gin.H, error) {
	if event == "" {
		return handler.auditArchiveList(ctx, id, []string{key}, from, to, cursor, false)
	}
	stamp, valid := auditevent.Time(event)
	if cursor != "" || !valid || !auditArchiveEventID.MatchString(event) || stamp.Before(from) || stamp.After(to) {
		return nil, apperror.ErrInvalidRequest
	}
	host, err := db.New(handler.db).GetHost(ctx, id)
	if err != nil {
		return nil, err
	}
	routes, _, err := handler.auditArchiveRoutes(ctx, id, host.InstanceName.String, key, true)
	if err != nil {
		return nil, err
	}
	clusters := make(map[int64]elasticsearchCluster)
	for _, route := range routes {
		cluster, err := handler.auditReadCluster(ctx, clusters, route.ClusterID)
		if err != nil {
			return nil, err
		}
		records, err := handler.archiveRouteRecords(ctx, cluster, route, id, key, from, to, []string{event}, false)
		if err != nil {
			return nil, err
		}
		if raw := archiveEventMessages(records, route.RuleID != 0)[event]; raw != "" {
			return gin.H{"output": raw}, nil
		}
	}
	return nil, apperror.New(404, "未找到该归档事件")
}

func (handler *Handler) auditReadCluster(ctx context.Context, clusters map[int64]elasticsearchCluster, id int64) (elasticsearchCluster, error) {
	if cluster, ok := clusters[id]; ok {
		return cluster, nil
	}
	cluster, err := handler.loadElasticsearchClusterByID(ctx, id)
	if err == nil {
		clusters[id] = cluster
	}
	return cluster, err
}

type archiveQueryRoute struct {
	db.ListLinuxAuditArchiveRoutesRow
	key string
	auditArchiveProfile
}

type combinedArchiveEvent struct {
	Key      string                   `json:"key"`
	RuleType string                   `json:"rule_type"`
	Summary  *auditevent.Summary      `json:"summary,omitempty"`
	Command  *auditevent.CommandEvent `json:"command,omitempty"`
}

func (handler *Handler) auditArchiveList(ctx context.Context, id int64, requested []string, from, to time.Time, cursor string, combined bool) (gin.H, error) {
	scopeKeys := strings.Join(requested, ",")
	if combined {
		scopeKeys = "keys:" + scopeKeys
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%s/%s", id, scopeKeys, from.UTC().Format(time.RFC3339Nano), to.UTC().Format(time.RFC3339Nano)))))
	var after *archiveEventSortKey
	if cursor != "" {
		if len(cursor) > 320 {
			return nil, apperror.ErrInvalidRequest
		}
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		var parsed archiveEventCursor
		if err != nil || json.Unmarshal(raw, &parsed) != nil || parsed.Scope != scope || !parsed.After.valid(from, to) ||
			combined && !slices.Contains(requested, parsed.After.Rule) || !combined && parsed.After.Rule != "" {
			return nil, apperror.New(400, "归档游标无效，请重新查询")
		}
		after = &parsed.After
	}
	host, err := db.New(handler.db).GetHost(ctx, id)
	if err != nil {
		return nil, err
	}
	// Validate every requested rule before making any Elasticsearch queries.
	var routes []archiveQueryRoute
	for _, key := range requested {
		rows, profile, err := handler.auditArchiveRoutes(ctx, id, host.InstanceName.String, key, false)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			routes = append(routes, archiveQueryRoute{row, key, profile})
		}
	}
	if combined && len(routes) > combinedAuditMaxRoutes {
		return nil, apperror.New(409, "历史归档查询范围过大，请减少规则数量")
	}
	clusters := make(map[int64]elasticsearchCluster)
	buckets := make([][]archiveEventSortKey, len(routes))
	for i, route := range routes {
		cluster, err := handler.auditReadCluster(ctx, clusters, route.ClusterID)
		if err != nil {
			return nil, err
		}
		buckets[i], err = handler.archivePageKeys(ctx, cluster, route.Stream, id, route.key, from, to, after, combined)
		if err != nil {
			return nil, err
		}
	}
	keys, owners, more := mergeArchivePage(buckets)
	byRoute := make([][]archiveEventSortKey, len(routes))
	for _, k := range keys {
		i := owners[k]
		byRoute[i] = append(byRoute[i], k)
	}
	events := make(map[archiveEventSortKey]combinedArchiveEvent, len(keys))
	for i, route := range routes {
		isCommand := route.ruleType == auditevent.CommandRuleType
		selected := byRoute[i]
		for start := 0; start < len(selected); start += 8 {
			chunk := selected[start:min(start+8, len(selected))]
			ids := make([]string, len(chunk))
			for j, k := range chunk {
				ids[j] = k.Event
			}
			records, err := handler.archiveRouteRecords(ctx, clusters[route.ClusterID], route.ListLinuxAuditArchiveRoutesRow, id, route.key, from, to, ids, isCommand)
			if err != nil {
				return nil, err
			}
			if isCommand {
				projections := make(map[string]*auditevent.CommandEvent, len(records))
				for _, record := range records {
					projections[record.Event] = record.Command
				}
				for _, k := range chunk {
					command := projections[k.Event]
					if command == nil {
						return nil, errors.New("归档命令事件已变化，请重新查询")
					}
					events[k] = combinedArchiveEvent{Key: route.key, RuleType: route.ruleType, Command: command}
				}
				continue
			}
			messages := archiveEventMessages(records, route.RuleID != 0)
			for _, k := range chunk {
				raw := messages[k.Event]
				if raw == "" {
					return nil, errors.New("归档事件原文已变化，请重新查询")
				}
				summary := auditevent.RawSummary(k.Event, time.UnixMilli(k.Time).UTC(), route.ruleType, route.preset)
				for _, parsed := range auditevent.SummariesForRawRule(raw, route.ruleType, route.preset) {
					if parsed.ID == k.Event {
						summary = parsed
						break
					}
				}
				events[k] = combinedArchiveEvent{Key: route.key, RuleType: route.ruleType, Summary: &summary}
			}
		}
	}
	var next string
	if more {
		raw, err := json.Marshal(archiveEventCursor{Scope: scope, After: keys[len(keys)-1]})
		if err != nil {
			return nil, err
		}
		next = base64.RawURLEncoding.EncodeToString(raw)
	}
	if combined {
		page := make([]combinedArchiveEvent, 0, len(keys))
		for _, k := range keys {
			page = append(page, events[k])
		}
		return gin.H{"events": page, "next_cursor": next}, nil
	}
	if routes[0].ruleType == auditevent.CommandRuleType {
		page := make([]auditevent.CommandEvent, 0, len(keys))
		for _, k := range keys {
			page = append(page, *events[k].Command)
		}
		return gin.H{"events": page, "next_cursor": next}, nil
	}
	page := make([]auditevent.Summary, 0, len(keys))
	for _, k := range keys {
		page = append(page, *events[k].Summary)
	}
	return gin.H{"events": page, "next_cursor": next}, nil
}

func archiveEventMessages(records []auditArchiveRecord, grouped bool) map[string]string {
	raw := make(map[string]*strings.Builder)
	for _, record := range records {
		if record.Message == "" {
			continue
		}
		output := raw[record.Event]
		if output == nil {
			output = new(strings.Builder)
			raw[record.Event] = output
		} else {
			if grouped {
				continue
			}
			output.WriteByte('\n')
		}
		output.WriteString(record.Message)
	}
	out := make(map[string]string, len(raw))
	for event, output := range raw {
		out[event] = output.String()
	}
	return out
}
