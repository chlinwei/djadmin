package monitor

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/vmalert"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

const (
	managedRuleID  = "djadmin_rule_id"
	managedVersion = "djadmin_release"
)

type managedRule struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Group           string  `json:"group"`
	Expression      string  `json:"expression"`
	ForSeconds      int     `json:"for_seconds"`
	IntervalSeconds int     `json:"interval_seconds"`
	Severity        string  `json:"severity"`
	Summary         string  `json:"summary"`
	Description     string  `json:"description"`
	Enabled         bool    `json:"enabled"`
	ServiceIDs      []int64 `json:"service_ids,omitempty"`
	ApplicationID   int64   `json:"application_id,omitempty"`
}

func (rule managedRule) snapshot() prometheusAlertRule {
	annotations := map[string]any{"summary": rule.Summary}
	if rule.Description != "" {
		annotations["description"] = rule.Description
	}
	return prometheusAlertRule{
		Name: rule.Name, GroupName: rule.Group, Query: rule.Expression, Duration: float64(rule.ForSeconds),
		Labels: map[string]any{"severity": rule.Severity}, Annotations: annotations,
	}
}

var ruleNamePattern = regexp.MustCompile(`^[\p{L}\p{N}_. -]{1,100}$`)

const ruleForAction = `\$for`

var ruleAnnotationPlaceholder = regexp.MustCompile(`^\{\{[ \t]*(?:` + ruleForAction + `|\$labels\.[a-zA-Z_][a-zA-Z0-9_]*|\$value|printf[ \t]+"%\.[0-9]f"[ \t]+\$value)[ \t]*\}\}`)
var ruleForPlaceholder = regexp.MustCompile(`\{\{[ \t]*` + ruleForAction + `[ \t]*\}\}`)

func validManagedAlertInterval(seconds int) bool { return seconds >= 15 && seconds <= 3600 }

func validateRuleAnnotation(field, text string) error {
	if len(text) > 1000 {
		return apperror.New(apperror.CodeInvalidArgument, field+"不能超过 1000 字节")
	}
	// Match from the first opening delimiter; never pass arbitrary template actions to vmalert.
	for {
		start := strings.Index(text, "{{")
		if start < 0 {
			return nil
		}
		action := ruleAnnotationPlaceholder.FindStringIndex(text[start:])
		if action == nil {
			return apperror.New(apperror.CodeInvalidArgument, field+`只支持标签、{{ $for }}、{{ $value }} 或 {{ printf "%.2f" $value }} 形式的占位符（保留 0–9 位小数）`)
		}
		text = text[start+action[1]:]
	}
}

func validateManagedRule(rule managedRule) error {
	if !ruleNamePattern.MatchString(rule.Name) || !ruleNamePattern.MatchString(rule.Group) ||
		strings.TrimSpace(rule.Name) == "" || strings.TrimSpace(rule.Group) == "" ||
		strings.TrimSpace(rule.Expression) == "" || len(rule.Expression) > 4000 ||
		rule.ForSeconds < 0 || rule.ForSeconds > 86400 || !validManagedAlertInterval(rule.IntervalSeconds) ||
		(rule.Severity != "info" && rule.Severity != "warning" && rule.Severity != "critical") {
		return apperror.New(apperror.CodeInvalidArgument, "规则名称、分组、PromQL、时间范围或级别无效")
	}
	if err := validateRuleAnnotation("摘要", rule.Summary); err != nil {
		return err
	}
	return validateRuleAnnotation("描述", rule.Description)
}

func (handler *Handler) ValidateManagedAlertRule(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var rule managedRule
	if c.ShouldBindJSON(&rule) != nil {
		response.BusinessError(c, 400, "规则请求无效", nil)
		return
	}
	if err := handler.applyDraftGroup(c, &rule); err != nil {
		response.Error(c, err)
		return
	}
	if err := dryRunManagedAlertRule(c.Request.Context(), rule); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, nil)
}

