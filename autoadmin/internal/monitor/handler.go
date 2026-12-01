package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/api/response"
	"autoadmin/internal/assets"
	"autoadmin/internal/automation"
	"autoadmin/internal/identity"
	"autoadmin/internal/logcollect"
	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
)

const defaultPrometheusBaseURL = "http://10.25.66.150:9999"

type Handler struct {
	db          *sql.DB
	client      *http.Client
	gateway     *agent.Gateway
	secrets     *assets.SecretEncryptor
	packageRoot string
	jobs        *automation.Handler
	// 目标安装缺少主机平台/架构信息时主动补采一次资产信息（由 assets 域注入，避免 monitor 反向依赖采集实现）。
	refreshHostInfo func(ctx context.Context, hostID int64) error
	// 采集目标的配置态评估（期望指纹 vs 已下发指纹）由日志采集域注入：主机列表要显示
	// 「配置状态」，但渲染采集配置的实现属于 logcollect。缺省时列表该列显示"未知"。
	evaluateLogConfigStates func(ctx context.Context, refs []logcollect.LogConfigTargetRef) (map[int64]logcollect.LogConfigState, error)
	// 告警通知的 SMTP 发信能力，缺省 sendSMTPMedia；单测可注入假实现。
	smtpSend          smtpSender
	maintenanceLookup func(context.Context, alertNotificationTarget, time.Time) ([]maintenanceWindowHit, error)
	activeDispatch    sync.Map
	notificationLocks [64]sync.Mutex
}

// SetHostInfoRefresher 注入主机资产补采能力（assets.Handler.RefreshHostInfoByID）。
func (handler *Handler) SetHostInfoRefresher(refresher func(ctx context.Context, hostID int64) error) {
	handler.refreshHostInfo = refresher
}

// SetLogConfigStateEvaluator 注入采集目标配置态评估能力（logcollect.Handler.EvaluateLogConfigStates）。
func (handler *Handler) SetLogConfigStateEvaluator(evaluator func(ctx context.Context, refs []logcollect.LogConfigTargetRef) (map[int64]logcollect.LogConfigState, error)) {
	handler.evaluateLogConfigStates = evaluator
}

// NewHandler 装配监控域 Handler。凭据加解密器与软件包根目录由调用方（router）统一构造后注入：
// 日志采集域（logcollect）同样需要这两者，集中构造可以保证两域指向同一份配置与同一个 media 目录。
func NewHandler(db *sql.DB, gateway *agent.Gateway, jobs *automation.Handler, secrets *assets.SecretEncryptor, packageRoot string) *Handler {
	handler := &Handler{db: db, client: &http.Client{Timeout: 8 * time.Second}, gateway: gateway, secrets: secrets, packageRoot: packageRoot, jobs: jobs}
	handler.smtpSend = handler.handlerSendSMTP
	handler.maintenanceLookup = handler.matchedMaintenanceWindows
	// 给历史 Filebeat 软件包补默认安装/卸载 Playbook（没配的补齐到软件包配置里）。
	handler.backfillFilebeatPackagePlaybooks()
	// 失联对账 ticker：单实例部署，进程内唯一 goroutine，随进程退出终止（无需优雅停止）。
	go handler.reconcileStaleAlertsLoop()
	return handler
}

// 告警模板是纯文本；转义后才能安全放入 HTML 部分。
func (handler *Handler) handlerSendSMTP(config map[string]any, subject, body string, recipients []string) (bool, string) {
	return handler.sendSMTPMessage(config, subject, body, templateHTMLBody(body), recipients)
}

func (handler *Handler) Summary(context *gin.Context) {
	summary, err := db.New(handler.db).CountMonitorTargetSummary(context)
	if err != nil {
		response.Error(context, err)
		return
	}
	total, managedEnabled, installSuccess, scrapeUp := summary.Total, summary.ManagedEnabled, summary.InstallSuccess, summary.ScrapeUp
	response.Success(context, gin.H{
		"module": "monitor", "name": "智能监控", "status": "ready",
		"message": "智能监控模块已就绪，可在此扩展告警、巡检与AI分析能力。",
		"targets": gin.H{"total": total, "managed_enabled": managedEnabled, "install_success": installSuccess, "scrape_up": scrapeUp},
	})
}

