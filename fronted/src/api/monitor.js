import requestUtil from '@/util/request'

const prefix = 'monitor/'

// 目标页统一展开逐台结果，不再由全局拦截器重复提示批量业务错误。
const postTargetBatch = (path, body) => requestUtil.post(prefix + path, body, null, { suppressBusinessErrorMessage: true })

export function getMonitorSummary() {
  return requestUtil.get(prefix + 'summary/')
}

export function getSoftwarePackages(params) {
  return requestUtil.get(prefix + 'packages/', params)
}

export function createSoftwarePackage(data) {
  return requestUtil.post(prefix + 'packages/', data)
}

export function uploadSoftwarePackageFile(id, formData) {
  return requestUtil.fileUpload(prefix + `packages/${id}/upload/`, formData)
}

export function updateSoftwarePackage(id, data) {
  return requestUtil.patch(prefix + `packages/${id}/`, data)
}

export function syncSoftwarePackageFromOfficial(id, version) {
  // 服务端需从 GitHub 下载官方 tarball，放宽超时避免网络较慢时误判失败
  return requestUtil.post(prefix + `packages/${id}/sync-official/`, { version }, 60000)
}

export function batchDeleteSoftwarePackages(ids) {
  return requestUtil.post(prefix + 'packages/batch-delete/', { ids })
}

export function getPrometheusOverview() {
  return requestUtil.get(prefix + 'targets/prometheus/overview/')
}

export function getPrometheusTargets() {
  return requestUtil.get(prefix + 'targets/prometheus/targets/')
}

export function getPrometheusTsdbStatus() {
  return requestUtil.get(prefix + 'targets/prometheus/tsdb-status/')
}

export function getPrometheusConfig() {
  return requestUtil.get(prefix + 'targets/prometheus/config/')
}

export function getPrometheusFlags() {
  return requestUtil.get(prefix + 'targets/prometheus/flags/')
}

export function queryPrometheusInstant(params, options) {
  return requestUtil.get(prefix + 'targets/prometheus/query/', params, null, options)
}

export function queryPrometheusRange(params) {
  return requestUtil.get(prefix + 'targets/prometheus/query-range/', params)
}

export function getPrometheusAlerts() {
  return requestUtil.get(prefix + 'current-alerts/')
}

export const getManagedAlertRules = () => requestUtil.get(prefix + 'alert-rules/')
export const saveManagedAlertGroup = ({ id, ...group }) => id
  ? requestUtil.patch(prefix + `alert-rule-groups/${id}/`, group)
  : requestUtil.post(prefix + 'alert-rule-groups/', group)
export const deleteManagedAlertGroups = (ids) => requestUtil.post(prefix + 'alert-rule-groups/batch-delete/', { ids })
export const getVmalertStatus = () => requestUtil.get(prefix + 'vmalert/status/', {}, null, { suppressBusinessErrorMessage: true })
export const saveManagedAlertRule = (rule) => rule.id
  ? requestUtil.patch(prefix + `alert-rules/${rule.id}/`, rule)
  : requestUtil.post(prefix + 'alert-rules/', rule)
export const deleteManagedAlertRules = (ids) => requestUtil.post(prefix + 'alert-rules/batch-delete/', { ids })
export const validateManagedAlertRule = ({ id, ...rule }) => requestUtil.post(
  prefix + (id ? `alert-rules/${id}/validate/` : 'alert-rules/validate/'),
  rule,
  null,
  { suppressBusinessErrorMessage: true },
)
export const publishManagedAlertRules = () => requestUtil.post(prefix + 'alert-rules/publish/', {}, 50000)
export function uploadVmalertPackage(file, onUploadProgress) {
  const form = new FormData()
  form.append('file', file)
  return requestUtil.fileUpload(prefix + 'vmalert/upload/', form, { timeout: 120000, onUploadProgress })
}
export const activateVmalertPackage = (digest) => requestUtil.post(prefix + 'vmalert/activate/', { digest })

// 历史告警：backend 替代 Alertmanager 接收 Prometheus 推送后落库的历史记录（只读查询）。
export function getAlertHistories(params) {
  return requestUtil.get(prefix + 'alert-histories/', params)
}
export const getAlertHistory = (id) => requestUtil.get(prefix + `alert-histories/${id}/`)

// 用户视角的通知链路诊断（P1）：userId 为空表示当前登录用户。
export function getUserNotificationChain(userId) {
  return requestUtil.get(prefix + 'alert-notification/user-chain/', userId ? { user_id: userId } : {})
}

