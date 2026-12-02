package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/binding"

	"github.com/gin-gonic/gin"
)

// nullStringInterface 把 NullString 转为驱动参数（无效即 nil=NULL）。
func nullStringInterface(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

// labelKeyRegexp 用于剔除 label_key 中的 JSON path 特殊字符（仅保留字母/数字/下划线）。
var labelKeyRegexp = regexp.MustCompile(`[^A-Za-z0-9_]`)

func optionalLikeParam(context *gin.Context, name string) sql.NullString {
	value := strings.TrimSpace(context.Query(name))
	if value == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: "%" + value + "%", Valid: true}
}

// optionalTimeParam 兼容前端可能传的几种时间格式；解析失败时当作未传，交给调用方决定要不要报错。
func optionalTimeParam(context *gin.Context, name string) sql.NullTime {
	value := strings.TrimSpace(context.Query(name))
	if value == "" {
		return sql.NullTime{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return sql.NullTime{Time: parsed, Valid: true}
		}
	}
	return sql.NullTime{}
}

func nullInt64Ptr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}
func nullInt32Ptr(value sql.NullInt32) *int32 {
	if !value.Valid {
		return nil
	}
	return &value.Int32
}
func nullTimePtr(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}
func nullFloat64Ptr(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	return &value.Float64
}

// ---- monitor_target_install_history ----

type installHistoryResponse struct {
	ID                        int64           `json:"id"`
	CreateTime                time.Time       `json:"create_time"`
	UpdateTime                time.Time       `json:"update_time"`
	Remark                    string          `json:"remark"`
	Action                    string          `json:"action"`
	TriggerType               string          `json:"trigger_type"`
	Status                    string          `json:"status"`
	HostIDSnapshot            *int32          `json:"host_id_snapshot"`
	HostNameSnapshot          string          `json:"host_name_snapshot"`
	HostIPSnapshot            string          `json:"host_ip_snapshot"`
	ExporterTypeSnapshot      string          `json:"exporter_type_snapshot"`
	SummaryMessage            string          `json:"summary_message"`
	StdoutSnapshot            string          `json:"stdout_snapshot"`
	StderrSnapshot            string          `json:"stderr_snapshot"`
	ErrorMessageSnapshot      string          `json:"error_message_snapshot"`
	ResultSummarySnapshot     json.RawMessage `json:"result_summary_snapshot"`
	RequestedUserIDSnapshot   *int32          `json:"requested_user_id_snapshot"`
	RequestedUsernameSnapshot string          `json:"requested_username_snapshot"`
	StartTime                 *time.Time      `json:"start_time"`
	EndTime                   *time.Time      `json:"end_time"`
	DurationSeconds           *float64        `json:"duration_seconds"`
	HostID                    *int64          `json:"host_id"`
	TargetID                  *int64          `json:"target_id"`
	LogCollectionTargetID     *int64          `json:"log_collection_target_id"`
	AutomationJobIDSnapshot   *int64          `json:"automation_job_id_snapshot"`
	HostName                  string          `json:"host_name"`
	HostIP                    string          `json:"host_ip"`
	TargetExporterType        string          `json:"target_exporter_type"`
	ManagedTargetID           *int64          `json:"managed_target_id"`
	TargetType                string          `json:"target_type"`
}