func (handler *Handler) PrometheusOverview(context *gin.Context) {
	baseURL, payload, err := handler.prometheusGet(context, "/api/v1/targets", url.Values{"state": {"active"}})
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	activeTargets, _ := payload.dataMap()["activeTargets"].([]any)
	up := 0
	for _, rawTarget := range activeTargets {
		target, _ := rawTarget.(map[string]any)
		if strings.EqualFold(fmt.Sprint(target["health"]), "up") {
			up++
		}
	}
	response.Success(context, gin.H{"status": "success", "prometheus_base_url": baseURL, "targets": gin.H{"total": len(activeTargets), "up": up, "down": len(activeTargets) - up}, "warnings": payload.Warnings})
}

func (handler *Handler) PrometheusTargets(context *gin.Context) {
	baseURL, payload, err := handler.prometheusGet(context, "/api/v1/targets", url.Values{"state": {"active"}})
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	activeTargets, _ := payload.dataMap()["activeTargets"].([]any)
	results := make([]gin.H, 0, len(activeTargets))
	for _, rawTarget := range activeTargets {
		target, _ := rawTarget.(map[string]any)
		labels, _ := target["labels"].(map[string]any)
		results = append(results, gin.H{
			"scrape_pool": stringValue(target["scrapePool"]), "health": defaultString(target["health"], "unknown"),
			"job": stringValue(labels["job"]), "instance": stringValue(labels["instance"]),
			"last_error": stringValue(target["lastError"]), "last_scrape": stringValue(target["lastScrape"]), "scrape_url": stringValue(target["scrapeUrl"]),
		})
	}
	response.Success(context, gin.H{"status": "success", "prometheus_base_url": baseURL, "count": len(results), "results": results, "warnings": payload.Warnings})
}

// alertSummaryText 告警的"问题"文案：annotation 的 summary，没写就退回 description。
//
// **当前告警与历史告警必须同一口径**：当前告警走 Prometheus 实时数据（annotations 是平铺的
// map），历史告警读落库的 `monitor_alert_history.annotations`（同一份东西的 JSON 快照）。
// 两处各写一遍就会出现"当前告警那栏有字、历史告警那栏空着"（2026-09-20 现场）。
func alertSummaryText(annotations map[string]any) string {
	return defaultString(annotations["summary"], stringValue(annotations["description"]))
}

func (handler *Handler) PrometheusAlerts(context *gin.Context) {
	_, payload, err := handler.prometheusGet(context, "/api/v1/alerts", nil)
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	indexes := handler.prometheusAlertRuleIndexes(context.Request.Context())
	handler.writeCurrentAlerts(context, payload, func(alert map[string]any, labels map[string]any) (prometheusAlertRule, bool) {
		rule, ok := indexes.byAlertname[strings.TrimSpace(stringValue(labels["alertname"]))]
		return rule, ok
	})
}

