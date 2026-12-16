package assets

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/logmacro"
	"autoadmin/internal/shared/logstream"
)

// ServiceTemplateLog：编辑逻辑服务弹窗"模板日志"表格行——部署模板的日志定义 + 服务级覆盖。
//
// 两条"只归一侧"的字段，前端分别是只读展示与可编辑：
//   - **解析规则只有模板一处**：TemplateProcessingRule* 是模板日志定义上的规则，服务侧只读
//     （迁移 000035 删掉了服务级覆盖 processing_rule_id——同一模板的日志格式相同，规则就该相同；
//     要不同就另建模板/另建日志定义）。
//   - **采集开关只有服务一处**：CollectionEnabled 是服务级覆盖值，null/无覆盖行 = 采（默认采、按需关），
//     false = 不采（迁移 000034 删掉了模板级开关）。
//
// 另带日志格式认证状态（迁移 000036，模型见 log_format_fingerprint.go 与架构文档 §4.8）：
// FormatState 是"当前配置指纹 vs 认证时指纹"的比对结果，只读库即可得出，不需要碰主机。
type ServiceTemplateLog struct {
	LogDefinition       int64           `json:"log_definition"`
	Name                string          `json:"name"`
	PathPattern         string          `json:"path_pattern"`
	ExcludeDirectories  json.RawMessage `json:"exclude_directories"`
	ExcludeFilePatterns json.RawMessage `json:"exclude_file_patterns"`
	// ResolvedPath 是**尽力解析后的路径**：模板 macro_definitions 的默认值 → 服务 macro_values，
	// 外加模板 app_home 作为 APP_HOME 默认值（与下发渲染同一套合并顺序，见 shared/logmacro）。
	// InstancePaths 单独呈现实例覆盖产生的不同结果，服务级结果仍保留给其他调用方。
	ResolvedPath           string                   `json:"resolved_path"`
	PendingMacros          []string                 `json:"pending_macros"`
	ResolutionError        string                   `json:"resolution_error,omitempty"`
	InstancePaths          []ServiceInstanceLogPath `json:"instance_paths,omitempty"`
	DataStream             string                   `json:"data_stream"`
	RetentionTier          *int64                   `json:"retention_tier"`
	CollectionEnabled      *bool                    `json:"collection_enabled"`
	CollectionFilterRuleID *int64                   `json:"collection_filter_rule_id"`
	// CollectionExcludeFilterRuleID 排除方向的覆盖（三态：NULL 继承模板 / 0 显式关闭 / >0 规则）。
	CollectionExcludeFilterRuleID *int64 `json:"collection_exclude_filter_rule_id"`
	// ExtraProcessors 服务级后处理器（2026-09-28，迁移 000050）：解析规则 pipeline 之后
	// 再执行的 ES ingest 处理器数组，`[]` = 不启用。保存校验见 ValidateServiceExtraProcessors，
	// 包装 pipeline 的生成/清理见 logcollect/service_pipeline.go。
	ExtraProcessors json.RawMessage `json:"extra_processors"`
	// 模板级默认（来自日志定义本身）：界面用它显示"继承的是哪条"，渲染用它做兜底。
	TemplateFilterIncludeRuleID *int64 `json:"template_filter_include_rule_id"`
	TemplateFilterExcludeRuleID *int64 `json:"template_filter_exclude_rule_id"`
	// TierCode 是这条日志**当前生效**的档位编码（覆盖档位 → 必填服务默认档位，
	// 与 data_stream 的尾段一致）。页面据此区分"当前档位"与"改档位后留下的历史流"：
	// 流的档位不在生效档位集合里，就说明它已停止写入、只是数据还没到期。
	TierCode string `json:"tier_code"`
	// ServiceCode 是**本服务自己**（不是这条日志）的编码。它只是展示用的受控标识：
	// 唯一域是 (业务系统, 环境) 而非全局（见 assets 000044 迁移），所以不再是可靠的全局连接键。
	// 日志中心页按服务取水位数据改传 application_service_id（见 log-storage-overview 与 scopeIndexPattern）。
	ServiceCode                string `json:"service_code"`
	TemplateProcessingRuleID   *int64 `json:"template_processing_rule_id"`
	TemplateProcessingRuleName string `json:"template_processing_rule_name"`
	// 格式认证：state ∈ unverified / verified / needs_recheck；fingerprint 是**当前**配置指纹
	// （验证接口回写的就是它），verified_* 是上一次认证的时间/依据/操作人。
	FormatState          string                   `json:"format_state"`
	FormatFingerprint    string                   `json:"format_fingerprint"`
	FormatVerifiedAt     *string                  `json:"format_verified_at"`
	FormatVerifiedSource string                   `json:"format_verified_source"`
	FormatVerifiedBy     string                   `json:"format_verified_by"`
	FormatInstances      []LogFormatInstanceState `json:"format_instances"`
	FormatTotal          int                      `json:"format_total"`
	FormatPassed         int                      `json:"format_passed"`
	FormatWaived         int                      `json:"format_waived"`
}

