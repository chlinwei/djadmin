package monitor

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/alertscope"
	"autoadmin/internal/shared/apperror"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

const (
	alertScopeHost        = "host"
	alertScopeApplication = alertscope.Application
	alertServiceLabel     = "service_id"
	maxAlertScopeServices = 20
)

func validateAlertGroupScope(group managedAlertGroup) error {
	switch group.Scope {
	case alertScopeHost, "":
		if group.ApplicationID == 0 {
			return nil
		}
	case alertScopeApplication:
		if group.ApplicationID > 0 {
			return nil
		}
	}
	return apperror.New(apperror.CodeInvalidArgument, "主机通用组不能关联应用，应用级规则组须选择一个应用")
}

// resolveManagedAlertScopes projects the mutable service bindings onto a release snapshot.
// An unbound application rule must never reach the renderer as an unscoped host rule.
func resolveManagedAlertScopes(ctx context.Context, q *db.Queries, draft managedAlertDraft) ([]managedRule, error) {
	byID := make(map[string]managedAlertGroup)
	for _, group := range draft.Groups {
		if group.ApplicationID > 0 {
			byID[group.ID] = group
		}
	}
	if len(byID) == 0 {
		return draft.Rules, nil
	}
	rows, err := q.ListAlertServiceGroupBindings(ctx)
	if err != nil {
		return nil, err
	}
	services := make(map[string][]int64, len(byID))
	for _, row := range rows {
		group, ok := byID[row.GroupID]
		if !ok || group.ApplicationID != row.ApplicationID {
			return nil, apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("逻辑服务 #%d 的告警组关联无效", row.ServiceID))
		}
		services[group.Name] = append(services[group.Name], row.ServiceID)
	}
	rules := make([]managedRule, 0, len(draft.Rules))
	for _, rule := range draft.Rules {
		if rule.ApplicationID > 0 {
			rule.ServiceIDs = services[rule.Group]
			if len(rule.ServiceIDs) == 0 {
				continue
			}
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func (handler *Handler) validateAlertServiceTargets(ctx context.Context, rules []managedRule) (string, error) {
	var ids []int64
	for _, rule := range rules {
		if rule.Enabled {
			ids = append(ids, rule.ServiceIDs...)
		}
	}
	if len(ids) == 0 {
		return "", nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	baseURL, err := handler.readPrometheusBaseURL(ctx)
	if err != nil {
		return "", apperror.WithCause(apperror.New(502, "无法读取 Prometheus 地址，发布未执行"), err)
	}
	payload, err := handler.prometheusGetAt(ctx, baseURL, "/api/v1/targets", url.Values{"state": {"active"}})
	if err != nil {
		return "", apperror.WithCause(apperror.New(502, "无法读取 Prometheus 采集目标，发布未执行"), err)
	}
	targets, ok := payload.dataMap()["activeTargets"].([]any)
	if !ok {
		return "", apperror.New(502, "Prometheus 返回的采集目标格式无效，发布未执行")
	}
	found := make(map[string]bool)
	for _, raw := range targets {
		target, _ := raw.(map[string]any)
		targetLabels, _ := target["labels"].(map[string]any)
		found[mapString(targetLabels, alertServiceLabel)] = true
	}
	for _, id := range ids {
		if !found[strconv.FormatInt(id, 10)] {
			return "", apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("逻辑服务 #%d 没有带 service_id 标签的 Prometheus 采集目标，发布未执行", id))
		}
	}
	return baseURL, nil
}

func managedRuleExpression(rule managedRule) (string, error) {
	if len(rule.ServiceIDs) == 0 {
		return rule.Expression, nil
	}
	var branches []string
	for _, id := range rule.ServiceIDs {
		expr, err := parser.ParseExpr(rule.Expression)
		if err != nil {
			return "", apperror.New(apperror.CodeInvalidArgument, "应用级规则的 PromQL 无效："+err.Error())
		}
		if expr.Type() != parser.ValueTypeVector {
			return "", apperror.New(apperror.CodeInvalidArgument, "应用级规则必须返回即时向量")
		}
		service := strconv.FormatInt(id, 10)
		hasSelector := false
		parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
			if selector, ok := node.(*parser.VectorSelector); ok {
				hasSelector = true
				selector.LabelMatchers = append(selector.LabelMatchers, &labels.Matcher{
					Type: labels.MatchEqual, Name: alertServiceLabel, Value: service,
				})
			}
			return nil
		})
		if !hasSelector {
			return "", apperror.New(apperror.CodeInvalidArgument, "应用级规则必须包含指标选择器")
		}
		// Scope all selectors before aggregation; stamp the service on the result even if the query drops its labels.
		branches = append(branches, fmt.Sprintf(`label_replace((%s), "service_id", %q, "", ".*")`, expr, service))
	}
	scoped := strings.Join(branches, " or ")
	if len(url.QueryEscape(scoped)) > 7500 {
		return "", apperror.New(apperror.CodeInvalidArgument, "应用级规则展开后表达式过长，请减少逻辑服务数量或简化 PromQL")
	}
	return scoped, nil
}
