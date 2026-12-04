package logcollect

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/response"
	platformdb "autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

const (
	sshLoginOfficialPipeline = "filebeat-8.13.0-system-auth-pipeline"
	sshLoginOfficialAsset    = "/opt/filebeat/module/system/auth/ingest/pipeline.yml"
	sshLoginOfficialSHA256   = "fc323f603582df410ab1b1d812f7d22ae8a56f0566677e0fc3942c0e2defb177"
	sshLoginAgentBudget      = 30 * time.Second
	sshLoginReceiptBudget    = 45 * time.Second
	sshLoginRequestLifetime  = 50 * time.Second
)

var errSSHLoginAlreadyEnabled = errors.New("SSH login collection already enabled")

func isSecurityArchiveStream(prefix, name string) bool {
	return isAuditArchiveStream(prefix, name) || strings.HasPrefix(name, prefix+"-ssh-login-t")
}

type sshLoginSettingInput struct {
	Enabled     *bool `json:"enabled"`
	TierID      int64 `json:"tier_id"`
	skipEnabled bool
}

type sshLoginAgentInput struct {
	HostID    string `json:"host_id"`
	Output    string `json:"output"`
	Stream    string `json:"stream"`
	ExpiresAt string `json:"expires_at"`
}

func sshLoginHostID(c *gin.Context) (int64, error) {
	id, err := strconv.ParseInt(c.Param("hostId"), 10, 64)
	if err != nil || id < 1 {
		return 0, apperror.New(400, "主机 ID 无效")
	}
	return id, nil
}

func sshLoginTierOptions(rows []db.ListSSHLoginTiersRow) []gin.H {
	options := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		options = append(options, gin.H{"id": row.ID, "code": row.Code, "name": retentionPeriodText(sshLoginTier(row))})
	}
	return options
}

func sshLoginTier(row db.ListSSHLoginTiersRow) retentionTierRow {
	return retentionTierRow{Code: row.Code, RetentionValue: int64(row.RetentionValue),
		RetentionUnit: row.RetentionUnit, DailySizeGB: row.DailySizeGb, RolloverMinIndexAge: row.RolloverMinIndexAge}
}

