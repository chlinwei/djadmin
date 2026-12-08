package logcollect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
)

const (
	sshLoginDefaultPageSize = 50
	sshLoginResultWindow    = 10000
	sshLoginHostField       = "djadmin_ssh_host_id"
	sshLoginMaxRange        = 366 * 24 * time.Hour // Cover a full past year even when it includes leap day.
)

type sshLoginPagination struct {
	number, size int32
}

func parseSSHLoginPagination(query url.Values) (sshLoginPagination, error) {
	page := sshLoginPagination{number: 1, size: sshLoginDefaultPageSize}
	for _, field := range []struct {
		key string
		dst *int32
	}{{"pageNumber", &page.number}, {"pageSize", &page.size}} {
		if !query.Has(field.key) {
			continue
		}
		raw := query.Get(field.key)
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 || strings.Trim(raw, "0123456789") != "" {
			return page, fmt.Errorf("%s 必须为正十进制整数", field.key)
		}
		*field.dst = int32(n)
	}
	switch page.size {
	case 10, 20, 30, 50:
	default:
		return page, errors.New("pageSize 必须为 10、20、30 或 50")
	}
	if page.number > (sshLoginResultWindow-1)/page.size+1 {
		return page, errors.New("最多可翻阅前 10,000 条结果，请缩小查询范围")
	}
	return page, nil
}

type sshLoginFilter struct {
	From, To time.Time
	HostID   int64
	Account  string
	SourceIP string
	Outcome  string
}

func parseSSHLoginFilter(query url.Values) (sshLoginFilter, error) {
	from, fromErr := time.Parse(time.RFC3339, query.Get("from"))
	to, toErr := time.Parse(time.RFC3339, query.Get("to"))
	if fromErr != nil || toErr != nil || !from.Before(to) || to.Sub(from) > sshLoginMaxRange {
		return sshLoginFilter{}, errors.New("from、to 必须为 RFC3339 时间，且查询范围须大于零、不超过 366 天")
	}
	filter := sshLoginFilter{From: from.UTC(), To: to.UTC(), Account: query.Get("account")}
	if outcome := query.Get("outcome"); outcome != "" {
		if outcome != "success" && outcome != "failure" {
			return sshLoginFilter{}, errors.New("outcome 必须为 success 或 failure")
		}
		filter.Outcome = outcome
	}
	if query.Has("host_id") {
		raw := query.Get("host_id")
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 || strings.Trim(raw, "0123456789") != "" {
			return sshLoginFilter{}, errors.New("host_id 必须为正十进制整数")
		}
		filter.HostID = id
	}
	if raw := query.Get("source_ip"); raw != "" {
		ip, err := netip.ParseAddr(raw)
		if err != nil || ip.Zone() != "" {
			return sshLoginFilter{}, errors.New("source_ip 必须为 IPv4 或 IPv6 地址（不带区域标识）")
		}
		filter.SourceIP = ip.Unmap().String()
	}
	return filter, nil
}

type sshLoginScope struct {
	clusterID int64
	prefix    string
	hostNames map[string]string
	hostIDs   []string
}

func newSSHLoginScope(rows []db.ListSSHLoginSettingsRow, filter sshLoginFilter) (sshLoginScope, error) {
	scope := sshLoginScope{hostNames: make(map[string]string)}
	for _, row := range rows {
		if filter.HostID != 0 && row.HostID != filter.HostID {
			continue
		}
		// 保留停用、待应用和状态存疑的行；当前写入档位不限制历史读取。
		if row.HostID < 1 || row.ClusterID < 1 || !deletionIndexPrefix.MatchString(row.IndexPrefix) {
			return sshLoginScope{}, errors.New("无效的 SSH 登录历史存储配置")
		}
		if scope.clusterID == 0 {
			scope.clusterID, scope.prefix = row.ClusterID, row.IndexPrefix
		} else if scope.clusterID != row.ClusterID || scope.prefix != row.IndexPrefix {
			return sshLoginScope{}, errors.New("SSH 登录历史的集群或索引前缀不一致")
		}
		id := strconv.FormatInt(row.HostID, 10)
		scope.hostNames[id] = row.HostName
	}
	for id := range scope.hostNames {
		scope.hostIDs = append(scope.hostIDs, id)
	}
	return scope, nil
}

func (handler *Handler) loadSSHLoginScope(ctx context.Context, filter sshLoginFilter) (sshLoginScope, error) {
	rows, err := db.New(handler.db).ListSSHLoginSettings(ctx)
	if err != nil {
		return sshLoginScope{}, err
	}
	return newSSHLoginScope(rows, filter)
}

type sshLoginEvent struct {
	Time       time.Time `json:"time"`
	HostID     int64     `json:"host_id"`
	HostName   string    `json:"host_name"`
	Account    string    `json:"account"`
	SourceIP   string    `json:"source_ip"`
	Method     string    `json:"method"`
	PID        *int64    `json:"pid"`
	SourcePort *int      `json:"source_port"`
	Original   string    `json:"original"`
	Outcome    string    `json:"outcome"`
}

type sshLoginPage struct {
	Events       []sshLoginEvent `json:"results"`
	MatchedCount int64           `json:"matchedCount"`
	Configured   bool            `json:"configured"`
}

type sshLoginSearchHit struct {
	Source struct {
		Time   time.Time `json:"@timestamp"`
		HostID string    `json:"djadmin_ssh_host_id"`
		Event  struct{ Original, Outcome string }
		User   struct{ Name string }
		Source struct {
			IP   string
			Port *int
		}
		System struct {
			Auth struct{ SSH struct{ Method string } }
		}
		Process struct{ PID *int64 }
	} `json:"_source"`
}