func (handler *Handler) VmalertAlerts(c *gin.Context) {
	payload, err := handler.vmalertGet(c, "/api/v1/alerts")
	if err != nil {
		vmalertReadError(c, err)
		return
	}
	release, err := db.New(handler.db).GetActiveManagedAlertRelease(c)
	if err != nil && err != sql.ErrNoRows {
		response.Error(c, err)
		return
	}
	releases := make(map[string]map[string]managedRule)
	if release.Version != "" {
		rules, err := decodeManagedRules(release.Rules)
		if err != nil {
			response.Error(c, err)
			return
		}
		index := make(map[string]managedRule, len(rules))
		for _, rule := range rules {
			index[rule.ID] = rule
		}
		releases[release.Version] = index
	}
	handler.writeCurrentAlerts(c, payload, func(alert map[string]any, labels map[string]any) (prometheusAlertRule, bool) {
		annotations, _ := alert["annotations"].(map[string]any)
		version := mapString(annotations, managedVersion)
		if _, ok := releases[version]; !ok && version != "" {
			raw, err := db.New(handler.db).GetManagedAlertReleaseRules(c, version)
			if err != nil {
				slog.WarnContext(c, "read release for live alert", "error", err)
			} else if rules, err := decodeManagedRules(raw); err != nil {
				slog.WarnContext(c, "decode release for live alert", "error", err)
			} else {
				index := make(map[string]managedRule, len(rules))
				for _, rule := range rules {
					index[rule.ID] = rule
				}
				releases[version] = index
			}
		}
		rule, ok := releases[version][mapString(labels, managedRuleID)]
		return rule.snapshot(), ok
	})
}

func (handler *Handler) writeCurrentAlerts(context *gin.Context, payload prometheusPayload, lookup func(map[string]any, map[string]any) (prometheusAlertRule, bool)) {
	alerts, ok := payload.dataMap()["alerts"].([]any)
	if !ok {
		response.BusinessError(context, 502, "当前告警响应无效", nil)
		return
	}
	observedAt := time.Now().UTC().Truncate(time.Microsecond)
	results := make([]gin.H, 0, len(alerts))
	occurrences := make(map[int]currentAlertOccurrence)
	firingCount, resolvedCount := 0, 0
	for _, rawAlert := range alerts {
		alert, _ := rawAlert.(map[string]any)
		labels, _ := alert["labels"].(map[string]any)
		annotations, _ := alert["annotations"].(map[string]any)
		state := strings.ToLower(stringValue(alert["state"]))
		if state == "firing" {
			firingCount++
			if activeAt := parseAlertTime(stringValue(alert["activeAt"]), time.Time{}); !activeAt.IsZero() && mapString(labels, "alertname") != "" {
				occurrences[len(results)] = currentAlertOccurrence{alertFingerprint(labels), activeAt.Truncate(time.Microsecond)}
			}
		} else if state == "resolved" {
			resolvedCount++
		}
		ruleDetails, hasRuleDetails := lookup(alert, labels)
		ruleGroup, ruleDetailsValue := "", any(nil)
		if hasRuleDetails {
			ruleGroup = ruleDetails.GroupName
			ruleDetailsValue = ruleDetails
		}
		results = append(results, gin.H{"name": stringValue(labels["alertname"]), "severity": stringValue(labels["severity"]), "state": defaultString(state, "unknown"), "instance": stringValue(labels["instance"]), "labels": labels, "annotations": nonNilMap(annotations), "summary": alertSummaryText(annotations), "active_at": stringValue(alert["activeAt"]), "value": stringValue(alert["value"]), "rule_group": ruleGroup, "rule_details": ruleDetailsValue, "history_id": nil, "notification_count": 0, "notification_delivery_count": 0, "notification_status": "none"})
	}
	notificationErr := handler.attachCurrentAlertNotifications(context.Request.Context(), occurrences, observedAt, results)
	if notificationErr != nil {
		slog.WarnContext(context.Request.Context(), "load current alert notification summaries", "error", notificationErr)
	}
	response.Success(context, gin.H{"status": "success", "count": len(results), "firing_count": firingCount, "resolved_count": resolvedCount, "results": results, "warnings": payload.Warnings, "notification_lookup_failed": notificationErr != nil})
}

type currentAlertOccurrence struct {
	fingerprint string
	activeAt    time.Time
}