func installHistoryResponseFrom(row db.ListInstallHistoriesRow) installHistoryResponse {
	return installHistoryResponse{
		ID: row.ID, CreateTime: row.CreateTime, UpdateTime: row.UpdateTime, Remark: row.Remark.String,
		Action: row.Action, TriggerType: row.TriggerType, Status: row.Status,
		HostIDSnapshot: nullInt32Ptr(row.HostIDSnapshot), HostNameSnapshot: row.HostNameSnapshot,
		HostIPSnapshot: row.HostIpSnapshot, ExporterTypeSnapshot: row.ExporterTypeSnapshot,
		SummaryMessage: row.SummaryMessage, StdoutSnapshot: row.StdoutSnapshot, StderrSnapshot: row.StderrSnapshot,
		ErrorMessageSnapshot: row.ErrorMessageSnapshot, ResultSummarySnapshot: row.ResultSummarySnapshot,
		RequestedUserIDSnapshot: nullInt32Ptr(row.RequestedUserIDSnapshot), RequestedUsernameSnapshot: row.RequestedUsernameSnapshot,
		StartTime: nullTimePtr(row.StartTime), EndTime: nullTimePtr(row.EndTime), DurationSeconds: nullFloat64Ptr(row.DurationSeconds),
		HostID: nullInt64Ptr(row.HostID), TargetID: nullInt64Ptr(row.TargetID), LogCollectionTargetID: nullInt64Ptr(row.LogCollectionTargetID),
		AutomationJobIDSnapshot: nullInt64Ptr(row.AutomationJobIDSnapshot),
		HostName:                row.HostName, HostIP: row.HostIp, TargetExporterType: row.TargetExporterType,
		ManagedTargetID: nullInt64Ptr(row.ManagedTargetID), TargetType: row.TargetType,
	}
}

func (handler *Handler) ListInstallHistories(context *gin.Context) {
	handler.installHistories(context, 0)
}
func (handler *Handler) GetInstallHistory(context *gin.Context) {
	handler.installHistories(context, parseID(context.Param("id")))
}

func (handler *Handler) installHistories(context *gin.Context, id int64) {
	page, size := pagination(context)
	idFilter := sql.NullInt64{}
	if id > 0 {
		idFilter = sql.NullInt64{Int64: id, Valid: true}
	}
	targetID, logCollectionTargetID := binding.OptionalInt64Param(context, "target_id"), binding.OptionalInt64Param(context, "log_collection_target_id")
	action, triggerType, status := binding.OptionalStringParam(context, "action"), binding.OptionalStringParam(context, "trigger_type"), binding.OptionalStringParam(context, "status")
	keyword := optionalLikeParam(context, "keyword")
	startTime, endTime := optionalTimeParam(context, "start_time"), optionalTimeParam(context, "end_time")

	queries := db.New(handler.db)
	count, err := queries.CountInstallHistories(context, db.CountInstallHistoriesParams{
		ID: idFilter, TargetID: targetID, LogCollectionTargetID: logCollectionTargetID,
		Action: action, TriggerType: triggerType, Status: status, Keyword: keyword, StartTime: startTime, EndTime: endTime,
	})
	if err != nil {
		response.Error(context, err)
		return
	}
	rows, err := queries.ListInstallHistories(context, db.ListInstallHistoriesParams{
		ID: idFilter, TargetID: targetID, LogCollectionTargetID: logCollectionTargetID,
		Action: action, TriggerType: triggerType, Status: status, Keyword: keyword, StartTime: startTime, EndTime: endTime,
		Limit: int32(size), Offset: int32((page - 1) * size),
	})
	if err != nil {
		response.Error(context, err)
		return
	}
	items := make([]installHistoryResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, installHistoryResponseFrom(row))
	}
	if id > 0 {
		if len(items) == 0 {
			response.BusinessError(context, 404, "install history not found", nil)
			return
		}
		response.Success(context, items[0])
		return
	}
	response.Paginated(context, items, count, int32(page), int32(size))
}

// ---- monitor_alert_history ----