// 单条历史告警的完整通知链路（P2）：路由匹配 → 媒介 → 用户绑定 → 事件/投递明细。
export function getAlertNotificationChain(historyId) {
  return requestUtil.get(prefix + `alert-notification/chain/${historyId}/`)
}

export function getAlertMediaList(params) {
  return requestUtil.get(prefix + 'media/', params)
}

export function createAlertMedia(data) {
  return requestUtil.post(prefix + 'media/', data)
}

export function updateAlertMedia(id, data) {
  return requestUtil.patch(prefix + `media/${id}/`, data)
}

export function batchDeleteAlertMedias(ids) {
  return requestUtil.post(prefix + 'media/batch-delete/', { ids })
}

export function testAlertMedia(id, data) {
  return requestUtil.post(prefix + `media/${id}/test/`, data)
}

export function previewAlertMediaTemplate(data) {
  return requestUtil.post(prefix + 'media/template-preview/', data)
}

// 通知策略树（Grafana notification policy 模型）：根节点内置，子策略按 position 排序。
export function getNotificationPolicyList() {
  return requestUtil.get(prefix + 'notification-policies/')
}

export function createNotificationPolicy(data) {
  return requestUtil.post(prefix + 'notification-policies/create/', data)
}

export function updateNotificationPolicy(data) {
  return requestUtil.post(prefix + 'notification-policies/update/', data)
}

export function batchDeleteNotificationPolicies(ids) {
  return requestUtil.post(prefix + 'notification-policies/batch-delete/', { ids })
}

export function retryManagedTarget(id) {
  return requestUtil.post(prefix + `targets/${id}/retry/`)
}

export function cancelManagedTarget(id) {
  return requestUtil.post(prefix + `targets/${id}/cancel/`)
}

export function checkManagedTargetServiceStatus(id) {
  return requestUtil.get(prefix + `targets/${id}/check-service-status/`)
}

export function startManagedTargetService(id) {
  return requestUtil.post(prefix + `targets/${id}/start-service/`)
}

export function stopManagedTargetService(id) {
  return requestUtil.post(prefix + `targets/${id}/stop-service/`)
}

export function getMonitorInstallHistoryList(params) {
  return requestUtil.get(prefix + 'install-histories/', params)
}

export function getElasticsearchClusterList(params) {
  return requestUtil.get(prefix + 'elasticsearch-clusters/', params)
}

export function saveElasticsearchCluster(data) {
  return data.id
    ? requestUtil.patch(prefix + `elasticsearch-clusters/${data.id}/`, data)
    : requestUtil.post(prefix + 'elasticsearch-clusters/', data)
}

export function batchDeleteElasticsearchClusters(ids) {
  return requestUtil.post(prefix + 'elasticsearch-clusters/batch-delete/', { ids })
}

export function testElasticsearchCluster(id) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/test-connection/`)
}

// 日志采集链路逐层对账（只读）：索引模板 / 保留策略 / 解析规则 / 主机配置 / 采集进程 / 数据写入
export function getLogPipelineHealth(id) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/log-health/`)
}

// 展示集群实际的索引模板 mapping（字段名/类型），读不到时后端回退内置标准字段
export function getElasticsearchIndexTemplate(id) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/index-template/`)
}

export function simulateElasticsearchPipeline(id, payload) {
  return requestUtil.post(prefix + `elasticsearch-clusters/${id}/pipeline-simulate/`, payload)
}

// 按逻辑服务查询原始日志：params 仅支持后端白名单字段（application_service_id/start/end/keyword/log_level/instance/host_ip/log_name/error_fingerprint/size/offset）
export function searchElasticsearchLogs(id, params) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/log-search/`, params)
}

export function getLogLiveTailStatus() {
  return requestUtil.get(prefix + 'log-tail/status/')
}

