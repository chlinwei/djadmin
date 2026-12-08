package logcollect

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"autoadmin/internal/api/response"

	"github.com/gin-gonic/gin"
)

type sshLoginTrendBucket struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Success int64     `json:"success"`
	Failure int64     `json:"failure"`
}

type sshLoginRank struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

type sshLoginStatistics struct {
	Configured bool                  `json:"configured"`
	Success    int64                 `json:"success"`
	Failure    int64                 `json:"failure"`
	Trend      []sshLoginTrendBucket `json:"trend"`
	SourceIPs  []sshLoginRank        `json:"source_ips"`
	Hosts      []sshLoginRank        `json:"hosts"`
}

func sshLoginInterval(elapsed time.Duration) time.Duration {
	for _, step := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
		if elapsed <= 96*step {
			return step
		}
	}
	return 7 * 24 * time.Hour
}

func (filter sshLoginFilter) statisticsBody(scope sshLoginScope, step time.Duration) gin.H {
	filter.Outcome = ""
	success := gin.H{"filter": gin.H{"term": gin.H{"event.outcome": "success"}}}
	terms := func(field string) gin.H { return gin.H{"terms": gin.H{"field": field, "size": 10}} }
	return gin.H{
		"size": 0, "track_total_hits": false, "query": filter.searchQuery(scope),
		"aggs": gin.H{
			"success": success,
			"failure": gin.H{
				"filter": gin.H{"term": gin.H{"event.outcome": "failure"}},
				"aggs":   gin.H{"source_ips": terms("source.ip"), "hosts": terms(sshLoginHostField)},
			},
			"trend": gin.H{
				"date_histogram": gin.H{"field": "@timestamp", "fixed_interval": strconv.FormatInt(step.Milliseconds(), 10) + "ms", "min_doc_count": 1},
				"aggs":           gin.H{"success": success},
			},
		},
	}
}

func (stats *sshLoginStatistics) decode(raw []byte, scope sshLoginScope, filter sshLoginFilter, step time.Duration) error {
	type count struct {
		DocCount *int64 `json:"doc_count"`
	}
	type term struct {
		count
		Key string `json:"key"`
	}
	var result struct {
		TimedOut *bool                        `json:"timed_out"`
		Shards   struct{ Failed, Total *int } `json:"_shards"`
		Aggs     *struct {
			Success count
			Failure struct {
				count
				SourceIPs struct{ Buckets []term } `json:"source_ips"`
				Hosts     struct{ Buckets []term }
			}
			Trend struct {
				Buckets []struct {
					count
					Key     *int64
					Success count
				}
			}
		} `json:"aggregations"`
	}
	incomplete := errors.New("Elasticsearch 未返回完整的 SSH 登录统计")
	if err := json.Unmarshal(raw, &result); err != nil || result.TimedOut == nil || *result.TimedOut ||
		result.Shards.Failed == nil || *result.Shards.Failed != 0 {
		return incomplete
	}
	aggs := result.Aggs
	if aggs == nil && result.Shards.Total != nil && *result.Shards.Total == 0 {
		return nil
	}
	valid := func(n *int64) bool { return n != nil && *n >= 0 }
	if aggs == nil || !valid(aggs.Success.DocCount) || !valid(aggs.Failure.DocCount) || aggs.Trend.Buckets == nil ||
		aggs.Failure.SourceIPs.Buckets == nil || aggs.Failure.Hosts.Buckets == nil {
		return incomplete
	}
	stats.Success, stats.Failure = *aggs.Success.DocCount, *aggs.Failure.DocCount
	var previousEnd time.Time
	var success, failure int64
	for _, bucket := range aggs.Trend.Buckets {
		if bucket.Key == nil || !valid(bucket.DocCount) || !valid(bucket.Success.DocCount) || *bucket.Success.DocCount > *bucket.DocCount {
			return incomplete
		}
		start := time.UnixMilli(*bucket.Key).UTC()
		end := start.Add(step).Add(-time.Millisecond)
		if start.Before(previousEnd) || end.Before(filter.From.Truncate(time.Millisecond)) || start.After(filter.To) {
			return incomplete
		}
		previousEnd = end
		// The audit endpoint uses inclusive bounds; stop at the final millisecond in this bucket.
		from, to := start, end
		if from.Before(filter.From) {
			from = filter.From
		}
		if to.After(filter.To) {
			to = filter.To
		}
		ok, failed := *bucket.Success.DocCount, *bucket.DocCount-*bucket.Success.DocCount
		stats.Trend = append(stats.Trend, sshLoginTrendBucket{from, to, ok, failed})
		success, failure = success+ok, failure+failed
	}
	if success != stats.Success || failure != stats.Failure {
		return incomplete
	}
	for _, row := range aggs.Failure.SourceIPs.Buckets {
		ip, err := netip.ParseAddr(row.Key)
		if err != nil || ip.Zone() != "" || !valid(row.DocCount) {
			return incomplete
		}
		stats.SourceIPs = append(stats.SourceIPs, sshLoginRank{row.Key, row.Key, *row.DocCount})
	}
	for _, row := range aggs.Failure.Hosts.Buckets {
		name, allowed := scope.hostNames[row.Key]
		if !allowed || !valid(row.DocCount) {
			return incomplete
		}
		if name == "" {
			name = "#" + row.Key
		}
		stats.Hosts = append(stats.Hosts, sshLoginRank{row.Key, name, *row.DocCount})
	}
	return nil
}

func (handler *Handler) SSHLoginStatistics(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		response.BusinessError(c, 400, "查询参数格式无效", nil)
		return
	}
	filter, err := parseSSHLoginFilter(query)
	if err != nil {
		response.BusinessError(c, 400, err.Error(), nil)
		return
	}
	ctx := c.Request.Context()
	scope, err := handler.loadSSHLoginScope(ctx, filter)
	if err != nil {
		response.Error(c, err)
		return
	}
	stats := sshLoginStatistics{Configured: len(scope.hostIDs) != 0, Trend: []sshLoginTrendBucket{}, SourceIPs: []sshLoginRank{}, Hosts: []sshLoginRank{}}
	if stats.Configured {
		step := sshLoginInterval(filter.To.Sub(filter.From))
		raw, err := handler.requestSSHLoginSearch(ctx, scope, filter.statisticsBody(scope, step))
		if err == nil {
			err = stats.decode(raw, scope, filter, step)
		}
		if err != nil {
			// Do not log raw Elasticsearch responses containing authentication data.
			slog.WarnContext(ctx, "SSH login statistics query failed", "cluster_id", scope.clusterID)
			response.BusinessError(c, 502, "SSH 登录统计查询失败，请稍后重试", nil)
			return
		}
	}
	response.Success(c, stats)
}