func (filter sshLoginFilter) timeRange() gin.H {
	return gin.H{"range": gin.H{"@timestamp": gin.H{"gte": filter.From, "lte": filter.To}}}
}

func (filter sshLoginFilter) searchQuery(scope sshLoginScope) gin.H {
	filters := []gin.H{
		filter.timeRange(),
		{"term": gin.H{"event.action": "ssh_login"}},
		{"terms": gin.H{sshLoginHostField: scope.hostIDs}},
	}
	if filter.Outcome != "" {
		filters = append(filters, gin.H{"term": gin.H{"event.outcome": filter.Outcome}})
	} else {
		filters = append(filters, gin.H{"terms": gin.H{"event.outcome": []string{"success", "failure"}}})
	}
	if filter.Account != "" {
		filters = append(filters, gin.H{"term": gin.H{"user.name": filter.Account}})
	}
	if filter.SourceIP != "" {
		filters = append(filters, gin.H{"term": gin.H{"source.ip": filter.SourceIP}})
	}
	return gin.H{"bool": gin.H{"filter": filters}}
}

func (filter sshLoginFilter) searchBody(scope sshLoginScope, page sshLoginPagination) gin.H {
	offset := (page.number - 1) * page.size
	return gin.H{
		"from":             offset,
		"size":             min(page.size, sshLoginResultWindow-offset),
		"track_total_hits": true,
		"sort":             []gin.H{{"@timestamp": "desc"}, {"_doc": "asc"}},
		"_source":          []string{"@timestamp", sshLoginHostField, "event.original", "event.outcome", "user.name", "source.ip", "source.port", "system.auth.ssh.method", "process.pid"},
		"query":            filter.searchQuery(scope),
	}
}

func (handler *Handler) requestSSHLoginSearch(ctx context.Context, scope sshLoginScope, body gin.H) ([]byte, error) {
	cluster, err := handler.loadElasticsearchClusterByID(ctx, scope.clusterID)
	if err != nil {
		return nil, err
	}
	// Consistent replica selection reduces reordering of equal timestamps between page requests.
	path := scope.prefix + "-ssh-login-t*/_search?allow_no_indices=true&allow_partial_search_results=false&preference=djadmin-ssh-login"
	return handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, path, body)
}

func (handler *Handler) sshLoginSearch(ctx context.Context, scope sshLoginScope, filter sshLoginFilter, pagination sshLoginPagination, page *sshLoginPage) error {
	raw, err := handler.requestSSHLoginSearch(ctx, scope, filter.searchBody(scope, pagination))
	if err != nil {
		return err
	}
	var result struct {
		TimedOut *bool                 `json:"timed_out"`
		Shards   struct{ Failed *int } `json:"_shards"`
		Hits     struct {
			Total struct {
				Value    *int64
				Relation string
			}
			Hits []sshLoginSearchHit
		}
	}
	err = json.Unmarshal(raw, &result)
	offset := (pagination.number - 1) * pagination.size
	total := result.Hits.Total.Value
	if err != nil || result.TimedOut == nil || *result.TimedOut || result.Shards.Failed == nil || *result.Shards.Failed != 0 ||
		total == nil || *total < 0 || result.Hits.Total.Relation != "eq" || result.Hits.Hits == nil ||
		int64(len(result.Hits.Hits)) != max(0, min(int64(pagination.size), min(*total, sshLoginResultWindow)-int64(offset))) {
		return errors.New("Elasticsearch 未返回完整的 SSH 登录历史")
	}
	page.MatchedCount = *total
	for _, hit := range result.Hits.Hits {
		src := hit.Source
		name, allowed := scope.hostNames[src.HostID]
		if !allowed || src.Time.IsZero() {
			return errors.New("SSH 登录历史包含未授权主机或不完整的记录")
		}
		hostID, _ := strconv.ParseInt(src.HostID, 10, 64)
		page.Events = append(page.Events, sshLoginEvent{
			Time: src.Time.UTC(), HostID: hostID, HostName: name, Account: src.User.Name, SourceIP: src.Source.IP,
			Method: src.System.Auth.SSH.Method, PID: src.Process.PID, SourcePort: src.Source.Port, Original: src.Event.Original, Outcome: src.Event.Outcome,
		})
	}
	return nil
}

func (handler *Handler) SSHLoginEvents(c *gin.Context) {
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
	pagination, err := parseSSHLoginPagination(query)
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
	page := sshLoginPage{Events: []sshLoginEvent{}, Configured: len(scope.hostIDs) != 0}
	if page.Configured {
		err = handler.sshLoginSearch(ctx, scope, filter, pagination, &page)
		if err != nil {
			// Elasticsearch responses can contain authentication logs.
			slog.WarnContext(ctx, "SSH login history query failed", "cluster_id", scope.clusterID, "error_type", fmt.Sprintf("%T", err))
			response.BusinessError(c, 502, "SSH 登录历史查询失败，请稍后重试", nil)
			return
		}
	}
	response.PaginatedWith(c, page.Events, min(page.MatchedCount, sshLoginResultWindow), pagination.number, pagination.size,
		gin.H{"configured": page.Configured, "matchedCount": page.MatchedCount})
}

func (handler *Handler) SSHLoginHistoryHosts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// Historical events stay queryable even when collection is disabled or unconfirmed.
	hosts, err := db.New(handler.db).ListSSHLoginHistoryHosts(c.Request.Context())
	if err != nil {
		response.Error(c, err)
		return
	}
	if hosts == nil {
		hosts = []db.ListSSHLoginHistoryHostsRow{}
	}
	response.Success(c, hosts)
}