// 通用分面统计：params.field 必须是后端白名单字段之一；options_only=true 只聚合候选值与计数，不计算样例/趋势。
export function searchElasticsearchLogFacetStats(id, params) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/log-facet-stats/`, params)
}

// 强制刷新该逻辑服务"采集中的 data stream"的 ES 索引（refresh_interval=10s 导致新日志要等一会
// 才可查，这里点一下立即刷新）。params 只需 application_service_id。
export function refreshElasticsearchLogIndex(id, params) {
  return requestUtil.post(prefix + `elasticsearch-clusters/${id}/log-refresh/`, params)
}

// 存储水位总览：data stream 运行态（大小/docs/rollover/ILM）+ 节点磁盘 + 服务树维度数据
// 存储水位总览。params 支持 application_service_id：只取该逻辑服务的流，并且后端会直接把 ES
// 查询收窄到该服务的索引（不是取全量再前端过滤），供「日志中心 → 本服务水位」用。
// 用 id 而不是 service_code：逻辑服务编码允许跨业务/环境重复，只凭 code 会命中错的维度段。
// 不传 application_service_id 时是**全量视图**：「日志中心 → 存储水位」tab 未选中服务（或选的
// 是项目/业务系统/环境）时用，前端再按树的层级过滤。
export function getLogStorageOverview(id, params) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/log-storage-overview/`, params)
}

// 逻辑服务写入量：terms 聚合文档数（非磁盘占用口径），params: business_system/environment/days
export function getLogServiceUsage(id, params) {
  return requestUtil.get(prefix + `elasticsearch-clusters/${id}/log-service-usage/`, params)
}

// 采集配置差异：期望片段 vs 主机上**已下发**的 inputs.d 片段（逐文件 added/removed/changed/unchanged
// + 两侧完整内容，行级 diff 由前端算）。params 可带 application_service_id：带上就再给该服务在这台
// 主机上的子指纹与"本服务是否待下发"。
// 差异内容必须读主机（库里只落指纹），所以主机离线时响应里 read_error 有话说、files 只含期望侧。
export function getLogTargetConfigDiff(id, params, options) {
  return requestUtil.get(prefix + `log-targets/${id}/config-diff/`, params, 60000, options)
}

export function getFilebeatMainConfigDiff(id) {
  return requestUtil.get(prefix + `log-targets/${id}/main-config-diff/`, undefined, 60000)
}

export function applyFilebeatMainConfig(id) {
  return requestUtil.post(prefix + `log-targets/${id}/apply-main-config/`, {}, 120000)
}

export function getLogProcessingRules(params) {
  return requestUtil.get(prefix + 'log-processing-rules/', params)
}

export function saveLogProcessingRule(data) {
  return data.id
    ? requestUtil.patch(prefix + `log-processing-rules/${data.id}/`, data)
    : requestUtil.post(prefix + 'log-processing-rules/', data)
}

export function batchDeleteLogProcessingRules(ids) {
  return requestUtil.post(prefix + 'log-processing-rules/batch-delete/', { ids })
}

// 解析规则的引用关系（模板日志定义 → 部署模板 → 逻辑服务），一次全量返回，前端按应用筛选。
export function getLogProcessingRuleUsages() {
  return requestUtil.get(prefix + 'log-processing-rules/usage/')
}

export function getLogCollectionFilterRules(params) {
  return requestUtil.get(prefix + 'log-collection-filter-rules/', params)
}

export function saveLogCollectionFilterRule(data) {
  return data.id
    ? requestUtil.patch(prefix + `log-collection-filter-rules/${data.id}/`, data)
    : requestUtil.post(prefix + 'log-collection-filter-rules/', data)
}

export function batchDeleteLogCollectionFilterRules(ids) {
  return requestUtil.post(prefix + 'log-collection-filter-rules/batch-delete/', { ids })
}

// 日志保留档位：档位即 data stream 后缀，保存后后端会把 ILM policy 重新下发到集群
export function getLogRetentionTiers(params) {
  return requestUtil.get(prefix + 'log-retention-tiers/', params)
}

export function saveLogRetentionTier(data) {
  return data.id
    ? requestUtil.patch(prefix + `log-retention-tiers/${data.id}/`, data)
    : requestUtil.post(prefix + 'log-retention-tiers/', data)
}

export function batchDeleteLogRetentionTiers(ids) {
  return requestUtil.post(prefix + 'log-retention-tiers/batch-delete/', { ids })
}

export function checkLogCollectionStatus(id) {
  return requestUtil.get(prefix + `log-targets/${id}/check-status/`)
}

export function retryLogCollectionTarget(id) {
  return requestUtil.post(prefix + `log-targets/${id}/retry/`, {})
}

export function startLogCollectionService(id) {
  return requestUtil.post(prefix + `log-targets/${id}/start-service/`, {})
}

export function stopLogCollectionService(id) {
  return requestUtil.post(prefix + `log-targets/${id}/stop-service/`, {})
}

export function cancelLogCollectionTarget(id) {
  return requestUtil.post(prefix + `log-targets/${id}/cancel/`, {})
}