// ServiceLogConfig 是 log-config 接口的响应体：模板日志定义（合入服务级覆盖）+ 服务级采集总开关。
//
// 总开关放在顶层而不是每行重复：它是"这个服务"的属性，而且逐条开关在总开关关闭时并不生效，
// 页面必须能区分这两层（否则用户会以为逐条都关了、其实只是总开关关了）。
type ServiceLogConfig struct {
	Logs        []ServiceTemplateLog `json:"logs"`
	TierNames   map[int64]string     `json:"tier_names"`
	FilterNames map[int64]string     `json:"filter_names"`
	// LogCollectionEnabled 服务级日志采集总开关。
	LogCollectionEnabled bool `json:"log_collection_enabled"`
	// LogRetentionTier 服务级**默认保留档位**（逐条日志没覆盖时生效；旧记录为 null 时需补选）。
	// 界面用它把"继承服务默认"写成"继承服务默认（标准 30 天）"——
	// 只说"继承"而不说继承的是什么，用户没法判断这条日志实际保留多久。
	LogRetentionTier *int64 `json:"log_retention_tier"`
	// ServiceCode 本服务的编码。放在顶层是为了让"本服务水位"不依赖 logs 非空：
	// 模板里的日志定义被删光之后，这个服务的存量流仍要能查出来（数据还在 ES 里，
	// 页面不能因为"没有日志定义"就当作没有流）。
	ServiceCode string `json:"service_code"`
}

// 回显只查已选关联（含模板继承和已停用规则），不把编辑候选目录暴露给查看者。
func (r *Repository) loadSelectedLogNames(ctx context.Context, config *ServiceLogConfig) error {
	config.TierNames, config.FilterNames = map[int64]string{}, map[int64]string{}
	var tiers, filters []int64
	add := func(ids *[]int64, id *int64) {
		if id != nil && *id > 0 {
			*ids = append(*ids, *id)
		}
	}
	add(&tiers, config.LogRetentionTier)
	for _, row := range config.Logs {
		add(&tiers, row.RetentionTier)
		add(&filters, row.TemplateFilterIncludeRuleID)
		add(&filters, row.TemplateFilterExcludeRuleID)
		add(&filters, row.CollectionFilterRuleID)
		add(&filters, row.CollectionExcludeFilterRuleID)
	}
	if len(tiers) > 0 {
		rows, err := r.queries.ListSelectedLogTierNames(ctx, normalizedServiceIDs(tiers))
		if err != nil {
			return err
		}
		for _, row := range rows {
			config.TierNames[row.ID] = row.Name
		}
	}
	if len(filters) > 0 {
		rows, err := r.queries.ListSelectedLogFilterNames(ctx, normalizedServiceIDs(filters))
		if err != nil {
			return err
		}
		for _, row := range rows {
			config.FilterNames[row.ID] = row.Name
		}
	}
	return nil
}