func (handler *Handler) attachCurrentAlertNotifications(ctx context.Context, occurrences map[int]currentAlertOccurrence, observedAt time.Time, results []gin.H) error {
	var earliest time.Time
	for _, alert := range occurrences {
		if earliest.IsZero() || alert.activeAt.Before(earliest) {
			earliest = alert.activeAt
		}
	}
	if earliest.IsZero() || earliest.After(observedAt) {
		return nil
	}
	rows, err := db.New(handler.db).ListCurrentAlertNotificationSummaries(ctx, db.ListCurrentAlertNotificationSummariesParams{
		EarliestActiveAt: earliest, ObservedAt: observedAt,
	})
	if err != nil {
		return err
	}
	byFingerprint := make(map[string][]db.ListCurrentAlertNotificationSummariesRow)
	for _, row := range rows {
		byFingerprint[row.Fingerprint] = append(byFingerprint[row.Fingerprint], row)
	}
	for i, alert := range occurrences {
		var match db.ListCurrentAlertNotificationSummariesRow
		for _, row := range byFingerprint[alert.fingerprint] {
			// Webhook startsAt is the firing time, which can be after activeAt (the rule's `for` period).
			if row.StartedAt.Before(alert.activeAt) {
				continue
			}
			if match.ID != 0 {
				match.ID = 0 // Multiple candidates: don't guess which notification chain to show.
				break
			}
			match = row
		}
		if match.ID == 0 {
			continue
		}
		results[i]["history_id"] = match.ID
		results[i]["notification_count"] = match.NotificationCount
		results[i]["notification_delivery_count"] = match.NotificationDeliveryCount
		results[i]["notification_status"] = notificationStatusFrom(match.NotificationCount, match.NotificationFailedCount, match.NotificationActiveCount, match.NotificationDeliveryCount, match.NotificationSuppressedCount, match.NotificationSentCount)
	}
	return nil
}

func (handler *Handler) PrometheusRules(context *gin.Context) {
	baseURL, payload, err := handler.prometheusGet(context, "/api/v1/rules", nil)
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	rawGroups, _ := payload.dataMap()["groups"].([]any)
	groups := make([]gin.H, 0, len(rawGroups))
	ruleCount := 0
	for _, rawGroup := range rawGroups {
		group, _ := rawGroup.(map[string]any)
		rawRules, _ := group["rules"].([]any)
		rules := make([]gin.H, 0, len(rawRules))
		for _, rawRule := range rawRules {
			rule, _ := rawRule.(map[string]any)
			labels, _ := rule["labels"].(map[string]any)
			annotations, _ := rule["annotations"].(map[string]any)
			ruleType := stringValue(rule["type"])
			activeAlerts, _ := rule["alerts"].([]any)
			rules = append(rules, gin.H{"type": ruleType, "name": stringValue(rule["name"]), "query": stringValue(rule["query"]), "duration": rule["duration"], "keep_firing_for": rule["keepFiringFor"], "labels": labels, "annotations": annotations, "health": stringValue(rule["health"]), "state": stringValue(rule["state"]), "last_error": stringValue(rule["lastError"]), "evaluation_time": rule["evaluationTime"], "last_evaluation": stringValue(rule["lastEvaluation"]), "active_alerts_count": len(activeAlerts)})
			ruleCount++
		}
		groups = append(groups, gin.H{"name": stringValue(group["name"]), "file": stringValue(group["file"]), "interval": group["interval"], "rules": rules})
	}
	response.Success(context, gin.H{"status": "success", "prometheus_base_url": baseURL, "group_count": len(groups), "rule_count": ruleCount, "groups": groups, "warnings": payload.Warnings})
}

func (handler *Handler) PrometheusQuery(context *gin.Context) {
	handler.prometheusQuery(context, "/api/v1/query", []string{"query", "time", "timeout"}, []string{"query"})
}

func (handler *Handler) PrometheusQueryRange(context *gin.Context) {
	handler.prometheusQuery(context, "/api/v1/query_range", []string{"query", "start", "end", "step", "timeout"}, []string{"query", "start", "end", "step"})
}