func (handler *Handler) applyDraftGroup(ctx context.Context, rule *managedRule) error {
	if strings.TrimSpace(rule.Group) == "" {
		return apperror.New(apperror.CodeInvalidArgument, "请选择规则组")
	}
	draft, err := handler.readManagedDraft(ctx)
	if err != nil {
		return err
	}
	group, ok := draft.groupByName(rule.Group)
	if !ok {
		return apperror.New(apperror.CodeInvalidArgument, "规则组不存在，请刷新后重试")
	}
	rule.IntervalSeconds = group.IntervalSeconds
	rule.ApplicationID = group.ApplicationID
	rule.ServiceIDs = nil
	return nil
}

func (handler *Handler) readManagedDraft(ctx context.Context) (managedAlertDraft, error) {
	raw, err := db.New(handler.db).GetManagedAlertDraft(ctx)
	if err != nil {
		return managedAlertDraft{}, err
	}
	return decodeManagedAlertDraft(raw)
}

func dryRunManagedAlertRule(ctx context.Context, rule managedRule) error {
	// Check disabled drafts too, using the same YAML shape as a published rule.
	rule.Enabled = true
	rule.ID = uuid.NewString()
	if rule.ApplicationID > 0 {
		// Validate the scoped expression shape even before any service opts in.
		rule.ServiceIDs = []int64{1}
	}
	rendered, err := renderManagedRules([]managedRule{rule}, uuid.NewString())
	if err != nil {
		return err
	}
	err = vmalert.ValidateRule(ctx, rendered)
	var rejection *vmalert.RuleRejection
	switch {
	case err == nil:
		return nil
	case errors.As(err, &rejection):
		message := "vmalert 规则校验未通过"
		if detail := strings.TrimSpace(rejection.Diagnostic); detail != "" {
			message += "：" + detail
		} else {
			message += "，请检查表达式和规则配置"
		}
		return apperror.New(apperror.CodeInvalidArgument, message)
	default:
		return apperror.WithCause(apperror.New(http.StatusBadGateway, "无法通过 vmalert 验证规则，请确认评估器已运行后重试"), err)
	}
}

func decodeManagedRules(raw []byte) ([]managedRule, error) {
	rules := []managedRule{}
	err := json.Unmarshal(raw, &rules)
	return rules, err
}

func (handler *Handler) ManagedAlertRules(c *gin.Context) {
	q := db.New(handler.db)
	release, err := q.GetActiveManagedAlertRelease(c)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		response.Error(c, err)
		return
	}
	published := make(map[string]managedRule)
	if err == nil {
		rules, err := decodeManagedRules(release.Rules)
		if err != nil {
			response.Error(c, err)
			return
		}
		for _, rule := range rules {
			published[rule.ID] = rule
		}
	}
	raw, err := q.GetManagedAlertDraft(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	draft, err := decodeManagedAlertDraft(raw)
	if err != nil {
		response.Error(c, err)
		return
	}
	type listedRule struct {
		managedRule
		PublicationStatus string `json:"publication_status"`
	}
	resolved, err := resolveManagedAlertScopes(c, q, draft)
	if err != nil {
		response.Error(c, err)
		return
	}
	resolvedByID := make(map[string]managedRule, len(resolved))
	for _, rule := range resolved {
		resolvedByID[rule.ID] = rule
	}
	results := make([]listedRule, 0, len(draft.Rules))
	for _, rule := range draft.Rules {
		status := "unpublished"
		if previous, ok := published[rule.ID]; ok {
			status = "modified"
			if current, ok := resolvedByID[rule.ID]; ok && reflect.DeepEqual(previous, current) {
				status = "published"
			}
		}
		results = append(results, listedRule{rule, status})
	}
	response.Success(c, gin.H{"results": results, "groups": draft.Groups})
}