type alertHistoryResponse struct {
	ID          int64           `json:"id"`
	CreateTime  time.Time       `json:"create_time"`
	UpdateTime  time.Time       `json:"update_time"`
	Remark      string          `json:"remark"`
	Fingerprint string          `json:"fingerprint"`
	Alertname   string          `json:"alertname"`
	Severity    string          `json:"severity"`
	Instance    string          `json:"instance"`
	Labels      json.RawMessage `json:"labels"`
	// Annotations 是告警自身的注释快照（JSON：summary / description / runbook_url…）。
	Annotations json.RawMessage `json:"annotations"`
	// Summary 是界面上「问题」那一列的文案：annotation 的 summary，缺了退 description。
	// 与「当前告警」用**同一个函数**算（alertSummaryText），否则会出现"当前告警那栏有字、
	// 历史告警那栏空着"——同一个告警在两处显示不一致（2026-09-20 现场）。
	Summary                   string          `json:"summary"`
	GeneratorURL              string          `json:"generator_url"`
	State                     string          `json:"state"`
	StartedAt                 time.Time       `json:"started_at"`
	ResolvedAt                *time.Time      `json:"resolved_at"`
	LastSeenAt                time.Time       `json:"last_seen_at"`
	ResolvedByReconciliation  bool            `json:"resolved_by_reconciliation"`
	RuleGroup                 string          `json:"rule_group"`
	RuleSnapshot              json.RawMessage `json:"rule_snapshot"`
	RuleDetails               json.RawMessage `json:"rule_details"`
	Source                    string          `json:"source"`
	NotificationCount         int64           `json:"notification_count"`
	NotificationDeliveryCount int64           `json:"notification_delivery_count"`
	NotificationStatus        string          `json:"notification_status"`
	VerifiedHostID            *int64          `json:"verified_host_id,omitempty"`
}

// notificationStatusFrom 的优先级与历史列表和计数查询的筛选保持一致。
func notificationStatusFrom(count, failed, active, delivery, suppressed, sent int64) string {
	if count == 0 {
		return "none"
	}
	if failed > 0 {
		return "failed"
	}
	if suppressed > 0 {
		if sent > 0 {
			return "partially_suppressed"
		}
		return "suppressed"
	}
	if active > 0 {
		return "in_progress"
	}
	if delivery == 0 {
		return "failed"
	}
	return "success"
}

// parseAnnotations 把落库的 annotations JSON 解成 map。解析失败返回空 map：
// 这时「问题」列显示"-"，而不是把坏 JSON 当文案吐出来。
func parseAnnotations(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	parsed := map[string]any{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return map[string]any{}
	}
	return parsed
}

func alertHistoryResponseFrom(row db.ListAlertHistoriesRow) alertHistoryResponse {
	return alertHistoryResponse{
		ID: row.ID, CreateTime: row.CreateTime, UpdateTime: row.UpdateTime, Remark: row.Remark.String,
		Fingerprint: row.Fingerprint, Alertname: row.Alertname, Severity: row.Severity, Instance: row.Instance,
		Labels: row.Labels, Annotations: row.Annotations, Summary: alertSummaryText(parseAnnotations(row.Annotations)),
		GeneratorURL: row.GeneratorUrl, State: row.State,
		StartedAt: row.StartedAt, ResolvedAt: nullTimePtr(row.ResolvedAt), LastSeenAt: row.LastSeenAt,
		ResolvedByReconciliation: row.ResolvedByReconciliation, RuleGroup: row.RuleGroup,
		RuleSnapshot: row.RuleSnapshot, RuleDetails: row.RuleSnapshot, Source: row.Source,
		NotificationCount: row.NotificationCount, NotificationDeliveryCount: row.NotificationDeliveryCount,
		NotificationStatus: notificationStatusFrom(row.NotificationCount, row.NotificationFailedCount, row.NotificationActiveCount, row.NotificationDeliveryCount, row.NotificationSuppressedCount, row.NotificationSentCount),
	}
}

func (handler *Handler) ListAlertHistories(context *gin.Context) { handler.alertHistories(context, 0) }
func (handler *Handler) GetAlertHistory(context *gin.Context) {
	id := parseID(context.Param("id"))
	if id <= 0 {
		response.Error(context, apperror.New(apperror.CodeInvalidArgument, "无效的告警历史 ID"))
		return
	}
	handler.alertHistories(context, id)
}