func (handler *Handler) prometheusQuery(context *gin.Context, path string, allowed, required []string) {
	query := url.Values{}
	for _, name := range allowed {
		if value := strings.TrimSpace(context.Query(name)); value != "" {
			query.Set(name, value)
		}
	}
	for _, name := range required {
		if query.Get(name) == "" {
			response.BusinessError(context, 400, name+" parameter is required", nil)
			return
		}
	}
	_, payload, err := handler.prometheusGet(context, path, query)
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	data := payload.dataMap()
	response.Success(context, gin.H{"status": "success", "result_type": stringValue(data["resultType"]), "result": data["result"], "warnings": payload.Warnings})
}

func (handler *Handler) PrometheusProxy(context *gin.Context) {
	path := "/" + strings.TrimLeft(context.Param("apiPath"), "/")
	if !strings.HasPrefix(path, "/api/v1/") {
		context.JSON(http.StatusBadRequest, gin.H{"status": "error", "errorType": "bad_data", "error": "only /api/v1/* is allowed"})
		return
	}
	query := context.Request.URL.Query()
	_, payload, err := handler.prometheusGet(context, path, query)
	if err != nil {
		context.JSON(http.StatusOK, gin.H{"status": "error", "data": gin.H{}, "errorType": payload.Error, "error": err.Error(), "warnings": payload.Warnings})
		return
	}
	context.JSON(http.StatusOK, gin.H{"status": "success", "data": payload.Data, "errorType": "", "error": "", "warnings": payload.Warnings})
}

func (handler *Handler) MachineAuthenticate() gin.HandlerFunc {
	return func(context *gin.Context) {
		token := strings.TrimSpace(context.Query("token"))
		if token == "" {
			authorization := strings.TrimSpace(context.GetHeader("Authorization"))
			if len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
				token = strings.TrimSpace(authorization[len("Bearer "):])
			} else {
				token = authorization
			}
		}
		// 过期判定用应用层传的时间（原实现是 SQL 里的 UTC_TIMESTAMP(6)，是方言函数）。
		tokens, err := db.New(handler.db).ListActiveAgentTokens(context, sql.NullTime{Time: time.Now().UTC(), Valid: true})
		if err != nil {
			context.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "token validation failed"})
			return
		}
		valid := false
		var matchedID int32
		for _, row := range tokens {
			if identity.VerifyPassword(row.TokenHash, token) {
				valid = true
				matchedID = row.ID
				break
			}
		}
		if !valid {
			context.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
		_ = db.New(handler.db).MarkAgentTokenUsed(context, db.MarkAgentTokenUsedParams{
			LastUsedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true}, ID: matchedID,
		})
		context.Next()
	}
}

func (handler *Handler) PrometheusHTTPServiceDiscovery(context *gin.Context) {
	rows, err := db.New(handler.db).ListPrometheusServiceDiscoveryTargets(context)
	if err != nil {
		context.JSON(http.StatusInternalServerError, gin.H{"error": "query targets failed"})
		return
	}
	results := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		if !row.Ip.Valid || strings.TrimSpace(row.Ip.String) == "" {
			continue
		}
		job := strings.TrimSpace(row.ExporterType)
		if job == "" {
			job = "exporter"
		}
		results = append(results, gin.H{"targets": []string{fmt.Sprintf("%s:%d", strings.TrimSpace(row.Ip.String), row.ScrapePort)}, "labels": gin.H{"job": job, "__meta_dj_exporter_type": row.ExporterType, "__meta_dj_host_id": strconv.FormatInt(row.ID, 10), "__meta_dj_instance_name": row.InstanceName.String}})
	}
	context.JSON(http.StatusOK, results)
}

// boolValue 把 PATCH 提交的 JSON 值转成 bool（兼容 true/1/"true" 三种写法）。
func boolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		return typed == "true" || typed == "1"
	default:
		return false
	}
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}
func defaultString(value any, fallback string) string {
	result := stringValue(value)
	if result == "" {
		return fallback
	}
	return result
}

func (handler *Handler) PrometheusTSDBStatus(context *gin.Context) {
	handler.prometheusStatus(context, "/api/v1/status/tsdb", false)
}

func (handler *Handler) PrometheusConfig(context *gin.Context) {
	handler.prometheusStatus(context, "/api/v1/status/config", true)
}