func (handler *Handler) SaveManagedAlertRule(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var rule managedRule
	if c.ShouldBindJSON(&rule) != nil {
		response.BusinessError(c, 400, "规则请求无效", nil)
		return
	}
	rule.ID = c.Param("id")
	if err := handler.applyDraftGroup(c, &rule); err != nil {
		response.Error(c, err)
		return
	}
	// Validate before taking the draft lock so an evaluator request cannot hold the transaction open.
	if err := dryRunManagedAlertRule(c.Request.Context(), rule); err != nil {
		response.Error(c, err)
		return
	}
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft, _ *db.Queries) error {
		if group, ok := draft.groupByName(rule.Group); !ok || group.IntervalSeconds != rule.IntervalSeconds || group.ApplicationID != rule.ApplicationID {
			return apperror.New(apperror.CodeInvalidArgument, "校验期间规则组已变更，请刷新后重试")
		}
		if rule.ID == "" {
			if len(draft.Rules) >= 100 {
				return apperror.New(apperror.CodeInvalidArgument, "最多支持 100 条规则")
			}
			rule.ID = uuid.NewString()
			draft.Rules = append(draft.Rules, rule)
			return nil
		}
		for i := range draft.Rules {
			if draft.Rules[i].ID == rule.ID {
				draft.Rules[i] = rule
				return nil
			}
		}
		return apperror.New(apperror.CodeNotFound, "规则不存在")
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, rule)
}

func (handler *Handler) SetManagedAlertRuleEnabled(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	var input struct {
		Enabled *bool `json:"enabled" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	ctx := c.Request.Context()
	draft, err := handler.readManagedDraft(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	id := c.Param("id")
	for _, current := range draft.Rules {
		if current.ID != id {
			continue
		}
		if current.Enabled != *input.Enabled {
			if err := dryRunManagedAlertRule(ctx, current); err != nil {
				response.Error(c, err)
				return
			}
			// Check the validated rule under the lock without overwriting unrelated changes.
			err := handler.editManagedDraft(ctx, func(latest *managedAlertDraft, _ *db.Queries) error {
				for i := range latest.Rules {
					if latest.Rules[i].ID == id {
						if !reflect.DeepEqual(latest.Rules[i], current) {
							return apperror.New(apperror.CodeInvalidArgument, "校验期间规则已变更，请刷新后重试")
						}
						latest.Rules[i].Enabled = *input.Enabled
						return nil
					}
				}
				return apperror.New(apperror.CodeNotFound, "规则不存在")
			})
			if err != nil {
				response.Error(c, err)
				return
			}
		}
		response.Success(c, gin.H{"enabled": *input.Enabled})
		return
	}
	response.Error(c, apperror.New(apperror.CodeNotFound, "规则不存在"))
}

func (handler *Handler) DeleteManagedAlertRules(c *gin.Context) {
	var input struct {
		IDs []string `json:"ids"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.IDs) == 0 || len(input.IDs) > 100 {
		response.BusinessError(c, 400, "请选择要删除的规则", nil)
		return
	}
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft, _ *db.Queries) error {
		selected := make(map[string]bool)
		for _, id := range input.IDs {
			selected[id] = true
		}
		kept := make([]managedRule, 0, len(draft.Rules))
		for _, rule := range draft.Rules {
			if !selected[rule.ID] {
				kept = append(kept, rule)
			}
		}
		if len(draft.Rules)-len(kept) != len(selected) {
			return apperror.New(apperror.CodeNotFound, "部分规则不存在，请刷新后重试")
		}
		draft.Rules = kept
		return nil
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{})
}

func (handler *Handler) editManagedDraft(ctx context.Context, edit func(*managedAlertDraft, *db.Queries) error) error {
	tx, err := handler.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := db.New(tx)
	raw, err := q.LockManagedAlertDraft(ctx)
	if err != nil {
		return err
	}
	draft, err := decodeManagedAlertDraft(raw)
	if err != nil {
		return err
	}
	if err := edit(&draft, q); err != nil {
		return err
	}
	raw, err = json.Marshal(draft)
	if err != nil {
		return err
	}
	if err := q.UpdateManagedAlertDraft(ctx, raw); err != nil {
		return err
	}
	return tx.Commit()
}

func formatRuleFor(seconds int) string {
	var parts []string
	if hours := seconds / 3600; hours > 0 {
		parts = append(parts, strconv.Itoa(hours)+" 小时")
	}
	if minutes := seconds % 3600 / 60; minutes > 0 {
		parts = append(parts, strconv.Itoa(minutes)+" 分钟")
	}
	if remainder := seconds % 60; remainder > 0 || seconds == 0 {
		parts = append(parts, strconv.Itoa(remainder)+" 秒")
	}
	return strings.Join(parts, " ")
}