func (handler *Handler) SSHLoginSettings(c *gin.Context) {
	id, err := sshLoginHostID(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	q := db.New(handler.db)
	if _, err := q.GetHost(ctx, id); err != nil {
		response.Error(c, err)
		return
	}
	setting, err := q.GetSSHLoginSetting(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		response.Error(c, err)
		return
	}
	tiers, err := q.ListSSHLoginTiers(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, sshLoginSettingsPayload(setting, tiers))
}

func sshLoginSettingsPayload(setting db.SshLoginSetting, tiers []db.ListSSHLoginTiersRow) gin.H {
	return gin.H{"enabled": setting.Enabled, "applied": setting.HostID == 0 || setting.Applied,
		"source": setting.Source, "tier_id": setting.TierID, "tiers": sshLoginTierOptions(tiers)}
}

func (handler *Handler) SetSSHLoginSettings(c *gin.Context) {
	handler.writeSSHLoginSettings(c, false)
}

func (handler *Handler) EnableSSHLoginIfNotEnabled(c *gin.Context) {
	handler.writeSSHLoginSettings(c, true)
}

func (handler *Handler) writeSSHLoginSettings(c *gin.Context, skipEnabled bool) {
	id, err := sshLoginHostID(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	var input sshLoginSettingInput
	bindErr := c.ShouldBindJSON(&input)
	if skipEnabled {
		enabled := true
		input.Enabled = &enabled
		input.skipEnabled = true
	}
	if bindErr != nil || input.Enabled == nil || (*input.Enabled && input.TierID < 1) {
		response.Error(c, apperror.New(400, "请选择有效的保留档位"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), auditArchiveManualBudget)
	defer cancel()
	setting, tiers, err := handler.setSSHLoginSettings(ctx, id, input)
	if errors.Is(err, errSSHLoginAlreadyEnabled) {
		payload := sshLoginSettingsPayload(setting, tiers)
		payload["skipped"] = true
		response.Success(c, payload)
		return
	}
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, sshLoginSettingsPayload(setting, tiers))
}

func (handler *Handler) setSSHLoginSettings(ctx context.Context, id int64, input sshLoginSettingInput) (db.SshLoginSetting, []db.ListSSHLoginTiersRow, error) {
	q := db.New(handler.db)
	host, err := q.GetHost(ctx, id)
	if err != nil {
		return db.SshLoginSetting{}, nil, err
	}
	tiers, err := q.ListSSHLoginTiers(ctx)
	if err != nil {
		return db.SshLoginSetting{}, nil, err
	}
	enabled := *input.Enabled
	setting, err := q.GetSSHLoginSetting(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return setting, nil, err
	}
	if err := sshLoginEnablePrecondition(setting, input); err != nil {
		return setting, tiers, err
	}
	if !enabled && (setting.HostID == 0 || !setting.Enabled && setting.Applied) {
		return setting, tiers, nil
	}
	instance := host.InstanceName.String
	var generation uint64
	if handler.gateway != nil && instance != "" {
		generation = handler.gateway.ReadySessionGenerations()[instance]
	}
	if generation == 0 {
		return setting, nil, apperror.New(409, "主机 Agent 未连接，未下发登录采集配置")
	}
	request := sshLoginAgentInput{HostID: strconv.FormatInt(id, 10)}
	if enabled {
		var tier retentionTierRow
		for _, row := range tiers {
			if row.ID == input.TierID {
				tier = sshLoginTier(row)
				break
			}
		}
		if tier.Code == "" {
			return setting, nil, apperror.New(400, "保留档位不存在或未启用")
		}
		handler.sshLoginProvision.Lock()
		defer handler.sshLoginProvision.Unlock()
		cluster, err := handler.sshLoginStorage(ctx, q, setting)
		if err != nil {
			return setting, nil, err
		}
		request.Output, err = firstElasticsearchURL(cluster.Hosts)
		if err != nil {
			return setting, nil, err
		}
		request.Stream = fmt.Sprintf("%s-ssh-login-t%d", cluster.IndexPrefix, input.TierID)
		if err := handler.ensureSSHLoginStream(ctx, cluster, request.Stream, input.TierID, tier); err != nil {
			return setting, nil, err
		}
		setting.ClusterID, setting.IndexPrefix = cluster.ID, cluster.IndexPrefix
	}
	expires := time.Now().Add(sshLoginRequestLifetime).Truncate(time.Second).UTC()
	request.ExpiresAt = expires.Format(time.RFC3339)
	// Record the collector mode in the existing settings schema.
	source := "module"
	// Reserve the host before dispatch. An ambiguous receipt leaves a visible
	// unconfirmed state and prevents a competing command until expiry.
	if err := platformdb.InTransaction(ctx, handler.db, func(tx *db.Queries) error {
		if _, err := tx.LockSSHLoginHost(ctx, id); err != nil {
			return err
		}
		current, err := tx.GetSSHLoginSetting(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// Recheck under the host lock so a concurrent enable cannot be overwritten.
		if err := sshLoginEnablePrecondition(current, input); err != nil {
			setting = current
			return err
		}
		if current.PendingUntil >= time.Now().Unix() || (current.HostID != 0 &&
			(current.ClusterID != setting.ClusterID || current.IndexPrefix != setting.IndexPrefix)) {
			return apperror.New(409, "主机已有未结束的登录采集操作，请稍后重试")
		}
		if current.HostID == 0 {
			return tx.CreateSSHLoginSetting(ctx, db.CreateSSHLoginSettingParams{HostID: id, ProtectedHostID: sql.NullInt64{Int64: id, Valid: true}, ClusterID: setting.ClusterID,
				IndexPrefix: setting.IndexPrefix, Source: source, TierID: input.TierID, Enabled: enabled, PendingUntil: expires.Unix()})
		}
		if !enabled {
			source, input.TierID = current.Source, current.TierID
		}
		return tx.UpdateSSHLoginSetting(ctx, db.UpdateSSHLoginSettingParams{HostID: id, Source: source,
			TierID: input.TierID, Enabled: enabled, PendingUntil: expires.Unix()})
	}); err != nil {
		return setting, tiers, err
	}
	if err := dispatchSSHLoginSetting(ctx, handler.gateway, instance, generation, request); err != nil {
		return setting, nil, err
	}
	n, err := q.ConfirmSSHLoginSetting(ctx, db.ConfirmSSHLoginSettingParams{HostID: id, PendingUntil: expires.Unix()})
	if err != nil {
		return setting, nil, err
	}
	if n != 1 {
		return setting, nil, apperror.New(409, "采集配置回执已过期，请重新同步")
	}
	setting.HostID, setting.Source, setting.TierID = id, source, input.TierID
	setting.Enabled, setting.Applied = enabled, true
	return setting, tiers, nil
}

func sshLoginEnablePrecondition(setting db.SshLoginSetting, input sshLoginSettingInput) error {
	if !*input.Enabled {
		return nil
	}
	if setting.Enabled && setting.Source != "module" {
		return apperror.New(409, "请先停用旧版 SSH 登录采集并确认，再开启官方 Filebeat 模块")
	}
	if input.skipEnabled && setting.Enabled && setting.Applied {
		return errSSHLoginAlreadyEnabled
	}
	return nil
}

func (handler *Handler) sshLoginStorage(ctx context.Context, q *db.Queries, setting db.SshLoginSetting) (elasticsearchCluster, error) {
	if setting.HostID == 0 {
		rows, err := q.ListSSHLoginSettings(ctx)
		if err != nil {
			return elasticsearchCluster{}, err
		}
		if len(rows) == 0 {
			return handler.defaultElasticsearchCluster(ctx)
		}
		setting.ClusterID, setting.IndexPrefix = rows[0].ClusterID, rows[0].IndexPrefix
	}
	cluster, err := handler.loadElasticsearchClusterByID(ctx, setting.ClusterID)
	if err == nil && (!cluster.Enabled || setting.IndexPrefix != cluster.IndexPrefix) {
		err = apperror.New(409, "登录审计绑定的 Elasticsearch 集群已停用或索引前缀已变化")
	}
	return cluster, err
}

func dispatchSSHLoginSetting(ctx context.Context, gateway ruleAuditArchiveGateway, instance string, generation uint64, request sshLoginAgentInput) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	// The Agent can spend another 10 seconds restoring Filebeat after its execution deadline.
	ctx, cancel := context.WithTimeout(ctx, sshLoginReceiptBudget)
	defer cancel()
	jobID := fmt.Sprintf("ssh-login-%s-%d", request.HostID, time.Now().UnixNano())
	result, err := gateway.ExecuteOnSession(ctx, instance, generation, &pb.AutomationExecuteRequest{
		JobId: jobID,
		Type:  "custom", Action: "configure_ssh_login_archive", ParamsJson: string(payload),
		TimeoutSeconds: int32(sshLoginAgentBudget / time.Second),
	})
	if err != nil {
		message := "未收到 Agent 登录采集回执，结果未确认；请刷新主机设置后再重试"
		if errors.Is(err, context.DeadlineExceeded) {
			message = "等待 Agent 登录采集回执超时，结果未确认；请刷新主机设置后再重试"
		}
		return apperror.WithCause(apperror.New(http.StatusGatewayTimeout, message), fmt.Errorf("%s: %w", jobID, err))
	}
	var receipt struct {
		Version    int  `json:"version"`
		Configured bool `json:"ssh_login_configured"`
	}
	if result != nil && (result.Status != "success" || result.ExitCode != 0) {
		if text := []rune(strings.TrimSpace(result.ErrorMessage)); len(text) > 0 {
			return apperror.New(409, string(text[:min(400, len(text))]))
		}
	}
	if result == nil || result.Status != "success" || result.ExitCode != 0 || len(result.ResultDataJson) > 64*1024 ||
		json.Unmarshal([]byte(result.ResultDataJson), &receipt) != nil || receipt.Version != 2 || !receipt.Configured {
		return apperror.New(409, "未收到有效登录采集回执，请检查 Agent 版本与运行状态")
	}
	return nil
}

func (handler *Handler) ensureSSHLoginStream(ctx context.Context, cluster elasticsearchCluster, stream string, tierID int64, tier retentionTierRow) error {
	if len(cluster.IndexPrefix) > 150 || !deletionIndexPrefix.MatchString(cluster.IndexPrefix) ||
		tierID < 1 || stream != fmt.Sprintf("%s-ssh-login-t%d", cluster.IndexPrefix, tierID) {
		return apperror.New(400, "登录审计索引前缀无效")
	}
	owner := map[string]string{"owner": "djadmin-ssh-login", "tier_id": strconv.FormatInt(tierID, 10)}
	exists, err := handler.auditArchiveStreamExists(ctx, cluster, stream)
	if err != nil {
		return err
	}
	templateExists, err := handler.checkRuleAuditTemplate(ctx, cluster, stream, owner)
	if err != nil {
		return err
	}
	if exists && !templateExists {
		return apperror.New(409, "现有登录采集数据流缺少归属模板")
	}
	if err := handler.ensureSSHLoginOfficialPipeline(ctx, cluster); err != nil {
		return err
	}
	policy, pipeline := buildILMPolicyName(cluster.IndexPrefix, tier.Code), stream+"-ssh-only"
	templatePath := "_index_template/" + stream + "-template"
	if !templateExists {
		templatePath += "?create=true"
	}
	for _, resource := range []struct {
		path string
		body any
	}{
		{"_ingest/pipeline/" + pipeline, sshLoginFilterPipeline()},
		{templatePath, sshLoginTemplate(stream, policy, pipeline, owner)},
		{"_ilm/policy/" + policy, buildILMPolicyBody(cluster.IndexPrefix, tier)},
	} {
		if err := handler.putAuditArchiveResource(ctx, cluster, resource.path, resource.body); err != nil {
			var upstream *elasticsearchHTTPError
			if errors.As(err, &upstream) && (upstream.code == http.StatusForbidden || upstream.code == http.StatusUnauthorized) {
				return apperror.New(409, "Elasticsearch 集群账号无权自动配置登录审计资源："+resource.path)
			}
			return err
		}
	}
	if exists {
		// Template settings only affect future backing indexes after rollover.
		if err := handler.putAuditArchiveResource(ctx, cluster, stream+"/_settings",
			gin.H{"index.final_pipeline": pipeline}); err != nil {
			return fmt.Errorf("更新 SSH 登录数据流的最终过滤管道: %w", err)
		}
	} else {
		createErr := handler.putAuditArchiveResource(ctx, cluster, "_data_stream/"+stream, nil)
		confirmed, verifyErr := handler.auditArchiveStreamExists(ctx, cluster, stream)
		if verifyErr != nil || !confirmed {
			return errors.Join(createErr, verifyErr, errors.New("未确认 SSH 登录数据流已创建"))
		}
	}
	return nil
}

func sshLoginTemplate(stream, policy, pipeline string, owner map[string]string) gin.H {
	field := func(kind string) gin.H { return gin.H{"type": kind} }
	object := func(properties gin.H) gin.H { return gin.H{"properties": properties} }
	properties := gin.H{
		"@timestamp": field("date"), "djadmin_ssh_host_id": field("keyword"),
		"user": object(gin.H{"name": field("keyword")}), "process": object(gin.H{"pid": field("long")}),
		"source": object(gin.H{"ip": field("ip"), "port": field("long")}),
		"event": object(gin.H{"action": field("keyword"), "outcome": field("keyword"),
			"original": gin.H{"type": "keyword", "index": false, "doc_values": false}}),
		"system": object(gin.H{"auth": object(gin.H{"ssh": object(gin.H{"method": field("keyword")})})}),
	}
	return gin.H{"index_patterns": []string{stream}, "priority": 300, "_meta": owner, "data_stream": gin.H{},
		"template": gin.H{"settings": gin.H{"index.lifecycle.name": policy, "index.final_pipeline": pipeline},
			"mappings": gin.H{"dynamic": false, "properties": properties}}}
}

func (handler *Handler) ensureSSHLoginOfficialPipeline(ctx context.Context, cluster elasticsearchCluster) error {
	path := "_ingest/pipeline/" + sshLoginOfficialPipeline
	if _, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodGet, path, nil); err == nil {
		return nil
	} else {
		var upstream *elasticsearchHTTPError
		if !errors.As(err, &upstream) || upstream.code != http.StatusNotFound {
			return err
		}
	}
	body, err := readSSHLoginOfficialPipeline(sshLoginOfficialAsset)
	if err != nil {
		return err
	}
	if err := handler.putAuditArchiveResource(ctx, cluster, path, body); err != nil {
		var upstream *elasticsearchHTTPError
		if errors.As(err, &upstream) && (upstream.code == http.StatusForbidden || upstream.code == http.StatusUnauthorized) {
			return apperror.New(409, "Elasticsearch 集群账号无权自动安装 Filebeat system/auth 官方管道")
		}
		return err
	}
	return nil
}

func readSSHLoginOfficialPipeline(path string) (map[string]any, error) {
	return readPinnedFilebeatPipeline(path, sshLoginOfficialSHA256, "system/auth")
}

func readPinnedFilebeatPipeline(path, checksum, fileset string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != checksum {
		return nil, apperror.New(409, "API 节点缺少未修改的 Filebeat 8.13.0 "+fileset+" 官方模块文件")
	}
	var result map[string]any
	if err := yaml.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("decode official Filebeat %s pipeline: %w", fileset, err)
	}
	return result, nil
}

func sshLoginFilterPipeline() gin.H {
	// The module parses system auth broadly; this stream is SSH authentication only.
	return gin.H{"description": "djadmin: retain classified SSH authentication events", "processors": []gin.H{
		{"drop": gin.H{"if": `ctx.djadmin_ssh_host_id == null || ctx.event?.action != 'ssh_login' || ctx.error != null || (ctx.process?.name != 'sshd' && ctx.process?.name != 'sshd-session') || (ctx.event?.outcome != 'success' && ctx.event?.outcome != 'failure')`}},
	}}
}