func (handler *Handler) PrometheusFlags(context *gin.Context) {
	handler.prometheusStatus(context, "/api/v1/status/flags", false)
}

func (handler *Handler) prometheusStatus(context *gin.Context, path string, includeYAML bool) {
	baseURL, payload, err := handler.prometheusGet(context, path, nil)
	data := gin.H{"status": "success", "prometheus_base_url": baseURL, "result": gin.H{}, "warnings": []any{}}
	if includeYAML {
		data["config_yaml"] = ""
	}
	if err != nil {
		prometheusReadError(context, payload, err)
		return
	}
	result := payload.dataMap()
	data["result"] = result
	data["warnings"] = payload.Warnings
	if includeYAML {
		data["config_yaml"] = fmt.Sprint(result["yaml"])
	}
	response.Success(context, data)
}

type prometheusPayload struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	Warnings  []any           `json:"warnings"`
	Error     string          `json:"error"`
	ErrorType string          `json:"errorType"`
}

// Only the native proxy uses Prometheus wire errors. A management read that cannot
// obtain the requested data must not look like a successful empty result.
func prometheusReadError(ctx *gin.Context, payload prometheusPayload, err error) {
	if payload.ErrorType == "bad_data" && payload.Error != "" {
		response.BusinessError(ctx, 400, payload.Error, nil)
		return
	}
	slog.WarnContext(ctx.Request.Context(), "Prometheus read failed", "route", ctx.FullPath(), "error", err)
	response.BusinessError(ctx, 502, "无法读取 Prometheus 数据，请检查上游服务", nil)
}

// dataMap 将 data 解为对象；label values、series 等端点的 data 是数组，会得到 nil。
func (payload prometheusPayload) dataMap() map[string]any {
	data := map[string]any{}
	_ = json.Unmarshal(payload.Data, &data)
	return data
}

func (handler *Handler) prometheusGet(requestContext context.Context, path string, query url.Values) (string, prometheusPayload, error) {
	baseURL := handler.prometheusBaseURL(requestContext)
	payload, err := handler.prometheusGetAt(requestContext, baseURL, path, query)
	return baseURL, payload, err
}

func (handler *Handler) prometheusGetAt(requestContext context.Context, baseURL, path string, query url.Values) (prometheusPayload, error) {
	endpoint := baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, endpoint, nil)
	if err != nil {
		return prometheusPayload{}, err
	}
	request.Header.Set("Accept", "application/json")
	upstream, err := handler.client.Do(request)
	if err != nil {
		return prometheusPayload{}, fmt.Errorf("prometheus request failed: %w", err)
	}
	defer upstream.Body.Close()
	var payload prometheusPayload
	if err = json.NewDecoder(upstream.Body).Decode(&payload); err != nil {
		return prometheusPayload{}, fmt.Errorf("prometheus invalid json response: %w", err)
	}
	if upstream.StatusCode < 200 || upstream.StatusCode >= 300 || !strings.EqualFold(payload.Status, "success") {
		if payload.Error == "" {
			payload.Error = upstream.Status
		}
		return payload, fmt.Errorf("%s", payload.Error)
	}
	if payload.Data == nil {
		payload.Data = json.RawMessage(`{}`)
	}
	return payload, nil
}

func (handler *Handler) prometheusBaseURL(context context.Context) string {
	value, err := handler.readPrometheusBaseURL(context)
	if err != nil {
		slog.WarnContext(context, "read Prometheus base URL; use default", "error", err)
		return defaultPrometheusBaseURL
	}
	return value
}

func (handler *Handler) readPrometheusBaseURL(ctx context.Context) (string, error) {
	value, err := db.New(handler.db).GetConfigValueByKey(ctx, "monitor.prometheus.base_url")
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if strings.TrimSpace(value) == "" {
		return defaultPrometheusBaseURL, nil
	}
	return strings.TrimRight(strings.TrimSpace(value), "/"), nil
}