func (handler *Handler) alertHistories(context *gin.Context, id int64) {
	page, size := pagination(context)
	idFilter := sql.NullInt64{}
	if id > 0 {
		idFilter = sql.NullInt64{Int64: id, Valid: true}
	}
	var notificationStatus string
	var ruleGroup sql.NullString
	if id == 0 {
		ruleGroup = binding.OptionalStringParam(context, "rule_group")
		switch status := strings.TrimSpace(context.Query("notification_status")); status {
		case "", "all":
		case "none", "in_progress", "success", "failed", "suppressed", "partially_suppressed":
			notificationStatus = status
		default:
			response.Error(context, apperror.New(apperror.CodeInvalidArgument, "无效的通知状态"))
			return
		}
	}
	state, severity := binding.OptionalStringParam(context, "state"), binding.OptionalStringParam(context, "severity")
	keyword := optionalLikeParam(context, "keyword")
	startTime, endTime := optionalTimeParam(context, "start_time"), optionalTimeParam(context, "end_time")
	// labels 精确过滤：label_key 仅允许字母/数字/下划线（防 JSON path 注入），label_value 精确等值。
	// 未过滤时 key 兜底为恒存在的安全 path（value 为 NULL，WHERE 短路不会真正比较）。
	labelKey := labelKeyRegexp.ReplaceAllString(strings.TrimSpace(context.Query("label_key")), "")
	labelValue := binding.OptionalStringParam(context, "label_value")
	if labelKey == "" {
		labelKey = "alertname"
		labelValue = sql.NullString{}
	}

	queries := db.New(handler.db)
	count, err := queries.CountAlertHistories(context, db.CountAlertHistoriesParams{
		ID: idFilter, State: state, Severity: severity, Keyword: keyword, StartTime: startTime, EndTime: endTime,
		LabelKey: labelKey, LabelValue: nullStringInterface(labelValue), RuleGroup: ruleGroup, NotificationStatus: notificationStatus,
		SkipNotificationStatus: notificationStatus == "",
	})
	if err != nil {
		response.Error(context, err)
		return
	}
	rows, err := queries.ListAlertHistories(context, db.ListAlertHistoriesParams{
		ID: idFilter, State: state, Severity: severity, Keyword: keyword, StartTime: startTime, EndTime: endTime,
		LabelKey: labelKey, LabelValue: nullStringInterface(labelValue), RuleGroup: ruleGroup, NotificationStatus: notificationStatus,
		SkipNotificationStatus: notificationStatus == "",
		Limit:                  int32(size), Offset: int32((page - 1) * size),
	})
	if err != nil {
		response.Error(context, err)
		return
	}
	items := make([]alertHistoryResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, alertHistoryResponseFrom(row))
	}
	if id > 0 {
		if len(items) == 0 {
			response.BusinessError(context, 404, "alert history not found", nil)
			return
		}
		items[0].VerifiedHostID = handler.verifiedMaintenanceHost(context, items[0].ID, items[0].Instance, unmarshalAlertLabels(items[0].Labels))
		response.Success(context, items[0])
		return
	}
	response.Paginated(context, items, count, int32(page), int32(size))
}

// ---- monitor_alert_notification_event/delivery ----

type notificationDeliveryResponse struct {
	ID           int64      `json:"id"`
	UserID       *int32     `json:"user_id"`
	Username     string     `json:"username"`
	MediaID      *int64     `json:"media_id"`
	MediaName    string     `json:"media_name"`
	MediaType    string     `json:"media_type"`
	Address      string     `json:"address"`
	Status       string     `json:"status"`
	AttemptCount int64      `json:"attempt_count"`
	ErrorMessage string     `json:"error_message"`
	SentAt       *time.Time `json:"sent_at"`
	CreateTime   time.Time  `json:"create_time"`
}

type notificationEventResponse struct {
	ID                 int64                          `json:"id"`
	CreateTime         time.Time                      `json:"create_time"`
	UpdateTime         time.Time                      `json:"update_time"`
	Remark             string                         `json:"remark"`
	EventType          string                         `json:"event_type"`
	DeduplicationKey   string                         `json:"deduplication_key"`
	Status             string                         `json:"status"`
	AttemptCount       int64                          `json:"attempt_count"`
	ErrorMessage       string                         `json:"error_message"`
	SentAt             *time.Time                     `json:"sent_at"`
	AlertID            int64                          `json:"alert_id"`
	Deliveries         []notificationDeliveryResponse `json:"deliveries"`
	MaintenanceWindows []maintenanceDecisionResponse  `json:"maintenance_windows"`
}