// ListServiceTemplateLogs 返回服务所属部署模板的全部日志定义，并合入该服务的覆盖值
// （无覆盖行时覆盖字段为 null，前端按"跟随默认"展示；采集默认是"采"）。
// resolved_path 用服务级 macro_values 替换 ${VAR} 后回显（实例级宏因逐实例而异不在
// 此处展开）；data_stream 按 monitor.LogDataStreamName 的同一构造规则生成
// （logs-<项目>-<业务系统>-<环境>-<服务>-<有效档位>，档位 = 覆盖档位 → 必填服务默认档位），
// 与 Filebeat 下发的 Index 命名保持一致。
func (r *Repository) ListServiceTemplateLogs(ctx context.Context, serviceID int64) ([]ServiceTemplateLog, error) {
	return r.listServiceTemplateLogs(ctx, serviceID, false)
}

func (r *Repository) listServiceTemplateLogs(ctx context.Context, serviceID int64, includeInstancePaths bool) ([]ServiceTemplateLog, error) {
	rows, err := r.queries.ListServiceTemplateLogs(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	items := make([]ServiceTemplateLog, 0, len(rows))
	var contexts []db.ListServicePortMacroContextsRow
	if includeInstancePaths && len(rows) > 0 {
		names, err := deploymentInstanceMacroNames(rows[0].MacroDefinitions)
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			for _, row := range rows {
				if len(logmacro.Pending(row.PathPattern)) == 0 {
					continue
				}
				contexts, err = r.queries.ListServicePortMacroContexts(ctx, serviceID)
				if err != nil {
					return nil, err
				}
				break
			}
		}
	}
	for _, row := range rows {
		item := ServiceTemplateLog{
			LogDefinition: row.ID, Name: row.Name, PathPattern: row.PathPattern,
			ExcludeDirectories:            row.ExcludeDirectories,
			ExcludeFilePatterns:           row.ExcludeFilePatterns,
			RetentionTier:                 intPtr(row.RetentionTierID),
			CollectionFilterRuleID:        intPtr(row.CollectionFilterRuleID),
			CollectionExcludeFilterRuleID: intPtr(row.CollectionExcludeFilterRuleID),
			ExtraProcessors:               normalizeExtraProcessors(row.ExtraProcessors),
			TemplateFilterIncludeRuleID:   intPtr(row.FilterIncludeRuleID),
			TemplateFilterExcludeRuleID:   intPtr(row.FilterExcludeRuleID),
			TierCode:                      row.TierCode,
			ServiceCode:                   row.ServiceCode,
			TemplateProcessingRuleID:      intPtr(row.ProcessingRuleID),
			TemplateProcessingRuleName:    row.ProcessingRuleName,
			CollectionEnabled:             row.OverrideCollectionEnabled,
		}
		values := logmacro.Merge(
			logmacro.TemplateDefaults(string(row.MacroDefinitions)),
			logmacro.InstanceValues("", row.AppHome),
			logmacro.ParseValues(string(row.MacroValues)),
		)
		resolvedPath, resolutionError := logmacro.ResolveChecked(item.PathPattern, values)
		item.ResolvedPath = resolvedPath
		if resolutionError != nil {
			item.ResolutionError = resolutionError.Error()
		}
		item.PendingMacros = logmacro.Pending(item.ResolvedPath)
		if len(logmacro.Pending(item.PathPattern)) > 0 {
			item.InstancePaths = resolveServiceInstanceLogPaths(item, values, contexts)
		}
		// 读取必须保留待修正的日志行；缺档位时不伪造流名，严格校验留在下发入口。
		if strings.TrimSpace(row.TierCode) != "" {
			item.DataStream = logstream.Name("autoadmin", row.ProjectCode, row.EnvironmentCode.String, row.BusinessSystemCode, row.ServiceCode, row.TierCode)
		}
		item.FormatFingerprint, item.FormatState, err = logFormatStateForRow(row)
		if err != nil {
			return nil, err
		}
		if row.FormatVerifiedAt.Valid {
			formatted := timestamp(row.FormatVerifiedAt.Time)
			item.FormatVerifiedAt = &formatted
		}
		item.FormatVerifiedSource = row.FormatVerifiedSource.String
		item.FormatVerifiedBy = row.FormatVerifiedBy.String
		items = append(items, item)
	}
	return items, nil
}