// 批量动作（下发配置 / 安装重试）不再同步跑完：后端建作业 + 入队，前端轮询作业进度。
// ids 省略且 action=apply 表示"全部待下发"（由后端实时算）。
// 服务级下发状态：承载该服务的**主机清单**（区分已纳管/未纳管）+ 各主机配置态聚合。
// 聚合而不是服务级指纹：config_fingerprint 是主机级的（同一服务在不同主机上因实例级
// runtime_variables 不同，渲染结果本就不同）。这个接口不查 ES，只做一次渲染比对。
export function getServiceLogConfigState(applicationServiceId) {
  return requestUtil.get(prefix + 'log-targets/service-config-state/', { application_service_id: applicationServiceId })
}

// 服务级「采集链路」诊断：查不到日志时按层回答断在哪（agent 在线 / Filebeat 进程 / 配置下发 /
// 解析规则是否已发布 / 最近有没有在写）。判定与链路体检同源，只是按服务收窄。
export function getServiceCollectionChain(applicationServiceId) {
  return requestUtil.get(prefix + 'log-targets/service-collection-chain/', { application_service_id: applicationServiceId })
}

// 服务级下发：对承载该服务的全部**已纳管**主机重下发（后端逐台全量——agent 侧 apply 是
// "交付即该主机 inputs.d 全量，未交付的 .yml 删除"，所以只能整台来）。返回批量作业，进度另查。
export function applyLogTargetsForService(applicationServiceId) {
  return requestUtil.post(prefix + 'log-targets/service-apply/', { application_service_id: applicationServiceId })
}

export function createLogBatchJob(action, ids) {
  const body = { action }
  if (Array.isArray(ids) && ids.length) body.ids = ids
  return requestUtil.post(prefix + 'log-targets/batch-jobs/', body)
}

export function getLogBatchJob(id) {
  return requestUtil.get(prefix + `log-targets/batch-jobs/${id}/`)
}

// 页面上还在跑的批量作业（刷新页面后仍能接着看进度）；没有时 data 为 null。
export function getActiveLogBatchJob(action) {
  return requestUtil.get(prefix + 'log-targets/batch-jobs/active/', { action })
}

export function batchStartLogCollectionTargets(ids) {
  return postTargetBatch('log-targets/batch-start-service/', { ids })
}

export function batchStopLogCollectionTargets(ids) {
  return postTargetBatch('log-targets/batch-stop-service/', { ids })
}

export function batchDeleteLogCollectionTargets(ids) {
  return requestUtil.post(prefix + 'log-targets/batch-delete/', { ids })
}

export function batchCreateLogCollectionTargets(hostIds, installNow = false) {
  return postTargetBatch('log-targets/batch-create/', { host_ids: hostIds, install_now: installNow })
}

export function getMonitorHostGroupTree() {
  return requestUtil.get(prefix + 'targets/host-group-tree/')
}

export function getMonitorHostOverview(params) {
  return requestUtil.get(prefix + 'targets/host-overview/', params)
}

export function getMonitorExporterOptions() {
  return requestUtil.get(prefix + 'targets/exporter-options/')
}

export function batchCreateMonitorTargets(payload) {
  return postTargetBatch('targets/batch-create/', payload)
}

export function batchDeleteMonitorTargets(ids) {
  return postTargetBatch('targets/batch-delete/', { ids })
}

export function batchStartMonitorTargets(ids) {
  return postTargetBatch('targets/batch-start-service/', { ids })
}

export function batchUninstallMonitorTargets(ids) {
  return postTargetBatch('targets/batch-uninstall/', { ids })
}

export function batchStopMonitorTargets(ids) {
  return postTargetBatch('targets/batch-stop-service/', { ids })
}

// 清理逻辑服务的数据流数据：mode=all|hours|days，amount 为小时/天数（all 可省略）。
// tier 可选：把范围从"这个服务的所有档位"收窄到某一条流（回收换档位后留下的历史流）。
export function cleanupLogDataStream(payload) {
  return requestUtil.post(prefix + 'log-datastreams/cleanup/', payload)
}

// 按**数据流名**清理（未识别流 / 档位段不在档位表里的历史流的兜底路径）。
// 服务端只收一条具体的数据流名：通配符、后备索引、前缀之外的名字一律拒绝。
export function cleanupLogDataStreamByStream(payload) {
  return requestUtil.post(prefix + 'log-datastreams/cleanup-stream/', payload)
}