func renderManagedRules(rules []managedRule, version string) ([]byte, error) {
	type yamlRule struct {
		Alert       string            `yaml:"alert"`
		Expr        string            `yaml:"expr"`
		For         string            `yaml:"for"`
		Labels      map[string]string `yaml:"labels"`
		Annotations map[string]string `yaml:"annotations"`
	}
	type group struct {
		Name     string     `yaml:"name"`
		Interval string     `yaml:"interval"`
		Rules    []yamlRule `yaml:"rules"`
	}
	groups := make([]group, 0)
	positions := make(map[string]int)
	names := make(map[[2]string]bool)
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if err := validateManagedRule(rule); err != nil {
			return nil, err
		}
		expression, err := managedRuleExpression(rule)
		if err != nil {
			return nil, err
		}
		key := [2]string{rule.Group, rule.Name}
		if names[key] {
			return nil, apperror.New(apperror.CodeInvalidArgument, "同一规则组不能有重名的启用规则")
		}
		names[key] = true
		index, exists := positions[rule.Group]
		interval := strconv.Itoa(rule.IntervalSeconds) + "s"
		if !exists {
			index = len(groups)
			positions[rule.Group] = index
			groups = append(groups, group{Name: rule.Group, Interval: interval})
		} else if groups[index].Interval != interval {
			return nil, apperror.New(apperror.CodeInvalidArgument, "同一规则组必须使用相同评估间隔")
		}
		// $for is a djadmin placeholder, not a vmalert variable; resolve it only in evaluator YAML.
		duration := formatRuleFor(rule.ForSeconds)
		annotations := map[string]string{managedVersion: version, "summary": ruleForPlaceholder.ReplaceAllLiteralString(rule.Summary, duration)}
		if rule.Description != "" {
			annotations["description"] = ruleForPlaceholder.ReplaceAllLiteralString(rule.Description, duration)
		}
		groups[index].Rules = append(groups[index].Rules, yamlRule{
			Alert: rule.Name, Expr: expression, For: strconv.Itoa(rule.ForSeconds) + "s",
			Labels:      map[string]string{managedRuleID: rule.ID, "severity": rule.Severity},
			Annotations: annotations,
		})
	}
	return yaml.Marshal(struct {
		Groups []group `yaml:"groups"`
	}{groups})
}