type ServiceInstanceLogPath struct {
	Deployment      int64  `json:"deployment"`
	InstanceName    string `json:"instance_name"`
	ResolvedPath    string `json:"resolved_path"`
	ResolutionError string `json:"resolution_error,omitempty"`
}

func resolveServiceInstanceLogPaths(log ServiceTemplateLog, values map[string]string, contexts []db.ListServicePortMacroContextsRow) []ServiceInstanceLogPath {
	var paths []ServiceInstanceLogPath
	different := false
	for _, row := range contexts {
		if !row.DeploymentID.Valid {
			continue
		}
		path, err := logmacro.ResolveChecked(log.PathPattern, values, logmacro.ParseValues(string(row.RuntimeVariables)))
		item := ServiceInstanceLogPath{Deployment: row.DeploymentID.Int64, InstanceName: row.InstanceName.String, ResolvedPath: path}
		if err != nil {
			item.ResolutionError = err.Error()
		}
		different = different || path != log.ResolvedPath || item.ResolutionError != log.ResolutionError
		paths = append(paths, item)
	}
	if !different {
		return nil
	}
	return paths
}

type ServiceTemplateLogStatus struct {
	LogDefinition     int64
	FormatFingerprint string
	FormatState       string
	CollectionEnabled *bool
	HasProcessingRule bool
}