type maintenanceDecisionResponse struct {
	maintenanceWindowHit
	DecidedAt time.Time `json:"decided_at"`
}

func (handler *Handler) verifiedMaintenanceHost(ctx context.Context, id int64, instance string, labels map[string]any) *int64 {
	f := newMaintenanceFacts(alertNotificationTarget{id: id, instance: instance, labels: labels})
	if err := handler.loadMaintenanceAssets(ctx, f); err != nil {
		slog.Warn("无法确认维护窗口预填主机", "alert_id", id, "error", err)
		return nil
	}
	if f.hostID == 0 {
		return nil
	}
	return &f.hostID
}

func (handler *Handler) notificationDecisions(ctx context.Context, id int64) ([]maintenanceDecisionResponse, error) {
	rows, err := db.New(handler.db).ListEventMaintenanceDecisions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]maintenanceDecisionResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, maintenanceDecisionResponse{maintenanceWindowHit{ID: row.WindowID, Title: row.Title, EndsAt: row.EndsAt}, row.DecidedAt})
	}
	return out, nil
}

func (handler *Handler) AlertNotificationStatus(context *gin.Context) {
	id := parseID(context.Param("id"))
	queries := db.New(handler.db)
	alert, err := queries.GetAlertHistoryAlertnameInstance(context, id)
	if err != nil {
		response.Error(context, err)
		return
	}
	eventRows, err := queries.ListAlertNotificationEvents(context, id)
	if err != nil {
		response.Error(context, err)
		return
	}
	events := make([]notificationEventResponse, 0, len(eventRows))
	for _, eventRow := range eventRows {
		deliveryRows, deliveryErr := queries.ListAlertNotificationDeliveries(context, eventRow.ID)
		if deliveryErr != nil {
			response.Error(context, deliveryErr)
			return
		}
		deliveries := make([]notificationDeliveryResponse, 0, len(deliveryRows))
		for _, deliveryRow := range deliveryRows {
			deliveries = append(deliveries, notificationDeliveryResponse{
				ID: deliveryRow.ID, UserID: nullInt32Ptr(deliveryRow.UserID), Username: deliveryRow.Username,
				MediaID: nullInt64Ptr(deliveryRow.MediaID), MediaName: deliveryRow.MediaName, MediaType: deliveryRow.MediaType,
				Address: deliveryRow.Address, Status: deliveryRow.Status, AttemptCount: int64(deliveryRow.AttemptCount),
				ErrorMessage: deliveryRow.ErrorMessage, SentAt: nullTimePtr(deliveryRow.SentAt), CreateTime: deliveryRow.CreateTime,
			})
		}
		event := notificationEventResponse{
			ID: eventRow.ID, CreateTime: eventRow.CreateTime, UpdateTime: eventRow.UpdateTime, Remark: eventRow.Remark.String,
			EventType: eventRow.EventType, DeduplicationKey: eventRow.DeduplicationKey, Status: eventRow.Status,
			AttemptCount: int64(eventRow.AttemptCount), ErrorMessage: eventRow.ErrorMessage, SentAt: nullTimePtr(eventRow.SentAt),
			AlertID: eventRow.AlertID, Deliveries: deliveries,
		}
		event.MaintenanceWindows, err = handler.notificationDecisions(context, event.ID)
		if err != nil {
			response.Error(context, err)
			return
		}
		// 没有任何投递明细却标记成功，说明状态不可信——不知道到底发没发给谁，必须改判失败并给出原因。
		if len(deliveries) == 0 && event.Status == "success" {
			event.Status = "failed"
			event.ErrorMessage = "没有投递明细，无法确认实际接收用户、媒介和地址"
		}
		events = append(events, event)
	}
	response.Success(context, gin.H{"alert_id": id, "alertname": alert.Alertname, "instance": alert.Instance, "events": events})
}