func (handler *Handler) PublishManagedAlertRules(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	raw, err := db.New(handler.db).GetManagedAlertDraft(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	draft, err := decodeManagedAlertDraft(raw)
	if err != nil {
		response.Error(c, err)
		return
	}
	rules, err := resolveManagedAlertScopes(ctx, db.New(handler.db), draft)
	if err != nil {
		response.Error(c, err)
		return
	}
	for _, rule := range rules {
		if rule.Enabled && len(rule.ServiceIDs) > maxAlertScopeServices {
			response.Error(c, apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("规则组「%s」最多可评估 %d 个逻辑服务", rule.Group, maxAlertScopeServices)))
			return
		}
	}
	version := uuid.NewString()
	rendered, err := renderManagedRules(rules, version)
	if err != nil {
		response.Error(c, err)
		return
	}
	// Require a reachable evaluator before publishing; the probe does not confirm reload of the new version.
	if _, err := handler.vmalertGet(ctx, "/api/v1/rules"); err != nil {
		slog.WarnContext(ctx, "cannot publish rules: vmalert read failed", "error", err)
		response.BusinessError(c, http.StatusBadGateway, "无法读取 vmalert 规则，发布未执行；请检查评估器是否运行", nil)
		return
	}
	baseURL, err := handler.validateAlertServiceTargets(ctx, rules)
	if err != nil {
		response.Error(c, err)
		return
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		expression, err := managedRuleExpression(rule)
		if err != nil {
			response.Error(c, err)
			return
		}
		query := url.Values{"query": {expression}}
		var payload prometheusPayload
		// When scopes were verified, query the same datasource as the target check.
		if baseURL == "" {
			_, payload, err = handler.prometheusGet(ctx, "/api/v1/query", query)
		} else {
			payload, err = handler.prometheusGetAt(ctx, baseURL, "/api/v1/query", query)
		}
		if err != nil {
			prometheusReadError(c, payload, err)
			return
		}
		if payload.dataMap()["resultType"] != "vector" {
			response.BusinessError(c, 400, fmt.Sprintf("规则 %s 必须返回即时向量", rule.Name), nil)
			return
		}
	}
	tx, err := handler.db.BeginTx(ctx, nil)
	if err != nil {
		response.Error(c, err)
		return
	}
	defer tx.Rollback()
	q := db.New(tx)
	current, err := q.LockManagedAlertDraft(ctx)
	if err != nil {
		response.Error(c, err)
		return
	}
	if string(current) != string(raw) {
		response.BusinessError(c, 400, "校验期间草稿已变更，请重试发布", nil)
		return
	}
	currentRules, err := resolveManagedAlertScopes(ctx, q, draft)
	if err != nil {
		response.Error(c, err)
		return
	}
	if !reflect.DeepEqual(currentRules, rules) {
		response.BusinessError(c, 400, "校验期间逻辑服务的告警组关联已变更，请重试发布", nil)
		return
	}
	releaseRules, err := json.Marshal(rules)
	if err != nil {
		response.Error(c, err)
		return
	}
	if err := q.CreateManagedAlertRelease(ctx, db.CreateManagedAlertReleaseParams{Version: version, Rules: releaseRules, RulesYaml: string(rendered)}); err != nil {
		response.Error(c, err)
		return
	}
	if err := tx.Commit(); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"version": version})
}

func (handler *Handler) AuthenticateVmalert(c *gin.Context) {
	raw, err := os.ReadFile(os.Getenv("VMALERT_NOTIFIER_TOKEN_FILE"))
	token, bearer := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	expected := strings.TrimSpace(string(raw))
	if err != nil || len(expected) < 32 || !bearer || subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}

func (handler *Handler) ManagedAlertRuleFeed(c *gin.Context) {
	release, err := db.New(handler.db).GetActiveManagedAlertRelease(c)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.ErrorContext(c, "load published vmalert rules", "error", err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		release.RulesYaml = "groups: []\n"
	}
	datasource, err := handler.readPrometheusBaseURL(c)
	if err != nil {
		slog.ErrorContext(c, "load vmalert datasource setting", "error", err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header(vmalert.DatasourceURLHeader, datasource)
	c.Data(http.StatusOK, "application/yaml", []byte(release.RulesYaml))
}

func (handler *Handler) vmalertGet(ctx context.Context, path string) (prometheusPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vmalert.ReadURL()+path, nil)
	if err != nil {
		return prometheusPayload{}, err
	}
	res, err := handler.client.Do(req)
	if err != nil {
		return prometheusPayload{}, err
	}
	defer res.Body.Close()
	var payload prometheusPayload
	err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&payload)
	if err != nil || res.StatusCode != http.StatusOK || payload.Status != "success" {
		return payload, fmt.Errorf("invalid vmalert response: HTTP %d: %s (%v)", res.StatusCode, payload.Error, err)
	}
	return payload, nil
}

func vmalertReadError(c *gin.Context, err error) {
	slog.WarnContext(c.Request.Context(), "vmalert read failed", "error", err)
	response.BusinessError(c, 502, "无法读取 vmalert 状态", nil)
}

const invalidVmalertStoreMessage = "vmalert 存储路径无效：VMALERT_STORE_DIR 必须是私有目录的绝对路径"