// ListServiceTemplateLogStatuses 读取层级状态汇总所需字段，不校验路径、保留档位或 data stream。
// 单条规则格式无效时保守计为未认证，避免一个历史异常配置拖垮整批服务树汇总。
func (r *Repository) ListServiceTemplateLogStatuses(ctx context.Context, serviceID int64) ([]ServiceTemplateLogStatus, error) {
	rows, err := r.queries.ListServiceTemplateLogs(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	statuses := make([]ServiceTemplateLogStatus, 0, len(rows))
	for _, row := range rows {
		fingerprint, formatState, formatErr := logFormatStateForRow(row)
		if formatErr != nil {
			formatState = formatStateUnverified
		}
		statuses = append(statuses, ServiceTemplateLogStatus{
			LogDefinition: row.ID, FormatFingerprint: fingerprint,
			FormatState: formatState, CollectionEnabled: row.OverrideCollectionEnabled,
			HasProcessingRule: row.ProcessingRuleID.Valid,
		})
	}
	return statuses, nil
}

func logFormatStateForRow(row db.ListServiceTemplateLogsRow) (string, string, error) {
	ruleSignature, err := logFormatRuleSignature(logFormatRuleInput{
		InputFormat: row.ProcessingRuleInputFormat, MultilineEnabled: row.ProcessingRuleMultilineEnabled,
		StartPattern: row.ProcessingRuleStartPattern, ContinuationPattern: row.ProcessingRuleContinuationPattern,
		FlushTimeout: row.ProcessingRuleFlushTimeout, PipelineBody: row.ProcessingRulePipelineBody,
	})
	if err != nil {
		return "", "", fmt.Errorf("日志定义 %d 的格式指纹计算失败: %w", row.ID, err)
	}
	fingerprint := logFormatFingerprintOf(logFormatFingerprintInput{
		LogDefinition: row.ID, LogName: row.Name, PathPattern: row.PathPattern,
		ExcludeDirectories:  string(row.ExcludeDirectories),
		ExcludeFilePatterns: string(row.ExcludeFilePatterns),
		RuleID:              row.ProcessingRuleID.Int64, RuleParsingSignature: ruleSignature,
		MacroValues: string(row.MacroValues), ApplicationVersion: row.ApplicationVersionID,
	})
	state := formatStateUnverified
	if stored := row.FormatVerifiedFingerprint.String; stored != "" {
		if stored == fingerprint {
			state = formatStateVerified
		} else {
			state = formatStateNeedsRecheck
		}
	}
	return fingerprint, state, nil
}

// ListServiceLogSettings 读回服务的日志覆盖行（只有采集开关/档位/过滤规则三项，
// 解析规则属于模板日志定义，不在覆盖里）。
func (r *Repository) ListServiceLogSettings(ctx context.Context, serviceID int64) ([]ServiceLogSettingInput, error) {
	rows, err := r.queries.ListServiceLogSettings(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	items := make([]ServiceLogSettingInput, 0, len(rows))
	for _, row := range rows {
		items = append(items, ServiceLogSettingInput{
			LogDefinition:        row.LogDefinitionID,
			RetentionTier:        intPtr(row.RetentionTierID),
			CollectionEnabled:    row.CollectionEnabled,
			CollectionFilterRule: intPtr(row.CollectionFilterRuleID),
		})
	}
	return items, nil
}

// ServiceLogOverrideInput 按行修改服务级日志覆盖：只有"采集开关"与"保留档位"两项
// （解析规则只由部署模板决定、采集过滤规则选了不生效，都不在这里）。
//
// 两个字段都是"覆盖值"语义：nil = 不覆盖（采集默认采、档位继承服务默认），与覆盖行不存在等价。
type ServiceLogOverrideInput struct {
	LogDefinition     int64  `json:"log_definition_id"`
	CollectionEnabled *bool  `json:"collection_enabled"`
	RetentionTier     *int64 `json:"retention_tier"`
	// 采集过滤的两个方向（三态：null 继承模板 / 0 显式关闭 / >0 指定规则）。
	// 与采集开关、档位一样是"按行 upsert，不碰其他列"，所以内联改动不会影响别的日志。
	CollectionFilterRule        *int64 `json:"collection_filter_rule"`
	CollectionExcludeFilterRule *int64 `json:"collection_exclude_filter_rule"`
	// ExtraProcessors 服务级后处理器（JSON 数组，null/缺列 = 不启用）。
	// 校验与归一见 ValidateServiceExtraProcessors；非空时保存后触发包装 pipeline 对账。
	ExtraProcessors json.RawMessage `json:"extra_processors"`
}

// normalizeExtraProcessors 回读口径归一：库里是 NOT NULL DEFAULT '[]'，但历史行/直接改库
// 可能出现 NULL 或空白——统一成 `[]`，前端不必判 null。
func normalizeExtraProcessors(raw json.RawMessage) json.RawMessage {
	if trimmed := trimJSONSpace(raw); len(trimmed) > 0 {
		return trimmed
	}
	return json.RawMessage("[]")
}

// UpsertServiceLogOverride 写回一条覆盖行（没有就插）。
//
// **不碰 format_verified_***：认证结果只由格式认证流程写。改采集开关/档位既不改日志格式、
// 也不进认证指纹（见 log_format_fingerprint.go 的输入清单），所以覆盖值更新后认证状态必须
// 原样保留——UPDATE 分支只列这两个覆盖列就是靠这一点保证的，改动这里要同步改
// TestUpsertServiceLogOverrideKeepsFormatVerification。
//
// ExtraProcessors：保存路径必须先过 ValidateServiceExtraProcessors 并传归一化后的数组
// （显式清空传 `[]`）；传 NULL = 不动该列（编辑逻辑服务表单的整表替换路径专用，见查询注释）。
func (r *Repository) UpsertServiceLogOverride(ctx context.Context, serviceID int64, input ServiceLogOverrideInput, checkers ...func(context.Context, db.DBTX, int64) error) error {
	tx, err := beginLogConfigWrite(ctx, r.pool)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	extra := input.ExtraProcessors
	if extra == nil {
		// 日志中心的按行保存路径没有"不知道这一列"的情形：缺列按不启用归一，
		// 避免"前端漏传就静默清不掉"（清空必须显式传 []）。
		extra = json.RawMessage("[]")
	}
	if err = db.New(tx).UpsertServiceLogOverride(ctx, db.UpsertServiceLogOverrideParams{
		CreateTime: now, UpdateTime: now,
		CollectionEnabled:             input.CollectionEnabled,
		LogDefinitionID:               input.LogDefinition,
		RetentionTierID:               nullableInt(input.RetentionTier),
		ServiceID:                     serviceID,
		CollectionFilterRuleID:        nullableInt(input.CollectionFilterRule),
		CollectionExcludeFilterRuleID: nullableInt(input.CollectionExcludeFilterRule),
		ExtraProcessors:               extra,
	}); err != nil {
		return err
	}
	if len(checkers) > 0 && checkers[0] != nil {
		if err = checkers[0](ctx, tx, serviceID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertServiceLogOverrides 在一个事务里逐行写回覆盖值（批量路径专用）。
//
// 为什么批量要单独一条路：日志中心页的批量操作把它**同一次动作**涉及的几十行一次提交，
// 逐行发 HTTP 会让服务端对每个 id 都重算一遍模板日志与认证指纹（两次全表读），而且中途失败
// 会留下"改了一半"的界面。这里一次事务写完成，服务层只做一次校验读 + 一次回读。
func (r *Repository) UpsertServiceLogOverrides(ctx context.Context, serviceID int64, inputs []ServiceLogOverrideInput, checkers ...func(context.Context, db.DBTX, int64) error) error {
	now := time.Now().UTC()
	tx, err := beginLogConfigWrite(ctx, r.pool)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	queries := db.New(tx)
	for _, input := range inputs {
		extra := input.ExtraProcessors
		if extra == nil {
			extra = json.RawMessage("[]")
		}
		if err = queries.UpsertServiceLogOverride(ctx, db.UpsertServiceLogOverrideParams{
			CreateTime: now, UpdateTime: now,
			CollectionEnabled:             input.CollectionEnabled,
			LogDefinitionID:               input.LogDefinition,
			RetentionTierID:               nullableInt(input.RetentionTier),
			ServiceID:                     serviceID,
			CollectionFilterRuleID:        nullableInt(input.CollectionFilterRule),
			CollectionExcludeFilterRuleID: nullableInt(input.CollectionExcludeFilterRule),
			ExtraProcessors:               extra,
		}); err != nil {
			return err
		}
	}
	if len(checkers) > 0 && checkers[0] != nil {
		if err = checkers[0](ctx, tx, serviceID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveServiceLogOverride 按行保存一条 (服务 × 日志定义) 的覆盖值，并回读该行。
//
// 与 SaveApplicationService 的 log_settings **不是同一套语义**：后者是整表替换
// （提交的集合即全量，先 DELETE 再逐行重插），只允许"完整表单"调用；按行操作必须走这里，
// 否则一次内联改动会把该服务其他日志的覆盖值一起删掉。两者边界见
// docs/architecture/LOG_COLLECTION_ARCHITECTURE.md §9.5。
//
// 校验：这条日志定义必须属于该服务当前所用的部署模板（否则就是往别的服务的行上写），
// 档位 ID 由外键兜底（不存在会被数据库拒绝并翻译成"关联资产不存在"）。
func (s *Service) SaveServiceLogOverride(ctx context.Context, serviceID int64, input ServiceLogOverrideInput) (ServiceTemplateLog, error) {
	if serviceID < 1 || input.LogDefinition < 1 {
		return ServiceTemplateLog{}, ErrInvalid
	}
	rows, err := s.repository.ListServiceTemplateLogs(ctx, serviceID)
	if err != nil {
		return ServiceTemplateLog{}, translate(err)
	}
	var target *ServiceTemplateLog
	for index := range rows {
		if rows[index].LogDefinition == input.LogDefinition {
			target = &rows[index]
			break
		}
	}
	if target == nil {
		return ServiceTemplateLog{}, ErrNotFound
	}
	// 后处理器：先校验归一（错误要在写库前暴露），落库后触发包装 pipeline 对账
	//（幂等；失败让整次保存以错误呈现，重试保存可补齐——见 syncServiceLogPipelines）。
	normalized, err := ValidateServiceExtraProcessors(input.ExtraProcessors)
	if err != nil {
		return ServiceTemplateLog{}, apperror.WithCause(apperror.New(apperror.CodeInvalidArgument, err.Error()), err)
	}
	input.ExtraProcessors = normalized
	if err = s.repository.UpsertServiceLogOverride(ctx, serviceID, input, s.checkLogConfigConsistency); err != nil {
		return ServiceTemplateLog{}, translate(err)
	}
	if err = s.syncServiceLogPipelines(ctx, serviceID); err != nil {
		return ServiceTemplateLog{}, err
	}
	// 回读：覆盖值与认证状态都由后端算，前端不自己拼（与格式认证同一做法）。
	refreshed, err := s.repository.ListServiceTemplateLogs(ctx, serviceID)
	if err != nil {
		return ServiceTemplateLog{}, translate(err)
	}
	for index := range refreshed {
		if refreshed[index].LogDefinition == input.LogDefinition {
			return refreshed[index], nil
		}
	}
	return *target, nil
}

// MaxBatchLogOverrides 一次批量覆盖值提交的行数上限。日志中心页的"全选"就是一屏的
// 日志定义（通常几条到几十条），上限只是防线：再多的量应该走部署模板调整，而不是批量刷覆盖值。
const MaxBatchLogOverrides = 500

// ServiceLogOverrideBatchResult 批量提交里**单条**的结果：与批量删除同口径——
// 不属于本服务模板的日志记 ok=false 并说明原因，不整体失败，其余照常写入。
type ServiceLogOverrideBatchResult struct {
	// LogDefinition 就是前端表格的行键（这条日志定义），前端用它把失败项对回到日志名。
	LogDefinition int64  `json:"id"`
	Code          int    `json:"code"`
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
}

// BatchSaveServiceLogOverrides 批量按行保存覆盖值（日志中心页的批量操作）。
//
// 与单条 SaveServiceLogOverride **同一套按行语义**，只是共用一次校验读与一次事务：
//   - 每个 item 都是该行覆盖值的**全集**（缺列 = 清成"不覆盖"），调用方必须从服务端回读的
//     行出发构造，只覆盖这次要改的那一列——否则会把其他列静默清空，与单条接口是同一个坑。
//   - 日志定义必须属于该服务当前所用的部署模板；不属于的记 ok=false（ErrNotFound 的批量口径），
//     剩下的照写，不整体失败。
//   - 全部写入在**一个事务**里完成：批量动作要么都落库、要么都不落（事务失败时返回 error），
//     不留半套配置给界面。与"批量删除逐 id 独立"的差别在于这里没有可独立的部分——
//     同一个批量动作改的是同一列的同一个值。
//
// 不返回回读行：调用方（日志中心页）在批量后重新拉一次 log-config（那一份还带认证状态与
// 待下发判定），比在这里逐行拼更不容易出现"界面显示的和库里不一致"。
func (s *Service) BatchSaveServiceLogOverrides(ctx context.Context, serviceID int64, inputs []ServiceLogOverrideInput) ([]ServiceLogOverrideBatchResult, error) {
	if serviceID < 1 || len(inputs) == 0 || len(inputs) > MaxBatchLogOverrides {
		return nil, ErrInvalid
	}
	rows, err := s.repository.ListServiceTemplateLogs(ctx, serviceID)
	if err != nil {
		return nil, translate(err)
	}
	// 本服务模板下的日志定义集合：不在其中的一律拒绝（否则就是往别的服务的行上写）。
	belongs := make(map[int64]bool, len(rows))
	for _, row := range rows {
		belongs[row.LogDefinition] = true
	}
	results := make([]ServiceLogOverrideBatchResult, 0, len(inputs))
	applicable := make([]ServiceLogOverrideInput, 0, len(inputs))
	for _, input := range inputs {
		if !belongs[input.LogDefinition] {
			results = append(results, ServiceLogOverrideBatchResult{
				LogDefinition: input.LogDefinition, Code: 404, OK: false,
				Message: "该日志不属于本服务的部署模板",
			})
			continue
		}
		// 后处理器逐行校验：不合法的行记 ok=false，其余照写（与"不属于本模板"同一口径）。
		normalized, err := ValidateServiceExtraProcessors(input.ExtraProcessors)
		if err != nil {
			results = append(results, ServiceLogOverrideBatchResult{
				LogDefinition: input.LogDefinition, Code: 400, OK: false,
				Message: err.Error(),
			})
			continue
		}
		input.ExtraProcessors = normalized
		results = append(results, ServiceLogOverrideBatchResult{LogDefinition: input.LogDefinition, Code: 200, OK: true})
		applicable = append(applicable, input)
	}
	if len(applicable) == 0 {
		// 一条都不适用：不是错误响应，把逐条原因照常返回（前端按 ok=false 提示）。
		return results, nil
	}
	if err = s.repository.UpsertServiceLogOverrides(ctx, serviceID, applicable, s.checkLogConfigConsistency); err != nil {
		return nil, translate(err)
	}
	// 事务提交后统一对账一次（整批只有这一个服务的包装要同步）；失败把整批以错误呈现，
	// 数据已落库且对账幂等，重试保存即可补齐。
	if err = s.syncServiceLogPipelines(ctx, serviceID); err != nil {
		return nil, err
	}
	return results, nil
}

// GetServiceLogDefaults 读服务级的两个日志默认值：采集总开关 + 默认保留档位（服务不存在时 ErrNotFound）。
//
// 两个一起读：日志中心的「日志配置」既要区分"总开关关了"与"逐条关了"，也要回答
// "**继承服务默认**的档位到底是哪一档"（现场反馈"我怎么知道默认是什么呢"）。
// 旧记录档位为空时如实返回，界面要求补选，不猜测平台默认档。
func (r *Repository) GetServiceLogDefaults(ctx context.Context, serviceID int64) (bool, *int64, error) {
	row, err := r.queries.GetApplicationServiceLogDefaults(ctx, serviceID)
	if err != nil {
		return false, nil, translate(err)
	}
	return row.LogCollectionEnabled, intPtr(row.LogRetentionTierID), nil
}

// SetServiceLogCollection 单独写服务级日志采集总开关（log_collection_enabled）。
//
// 关掉之后：该服务下**任何**日志都不再被采集（渲染层按 `s.log_collection_enabled = TRUE` 过滤），
// 逐条日志的开关随之失去意义——但逐条开关是"配置意图"，仍然保留，重新打开总开关即恢复原样。
//
// 不影响格式认证：总开关不进认证指纹，认证四列也在 log_setting 行上、不在这张表。
// 返回写入后的值（回读口径统一由后端给，前端不自己拼）。
func (s *Service) SetServiceLogCollection(ctx context.Context, serviceID int64, enabled bool) (bool, error) {
	if serviceID < 1 {
		return false, ErrInvalid
	}
	tx, err := beginLogConfigWrite(ctx, s.repository.pool)
	if err != nil {
		return false, translate(err)
	}
	defer tx.Rollback()
	result, err := db.New(tx).UpdateApplicationServiceLogCollection(ctx, db.UpdateApplicationServiceLogCollectionParams{
		UpdateTime: time.Now().UTC(), LogCollectionEnabled: enabled, ID: serviceID,
	})
	if err != nil {
		return false, translate(err)
	}
	if affected, affectedErr := result.RowsAffected(); affectedErr == nil && affected == 0 {
		// 服务不存在（或 id 写错）：必须报出来，不能让"什么都没改"看起来像成功。
		return false, ErrNotFound
	}
	if err = s.checkLogConfigConsistency(ctx, tx, serviceID); err != nil {
		return false, translate(err)
	}
	if err = tx.Commit(); err != nil {
		return false, translate(err)
	}
	return enabled, nil
}