func (handler *Handler) ManagedAlertRuntime(c *gin.Context) {
	status, err := vmalert.Status(c)
	if err != nil {
		if errors.Is(err, vmalert.ErrInvalidStoreDir) {
			response.Error(c, apperror.WithCause(apperror.New(http.StatusServiceUnavailable, invalidVmalertStoreMessage), err))
			return
		}
		response.Error(c, err)
		return
	}
	release, err := db.New(handler.db).GetActiveManagedAlertRelease(c)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		response.Error(c, err)
		return
	}
	var loaded bool
	var runtimeError string
	if status.Healthy {
		payload, err := handler.vmalertGet(c, "/api/v1/rules")
		if err != nil {
			slog.WarnContext(c, "load vmalert rules", "error", err)
			runtimeError = "读取评估器规则失败"
		} else if release.Version != "" {
			rules, err := decodeManagedRules(release.Rules)
			if err != nil {
				response.Error(c, err)
				return
			}
			loaded = matchesManagedRelease(payload.Data, rules, release.Version)
		}
	}
	response.Success(c, gin.H{"process": status, "published_version": release.Version, "loaded": loaded, "runtime_error": runtimeError})
}

func matchesManagedRelease(data json.RawMessage, expected []managedRule, version string) bool {
	var result struct {
		Groups *[]struct {
			Name  string `json:"name"`
			Rules []struct {
				Labels      map[string]string `json:"labels"`
				Annotations map[string]string `json:"annotations"`
			} `json:"rules"`
		} `json:"groups"`
	}
	if json.Unmarshal(data, &result) != nil || result.Groups == nil {
		return false
	}
	want := make(map[string]string)
	for _, rule := range expected {
		if rule.Enabled {
			want[rule.ID] = rule.Group
		}
	}
	for _, group := range *result.Groups {
		for _, rule := range group.Rules {
			id := rule.Labels[managedRuleID]
			if id == "" || want[id] != group.Name || rule.Annotations[managedVersion] != version {
				return false
			}
			delete(want, id)
		}
	}
	return len(want) == 0
}

func (handler *Handler) UploadVmalert(c *gin.Context) {
	const maxRequest = vmalert.MaxArchive + (1 << 20)
	tooLarge := fmt.Sprintf("vmutils 安装包不能超过 %d MiB", vmalert.MaxArchive>>20)
	if c.Request.ContentLength > maxRequest {
		response.Error(c, apperror.New(http.StatusRequestEntityTooLarge, tooLarge))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequest)
	file, header, err := c.Request.FormFile("file")
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		var limitError *http.MaxBytesError
		if errors.As(err, &limitError) {
			response.Error(c, apperror.WithCause(apperror.New(http.StatusRequestEntityTooLarge, tooLarge), err))
			return
		}
		response.BusinessError(c, 400, "请选择有效的 vmutils 安装包", nil)
		return
	}
	defer file.Close()
	if header.Size > vmalert.MaxArchive {
		response.Error(c, apperror.New(http.StatusRequestEntityTooLarge, tooLarge))
		return
	}
	digest, err := vmalert.Upload(file)
	if err != nil {
		switch {
		case errors.Is(err, vmalert.ErrInvalidStoreDir):
			response.Error(c, apperror.WithCause(apperror.New(http.StatusServiceUnavailable, invalidVmalertStoreMessage), err))
		case errors.Is(err, vmalert.ErrWriteStore):
			response.Error(c, apperror.WithCause(apperror.New(http.StatusServiceUnavailable,
				"无法写入 vmalert 存储目录，请检查 VMALERT_STORE_DIR 的目录权限和可用空间"), err))
		default:
			slog.WarnContext(c, "vmalert upload rejected", "error", err)
			response.BusinessError(c, 400, "安装包校验失败，请检查是否为匹配后端架构的完整 vmutils 归档", nil)
		}
		return
	}
	response.Success(c, gin.H{"digest": digest})
}

func (handler *Handler) ActivateVmalert(c *gin.Context) {
	var input struct {
		Digest string `json:"digest"`
	}
	if c.ShouldBindJSON(&input) != nil {
		response.BusinessError(c, 400, "版本参数无效", nil)
		return
	}
	if err := vmalert.Activate(input.Digest); err != nil {
		slog.WarnContext(c, "vmalert activation request rejected", "error", err)
		response.BusinessError(c, 400, "无法启用指定版本，请检查上传状态与部署配置", nil)
		return
	}
	response.Success(c, gin.H{"requested": input.Digest})
}
