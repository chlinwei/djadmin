import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import store from '@/store'

let panelObserver
beforeEach(() => {
  store.state.role_codes = ['operator']
  store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'monitor:log_collect:execute', 'monitor:logs:delete', 'assets:applications:update']
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback) {
      this.callback = callback
      this.observe = vi.fn()
      this.disconnect = vi.fn()
      panelObserver = this
    }
  })
})
afterEach(() => vi.unstubAllGlobals())

vi.mock('@/api/assets/application', () => ({
  previewApplicationServiceLogGlob: vi.fn(),
  // 层级视图（非服务节点）要用的三份名单 + 多服务日志状态汇总。
  getProjectList: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 301, name: '订单项目' },
  ], count: 1, totalPages: 1 } } })),
  getBusinessSystemList: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 7, code: 'tib', name: '订单系统', project: 301 },
  ], count: 1, totalPages: 1 } } })),
  // 跨服务查询的维度列名称映射需要环境名单（编码 → 名称）。
  getBusinessEnvironmentList: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 10, code: 'poc', name: 'poc' },
  ], count: 1, totalPages: 1 } } })),
  getApplicationServiceList: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 15, code: 'nginx', name: 'nginx', business_system: 7, environment: 10, environment_name: 'poc', log_collection_enabled: true, log_retention_tier: 3 },
    { id: 16, code: 'redis', name: 'redis', business_system: 7, environment: 10, environment_name: 'poc', log_collection_enabled: false, log_retention_tier: null },
  ], count: 2, totalPages: 1 } } })),
  // 一批服务的日志状态汇总：日志定义分桶 + 配置态（待下发）。pending 为 null 表示"没算出来"。
  // 载荷抽成函数是因为有的用例要临时改它，改完还得能还原（clearAllMocks 不清实现）。
  getApplicationServiceLogStatusSummary: vi.fn((serviceIds) => Promise.resolve({ data: { data: logStatusSummaryPayload(serviceIds) } })),
  getApplicationServiceLogConfig: vi.fn(() => Promise.resolve({ data: { data: {
    log_collection_enabled: true,
    service_code: 'nginx',
    // 服务级默认保留档位：界面上的"继承服务默认（…）"靠它写清继承的是哪一档。
    log_retention_tier: 3,
    tier_names: { 3: '标准 30 天' }, filter_names: { 17: '匹配异常' },
    logs: [
    {
      log_definition: 81, name: 'access.log', resolved_path: '/srv/tomcat/logs/application.log',
      template_processing_rule_id: 91, template_processing_rule_name: 'tomcat rule',
      collection_enabled: null, retention_tier: 3, tier_code: 'hot', service_code: 'nginx',
      format_state: 'unverified', data_stream: 'autoadmin-yilake-tib-poc-nginx-wuhan-test',
    },
  ] } } })),
  getApplicationDeploymentList: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 13, instance_name: 'tomcat-1', host_name: 'node-3' },
  ], totalPages: 1 } } })),
  setApplicationServiceLogCollection: vi.fn((_id, enabled) => Promise.resolve({ data: { data: { log_collection_enabled: enabled } } })),
  saveApplicationServiceLogSetting: vi.fn((_id, payload) => Promise.resolve({ data: { data: {
    log_definition: payload.log_definition_id, name: 'access.log',
    resolved_path: '/srv/tomcat/logs/application.log',
    path_pattern: '${APP_HOME}/logs/application.log', template_processing_rule_id: 91,
    template_processing_rule_name: 'tomcat rule', collection_enabled: payload.collection_enabled,
    retention_tier: payload.retention_tier, tier_code: 'hot', service_code: 'nginx', format_state: 'verified',
    data_stream: 'autoadmin-yilake-tib-poc-nginx-wuhan-test',
  } } })),
  // 批量接口的响应口径与批量删除一致：count + 逐条 {id, ok, message}。
  batchSaveApplicationServiceLogSettings: vi.fn((_id, items) => Promise.resolve({ data: { data: {
    count: items.length,
    results: items.map((item) => ({ id: item.log_definition_id, ok: true, message: '' })),
  } } })),
}))

vi.mock('@/api/monitor', () => ({
  createLogBatchJob: vi.fn(() => Promise.resolve({ data: { data: { job: { id: 78 } } } })),
  getElasticsearchClusterList: vi.fn(() => Promise.resolve({ data: { data: { results: [{ id: 1 }] } } })),
  getLogRetentionTiers: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 1, code: 'hot', name: '热（7 天）', is_default: true },
    { id: 3, code: 'std', name: '标准 30 天' },
    { id: 4, code: 'wuhan-test', name: '保留2天' },
  ] } } })),
  getLogStorageOverview: vi.fn(() => Promise.resolve({ data: { data: { data_streams: [
    { name: 'autoadmin-yilake-tib-poc-nginx-wuhan-test', service: 'nginx', tier: 'wuhan-test', docs: 4758176, bytes: 1054670278, ilm_state: 'hot', recognized: true, historical: true, service_enabled: true, service_collection_enabled: true },
    { name: 'autoadmin-yilake-tib-poc-nginx-hot', service: 'nginx', tier: 'hot', docs: 10, bytes: 55867, ilm_state: 'hot', recognized: true, historical: false, service_enabled: false, service_collection_enabled: true },
  ], dims: { services: [
    { id: 15, code: 'nginx', name: 'nginx', business_system: 'tib', environment: 'poc' },
  ] } } } })),
  searchElasticsearchLogs: vi.fn(() => Promise.resolve({ data: { data: { results: [], count: 0 } } })),
  searchElasticsearchLogFacetStats: vi.fn(() => Promise.resolve({ data: { data: { buckets: [] } } })),
  cleanupLogDataStream: vi.fn(),
  cleanupLogDataStreamByStream: vi.fn(),
  getLogProcessingRules: vi.fn(() => Promise.resolve({ data: { data: { results: [] } } })),
  getServiceLogConfigState: vi.fn(() => Promise.resolve({ data: { data: {
    summary: { hosts: 3, managed: 2, unmanaged: 1, synced: 1, drift: 1, never: 0, unknown: 0 },
    hosts: [
      { host_id: 10, host_ip: '10.0.0.10', host_instance_name: 'node-a', target_id: 101, config_state: 'synced', managed: true },
      { host_id: 20, host_ip: '10.0.0.20', host_instance_name: 'node-b', target_id: 102, config_state: 'drift', managed: true },
    ],
    unmanaged_hosts: [{ host_id: 30, host_ip: '10.0.0.30', host_instance_name: 'node-c', target_id: 0, managed: false }],
  } } })),
  getServiceCollectionChain: vi.fn(() => Promise.resolve({ data: { data: {
    service: { id: 15, name: 'nginx', code: 'nginx', enabled: true, log_collection_enabled: true },
    layers: [
      { key: 'agent', name: 'Agent 在线', status: 'ok', summary: '2/2 台正常', items: [] },
      { key: 'runtime', name: '采集进程', status: 'drift', summary: '1/2 台正常（1 台待处理）', items: [
        { name: 'node-a（10.0.0.10）', status: 'ok', detail: '运行中' },
        { name: 'node-b（10.0.0.20）', status: 'drift', detail: 'Filebeat 服务已停止：日志不会写入' },
      ] },
      { key: 'host_configs', name: '主机配置', status: 'drift', summary: '1/2 台正常（1 台待处理）', items: [] },
      { key: 'pipelines', name: '解析规则', status: 'ok', summary: '1 项全部一致', items: [] },
      { key: 'data_flow', name: '数据写入', status: 'warn', summary: '最近 30 分钟没有新日志写入', items: [] },
    ],
    hosts: { items: [
      { host_id: 10, host_ip: '10.0.0.10', host_instance_name: 'node-a', target_id: 101, managed: true, agent_online: true, runtime_status: 'running' },
      { host_id: 20, host_ip: '10.0.0.20', host_instance_name: 'node-b', target_id: 102, managed: true, agent_online: true, runtime_status: 'stopped' },
    ], unmanaged_items: [], summary: { total: 2 } },
    window_minutes: 30,
    checked_at: '2026-09-19T09:00:00Z',
  } } })),
  checkLogCollectionStatus: vi.fn(() => Promise.resolve({ data: { data: { exit_code: 0 } } })),
  getLogCollectionFilterRules: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 1, name: 'common-error', rule_type: 'include', enabled: true, pattern: '(?i)error' },
    { id: 2, name: 'drop-noise', rule_type: 'exclude', enabled: true, pattern: '(?i)healthcheck' },
  ] } } })),
  // 层级视图叶子层的"最近写入"：按**服务编码**聚合文档数（不是服务 id）。
  // 配置差异（默认空差异；用例按需覆盖）。
  getLogTargetConfigDiff: vi.fn(() => Promise.resolve({ data: { data: {
    target_id: 101, host_id: 10, host_ip: '10.0.0.10', host_instance_name: 'node-a',
    state: 'drift', expected_fingerprint: 'e', applied_fingerprint_from_db: 'a',
    files: [], summary: { added: 0, removed: 0, changed: 0, unchanged: 0, unread: 0 }, read_error: '',
  } } })),
  getLogServiceUsage: vi.fn(() => Promise.resolve({ data: { data: {
    business_system: 7, environment: 10, days: 30, total_docs: 2600,
    items: [{ service: 'nginx', project: 'yilake', docs: 2600 }],
  } } })),
  applyLogTargetsForService: vi.fn(() => Promise.resolve({ data: { data: {
    job: { id: 77 }, target_total: 2,
    unmanaged_hosts: [{ host_id: 30, host_ip: '10.0.0.30', host_instance_name: 'node-c' }],
    message: '有 1 台承载主机还没有纳管日志采集，本次不会下发：node-c',
  } } })),
  getLogBatchJob: vi.fn(() => Promise.resolve({ data: { data: {
    id: 77, is_running: false, total_count: 2, success_count: 2, failed_count: 0, pending_count: 0, message: '全部完成',
  } } })),
}))

vi.mock('@/util/deleteConfirm', () => ({ openDeleteConfirm: vi.fn(() => Promise.resolve(true)) }))

import LogCenter from './index.vue'
import { formatStateTooltip } from '@/util/logFormatState'

const serviceScope = {
  nodeType: 'service', applicationServiceId: 15, nodeTitle: 'nginx',
  businessSystemName: 'TIB', environmentName: 'poc',
}

// 富载荷：含集群/数据时间/节点磁盘/维度码/未识别流——旧「存储水位」页能看到的全部信息
// （该页已并入日志中心，见迁移 000038，所以这里的字段不能少）。
function fullOverviewPayload() {
  return {
    cluster: { id: 1, index_prefix: 'autoadmin' },
    generated_at: '2026-09-19T04:00:00Z',
    allocation: [{ node: '192.168.201.123:9200', name: 'es-1', shards: 12, 'disk.used': 85899345920, 'disk.total': 109951162777, 'disk.percent': '78' }],
    dims: {
      projects: [{ id: 15, code: 'yilake', name: 'yilake' }, { id: 2, code: 'nkg', name: 'nkg' }, { id: 1, code: 'kul', name: 'KUL 项目' }],
      business_systems: [
        { id: 19, code: 'tib', name: 'TIB', project_id: 15 },
        { id: 20, code: 'cdm', name: 'CDM', project_id: 15 },
      ],
      environments: [{ id: 10, code: 'poc', name: 'poc' }, { id: 11, code: 'prod', name: '生产' }],
      services: [
        { id: 15, code: 'nginx', name: 'nginx', business_system: 'tib', environment: 'poc' },
        { id: 17, code: 'mgmt', name: 'mgmt', business_system: 'tib', environment: 'poc' },
        { id: 18, code: 'redis', name: 'redis', business_system: 'cdm', environment: 'prod' },
      ],
    },
    data_streams: [
      { name: 'autoadmin-yilake-tib-poc-nginx-hot', project: 'yilake', environment: 'poc', business_system: 'tib', service: 'nginx', tier: 'hot', health: 'green', docs: 10, bytes: 55867, ilm_state: 'hot', recognized: true, service_enabled: true, service_collection_enabled: true, backing_indices: [{ index: '.ds-autoadmin-yilake-tib-poc-nginx-hot-2026.09.19-000001', health: 'green', docs: 10, bytes: 55867, create_at: '2026-09-19T02:00:00Z', ilm_state: 'hot' }] },
      { name: 'autoadmin-yilake-tib-poc-nginx-wuhan-test', project: 'yilake', environment: 'poc', business_system: 'tib', service: 'nginx', tier: 'wuhan-test', health: 'yellow', docs: 4758176, bytes: 1054670278, ilm_state: 'hot', recognized: true, historical: true, service_enabled: true, service_collection_enabled: true, backing_indices: [] },
      { name: 'autoadmin-nkg-tib-poc-mgmt-hot', project: 'nkg', environment: 'poc', business_system: 'tib', service: 'mgmt', tier: 'hot', health: 'green', docs: 5, bytes: 1024, ilm_state: 'hot', recognized: true, service_enabled: true, service_collection_enabled: true, backing_indices: [] },
      { name: 'autoadmin-yilake-tib-poc-legacy-hot', project: 'yilake', environment: 'poc', business_system: 'tib', service: 'legacy', tier: 'hot', health: 'green', docs: 7, bytes: 4096, ilm_state: 'hot', recognized: true, historical: true, service_enabled: true, service_collection_enabled: true, backing_indices: [] },
      { name: 'manual-test-stream', health: 'green', docs: 3, bytes: 2048, ilm_state: '', recognized: false, service_enabled: false, service_collection_enabled: false, backing_indices: [] },
    ],
  }
}

// 层级视图的日志状态汇总载荷（默认 mock 用；用例改过之后也用它还原）。
function logStatusSummaryPayload(serviceIds = []) {
  return {
    items: (serviceIds || []).map((serviceId) => (serviceId === 15
      ? {
        service_id: 15, logs: 6, verified: 2, needs_recheck: 1, unverified: 3, disabled_logs: 1, no_rule: 0,
        pending: { hosts: 3, managed: 2, unmanaged: 1, synced: 1, drift: 1, never: 0 },
      }
      : {
        service_id: 16, logs: 4, verified: 4, needs_recheck: 0, unverified: 0, disabled_logs: 0, no_rule: 0,
        pending: { hosts: 1, managed: 1, unmanaged: 0, synced: 1, drift: 0, never: 0 },
      })),
    totals: {
      services: (serviceIds || []).length, logs: 10, verified: 6, needs_recheck: 1, unverified: 3,
      disabled_logs: 1, no_rule: 0, hosts: 4, managed: 3, unmanaged: 1, synced: 2, drift: 1, never: 0,
    },
    pending_error: '',
  }
}

async function mountPage(query = {}, hash = '') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/monitor/logging/center', component: LogCenter },
      { path: '/other', component: { template: '<div />' } },
    ],
  })
  await router.push({ path: '/monitor/logging/center', query, hash })
  await router.isReady()
  const wrapper = mount(LogCenter, {
    attachTo: document.body,
    global: {
      plugins: [Antd, router],
      stubs: {
        // 树与查询面板各有一整套自己的数据流与 spec，这里只验证本页的接线（scope → 各 tab 的数据）。
        ServiceTree: { name: 'ServiceTree', props: ['selectedScope'], emits: ['select', 'stats-change', 'search-service-ids-change'], template: '<div class="stub-tree" />' },
        LogQueryPanel: { name: 'LogQueryPanel', props: ['scope', 'candidateServices', 'serviceHiddenByTreeSearch', 'dimensionNames', 'scopeTrail'], methods: { resize: vi.fn() }, template: '<div class="stub-query-panel" />' },
        LogFormatVerifyDialog: { name: 'LogFormatVerifyDialog', props: ['open', 'serviceId', 'target', 'targets', 'deploymentOptions'], template: '<div class="stub-verify" />' },
        // echarts 在 jsdom 里没有真实 canvas：只验证 option 接线（option 的构造另有纯函数单测）。
        StorageUsagePie: { name: 'StorageUsagePie', props: ['option'], methods: { resize: vi.fn() }, template: '<div class="stub-pie" />' },
      },
    },
  })
  await flushPromises()
  return wrapper
}

// 两条日志的服务配置：一条"默认全继承"（无覆盖），一条四列都有显式覆盖值——
// 批量改动必须只动被改的那一列，把其他列（筛选/开关/档位）原样带回，这条数据就是为了钉住它。
function configWithTwoLogs() {
  return {
    log_collection_enabled: true,
    service_code: 'nginx',
    logs: [
      {
        log_definition: 81, name: 'access.log', resolved_path: '/srv/tomcat/logs/access.log',
        template_processing_rule_id: 91, template_processing_rule_name: 'tomcat rule',
        collection_enabled: null, retention_tier: 3, tier_code: 'hot', service_code: 'nginx',
        format_state: 'unverified', data_stream: 'autoadmin-yilake-tib-poc-nginx-hot',
      },
      {
        log_definition: 82, name: 'error.log', resolved_path: '/srv/tomcat/logs/error.log',
        // 故意不挂解析规则：批量格式认证要跳过它（认证不了没有规则的日志）。
        template_processing_rule_id: null, template_processing_rule_name: '',
        collection_enabled: false, retention_tier: null, tier_code: 'std', service_code: 'nginx',
        collection_filter_rule_id: 1, collection_exclude_filter_rule_id: 0,
        template_filter_include_rule_id: null, template_filter_exclude_rule_id: null,
        format_state: 'unverified', data_stream: 'autoadmin-yilake-tib-poc-nginx-std',
      },
    ],
  }
}

function storagePageRows(count) {
  return Array.from({ length: count }, (_, index) => ({
    name: `logs-nginx-${String(index).padStart(3, '0')}`,
    recognized: true, service: 'nginx', tier: 'std',
    project: 'yilake', business_system: 'tib', environment: 'poc',
    docs: index + 1, bytes: 100, health: 'green', historical: false,
    service_enabled: true, service_collection_enabled: true, backing_indices: [],
  }))
}

// 勾选日志行：用真实的表格勾选列（多选这个功能本身也是被验的对象）。
async function selectConfigRows(wrapper, indexes = [0, 1]) {
  const boxes = wrapper.findAll('.ant-table-tbody .ant-checkbox-input')
  for (const index of indexes) await boxes[index].setValue(true)
  await flushPromises()
}

describe('日志中心（服务树 + 三个 tab）', () => {
  it('view-only 从服务树进入工作区仍可查看，但不能保存配置、下发或清理日志', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'assets:applications:view']
    const { applyLogTargetsForService, createLogBatchJob, cleanupLogDataStreamByStream } = await import('@/api/monitor')
    const { saveApplicationServiceLogSetting, setApplicationServiceLogCollection } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.logRows.length).toBeGreaterThan(0)
    const api = await import('@/api/monitor')
    expect(api.getLogCollectionFilterRules).not.toHaveBeenCalled()
    expect(api.getLogRetentionTiers).not.toHaveBeenCalled()
    expect((await import('@/api/assets/application')).getApplicationDeploymentList).not.toHaveBeenCalled()
    const row = { ...wrapper.vm.logRows[0], collection_filter_rule_id: 17 }
    expect(wrapper.vm.filterOptionsForRow(row, 'include')).toContainEqual({ value: 17, label: '匹配异常' })
    expect(wrapper.vm.tierOptionsForRow(row)).toContainEqual({ value: 3, label: '标准 30 天' })
    wrapper.vm.openExtraProcessors({ ...row, extra_processors: [{ convert: { field: 'count', type: 'long' } }] })
    await flushPromises()
    const dialog = document.querySelector('.ant-modal-content')
    expect(dialog.querySelector('textarea').disabled).toBe(true)
    expect(dialog.querySelector('textarea').value).toContain('convert')
    expect(dialog.querySelector('.ant-modal-footer').textContent.replace(/\s/g, '')).toBe('关闭')
    await wrapper.vm.saveExtraProcessors()
    expect(wrapper.vm.canApply).toBe(false)
    expect(wrapper.vm.canEditConfig).toBe(false)
    expect(wrapper.findAll('button').some((button) => /下发|清理数据/.test(button.text()))).toBe(false)
    await wrapper.vm.applyService()
    await wrapper.vm.previewScopeApply()
    await wrapper.vm.toggleServiceCollect(false)
    await wrapper.vm.saveOverride({ log_definition: 81 }, { collection_enabled: false })
    wrapper.vm.cleanupStream({ name: 'logs-test' })
    expect(applyLogTargetsForService).not.toHaveBeenCalled()
    expect(createLogBatchJob).not.toHaveBeenCalled()
    expect(saveApplicationServiceLogSetting).not.toHaveBeenCalled()
    expect(setApplicationServiceLogCollection).not.toHaveBeenCalled()
    expect(cleanupLogDataStreamByStream).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('存储水位仅查看权限不显示操作整列，保留后备索引查看', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    const table = wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    expect(table.props('columns').some((column) => column.key === 'actions')).toBe(false)
    expect(table.findAll('th').map((th) => th.text())).not.toContain('操作')
    expect(table.findAll('button').some((button) => /清理数据|切回该档位/.test(button.text()))).toBe(false)
    expect(table.props('columns').some((column) => column.key === 'backing')).toBe(true)
    await table.findAll('button').find((button) => button.text().includes('个')).trigger('click')
    await flushPromises()
    expect(table.text()).toContain('的后备索引')
    wrapper.unmount()
  })

  it('存储水位操作列随权限、服务上下文和可见行动作动态显示', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    const table = () => wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    const actionColumn = () => table().props('columns').find((column) => column.key === 'actions')
    expect(actionColumn()).toBeUndefined()
    store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'monitor:logs:delete']
    await flushPromises()
    expect(actionColumn()).toMatchObject({ fixed: 'right', width: 160 })
    expect(table().text()).toContain('清理数据')
    store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'assets:applications:update']
    await flushPromises()
    expect(actionColumn()).toBeUndefined()

    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    expect(actionColumn()).toMatchObject({ fixed: 'right', width: 160 })
    expect(table().text()).toContain('切回该档位')
    expect(table().text()).not.toContain('清理数据')
    wrapper.vm.storageKeyword = 'nginx-hot'
    await flushPromises()
    expect(actionColumn()).toBeUndefined()
    wrapper.vm.storageKeyword = ''
    await flushPromises()
    expect(actionColumn()).toBeDefined()
    wrapper.vm.storageRows = [{ name: 'shared-history', shared_source_id: 7, recognized: true, historical: true }]
    await flushPromises()
    expect(actionColumn()).toBeUndefined()
    store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'monitor:logs:delete']
    await flushPromises()
    expect(actionColumn()).toBeDefined()
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    await flushPromises()
    expect(actionColumn()).toBeUndefined()
    store.state.perms = ['monitor:view', 'monitor:log_collect:view', 'monitor:logs:delete']
    wrapper.vm.storageRows = []
    await flushPromises()
    expect(actionColumn()).toBeUndefined()
    wrapper.unmount()
  })

  it.each([
    [{ nodeType: 'project', projectId: 301, nodeTitle: '订单项目' }, 'query'],
    [{ nodeType: 'businessSystem', businessSystemId: 7, nodeTitle: '订单系统' }, 'config'],
    [{ nodeType: 'environment', businessSystemId: 7, environment: 10, nodeTitle: 'poc' }, 'storage'],
    [{ nodeType: 'environment', businessSystemId: 7, environment: null, nodeTitle: '未配置环境' }, 'config'],
    [{ nodeType: 'service', applicationServiceId: 15, nodeTitle: 'nginx' }, 'query'],
    [{ nodeType: 'service', applicationServiceId: 15, nodeTitle: 'nginx' }, 'config'],
    [{ nodeType: 'service', applicationServiceId: 15, nodeTitle: 'nginx' }, 'storage'],
    [{ nodeType: 'deployment', applicationServiceId: 15, deploymentId: 13, nodeTitle: 'tomcat-1' }, 'storage'],
  ])('restores selected node %j and tab %s after reopening its URL', async (selectedScope, tab) => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    let wrapper = await mountPage({ unrelated: 'keep' }, '#location')
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', selectedScope)
    await flushPromises()
    await wrapper.get(`[role="tab"][id$="-tab-${tab}"]`).trigger('click')
    await flushPromises()
    const query = { ...wrapper.vm.$router.currentRoute.value.query }
    expect(query).toMatchObject({ node_type: selectedScope.nodeType, unrelated: 'keep' })
    expect(query.panel).toBe(tab === 'query' ? undefined : tab)
    expect(wrapper.vm.$router.currentRoute.value.hash).toBe('#location')
    wrapper.unmount()

    getApplicationServiceLogConfig.mockClear()
    wrapper = await mountPage(query)
    expect(wrapper.findComponent({ name: 'ServiceTree' }).props('selectedScope')).toMatchObject(selectedScope)
    expect(wrapper.vm.activeTab).toBe(tab)
    if (selectedScope.applicationServiceId) {
      expect(getApplicationServiceLogConfig).toHaveBeenCalledWith(selectedScope.applicationServiceId)
    }
    if (tab === 'query') {
      expect(wrapper.findComponent({ name: 'LogQueryPanel' }).props('scope')).toMatchObject(selectedScope)
    }
    wrapper.unmount()
  })

  it('updates links when drilling down and clears stale node IDs at the root', async () => {
    const wrapper = await mountPage({ application_service_id: '15', panel: 'storage' })
    wrapper.vm.drillDown({ nodeType: 'businessSystem', businessSystemId: 7, nodeTitle: '订单系统' })
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.query).toMatchObject({ node_type: 'businessSystem', business_system_id: '7', panel: 'storage' })
    expect(wrapper.vm.$router.currentRoute.value.query.application_service_id).toBeUndefined()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.query).toEqual({ panel: 'storage' })
    wrapper.unmount()
  })

  it('handles new links on the cached page and ignores route changes on other pages', async () => {
    const wrapper = await mountPage()
    await wrapper.vm.$router.push({
      path: '/monitor/logging/center', query: { application_service_id: '15', panel: 'config' },
    })
    await flushPromises()
    expect(wrapper.vm.scope.applicationServiceId).toBe(15)
    expect(wrapper.vm.activeTab).toBe('config')
    await wrapper.vm.$router.push({
      path: '/other', query: { application_service_id: '99', panel: 'storage' },
    })
    await flushPromises()
    expect(wrapper.vm.scope.applicationServiceId).toBe(15)
    expect(wrapper.vm.activeTab).toBe('config')
    wrapper.unmount()
  })

  it('supports the shared panel controls without resetting scope, query instance or tab', async () => {
    const wrapper = await mountPage()
    Object.defineProperty(wrapper.get('.log-center').element, 'clientWidth', { value: 1200 })
    panelObserver.callback()
    const tree = wrapper.findComponent({ name: 'ServiceTree' })
    tree.vm.$emit('select', serviceScope)
    await flushPromises()
    const queryPanel = wrapper.findComponent({ name: 'LogQueryPanel' })
    await wrapper.get('[aria-label="放大面板"]').trigger('click')
    expect(wrapper.get('[role="separator"]').attributes('aria-valuenow')).toBe('640')
    await wrapper.get('[aria-label="还原宽度"]').trigger('click')
    expect(wrapper.get('[role="separator"]').attributes('aria-valuenow')).toBe('260')
    const divider = wrapper.get('[role="separator"]')
    divider.element.setPointerCapture = vi.fn()
    divider.element.hasPointerCapture = vi.fn(() => true)
    divider.element.releasePointerCapture = vi.fn()
    await divider.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 260 })
    await divider.trigger('pointermove', { pointerId: 1, clientX: 420 })
    await divider.trigger('pointerup', { pointerId: 1 })
    expect(divider.attributes('aria-valuenow')).toBe('420')
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    await wrapper.get('[aria-label="收起树面板"]').trigger('click')
    expect(wrapper.get('#log-center-tree-navigation').isVisible()).toBe(false)
    expect(wrapper.findComponent({ name: 'ServiceTree' }).vm).toBe(tree.vm)
    expect(wrapper.findComponent({ name: 'LogQueryPanel' }).vm).toBe(queryPanel.vm)
    expect(queryPanel.props('scope')).toEqual(serviceScope)
    expect(wrapper.vm.activeTab).toBe('storage')
    panelObserver.callback()
    expect(queryPanel.vm.$options.methods.resize).toHaveBeenCalled()
    await wrapper.get('[aria-label="展开树面板"]').trigger('click')
    expect(wrapper.get('#log-center-tree-navigation').isVisible()).toBe(true)
    expect(wrapper.get('[role="separator"]').attributes('aria-valuenow')).toBe('420')
    expect(wrapper.vm.activeTab).toBe('storage')
    wrapper.unmount()
    expect(panelObserver.disconnect).toHaveBeenCalled()
  })

  it('always cleans the exact clicked stream including missing and unknown tiers', async () => {
    const wrapper = await mountPage()
    for (const tier of ['', 'hot', 'unknown-tier']) {
      const name = `autoadmin-yilake-tib-poc-nginx-${tier}`
      wrapper.vm.cleanupStream({ name, tier, service: 'nginx', recognized: true })
      expect(wrapper.vm.cleanupScope).toMatchObject({ kind: 'stream', stream: name })
      expect(wrapper.vm.cleanupScope.serviceId).toBeUndefined()
      expect(wrapper.vm.cleanupScope.tier).toBeUndefined()
    }
    wrapper.unmount()
  })
  it('存储水位默认每页50条，支持翻页和全量排序且不改变汇总或重新查询ES', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    const { getLogStorageOverview } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    wrapper.vm.storageDims = fullOverviewPayload().dims
    wrapper.vm.storageRows = storagePageRows(61)
    await flushPromises()
    const table = wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    const rows = () => table.findAll('tbody > tr.ant-table-row')
    const requests = getLogStorageOverview.mock.calls.length
    expect(table.props('pagination')).toMatchObject({
      current: 1, pageSize: 50, total: 61,
      pageSizeOptions: ['50', '100', '200'], showQuickJumper: true, showSizeChanger: true,
    })
    expect(rows()).toHaveLength(50)
    expect(table.text()).toContain('共 61 条记录')
    const summary = { ...wrapper.vm.storageSummary }
    expect(summary).toMatchObject({ streams: 61, docs: 1891, bytes: 6100 })
    expect(wrapper.vm.storageGroups.find((group) => group.name === 'yilake').streams).toBe(61)
    wrapper.vm.toggleBackingIndices(wrapper.vm.storageRows[0])
    await flushPromises()
    expect(wrapper.vm.expandedRowKeys).toHaveLength(1)
    await table.get('.ant-pagination-next button').trigger('click')
    await flushPromises()
    expect(table.props('pagination').current).toBe(2)
    expect(rows()).toHaveLength(11)
    expect(rows()[0].attributes('data-row-key')).toBe('logs-nginx-050')
    expect(wrapper.vm.expandedRowKeys).toEqual([])
    expect(wrapper.vm.storageSummary).toEqual(summary)

    await table.findAll('th').find((header) => header.text() === '文档数').trigger('click')
    await flushPromises()
    expect(table.props('pagination').current).toBe(1)
    await table.findAll('th').find((header) => header.text() === '文档数').trigger('click')
    await flushPromises()
    expect(rows()[0].attributes('data-row-key')).toBe('logs-nginx-060')
    for (const pageSize of [100, 200, 50]) {
      table.vm.$emit('change', { current: 2, pageSize }, {}, {}, { action: 'paginate' })
      await flushPromises()
      expect(table.props('pagination')).toMatchObject({ current: 1, pageSize, total: 61 })
      expect(rows()).toHaveLength(Math.min(pageSize, 61))
    }
    expect(wrapper.vm.storageSummary).toEqual(summary)
    expect(getLogStorageOverview).toHaveBeenCalledTimes(requests)
    wrapper.unmount()
  }, 20000)

  it('存储水位搜索和切换范围重置页码，刷新数据减少时自动收敛页码', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    const { getLogStorageOverview } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    const records = storagePageRows(61).map((row, index) => ({
      ...row, project: index < 20 ? 'yilake' : 'nkg',
    }))
    wrapper.vm.storageDims = fullOverviewPayload().dims
    wrapper.vm.storageRows = records
    await flushPromises()
    const table = wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    table.vm.$emit('change', { current: 2, pageSize: 50 }, {}, {}, { action: 'paginate' })
    await flushPromises()
    wrapper.vm.storageKeyword = 'nginx-060'
    await flushPromises()
    expect(table.props('pagination')).toMatchObject({ current: 1, total: 1 })
    expect(table.findAll('tbody > tr.ant-table-row')).toHaveLength(1)
    wrapper.vm.storageKeyword = ''
    await flushPromises()
    table.vm.$emit('change', { current: 2, pageSize: 50 }, {}, {}, { action: 'paginate' })
    await flushPromises()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', {
      nodeType: 'project', projectId: 15, nodeTitle: 'yilake',
    })
    await flushPromises()
    expect(table.props('pagination')).toMatchObject({ current: 1, total: 20, pageSize: 50 })
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()
    table.vm.$emit('change', { current: 2, pageSize: 50 }, {}, {}, { action: 'paginate' })
    await flushPromises()
    expect(table.props('pagination').current).toBe(2)
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: {
      data_streams: [records[0]], dims: fullOverviewPayload().dims,
    } } })
    await wrapper.vm.loadStorage()
    await flushPromises()
    expect(table.props('pagination')).toMatchObject({ current: 1, total: 1 })
    wrapper.vm.storageKeyword = 'no-matching-stream'
    await flushPromises()
    expect(table.props('pagination')).toMatchObject({ current: 1, total: 0 })
    expect(table.findAll('tbody > tr.ant-table-row')).toHaveLength(0)
    wrapper.unmount()
  }, 20000)

  it('flags missing tiers and separates ILM management from configured collection', async () => {
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    wrapper.vm.storageRows = [
      { name: 'autoadmin-yilake-tib-poc-nginx-', recognized: true, service: 'nginx', tier: '', ilm_state: 'unmanaged', service_enabled: true, service_collection_enabled: true },
      { name: 'autoadmin-yilake-tib-poc-nginx-hot', recognized: true, service: 'nginx', tier: 'hot', ilm_state: 'query_failed', service_enabled: true, service_collection_enabled: true },
    ]
    await flushPromises()
    expect(wrapper.text()).toContain('档位缺失')
    expect(wrapper.text()).toContain('未托管')
    expect(wrapper.text()).toContain('查询失败')
    expect(wrapper.text()).toContain('当前配置')
    expect(wrapper.text()).toContain('非当前档位自动回收')
    expect(wrapper.text()).toContain('系统每 10 分钟检查')
    expect(wrapper.text()).not.toContain('采集中')
    expect(wrapper.vm.ilmStateLabel('multiple_phases')).toBe('多阶段')
    expect(wrapper.vm.ilmStateColor('multiple_phases')).toBe('blue')
    expect(wrapper.vm.ilmStateLabel('partial_unmanaged')).toBe('部分未托管')
    expect(wrapper.vm.ilmStateColor('partial_unmanaged')).toBe('orange')
    expect(wrapper.vm.ilmStateLabel('ERROR')).toBe('执行错误')
    expect(wrapper.vm.ilmStateColor('unmanaged')).toBe('orange')
    wrapper.unmount()
  })
  it.each([
    { nodeType: 'all', nodeTitle: '全部业务' },
    { nodeType: 'project', projectId: 301, nodeTitle: '订单项目' },
    { nodeType: 'businessSystem', businessSystemId: 7, nodeTitle: '订单系统' },
    { nodeType: 'environment', businessSystemId: 7, environment: 10, nodeTitle: 'poc' },
  ])('previews and applies only deduplicated pending targets under $nodeType', async (selectedScope) => {
    const { createLogBatchJob } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', selectedScope)
    await flushPromises()
    await wrapper.vm.previewScopeApply()
    expect(wrapper.vm.scopeApplyServices.map((service) => service.id)).toEqual([15, 16])
    expect(wrapper.vm.scopeApplyTargets.map((host) => host.target_id)).toEqual([102])
    expect(wrapper.vm.scopeApplyUnmanaged).toHaveLength(1)
    expect(wrapper.vm.scopeApplyTitle).toBe(selectedScope.nodeTitle)
    await wrapper.vm.applyScope()
    await flushPromises()
    expect(createLogBatchJob).toHaveBeenCalledWith('apply', [102])
    expect(wrapper.vm.applyJob.id).toBe(77)
    wrapper.unmount()
  })

  it('never submits an empty target list as a global apply', async () => {
    const { createLogBatchJob } = await import('@/api/monitor')
    const wrapper = await mountPage()
    await wrapper.vm.applyScope()
    expect(createLogBatchJob).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not open confirmation when a service state request fails', async () => {
    const { getServiceLogConfigState, createLogBatchJob } = await import('@/api/monitor')
    const wrapper = await mountPage()
    getServiceLogConfigState.mockRejectedValueOnce(new Error('state unavailable'))
    await wrapper.vm.previewScopeApply()
    expect(wrapper.vm.scopeApplyOpen).toBe(false)
    expect(createLogBatchJob).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not label failed or loading host information as an unbound deployment', async () => {
    const { getServiceLogConfigState } = await import('@/api/monitor')
    const wrapper = await mountPage()
    let rejectState
    getServiceLogConfigState.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectState = reject }))
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    wrapper.vm.activeTab = 'config'
    await flushPromises()
    expect(wrapper.text()).toContain('正在读取主机信息')
    expect(wrapper.text()).not.toContain('未绑定部署实例')
    rejectState(new Error('主机 779 同一路径 /var/mqm/errors/AMQERR01.LOG'))
    await flushPromises()
    expect(wrapper.text()).toContain('配置状态读取失败')
    expect(wrapper.text()).not.toContain('未绑定部署实例')
    expect(wrapper.text()).not.toContain('该服务还没有绑定任何部署实例')
    expect(wrapper.get('.config-state-error').text()).toContain('/var/mqm/errors/AMQERR01.LOG')
    expect(wrapper.get('.apply-summary').text()).toBe('配置状态读取失败')
    getServiceLogConfigState.mockResolvedValueOnce({ data: { data: { hosts: [], unmanaged_hosts: [], summary: { hosts: 0 } } } })
    await wrapper.vm.loadApplyState()
    await flushPromises()
    expect(wrapper.text()).toContain('未绑定部署实例')
    expect(wrapper.find('.config-state-error').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps valid log hosts visible when another log has no effective retention tier', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const { getServiceLogConfigState } = await import('@/api/monitor')
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: {
      log_collection_enabled: true,
      log_retention_tier: null,
      logs: [
        { log_definition: 81, name: 'valid.log', resolved_path: '/logs/valid.log', tier_code: 'hot', retention_tier: 1 },
        { log_definition: 82, name: 'invalid.log', resolved_path: '/logs/invalid.log', tier_code: '', retention_tier: null },
      ],
    } } })
    getServiceLogConfigState.mockResolvedValueOnce({ data: { data: {
      config_error: '服务 nginx 存在有效保留档位为空或未启用的日志',
      summary: { hosts: 1, managed: 1, unknown: 1, synced: 0 },
      hosts: [{ host_id: 10, host_instance_name: 'node-a', host_ip: '10.0.0.10', target_id: 101, managed: true, config_state: 'unknown' }],
      unmanaged_hosts: [],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    wrapper.vm.activeTab = 'config'
    await flushPromises()
    const validRow = wrapper.get('tr[data-row-key="81"]')
    const invalidRow = wrapper.get('tr[data-row-key="82"]')
    expect(validRow.text()).toContain('node-a')
    expect(validRow.text()).not.toContain('配置状态读取失败')
    expect(invalidRow.text()).toContain('配置状态读取失败')
    expect(invalidRow.text()).not.toContain('未绑定部署实例')
    expect(wrapper.get('.apply-summary').text()).toBe('配置状态读取失败')
    wrapper.unmount()
  })

  it('discards a pending preview when the selected tree scope changes', async () => {
    const { getServiceLogConfigState } = await import('@/api/monitor')
    const wrapper = await mountPage()
    let resolveState
    getServiceLogConfigState.mockImplementationOnce(() => new Promise((resolve) => { resolveState = resolve }))
    const preview = wrapper.vm.previewScopeApply()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'project', projectId: 999 })
    await flushPromises()
    resolveState({ data: { data: { hosts: [], summary: {} } } })
    await preview
    expect(wrapper.vm.scopeApplyOpen).toBe(false)
    wrapper.unmount()
  })
  afterEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
  })

  // 未选中服务时：不再是一句"请选择逻辑服务"，而是**这一层的日志视图**（层级下钻，见 §9.5）。
  // 但服务级的数据一律不发（没有服务就无从查起）。
  it('shows the level view instead of a bare empty state before a service is selected', async () => {
    const { getApplicationServiceLogConfig, getApplicationServiceLogStatusSummary } = await import('@/api/assets/application')
    const wrapper = await mountPage()

    // 服务级接口一次都没发（没有服务就无从查起）。
    expect(getApplicationServiceLogConfig).not.toHaveBeenCalled()
    // 层级视图的内容来自"这批服务的日志状态汇总"：它只问这一层实际列出的服务。
    expect(getApplicationServiceLogStatusSummary).toHaveBeenCalledWith([15, 16])
    expect(document.body.textContent).not.toContain('请在左侧选择逻辑服务或部署实例')
    wrapper.unmount()
  })

  // 命中服务后：日志配置来自 assets 域的 log-config，采集开关按"无覆盖行=采"的口径展示。
  it('renders the log config of the selected service', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(getApplicationServiceLogConfig).toHaveBeenCalledWith(15)
    // 名称与路径故意取不同值：名称列为空时（列缺 dataIndex/插槽）这里才会失败，
    // 若名称是路径的子串，路径列会把断言"顶替"通过。
    expect(document.body.textContent).toContain('access.log')
    expect(document.body.textContent).toContain('/srv/tomcat/logs/application.log')
    expect(document.body.textContent).toContain('tomcat rule')
    // 层次要分清：服务级总开关（apply-switch）、逐条日志的采集开关（表体行内）、
    // 以及「路径」列表头那个"原始/解析后"小开关（只在表头，不是行内控件）。
    expect(wrapper.findAll('.apply-switch .ant-switch')).toHaveLength(1)
    expect(wrapper.findAll('.ant-table-tbody .ant-switch')).toHaveLength(1)
    expect(wrapper.findAll('.ant-table-thead .ant-switch')).toHaveLength(1)
    // 无覆盖行 = 采：逐条开关处于勾选态（不再是"采集中"标签）。
    expect(wrapper.findAll('.ant-table-tbody .ant-switch-checked')).toHaveLength(1)
    expect(wrapper.vm.isLogCollected(wrapper.vm.logRows[0])).toBe(true)
    // 档位列是下拉：显示当前档位名。
    expect(wrapper.find('.ant-select-selection-item').text()).toBe('标准 30 天')
    expect(document.body.textContent).toContain('autoadmin-yilake-tib-poc-nginx-wuhan-test')
    wrapper.unmount()
  })

  it('filters service log config by name and both path forms without retaining hidden selections', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'config'
    wrapper.vm.logRows = configWithTwoLogs().logs.map((row) => ({
      ...row, path_pattern: '${APP_HOME}/logs/' + row.name,
    }))
    await flushPromises()
    const inputs = wrapper.findAll('.config-filter-field input')
    expect(inputs).toHaveLength(2)
    wrapper.vm.selectedLogKeys = [81, 82]
    await inputs[0].setValue(' ACCESS ')
    expect(wrapper.vm.visibleLogRows.map((row) => row.log_definition)).toEqual([81])
    expect(wrapper.vm.selectedLogKeys).toEqual([81])
    await inputs[1].setValue('/SRV/TOMCAT')
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    await inputs[1].setValue('${APP_HOME}')
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    await inputs[1].setValue('error.log')
    expect(wrapper.vm.visibleLogRows).toHaveLength(0)
    expect(wrapper.vm.selectedLogKeys).toEqual([])
    await inputs[0].setValue('')
    expect(wrapper.vm.visibleLogRows.map((row) => row.log_definition)).toEqual([82])
    await inputs[1].setValue('')
    expect(wrapper.vm.visibleLogRows).toHaveLength(2)
    wrapper.vm.configFilters.name = 'missing'
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { ...serviceScope, applicationServiceId: 16 })
    await flushPromises()
    expect(wrapper.vm.configFilters).toEqual({ name: '', path: '' })
    wrapper.unmount()
  })

  it('searches real files explicitly and retains cached matches across filtering', async () => {
    const { previewApplicationServiceLogGlob } = await import('@/api/assets/application')
    previewApplicationServiceLogGlob.mockResolvedValue({ data: { data: { instances: [
      { deployment_instance_name: 'node-a', matches: ['/logs/real-error.log'] },
      { deployment_instance_name: 'node-b', error: 'agent offline', matches: [] },
    ] } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'config'
    wrapper.vm.logRows = [{ ...configWithTwoLogs().logs[0], resolved_path: '/logs/*.log' }]
    wrapper.vm.configFilters.path = 'real-error'
    await flushPromises()
    expect(wrapper.vm.visibleLogRows).toHaveLength(0)
    expect(previewApplicationServiceLogGlob).not.toHaveBeenCalled()
    await wrapper.vm.searchRealFiles()
    await flushPromises()
    expect(previewApplicationServiceLogGlob).toHaveBeenCalledWith(15, 81)
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    expect(wrapper.vm.fileSearchDone).toBe(1)
    expect(wrapper.vm.fileSearchErrors.join(' ')).toContain('agent offline')
    wrapper.vm.configFilters.path = 'absent'
    await flushPromises()
    wrapper.vm.configFilters.path = 'REAL-ERROR'
    await flushPromises()
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    await wrapper.vm.searchRealFiles()
    expect(previewApplicationServiceLogGlob).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('can disable real-file matching without losing cached results', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'config'
    wrapper.vm.configFilters.path = 'real-error'
    wrapper.vm.globResults = { 81: { instances: [{ matches: ['/logs/real-error.log'] }] } }
    await flushPromises()
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    await wrapper.find('.config-filter-actions input[type="checkbox"]').setValue(false)
    expect(wrapper.vm.visibleLogRows).toHaveLength(0)
    expect(wrapper.vm.globResults[81]).toBeDefined()
    await wrapper.find('.config-filter-actions input[type="checkbox"]').setValue(true)
    expect(wrapper.vm.visibleLogRows).toHaveLength(1)
    wrapper.unmount()
  })

  it('cancels real-file search immediately and ignores late results', async () => {
    const { previewApplicationServiceLogGlob } = await import('@/api/assets/application')
    let completeRequest
    previewApplicationServiceLogGlob.mockImplementationOnce(() => new Promise((resolve) => { completeRequest = resolve }))
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.logRows = configWithTwoLogs().logs
    wrapper.vm.configFilters.path = 'real-error'
    const pending = wrapper.vm.searchRealFiles()
    expect(wrapper.vm.fileSearchLoading).toBe(true)
    wrapper.vm.cancelFileSearch()
    expect(wrapper.vm.fileSearchLoading).toBe(false)
    expect(wrapper.vm.fileSearchCancelled).toBe(true)
    completeRequest({ data: { data: { instances: [{ matches: ['/logs/real-error.log'] }] } } })
    await pending
    expect(previewApplicationServiceLogGlob).toHaveBeenCalledTimes(1)
    expect(wrapper.vm.globResults).toEqual({})
    expect(wrapper.vm.fileSearchDone).toBe(0)
    wrapper.unmount()
  })

  // 日志在哪台机器上：日志配置 tab 必须给出承载主机的 IP——用户是按行看"这条日志在哪台服务器"的，
  // 只给"承载 3 台主机，1 台待下发"这种计数不够（现场反馈：找不到日志所在机器的 IP）。
  // 采集过滤改一次可能永久丢数据（被滤掉的记录进不了 ES），所以选完先弹确认、确认后才入库。
  // 其他列不弹：那是可逆的，而且每个都弹会把这一页变吵。
  it('asks for confirmation before saving a collection filter change', async () => {
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    saveApplicationServiceLogSetting.mockClear()

    // 取消：不落库（值也不会变，因为控件值由 record 派生）
    openDeleteConfirm.mockResolvedValueOnce(false)
    await wrapper.vm.confirmFilterChange(wrapper.vm.logRows[0], 'include', 1)
    await flushPromises()
    expect(saveApplicationServiceLogSetting).not.toHaveBeenCalled()
    // 确认文案要说清后果与生效方式
    const options = openDeleteConfirm.mock.calls.at(-1)[0]
    expect(options.title).toContain('保留（白名单）')
    expect(options.items.join('')).toContain('不会进 ES')
    expect(options.items.join('')).toContain('下发')

    // 确认：按行保存，且两个过滤列都带上（缺列会被清成"继承模板"）
    openDeleteConfirm.mockResolvedValueOnce(true)
    await wrapper.vm.confirmFilterChange(wrapper.vm.logRows[0], 'include', 1)
    await flushPromises()
    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, expect.objectContaining({
      log_definition_id: 81, collection_filter_rule: 1,
    }))
    wrapper.unmount()
  })

  // 改完覆盖值（过滤/档位/逐条开关）要**就地重拉采集链路**：期望配置指纹变了，「主机配置」层的
  // 结论就从"一致"变成"待下发"。以前这里只重拉下发状态，链路停在旧结论上，用户只能去点
  // 「刷新运行态」——而那个按钮只是顺带重拉了链路，看起来像"运行态需要刷新"（2026-09-19 现场）。
  it('reloads the collection chain right after an override is saved', async () => {
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const { getServiceCollectionChain, checkLogCollectionStatus } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    getServiceCollectionChain.mockClear()
    checkLogCollectionStatus.mockClear()

    openDeleteConfirm.mockResolvedValueOnce(true)
    await wrapper.vm.confirmFilterChange(wrapper.vm.logRows[0], 'exclude', 2)
    await flushPromises()

    expect(getServiceCollectionChain).toHaveBeenCalledWith(15)
    // 重拉链路 ≠ 去查主机：链路是读库+读 ES，不该因为改了个过滤就往主机上打命令。
    expect(checkLogCollectionStatus).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // 一致性：这一页**每个**可写控件都先确认再入库。分开写用例是因为"只给一部分加确认"
  // 正是之前的毛病——用户看到有的弹有的不弹，就会怀疑哪些改动真的保存了。
  it('asks for confirmation on every editable control in the log config tab', async () => {
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const { saveApplicationServiceLogSetting, setApplicationServiceLogCollection } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    saveApplicationServiceLogSetting.mockClear()
    setApplicationServiceLogCollection.mockClear()

    // 逐条采集开关（关闭）
    openDeleteConfirm.mockClear()
    await wrapper.vm.confirmLogCollectChange(wrapper.vm.logRows[0], false)
    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(saveApplicationServiceLogSetting).toHaveBeenCalledTimes(1)

    // 保留档位
    openDeleteConfirm.mockClear()
    await wrapper.vm.confirmTierChange(wrapper.vm.logRows[0], 4)
    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(openDeleteConfirm.mock.calls.at(-1)[0].title).toContain('保留档位')
    expect(openDeleteConfirm.mock.calls.at(-1)[0].items.join('')).toContain('不迁移数据')

    // 采集过滤（两个方向同一个确认入口）
    openDeleteConfirm.mockClear()
    await wrapper.vm.confirmFilterChange(wrapper.vm.logRows[0], 'exclude', 2)
    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(openDeleteConfirm.mock.calls.at(-1)[0].title).toContain('排除（黑名单）')

    // 服务采集总开关
    openDeleteConfirm.mockClear()
    await wrapper.vm.toggleServiceCollect(false)
    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(setApplicationServiceLogCollection).toHaveBeenCalledWith(15, false)

    // 打开逐条开关（回到默认）不需要确认：它不会让任何东西停止采集。
    openDeleteConfirm.mockClear()
    await wrapper.vm.confirmLogCollectChange(wrapper.vm.logRows[0], true)
    expect(openDeleteConfirm).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // 「路径」列的小开关：原始模式 ↔ 解析后。默认解析后（人想看的是"实际落在哪"），
  // 但排查"这个宏是哪一层给的"时要能看回原始 —— 两页共用 util/logPathMacro，口径一致。
  it('toggles the path column between the raw pattern and the resolved path', async () => {
    // 不依赖用例顺序：别的用例会 mockResolvedValue 覆盖日志配置（且不清除），这里显式给这一条日志定义，
    // 跑完再把模块级 mock 还原回去（否则会污染后面的用例）。
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const original = getApplicationServiceLogConfig.getMockImplementation()
    getApplicationServiceLogConfig.mockResolvedValue({ data: { data: { logs: [{
      log_definition: 81,
      name: 'access.log',
      resolved_path: '/srv/tomcat/logs/application.log',
      path_pattern: '${APP_HOME}/logs/application.log',
      collection_enabled: null,
      template_processing_rule_id: 91,
      template_processing_rule_name: 'tomcat rule',
      retention_tier: 3,
      format_state: 'unverified',
      data_stream: 'autoadmin-yilake-tib-poc-nginx-wuhan-test',
    }] } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.showResolvedPath).toBe(true)
    expect(document.body.textContent).toContain('/srv/tomcat/logs/application.log')
    wrapper.vm.showResolvedPath = false
    await flushPromises()
    expect(document.body.textContent).toContain('${APP_HOME}/logs/application.log')
    expect(document.body.textContent).not.toContain('/srv/tomcat/logs/application.log')
    wrapper.unmount()
    getApplicationServiceLogConfig.mockImplementation(original)
  })

  // 采集链路：查不到日志时按层回答"断在哪"。判定来自后端（与链路体检同源），前端只呈现，
  // 所以这里验证的是接线与呈现：五层都在、异常层的状态带出来、明细进 tooltip。
  it('renders the collection chain layers with the failing layer visible', async () => {
    const { getServiceCollectionChain } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(getServiceCollectionChain).toHaveBeenCalledWith(15)
    const text = document.body.textContent
    for (const layerName of ['Agent 在线', '采集进程', '主机配置', '解析规则', '数据写入']) {
      expect(text).toContain(layerName)
    }
    // 断点要一眼可见：Filebeat 已停止的那台说明必须在明细里，而不是只在汇总计数里。
    const runtimeLines = wrapper.vm.chainLayerTooltipLines(wrapper.vm.chainLayers[1])
    expect(runtimeLines.join('\n')).toContain('Filebeat 服务已停止')
    expect(runtimeLines.join('\n')).toContain('node-b（10.0.0.20）')
    // 异常层的 class 决定了颜色，class 名是"状态 → 颜色"的唯一映射。
    expect(wrapper.findAll('.chain-layer.chain-drift')).toHaveLength(2)
    wrapper.unmount()
  })

  // 刷新运行态：落库的 Filebeat 状态是快照，只有查过才新鲜。查的是"已纳管 + agent 在线"的主机，
  // 未纳管的主机没有目标 id，查不了也不该查（后端会 400）。
  it('refreshes filebeat runtime status per managed host and reloads the chain', async () => {
    const { checkLogCollectionStatus, getServiceCollectionChain } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    getServiceCollectionChain.mockClear()

    await wrapper.vm.refreshChainRuntime()

    expect(checkLogCollectionStatus).toHaveBeenCalledTimes(2)
    expect(checkLogCollectionStatus).toHaveBeenCalledWith(101)
    expect(checkLogCollectionStatus).toHaveBeenCalledWith(102)
    // 查完要重拉链路：状态文案由后端生成，前端不自己拼（否则会和体检说法不一致）。
    expect(getServiceCollectionChain).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  // 状态未知（新纳管、刚下发重启过）时**自动查一次**，不必再手点「刷新运行态」。
  // 现场反馈："日志配置里每次修改了东西都要手动刷新运行态，麻烦"（2026-09-19）。
  it('auto-refreshes filebeat status when a host has never been checked', async () => {
    const { getServiceCollectionChain, checkLogCollectionStatus } = await import('@/api/monitor')
    getServiceCollectionChain.mockResolvedValueOnce({ data: { data: {
      service: { id: 15, name: 'nginx', code: 'nginx', enabled: true, log_collection_enabled: true },
      layers: [],
      hosts: { items: [
        { host_id: 10, host_ip: '10.0.0.10', host_instance_name: 'node-a', target_id: 101, managed: true, agent_online: true, runtime_status: '' },
      ], unmanaged_items: [], summary: { total: 1 } },
      window_minutes: 30,
      checked_at: '2026-09-19T09:00:00Z',
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(checkLogCollectionStatus).toHaveBeenCalledTimes(1)
    expect(checkLogCollectionStatus).toHaveBeenCalledWith(101)
    // 查完重拉链路（状态文案由后端生成）；此刻状态已有值，不会反复自动查。
    expect(getServiceCollectionChain.mock.calls.length).toBeGreaterThanOrEqual(2)
    wrapper.unmount()
  })

  // 状态已知时**不许打扰主机**：自动刷新不能变成"每打开一次页面就把全网主机 systemctl 一遍"。
  it('does not touch hosts when the runtime status is already known', async () => {
    const { checkLogCollectionStatus } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(checkLogCollectionStatus).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // 下发会**重启 Filebeat**，重启后的进程态谁都不知道 → 作业一结束就自动查一次。
  // 这正是"改完还要手动刷新"的那一步：以前作业结束只重拉配置态，运行态还是重启前的旧快照。
  it('does not probe a Filebeat restart after a fragment-only delivery', async () => {
    const { checkLogCollectionStatus } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    checkLogCollectionStatus.mockClear()

    await wrapper.vm.applyService()
    await flushPromises()

    expect(checkLogCollectionStatus).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // 服务停用 / 服务级采集总开关关闭不在五层里，但它是"查不到日志"最常见的原因，必须显式提示。
  it('calls out a stopped service as the reason for missing logs', async () => {
    const { getServiceCollectionChain } = await import('@/api/monitor')
    getServiceCollectionChain.mockResolvedValueOnce({ data: { data: {
      service: { id: 15, name: 'nginx', code: 'nginx', enabled: false, log_collection_enabled: true },
      layers: [], hosts: { items: [], unmanaged_items: [] }, window_minutes: 30,
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.chainServiceStopReason).toContain('该逻辑服务已停用')
    expect(document.body.textContent).toContain('该逻辑服务已停用')
    wrapper.unmount()
  })

  // 「未验证」标红：没验证就采集属于静默坏数据（日志查得到但级别/消息列为空、关键词搜不到、
  // 错误清单失效）。灰色标签混在表格里会被忽略，所以标签颜色就是"要不要人去处理"。
  it('shows pending certification without requiring a manual first verification', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    wrapper.vm.logRows[0].format_state = 'pending'
    await flushPromises()
    const tag = wrapper.findAll('.ant-table .ant-tag').find((node) => node.text() === '待认证')
    expect(tag, '待认证标签应该渲染出来').toBeTruthy()
    expect(tag.classes()).toContain('ant-tag-orange')
    // 光红不够：要说清后果与下一步动作（点哪一行、点哪个按钮）。
    const tooltip = formatStateTooltip(wrapper.vm.logRows[0])
    expect(tooltip).toContain('真实实例通过')
    expect(tooltip).not.toContain('发起认证')
    wrapper.unmount()
  })

  it('shows the carrying hosts with their IPs in the log config tab', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    // 首台完整显示（主机实例名 + IP），其余折叠成"N 台"，全部明细进 tooltip。
    expect(wrapper.vm.carryingHostsSummary).toBe('node-a（10.0.0.10） 等 3 台')
    expect(document.body.textContent).toContain('node-a（10.0.0.10）')
    // 未纳管的主机也要列出来并标注，否则用户以为这个服务就这几台机器（它与"下发不到"直接相关）。
    expect(wrapper.vm.carryingHostsTooltip).toContain('node-b（10.0.0.20）')
    expect(wrapper.vm.carryingHostsTooltip).toContain('node-c（10.0.0.30）（未纳管，配置下发不到）')
    wrapper.unmount()
  })

  it('explains how to resolve duplicate-path conflicts without offering shared-source management', async () => {
    const { getServiceLogConfigState } = await import('@/api/monitor')
    const conflict = '主机 779：服务 A 与服务 B 在同一主机上展开成同一路径 /var/mqm/errors/AMQERR01.LOG'
    getServiceLogConfigState.mockRejectedValueOnce(new Error(conflict))
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'config'
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.text()).toContain('请修正路径或停用重复日志项')
    expect(wrapper.vm.activeTab).toBe('config')
    expect(wrapper.text()).not.toContain('共享采集源')
    expect(wrapper.findAll('.ant-tabs-tab').map((tab) => tab.text())).toEqual(['日志查询', '日志配置', '本服务水位'])
    wrapper.unmount()
  })

  // 水位只在切到那个 tab 时读，并且**必须带 application_service_id**：后端据此把 ES 查询收窄到本服务的索引，
  // 少了它就会退化成"取全集群再前端过滤"（页面看起来一样，代价差很多）。用 id 而非 code：
  // 逻辑服务编码现在允许跨业务/环境重复，只凭 code 会命中错的维度段。
  it('loads the water level lazily with application_service_id so the backend can narrow the ES query', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(getLogStorageOverview).not.toHaveBeenCalled()

    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    expect(getLogStorageOverview).toHaveBeenCalledWith(1, { application_service_id: 15 })
    // 断言完整流名（只出现在 Data Stream 列），而不是 "wuhan-test"——那是档位列的内容。
    expect(document.body.textContent).toContain('autoadmin-yilake-tib-poc-nginx-wuhan-test')
    // 服务停用的那条流要标注"已停用"，而不是和正常采集长得一样。
    expect(document.body.textContent).toContain('已停用')
    wrapper.unmount()
  })

  // 回归：点开服务的瞬间，配置还在路上时**不能**按"总开关已关闭"渲染——否则会闪一条
  // 黄色警告再消失（用户看到的"最开始有个黄色的界面"就是这个）。同理也不能显示上一个
  // 服务的日志（串台）。这里用一个人为挂起的请求把"在途"这一刻固定住。
  it('does not flash the switched-off warning or stale logs while the config is loading', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    const tree = wrapper.findComponent({ name: 'ServiceTree' })

    // 第一个服务：正常返回一条日志
    tree.vm.$emit('select', serviceScope)
    await flushPromises()
    expect(document.body.textContent).toContain('access.log')

    // 第二个服务：请求挂起，模拟"刚点开、数据还没回来"
    let resolvePending
    getApplicationServiceLogConfig.mockImplementationOnce(() => new Promise((resolve) => { resolvePending = resolve }))
    tree.vm.$emit('select', { ...serviceScope, applicationServiceId: 16, nodeTitle: 'redis' })
    await flushPromises()

    // 在途时：不许有"总开关已关闭"的黄色告警，也不许残留上一个服务的日志行。
    expect(wrapper.vm.serviceCollectEnabled).toBeNull()
    expect(document.body.textContent).not.toContain('服务采集总开关已关闭')
    expect(document.body.textContent).not.toContain('access.log')
    // 开关此刻是禁用+loading，避免用户在"状态未知"时误点。
    const masterSwitch = wrapper.find('.apply-switch .ant-switch')
    expect(masterSwitch.classes()).toContain('ant-switch-disabled')
    expect(masterSwitch.classes()).toContain('ant-switch-loading')

    // 数据回来后：仍然是采集开启，且没有黄色告警。
    resolvePending({ data: { data: { log_collection_enabled: true, service_code: 'redis', logs: [
      { log_definition: 91, name: 'redis.log', resolved_path: '/var/log/redis/redis.log', tier_code: 'hot',
        template_processing_rule_id: 12, template_processing_rule_name: 'redis rule', collection_enabled: null },
    ] } } })
    await flushPromises()

    expect(document.body.textContent).not.toContain('服务采集总开关已关闭')
    expect(document.body.textContent).toContain('redis.log')
    wrapper.unmount()
  })

  // 服务级采集总开关：与逐条开关是两层，缺了它用户会以为"逐条都关了"其实只是总开关关了
  // （或者反过来，找不到关掉整个服务采集的地方）。
  it('shows the service-level collection switch and saves it per service', async () => {
    const { setApplicationServiceLogCollection } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.serviceCollectEnabled).toBe(true)
    expect(document.body.textContent).toContain('服务采集总开关')

    await wrapper.vm.toggleServiceCollect(false)
    await flushPromises()

    expect(setApplicationServiceLogCollection).toHaveBeenCalledWith(15, false)
    expect(wrapper.vm.serviceCollectEnabled).toBe(false)
    wrapper.unmount()
  })

  // 总开关关掉时必须明说"逐条开关不生效"，否则用户会去逐条打开却发现没效果。
  it('warns that per-log switches do not apply while the service switch is off', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: {
      log_collection_enabled: false,
      service_code: 'nginx',
      logs: [{
        log_definition: 81, name: 'access.log', resolved_path: '/srv/tomcat/logs/application.log',
        template_processing_rule_id: 91, template_processing_rule_name: 'tomcat rule',
        collection_enabled: null, retention_tier: 3, service_code: 'nginx',
        format_state: 'unverified', data_stream: 'autoadmin-yilake-tib-poc-nginx-wuhan-test',
      }],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.serviceCollectEnabled).toBe(false)
    expect(document.body.textContent).toContain('服务采集总开关已关闭')
    expect(document.body.textContent).toContain('逐条的采集开关不生效')
    wrapper.unmount()
  })

  // 下发状态只能是主机级聚合：文案要说"承载 N 台主机 / M 台待下发"，不能写成"本服务已同步"。
  it('aggregates the per-host config state instead of inventing a service-level one', async () => {
    const { getServiceLogConfigState } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(getServiceLogConfigState).toHaveBeenCalledWith(15)
    expect(wrapper.vm.applySummaryText).toContain('承载 3 台主机')
    expect(wrapper.vm.applySummaryText).toContain('1 台已同步')
    expect(wrapper.vm.applySummaryText).toContain('1 台待下发')
    expect(wrapper.vm.applySummaryText).toContain('1 台未纳管')
    // 未纳管的主机要显式提示（下发不到它们，不能静默少下发）
    expect(wrapper.vm.applyUnmanagedText).toContain('node-c')
    wrapper.unmount()
  })

  // 服务级下发：调服务级接口（而不是自己拼目标 id），随后按作业 id 轮询进度。
  it('在当前页展示下发失败主机和完整原因，成功后清除错误区', async () => {
    const { getLogBatchJob } = await import('@/api/monitor')
    getLogBatchJob.mockResolvedValueOnce({ data: { data: {
      id: 77, is_running: false, total_count: 2, success_count: 1, failed_count: 1, pending_count: 0,
      items: [
        { host_id: 933, host_name: 'hak_imf1', host_ip: '10.25.66.233', status: 'failed', message: '路径不规范：/home//apps/adapter1/logs/errorLog.log' },
        { host_id: 782, host_name: 'healthy-host', status: 'success', message: '完成' },
      ],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'config'
    await wrapper.vm.applyService()
    await flushPromises()
    expect(wrapper.vm.applyFailureText).toContain('hak_imf1 (10.25.66.233)')
    expect(wrapper.vm.applyFailureText).toContain('/home//apps/adapter1/logs/errorLog.log')
    expect(wrapper.vm.applyFailureText).not.toContain('healthy-host')
    expect(document.body.textContent).toContain('下发失败详情')
    await wrapper.vm.applyService()
    await flushPromises()
    expect(wrapper.vm.applyFailureText).toBe('')
    expect(document.body.textContent).not.toContain('下发失败详情')
    wrapper.unmount()
  })

  it('applies for the whole service and polls the created batch job', async () => {
    const { applyLogTargetsForService, getLogBatchJob } = await import('@/api/monitor')
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    openDeleteConfirm.mockResolvedValueOnce(false)
    await wrapper.vm.applyService()
    expect(applyLogTargetsForService).not.toHaveBeenCalled()
    await wrapper.vm.applyService()
    await flushPromises()

    expect(openDeleteConfirm.mock.calls.at(-1)[0].summary).toContain('不会重启 Filebeat')
    expect(applyLogTargetsForService).toHaveBeenCalledWith(15)
    expect(getLogBatchJob).toHaveBeenCalledWith(77)
    expect(wrapper.vm.applyJob.total_count).toBe(2)
    expect(wrapper.vm.applyJobPercent).toBe(100)
    wrapper.unmount()
  })

  it('展示档位参考容量和真实使用率，副本占用独立且历史流单独标注', async () => {
    store.state.perms = ['monitor:view', 'monitor:log_collect:view']
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    wrapper.vm.storageRows = [
      { name: 'logs-normal', recognized: true, tier: 'std', bytes: 120 * 1024 ** 3, primary_bytes: 60 * 1024 ** 3, tier_capacity_bytes: 150 * 1024 ** 3, tier_usage_percent: 40, tier_capacity_status: 'available' },
      { name: 'logs-over', recognized: true, tier: 'std', bytes: 300 * 1024 ** 3, primary_bytes: 225 * 1024 ** 3, tier_capacity_bytes: 150 * 1024 ** 3, tier_usage_percent: 150, tier_capacity_status: 'available' },
      { name: 'logs-empty', recognized: true, tier: 'std', bytes: 0, primary_bytes: 0, tier_capacity_bytes: 150 * 1024 ** 3, tier_usage_percent: 0, tier_capacity_status: 'available' },
      { name: 'logs-history', recognized: true, historical: true, tier: 'old', bytes: 60 * 1024 ** 3, primary_bytes: 30 * 1024 ** 3, tier_capacity_bytes: 150 * 1024 ** 3, tier_usage_percent: 20, tier_capacity_status: 'available' },
    ]
    await flushPromises()
    const table = wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    expect(table.props('scroll').x).toBe(1800)
    expect(table.props('columns').map((column) => column.title)).toEqual(expect.arrayContaining([
      '索引占用（含副本）', '主分片占用', '档位参考容量', '档位容量使用率',
    ]))
    const rows = table.findAll('tr[data-row-key]')
    const normal = rows.find((row) => row.attributes('data-row-key') === 'logs-normal')
    expect(normal.text()).toContain('120.0 GB')
    expect(normal.text()).toContain('60.0 GB')
    expect(normal.text()).toContain('150.0 GB')
    expect(normal.text()).toContain('40.0%')
    const over = rows.find((row) => row.attributes('data-row-key') === 'logs-over')
    expect(over.text()).toContain('150.0%')
    expect(over.findComponent({ name: 'AProgress' }).props()).toMatchObject({ percent: 100, status: 'exception' })
    expect(rows.find((row) => row.attributes('data-row-key') === 'logs-empty').text()).toContain('0.0%')
    const history = rows.find((row) => row.attributes('data-row-key') === 'logs-history')
    expect(history.text()).toContain('20.0%')
    expect(history.text()).toContain('历史流 · 当前参数参考')
    expect(wrapper.text()).toContain('不是硬配额')
    expect(wrapper.text()).toContain('超过 100% 不代表磁盘已满')
    wrapper.unmount()
  })

  it('无法计算的档位容量显示明确原因，不把 null 显示成零使用率', async () => {
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    wrapper.vm.storageRows = ['unrecognized', 'tier_missing', 'invalid_budget', 'primary_size_unavailable'].map((status) => ({
      name: `logs-${status}`, recognized: status !== 'unrecognized', tier: 'std',
      bytes: 10, primary_bytes: null, tier_capacity_bytes: status === 'primary_size_unavailable' ? 1024 ** 3 : null,
      tier_usage_percent: null, tier_capacity_status: status,
    }))
    await flushPromises()
    const table = wrapper.findAllComponents({ name: 'ATable' })
      .find((item) => item.props('columns').some((column) => column.key === 'tier_usage_percent'))
    const rows = table.findAll('tr[data-row-key]')
    for (const row of rows) {
      expect(row.text()).toContain('无法计算')
      expect(row.text()).not.toContain('0.0%')
      expect(row.findComponent({ name: 'AProgress' }).exists()).toBe(false)
    }
    const primaryMissing = rows.find((row) => row.attributes('data-row-key') === 'logs-primary_size_unavailable')
    expect(primaryMissing.text()).toContain('1.0 GB')
    expect(primaryMissing.text()).toContain('未知')
    const reason = primaryMissing.findAllComponents({ name: 'ATooltip' })
      .find((tooltip) => tooltip.props('title')?.includes('主分片占用不可用'))
    expect(reason.props('placement')).toBe('top')
    await reason.find('span').trigger('mouseenter')
    await new Promise((resolve) => setTimeout(resolve, 150))
    await flushPromises()
    expect(document.body.textContent).toContain('不能将缺失数据当作 0')
    wrapper.unmount()
  })

  // 改档位会留下历史流（旧流停止写入、数据按原档位保留到期）。它必须被标出来：
  // 现场 nginx 的旧流还留着 1.0 GB / 475 万条，如果和当前档位的流长得一样（绿标签"采集中"），
  // 用户会以为数据还在往那里写，也看不懂"本服务磁盘占用"为什么这么大。
  it('marks streams of a retired tier as historical instead of showing them as collecting', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 判定来自后端字段（只有后端知道该服务当前生效的档位集合，全局视图里前端也推不出）。
    const byName = Object.fromEntries(wrapper.vm.storageRows.map((row) => [row.name, row]))
    expect(byName['autoadmin-yilake-tib-poc-nginx-wuhan-test'].historical).toBe(true)
    expect(byName['autoadmin-yilake-tib-poc-nginx-hot'].historical).toBe(false)
    expect(wrapper.vm.isHistoricalTier(byName['autoadmin-yilake-tib-poc-nginx-wuhan-test'])).toBe(true)
    expect(wrapper.vm.isHistoricalTier({ recognized: true, tier: 'wuhan-test' })).toBe(false)

    expect(document.body.textContent).toContain('历史档位（已停写）')
    // 占用必须拆开：活跃占用是当前成本，历史占用是"还占着盘但已不再写入"的沉淀，
    // 合成一个数既看不出问题，也没法判断该不该清理。
    expect(wrapper.vm.storageSummary).toMatchObject({
      historicalStreams: 1, activeBytes: 55867, historicalBytes: 1054670278,
    })
    expect(document.body.textContent).toContain('活跃 54.6 KB')
    expect(document.body.textContent).toContain('历史 1005.8 MB')
    wrapper.unmount()
  })

  // 模板里的日志定义被删光之后：这个服务什么都不采了，但 ES 里的存量流还在。
  // 页面不能因为"没有日志定义"就当作没有流（数据还在，占地还在）。
  it('lists leftover streams as historical when the template has no log definitions', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const { getLogStorageOverview } = await import('@/api/monitor')
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: {
      log_collection_enabled: true, service_code: 'nginx', logs: [],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 仍然按服务收窄查了水位（用的是选中的服务 id，而不是 logs[0]）
    expect(getLogStorageOverview).toHaveBeenCalledWith(1, { application_service_id: 15 })
    expect(wrapper.vm.storageRows).toHaveLength(2)
    // 展示层不再自己推断历史流（判定在后端），这里只保证"没有日志定义也不隐藏存量流"。
    expect(wrapper.vm.storageRows.map((row) => row.name)).toContain('autoadmin-yilake-tib-poc-nginx-wuhan-test')
    wrapper.unmount()
  })

  // 业务系统 code 只在**项目内**唯一：水位在业务系统节点必须按 (项目, 业务系统) 双码收窄，
  // 否则别的项目里同名业务系统的流与环境会混进来（现场：yilake/aos 只该有 poc，却多出 test）。
  it('scopes business-system storage stats by project when codes collide', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: {
      data_streams: [
        { name: 'autoadmin-p1-aos-poc-svc1-hot', project: 'p1', business_system: 'aos', environment: 'poc', service: 'svc1', tier: 'hot', docs: 10, bytes: 100, recognized: true, historical: false },
        { name: 'autoadmin-p2-aos-test-svc2-hot', project: 'p2', business_system: 'aos', environment: 'test', service: 'svc2', tier: 'hot', docs: 20, bytes: 200, recognized: true, historical: false },
      ],
      dims: {
        projects: [{ id: 1, code: 'p1' }, { id: 2, code: 'p2' }],
        business_systems: [{ id: 11, code: 'aos', project_id: 1 }, { id: 12, code: 'aos', project_id: 2 }],
        environments: [{ id: 5, code: 'poc' }, { id: 6, code: 'test' }],
        services: [
          { id: 21, code: 'svc1', business_system: 'aos', project_id: 1, environment: 'poc' },
          { id: 22, code: 'svc2', business_system: 'aos', project_id: 2, environment: 'test' },
        ],
      },
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', {
      nodeType: 'businessSystem', businessSystemId: 11, projectId: 1, nodeTitle: 'aos',
    })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    expect(wrapper.vm.visibleStorageRows.map((row) => row.name))
      .toEqual(['autoadmin-p1-aos-poc-svc1-hot'])
    expect(wrapper.vm.groupEntries.map((entry) => entry.code)).toEqual(['poc'])
    wrapper.unmount()
  })

  it('scopes environment storage services and streams by project and business system', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: {
      dims: {
        projects: [{ id: 1, code: 'p1' }, { id: 2, code: 'p2' }],
        business_systems: [{ id: 11, code: 'aos', project_id: 1 }, { id: 12, code: 'tib', project_id: 1 }, { id: 13, code: 'aos', project_id: 2 }],
        environments: [{ id: 5, code: 'poc' }],
        services: [
          { id: 21, code: 'aos', name: 'aos', business_system: 'aos', project_id: 1, environment: 'poc' },
          { id: 22, code: 'arte', name: 'artemis', business_system: 'aos', project_id: 1, environment: 'poc' },
          { id: 23, code: 'redis', name: 'redis', business_system: 'tib', project_id: 1, environment: 'poc' },
          { id: 24, code: 'other', name: 'other', business_system: 'aos', project_id: 2, environment: 'poc' },
        ],
      },
      data_streams: [
        { name: 'selected', project: 'p1', business_system: 'aos', environment: 'poc', service: 'aos', recognized: true, docs: 10, bytes: 100 },
        { name: 'other-system', project: 'p1', business_system: 'tib', environment: 'poc', service: 'redis', recognized: true, docs: 20, bytes: 200 },
        { name: 'other-project', project: 'p2', business_system: 'aos', environment: 'poc', service: 'other', recognized: true, docs: 30, bytes: 300 },
        ...Array.from({ length: 5 }, (_, index) => ({ name: `unrecognized-${index}`, recognized: false, docs: 99, bytes: 999 })),
      ],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', {
      nodeType: 'environment', businessSystemId: 11, environment: 5, nodeTitle: 'poc',
    })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()
    expect(wrapper.vm.groupEntries.map((entry) => entry.name)).toEqual(['aos', 'artemis'])
    expect(wrapper.vm.visibleStorageRows.map((row) => row.name)).toEqual(['selected'])
    expect(wrapper.vm.unrecognizedStreams).toEqual([])
    expect(wrapper.vm.storageGroups).toHaveLength(2)
    expect(wrapper.vm.storageSummary).toMatchObject({ streams: 1, docs: 10, bytes: 100 })
    wrapper.unmount()
  })

  // 「切回该档位」：候选是"当前生效档位不等于该历史档位"的日志，逐条按行提交；
  // 每条请求都要带上采集开关的当前值——按行接口把提交体当作该行覆盖值的全集，缺一列会清掉它。
  it('switches selected logs back to the historical tier, one row per request', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const historical = wrapper.vm.storageRows.find((row) => row.tier === 'wuhan-test')
    wrapper.vm.openSwitchTier(historical)
    await flushPromises()

    // 当前生效档位是 hot，所以这条日志是候选；目标档位 wuhan-test 的 id 是 4。
    expect(wrapper.vm.switchTierCandidates.map((row) => row.log_definition)).toEqual([81])
    expect(wrapper.vm.switchTierSelected).toEqual([81])

    await wrapper.vm.submitSwitchTier()
    await flushPromises()

    // 提交体是该行覆盖值的**全集**：两个采集过滤列也要原样带上，缺了会被清成"继承模板"。
    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, {
      log_definition_id: 81, retention_tier: 4, collection_enabled: null,
      collection_filter_rule: null, collection_exclude_filter_rule: null, extra_processors: [],
    })
    // 档位改完要重新读配置/水位/下发状态（档位变了 → 渲染内容变 → 变成待下发）。
    expect(wrapper.vm.switchTierOpen).toBe(false)
    wrapper.unmount()
  })

  // 清理入口（2026-09-19）：改成**每条流**都能清，弹窗也换成与「日志查询」原来那套一致的
  // 共享组件（范围可选 保留 N 小时 / N 天 / 全部清空）。日志查询面板里的清理按钮已删除，
  // 清理入口统一在数据流列表（这里）。
  //
  // 所有单条流清理都按完整流名，不能按服务与档位重新推导目标。
  async function openCleanupDialog(wrapper, stream) {
    wrapper.vm.cleanupStream(stream)
    await flushPromises()
    return wrapper.findComponent({ name: 'LogCleanupDialog' })
  }

  it('cleans only the historical stream by its exact name', async () => {
    const { cleanupLogDataStream, cleanupLogDataStreamByStream } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const historical = wrapper.vm.storageRows.find((row) => row.tier === 'wuhan-test')
    const dialog = await openCleanupDialog(wrapper, historical)

    // 弹窗必须点名清理对象（否则用户不知道点的是哪条流），且默认是"保留最近 7 天"。
    expect(dialog.vm.targetLabel).toContain('autoadmin-yilake-tib-poc-nginx-wuhan-test')
    expect(dialog.vm.mode).toBe('days')
    expect(dialog.vm.amount).toBe(7)

    // 未确认前不发请求；全部清空也只能命中这一条流。
    expect(cleanupLogDataStream).not.toHaveBeenCalled()
    dialog.vm.mode = 'all'
    await dialog.vm.submit()
    await flushPromises()
    expect(cleanupLogDataStreamByStream).toHaveBeenCalledWith({ stream: historical.name, mode: 'all', amount: 0 })
    expect(cleanupLogDataStream).not.toHaveBeenCalled()
    expect(wrapper.vm.cleanupOpen).toBe(false)
    wrapper.unmount()
  })

  // 时间窗（保留最近 N 天）必须真的传下去：这是"只清旧数据、留最近"的唯一手段。
  it('passes the keep-recent window through to the cleanup API', async () => {
    const { cleanupLogDataStreamByStream } = await import('@/api/monitor')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const active = wrapper.vm.storageRows.find((row) => row.name.endsWith('-hot'))
    const dialog = await openCleanupDialog(wrapper, active)
    dialog.vm.mode = 'days'
    dialog.vm.amount = 30
    await dialog.vm.submit()
    await flushPromises()

    expect(cleanupLogDataStreamByStream).toHaveBeenCalledWith({ stream: active.name, mode: 'days', amount: 30 })
    wrapper.unmount()
  })

  it('cleans an active stream and says that collection continues', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const active = wrapper.vm.storageRows.find((row) => row.name.endsWith('-hot'))
    expect(wrapper.vm.streamCleanupTarget(active)).toEqual({ kind: 'stream', stream: active.name })
    const dialog = await openCleanupDialog(wrapper, active)
    // 活跃流最容易被误解成"停止采集"：弹窗里必须写清"清理不停采集"（提示文字在正文里，断言渲染结果）。
    expect(document.body.textContent).toContain('不会停止采集')
    expect(dialog.vm.title).toBe('清理数据流')
    wrapper.unmount()
  })

  // 清理入口的文案统一成「清理数据」（2026-09-20）：历史档位流与在写的流**是同一个动作**，
  // 差别只在后果（在写的流删完还会继续写入，那件事在 tooltip 里说），不该给同一个动作起两个名。
  it('labels the cleanup action the same on every kind of stream', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 夹具里同时有历史档位流（wuhan-test）与在写的流（hot）。
    const historical = wrapper.vm.storageRows.find((row) => row.tier === 'wuhan-test')
    const active = wrapper.vm.storageRows.find((row) => row.name.endsWith('-hot'))
    expect(historical).toBeTruthy()
    expect(active).toBeTruthy()

    const buttons = wrapper.findAll('.ant-table-tbody button').filter((button) => button.text().includes('清理'))
    expect(buttons.length).toBeGreaterThan(0)
    expect(buttons.every((button) => button.text() === '清理数据')).toBe(true)
    // 旧文案不许再出现（统一之前历史流行显示的是"立即清理"）。
    expect(document.body.textContent).not.toContain('立即清理')
    wrapper.unmount()
  })

  it('cleans an unrecognized stream by its name', async () => {
    const { cleanupLogDataStream, cleanupLogDataStreamByStream, getLogStorageOverview } = await import('@/api/monitor')
    // 未识别流单独注入（默认夹具不塞它，免得改坏"数流数量"的既有用例）。
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: {
      data_streams: [
        { name: 'autoadmin-nkg-tib-prod-oldservice-std', tier: 'std', docs: 4200, bytes: 33100000, ilm_state: 'hot', recognized: false, historical: false },
      ],
      dims: { services: [] },
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const unrecognized = wrapper.vm.storageRows.find((row) => !row.recognized)
    expect(unrecognized).toBeTruthy()
    expect(wrapper.vm.streamCleanupTarget(unrecognized)).toEqual({ kind: 'stream', stream: unrecognized.name })
    const dialog = await openCleanupDialog(wrapper, unrecognized)
    expect(dialog.vm.alertDescription).toContain('不影响其他档位')
    dialog.vm.mode = 'all'
    await dialog.vm.submit()
    await flushPromises()

    expect(cleanupLogDataStreamByStream).toHaveBeenCalledWith({ stream: unrecognized.name, mode: 'all', amount: 0 })
    expect(cleanupLogDataStream).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // 用户反馈（2026-09-19）：全量视图 / 项目 / 业务系统 / 环境节点下**整列操作都不在**——
  // 因为列定义曾经按"是否选中服务"开关，而之前那个用例只调了 vm 上的函数，没验渲染出来的列。
  // 这里改成从 DOM 断言：列头在、按钮在、点得动；并确认"切回该档位"只在选中服务时出现。
  it('renders the actions column on every stream row in the full view too', async () => {
    const wrapper = await mountPage()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 页面上有多张表（磁盘水位 / 按维度聚合 / 流表 / 层级视图），必须挑**流表**来断言：
    // 之前那次漏检就是因为只看了 vm 上的函数，没确认渲染出来的到底是哪张表。
    // 按「后备索引」挑（只有流表有这一列）：层级视图也有「操作」列，只按「操作」会挑错表。
    const streamTable = wrapper.findAll('table').find((table) => table.find('thead').text().includes('后备索引'))
    expect(streamTable, '流表的表头里必须有「操作」列').toBeTruthy()
    const streamRows = streamTable.findAll('tbody tr').filter((row) => row.text().trim() !== '')
    expect(streamRows.length).toBeGreaterThan(0)
    // 全量视图下每行都有清理入口（历史档位流与在写的流都在）。
    expect(streamRows.every((row) => row.text().includes('清理'))).toBe(true)
    // 「切回该档位」需要服务上下文（要改该服务的日志定义），全量视图下不给。
    expect(wrapper.text()).not.toContain('切回该档位')
    wrapper.unmount()
  })

  it('offers 切回该档位 only when a service is selected', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    expect(wrapper.text()).toContain('切回该档位')
    wrapper.unmount()
  })

  it('cleans from the all-streams view too (no service selected)', async () => {
    const { cleanupLogDataStreamByStream } = await import('@/api/monitor')
    const wrapper = await mountPage()
    // 不选服务（全量视图）——这正是用户要的"全部 data stream 也能清"。
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const historical = wrapper.vm.storageRows.find((row) => row.historical)
    expect(wrapper.vm.streamCleanupTarget(historical)).toEqual({ kind: 'stream', stream: historical.name })
    const dialog = await openCleanupDialog(wrapper, historical)
    dialog.vm.mode = 'all'
    await dialog.vm.submit()
    await flushPromises()
    expect(cleanupLogDataStreamByStream).toHaveBeenCalledWith({ stream: historical.name, mode: 'all', amount: 0 })
    wrapper.unmount()
  })

  it('opens the shared verify dialog with the log row as target', async () => {
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.verifyDialogVisible).toBe(false)
    wrapper.vm.openVerifyDialog(wrapper.vm.logRows[0])
    await flushPromises()

    expect(wrapper.vm.verifyDialogVisible).toBe(true)
    const dialog = wrapper.findComponent({ name: 'LogFormatVerifyDialog' })
    expect(dialog.props('target').log_definition).toBe(81)
    expect(dialog.props('serviceId')).toBe(15)
    // 实例候选来自该服务已绑定的部署实例（后端按库里的绑定取实例）。
    expect(dialog.props('deploymentOptions').map((item) => item.value)).toEqual([13])
    wrapper.unmount()
  })

  // 内联改采集开关：勾选态在库里是"无覆盖"（null），取消才落 false——与编辑弹窗同一口径。
  // 传参必须带上另一列（档位）的当前值：接口把提交体当作该行覆盖值的全集，缺一列等于清掉它。
  it('saves the collection switch as a per-row override and keeps the tier value', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    await wrapper.vm.saveOverride(wrapper.vm.logRows[0], { collection_enabled: false })
    await flushPromises()

    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, {
      log_definition_id: 81, collection_enabled: false, retention_tier: 3,
      collection_filter_rule: null, collection_exclude_filter_rule: null, extra_processors: [],
    })
    // 用后端回读的行更新界面（不在前端拼状态）
    expect(wrapper.vm.logRows[0].format_state).toBe('verified')
    wrapper.unmount()
  })

  it('sends null to mean "follow the default" when switching collection back on', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    await wrapper.vm.saveOverride(wrapper.vm.logRows[0], { collection_enabled: null })
    await flushPromises()

    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, {
      log_definition_id: 81, collection_enabled: null, retention_tier: 3,
      collection_filter_rule: null, collection_exclude_filter_rule: null, extra_processors: [],
    })
    wrapper.unmount()
  })

  // 条件丢弃（机制名"服务级后处理"，2026-09-28）：结构化条件行保存的 payload 必须与编译结果一致——
  // 这一层是 UI 与 ES 处理器存储之间的契约，编译细节由 util/logDropRules.spec 覆盖。
  it('saves the structured drop conditions as compiled extra processors', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    // 空配置打开 → 结构化模式的空卡片；填两条条件（任一）后保存。
    wrapper.vm.openExtraProcessors(wrapper.vm.logRows[0])
    expect(wrapper.vm.extraDialog.mode).toBe('card')
    expect(wrapper.vm.extraDialog.rows).toEqual([])
    wrapper.vm.extraDialog.logic = 'any'
    wrapper.vm.extraDialog.rows = [
      { field: 'log_level', op: 'eq', value: 'ERROR' },
      { field: 'service', op: 'contains', value: 'test' },
    ]
    await wrapper.vm.saveExtraProcessors()
    await flushPromises()

    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(openDeleteConfirm.mock.calls.at(-1)[0].items.join('\n')).toContain('不进 ES')
    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, {
      log_definition_id: 81, collection_enabled: null, retention_tier: 3,
      collection_filter_rule: null, collection_exclude_filter_rule: null,
      extra_processors: [{ drop: { if: "(ctx?.log_level == 'ERROR') || (ctx?.service != null && ctx?.service.toString().contains('test'))" } }],
    })
    // 保存成功后弹窗关闭（重新打开时的条件行还原由 parseDropRule 的往返测试覆盖）。
    expect(wrapper.vm.extraDialog.open).toBe(false)
    wrapper.unmount()
  })

  // 认不出的处理器形状（手写 convert 等）自动落高级模式原样保存，不丢内容。
  it('falls back to advanced mode for unrecognized processor shapes', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.logRows[0].extra_processors = [{ convert: { field: 'status', type: 'integer' } }]

    wrapper.vm.openExtraProcessors(wrapper.vm.logRows[0])
    expect(wrapper.vm.extraDialog.mode).toBe('advanced')
    expect(JSON.parse(wrapper.vm.extraDialog.advancedText)).toEqual([{ convert: { field: 'status', type: 'integer' } }])

    await wrapper.vm.saveExtraProcessors()
    await flushPromises()
    expect(saveApplicationServiceLogSetting).toHaveBeenCalledWith(15, expect.objectContaining({
      extra_processors: [{ convert: { field: 'status', type: 'integer' } }],
    }))
    wrapper.unmount()
  })

  // 保存失败：控件值由 record 派生（不做乐观更新），所以失败时界面自然留在原值，
  // 不会出现"界面显示改了、库里没改"。
  it('keeps the row unchanged and surfaces the error when saving fails', async () => {
    const { saveApplicationServiceLogSetting } = await import('@/api/assets/application')
    saveApplicationServiceLogSetting.mockRejectedValueOnce({ response: { data: { msg: '档位不存在' } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    const before = { ...wrapper.vm.logRows[0] }
    await wrapper.vm.saveOverride(wrapper.vm.logRows[0], { retention_tier: 99 })
    await flushPromises()

    expect(wrapper.vm.logRows[0].retention_tier).toBe(before.retention_tier)
    expect(wrapper.vm.savingRows[81]).toBeUndefined()
    wrapper.unmount()
  })

  // 集群级信息必须在日志中心完整保留：节点磁盘（盘快满了比任何单条流都紧急）、
  // 数据时间与集群前缀（水位是"某集群某时刻"的快照，不给这两项数字没法解读）。
  // 数据时间与集群前缀（水位是"某集群某时刻"的快照，不给这两项数字没法解读）。
  it('shows the cluster, data time and node disk levels from the water level payload', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    expect(wrapper.vm.storageCluster.index_prefix).toBe('autoadmin')
    expect(wrapper.vm.storageGeneratedAt).toBe('2026-09-19T04:00:00Z')
    expect(wrapper.vm.storageAllocation).toHaveLength(1)
    expect(document.body.textContent).toContain('Elasticsearch 节点磁盘')
    expect(document.body.textContent).toContain('78%')
    // 使用率高的节点要一眼看出来（>=70 橙、>=85 红）。
    expect(document.body.textContent).toContain('数据时间：2026-09-19T04:00:00Z')
    wrapper.unmount()
  })

  // 后备索引：真实磁盘占用的最细粒度（旧页的「后备索引」按钮），要能展开。
  it('expands the backing indices of a stream', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 按流名取：全量视图里同档位的流不止一条（mgmt 也是 hot），按 tier 取会拿到没有后备索引的那条。
    const row = wrapper.vm.storageRows.find((item) => item.name === 'autoadmin-yilake-tib-poc-nginx-hot')
    wrapper.vm.toggleBackingIndices(row)
    await flushPromises()
    expect(document.body.textContent).toContain('.ds-autoadmin-yilake-tib-poc-nginx-hot-2026.09.19-000001')
    // 再点一次收起。
    wrapper.vm.toggleBackingIndices(row)
    expect(wrapper.vm.expandedStream).toBeNull()
    wrapper.unmount()
  })

  // 回归（2026-09-21 现场）：树顶层（未选服务）点「后备索引」，下面展不开。
  it('expands the backing indices of a stream at the top level too', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务', projectIds: [], environmentIds: [] })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const row = wrapper.vm.storageRows.find((item) => item.name === 'autoadmin-yilake-tib-poc-nginx-hot')
    wrapper.vm.toggleBackingIndices(row)
    await flushPromises()
    expect(wrapper.vm.expandedStream).not.toBeNull()
    expect(document.body.textContent).toContain('.ds-autoadmin-yilake-tib-poc-nginx-hot-2026.09.19-000001')
    wrapper.unmount()
  })

  // 未选中服务时：水位 tab 变成全量视图——按树的层级过滤，并且把**未识别流**照旧列出来
  // （旧页的「未识别」容器；藏掉它们就等于让人看不见手工建的流和维度已删除的遗留数据）。
  it('shows the global view with unrecognized streams when no service is selected', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    // 选"全部业务"：不带服务，走全量
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务', projectIds: [], environmentIds: [] })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    // 全量调用不带 service_code
    expect(getLogStorageOverview).toHaveBeenLastCalledWith(1, undefined)
    expect(wrapper.vm.unrecognizedStreams).toHaveLength(1)
    expect(document.body.textContent).toContain('无法按')
    expect(document.body.textContent).toContain('未识别')
    // 未识别流排在最后，且不属于任何服务，不该被当成历史档位（那需要"本服务生效档位"这个前提）。
    expect(wrapper.vm.visibleStorageRows.at(-1).name).toBe('manual-test-stream')
    expect(wrapper.vm.isHistoricalTier(wrapper.vm.visibleStorageRows.at(-1))).toBe(false)

    // 按项目过滤：只剩该项目的流（未识别的仍保留）
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'project', projectId: 15, nodeTitle: 'yilake' })
    await flushPromises()
    expect(wrapper.vm.visibleStorageRows.every((row) => !row.recognized || row.project === 'yilake')).toBe(true)
    expect(wrapper.vm.visibleStorageRows.some((row) => row.project === 'nkg')).toBe(false)
    wrapper.unmount()
  })

  // 2026-09-21 加：流列表很长时需要搜索与排序，否则找不到目标流。
  it('filters the data stream table by keyword and exposes sorters', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValueOnce({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务', projectIds: [], environmentIds: [] })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    wrapper.vm.storageKeyword = 'mgmt'
    await flushPromises()
    expect(wrapper.vm.visibleStorageRows.map((row) => row.name)).toContain('autoadmin-nkg-tib-poc-mgmt-hot')
    expect(wrapper.vm.visibleStorageRows.some((row) => row.recognized && row.service === 'nginx')).toBe(false)

    wrapper.vm.storageKeyword = ''
    await flushPromises()
    expect(wrapper.vm.visibleStorageRows.length).toBeGreaterThan(1)

    // 关键列要带 sorter（否则表头点不动）。
    const sortable = ['name', 'tier', 'docs', 'bytes', 'ilm_state']
    for (const key of sortable) {
      expect(typeof wrapper.vm.storageColumns.find((column) => column.key === key)?.sorter).toBe('function')
    }
    wrapper.unmount()
  })

  // 容量视角统计：选到"全部业务"时按**项目**聚合占用（降序 + 占比），这是回答
  // "哪个项目最占盘"的地方；未识别流没有维度，不进聚合。
  it('aggregates disk usage by the next level of the selected tree node', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValue({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    const tree = wrapper.findComponent({ name: 'ServiceTree' })

    // 全部业务 → 按项目
    tree.vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务', projectIds: [], environmentIds: [] })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    expect(wrapper.vm.groupDimension.label).toBe('项目')
    const byName = Object.fromEntries(wrapper.vm.storageGroups.map((item) => [item.name, item]))
    // **每个项目都要出现**，没有日志的项目也在（"一条日志都没有"本身就是要看的信息）。
    expect(Object.keys(byName).sort()).toEqual(['KUL 项目', 'nkg', 'yilake'])
    expect(byName['KUL 项目'].streams).toBe(0)
    expect(byName['KUL 项目'].bytes).toBe(0)
    // 占用降序（有占用的在前，零占用的按名字排在后面）+ 占比
    expect(wrapper.vm.storageGroups[0].name).toBe('yilake')
    expect(byName.yilake.bytes).toBe(1054726145 + 4096)
    expect(byName.nkg.bytes).toBe(1024)
    expect(wrapper.vm.storageGroups.at(-1).name).toBe('KUL 项目')
    // 历史档位占用单独列出来（它才是"沉淀"，只看总数会以为都是活跃数据）
    expect(byName.yilake.historicalBytes).toBe(1054670278 + 4096)
    expect(byName.yilake.historicalStreams).toBe(2)
    expect(byName.yilake.unhealthy).toBe(1)
    expect(document.body.textContent).toContain('按项目统计')
    expect(document.body.textContent).toContain('无日志')
    // 未识别流不进聚合（没有项目维度），但仍列在明细里
    expect(wrapper.vm.storageGroups.some((item) => item.name === '(未设置)')).toBe(false)

    // 项目 → 按业务系统：该项目下**所有**业务系统都列出（cdm 一条流都没有）
    tree.vm.$emit('select', { nodeType: 'project', projectId: 15, nodeTitle: 'yilake' })
    await flushPromises()
    expect(wrapper.vm.groupDimension.label).toBe('业务系统')
    expect(wrapper.vm.storageGroups.map((item) => item.name)).toEqual(['TIB', 'CDM'])
    expect(Object.fromEntries(wrapper.vm.storageGroups.map((item) => [item.name, item.streams])).CDM).toBe(0)

    // 业务系统 → 按环境：环境由该业务系统名下**服务**反推（环境不挂在业务系统下）
    tree.vm.$emit('select', { nodeType: 'businessSystem', businessSystemId: 20, nodeTitle: 'CDM' })
    await flushPromises()
    expect(wrapper.vm.groupDimension.label).toBe('环境')
    // 环境显示的是名称（'生产'）而不是编码（'prod'）——与项目/业务系统/服务一致
    expect(wrapper.vm.storageGroups.map((item) => item.name)).toEqual(['生产'])

    // 环境 → 按逻辑服务：该环境下的服务全列出
    tree.vm.$emit('select', { nodeType: 'environment', businessSystemId: 19, environment: 10, nodeTitle: 'poc' })
    await flushPromises()
    expect(wrapper.vm.groupDimension.label).toBe('逻辑服务')
    // mgmt 的流属于其他项目，不能因同为 poc 环境而混入。
    expect(wrapper.vm.storageGroups.map((item) => item.name)).toEqual(['nginx', 'legacy'])
    // "流里有、维度表里没有"的服务要补登出来（否则这条流从统计里消失，而明细里还在）
    const legacy = wrapper.vm.storageGroups.find((item) => item.name === 'legacy')
    expect(legacy.extra).toBe(true)
    expect(document.body.textContent).toContain('维度已停用')
    wrapper.unmount()
  })

  // 饼图：option 由纯函数构造（见 util/storageUsagePie.test.js），这里只验证接线与"零值不画"。
  it('passes a pie option built from non-empty groups to the chart', async () => {
    const { getLogStorageOverview } = await import('@/api/monitor')
    getLogStorageOverview.mockResolvedValue({ data: { data: fullOverviewPayload() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务', projectIds: [], environmentIds: [] })
    await flushPromises()
    wrapper.vm.activeTab = 'storage'
    await flushPromises()

    const pie = wrapper.findComponent({ name: 'StorageUsagePie' })
    expect(pie.exists()).toBe(true)
    const names = pie.props('option').series[0].data.map((item) => item.name)
    expect(names).toEqual(['yilake', 'nkg'])   // kul 是 0 占用，不画进饼图
    expect(pie.props('option').title.text).toBe('项目占用占比')
    panelObserver.callback()
    expect(pie.vm.$options.methods.resize).toHaveBeenCalled()
    wrapper.unmount()
  })

  // ── 层级视图（非服务节点：全部/项目/业务系统/环境） ────────────────────────
  // 现场问题：选中这些节点时两个 tab 都是空的（只剩"请选择逻辑服务"）。现在这一层给"下一层清单 +
  // 指标条"，点行下钻，到环境层的行就是服务、点进去就是服务级界面。
  it('shows the next level with log status for a non-service node', async () => {
    const { getApplicationServiceLogStatusSummary, getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    // 停在"全部业务"根节点：下一层是项目。
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()

    expect(document.body.textContent).toContain('订单项目')
    // 指标条与清单同源：两个服务里有一个关着采集。
    expect(document.body.textContent).toContain('采集关闭')
    expect(document.body.textContent).toContain('未认证日志')
    // 汇总接口只问**这一层实际列出的服务**（根节点下两个服务都在）。
    expect(getApplicationServiceLogStatusSummary).toHaveBeenCalledWith([15, 16])
    // 服务级接口一次都没发（还没选服务）。
    expect(getApplicationServiceLogConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('drills down level by level and enters the service when a leaf row is used', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    const tree = wrapper.findComponent({ name: 'ServiceTree' })
    tree.vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()

    // 点项目行 → 下钻到项目（左树高亮由 scope 反推，见 ServiceTree 的 scopeKey）。
    await wrapper.find('.ant-table-tbody tr.ant-table-row').trigger('click')
    await flushPromises()
    expect(wrapper.vm.scope).toMatchObject({ nodeType: 'project', projectId: 301 })

    // 项目层列出业务系统；再下钻到业务系统 → 列出环境。
    await wrapper.find('.ant-table-tbody tr.ant-table-row').trigger('click')
    await flushPromises()
    expect(wrapper.vm.scope).toMatchObject({ nodeType: 'businessSystem', businessSystemId: 7 })
    expect(document.body.textContent).toContain('poc')

    // 环境层：一行一个服务；点服务 = 进入服务级（两个 tab 都变成那个服务的内容）。
    await wrapper.find('.ant-table-tbody tr.ant-table-row').trigger('click')
    await flushPromises()
    expect(wrapper.vm.scope).toMatchObject({ nodeType: 'environment' })

    const serviceRow = wrapper.findAll('.ant-table-tbody tr.ant-table-row')
      .find((row) => row.text().includes('nginx'))
    await serviceRow.trigger('click')
    await flushPromises()

    expect(wrapper.vm.scope).toMatchObject({ nodeType: 'service', applicationServiceId: 15 })
    expect(getApplicationServiceLogConfig).toHaveBeenCalledWith(15)
    wrapper.unmount()
  })

  it('limits environment log queries to services shown by tree search and restores scope on clear', async () => {
    const wrapper = await mountPage()
    const tree = wrapper.findComponent({ name: 'ServiceTree' })
    tree.vm.$emit('select', {
      nodeType: 'environment', businessSystemId: 7, businessSystemName: '订单系统',
      environment: 10, environmentName: 'poc', nodeTitle: 'poc',
    })
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'LogQueryPanel' })
    expect(panel.props('scope').nodeType).toBe('environment')
    for (const [matches, expected] of [[new Set([15, 99]), [15]], [new Set(), []], [null, [15, 16]]]) {
      tree.vm.$emit('search-service-ids-change', matches)
      await flushPromises()
      expect(panel.props('candidateServices').map((service) => service.id)).toEqual(expected)
    }
    tree.vm.$emit('select', serviceScope)
    tree.vm.$emit('search-service-ids-change', new Set([16]))
    await flushPromises()
    expect(panel.props('serviceHiddenByTreeSearch')).toBe(true)
    wrapper.unmount()
  })

  it('passes root project/environment filters to the query candidate list', async () => {
    const { getBusinessSystemList, getApplicationServiceList } = await import('@/api/assets/application')
    const originalSystems = getBusinessSystemList.getMockImplementation()
    const originalServices = getApplicationServiceList.getMockImplementation()
    getBusinessSystemList.mockResolvedValue({ data: { data: { results: [
      { id: 7, project: 301 }, { id: 8, project: 302 },
    ], totalPages: 1 } } })
    getApplicationServiceList.mockResolvedValue({ data: { data: { results: [
      { id: 15, business_system: 7, environment: 10 },
      { id: 16, business_system: 7, environment: 11 },
      { id: 17, business_system: 8, environment: 10 },
    ], totalPages: 1 } } })
    const wrapper = await mountPage()
    try {
      const tree = wrapper.findComponent({ name: 'ServiceTree' })
      const panel = wrapper.findComponent({ name: 'LogQueryPanel' })
      tree.vm.$emit('select', { nodeType: 'all', projectIds: [301], environmentIds: [10] })
      await flushPromises()
      expect(panel.props('candidateServices').map((service) => service.id)).toEqual([15])
      tree.vm.$emit('select', { nodeType: 'all', projectIds: [302], environmentIds: [11] })
      await flushPromises()
      expect(panel.props('candidateServices')).toEqual([])
      tree.vm.$emit('select', { nodeType: 'all', projectIds: [], environmentIds: [] })
      await flushPromises()
      expect(panel.props('candidateServices').map((service) => service.id)).toEqual([15, 16, 17])
    } finally {
      wrapper.unmount()
      getBusinessSystemList.mockImplementation(originalSystems)
      getApplicationServiceList.mockImplementation(originalServices)
    }
  })

  // 「继承服务默认」必须写清继承到哪一档（现场反馈"我怎么知道默认是什么呢"）。
  // 单条日志继承必填服务档位；旧记录缺失时必须明确提示补选。
  it('spells out what the inherited retention tier actually is', async () => {
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    // 这个服务的默认档位是 3（标准 30 天）：行上的"继承"选项直接写出名字。
    expect(wrapper.vm.serviceDefaultTierId).toBe(3)
    expect(wrapper.vm.inheritedTierLabel()).toBe('继承服务默认（标准 30 天）')
    // 当前生效的档位也要能说出来。
    expect(wrapper.vm.effectiveTierLabel(wrapper.vm.logRows[0])).toBe('标准 30 天')

    // 确认框里也用具体档位名，而不是"继承服务默认档位"（等于没说）。
    await wrapper.vm.confirmTierChange(wrapper.vm.logRows[0], null)
    expect(openDeleteConfirm.mock.calls.at(-1)[0].summary).toContain('继承服务默认（标准 30 天）')

    // 服务没有默认档位时，不再展示为继承平台默认。
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: {
      log_collection_enabled: true, service_code: 'nginx', log_retention_tier: null, logs: [],
    } } })
    await wrapper.vm.loadLogConfig()
    expect(wrapper.vm.serviceDefaultTierId).toBe(null)
    expect(wrapper.vm.inheritedTierLabel()).toBe('服务默认档位缺失，请先编辑逻辑服务补选')
    wrapper.unmount()
  })

  // 配置态算不出来（没有启用的默认集群等）时：这一列显示"-"并说明原因，不能当成"都已同步"。
  it('shows a dash and the reason when the pending state cannot be evaluated', async () => {
    const { getApplicationServiceLogStatusSummary } = await import('@/api/assets/application')
    getApplicationServiceLogStatusSummary.mockImplementation(() => Promise.resolve({ data: { data: {
      items: [
        { service_id: 15, logs: 6, verified: 2, needs_recheck: 1, unverified: 3, disabled_logs: 1, no_rule: 0, pending: null },
      ],
      totals: { services: 1, logs: 6, verified: 2, needs_recheck: 1, unverified: 3, disabled_logs: 1, no_rule: 0, hosts: 0, managed: 0, unmanaged: 0, synced: 0, drift: 0, never: 0 },
      pending_error: '没有已启用的默认 Elasticsearch 集群',
    } } }))
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', {
      nodeType: 'environment', businessSystemId: 7, environment: 10, environmentName: 'poc', nodeTitle: 'poc',
    })
    await flushPromises()

    expect(document.body.textContent).toContain('配置态没算出来')
    expect(document.body.textContent).toContain('没有已启用的默认 Elasticsearch 集群')
    // 还原默认实现：clearAllMocks 只清调用记录、不清实现，留着会污染后面的用例。
    getApplicationServiceLogStatusSummary.mockImplementation((serviceIds) => Promise.resolve({ data: { data: logStatusSummaryPayload(serviceIds) } }))
    wrapper.unmount()
  })

  // 加载失败必须与"这个范围没有服务"区分开。
  it('surfaces a failed level view load instead of showing an empty list', async () => {
    const { message } = await import('ant-design-vue')
    const errorSpy = vi.spyOn(message, 'error').mockImplementation(() => {})
    const { getApplicationServiceList } = await import('@/api/assets/application')
    getApplicationServiceList.mockRejectedValueOnce({ response: { data: { msg: '资产不存在' } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()

    expect(errorSpy).toHaveBeenCalledWith('资产不存在')
    errorSpy.mockRestore()
    wrapper.unmount()
  })

  // 配置差异入口（2026-09-20）：界面上只说"待下发"、不给差异内容时，用户没法判断该不该点下发。
  // 入口默认落在**待下发的那台**主机上（那才是点开它要问的问题），并把本服务 id 带上
  //（后端据此给本服务的子指纹与"本服务待下发"）。
  it('opens the config diff for a pending host and asks the backend for that service', async () => {
    const { getLogTargetConfigDiff } = await import('@/api/monitor')
    getLogTargetConfigDiff.mockResolvedValue({ data: { data: {
      target_id: 102, host_id: 20, host_ip: '10.0.0.20', host_instance_name: 'node-b',
      state: 'drift', expected_fingerprint: 'e', applied_fingerprint_from_db: 'a',
      files: [], summary: { added: 0, removed: 0, changed: 0, unchanged: 0, unread: 0 }, read_error: '',
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(document.body.textContent).toContain('查看配置差异')
    wrapper.vm.openConfigDiff()
    await flushPromises()

    // applyState 的夹具里 node-a 是 synced、node-b 是 drift → 默认看 node-b（待下发的那个）。
    expect(getLogTargetConfigDiff).toHaveBeenCalledWith(102, { application_service_id: 15 })
    expect(wrapper.vm.configDiffTargetId).toBe(102)
    expect(wrapper.vm.configDiffHostLabel).toContain('node-b')

    // 换主机：重新按那台目标拉一次（差异是"某台主机的现状"，多台各不相同）。
    wrapper.vm.selectConfigDiffHost(101)
    await flushPromises()
    expect(getLogTargetConfigDiff).toHaveBeenLastCalledWith(101, { application_service_id: 15 })
    wrapper.unmount()
  })

  // 没有已纳管的承载主机时不给入口（点开也没有可对比的对象），并说明原因。
  it('refuses to open the config diff without a managed host', async () => {
    const { message } = await import('ant-design-vue')
    const warningSpy = vi.spyOn(message, 'warning').mockImplementation(() => {})
    const { getServiceLogConfigState } = await import('@/api/monitor')
    getServiceLogConfigState.mockResolvedValueOnce({ data: { data: {
      summary: { hosts: 1, managed: 0, unmanaged: 1, synced: 0, drift: 0, never: 0, unknown: 0 },
      hosts: [], unmanaged_hosts: [{ host_id: 30, host_ip: '10.0.0.30', host_instance_name: 'node-c', target_id: 0, managed: false }],
    } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    wrapper.vm.openConfigDiff()
    await flushPromises()
    expect(warningSpy).toHaveBeenCalledWith(expect.stringContaining('没有已纳管的承载主机'))
    expect(wrapper.vm.configDiffOpen).toBe(false)
    warningSpy.mockRestore()
    wrapper.unmount()
  })

  // 加载失败必须与"确实没有日志定义"区分开：两者在界面上都是空表格（2026-09-19 现场教训）。
  it('surfaces a failed log config load instead of showing an empty table', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    getApplicationServiceLogConfig.mockRejectedValueOnce({ response: { data: { msg: '资产不存在' } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    expect(wrapper.vm.configError).toBe('资产不存在')
    expect(document.body.textContent).toContain('资产不存在')
    wrapper.unmount()
  })

  // ── 批量操作（勾选多行一起调） ────────────────────────────────────────────
  // 现场诉求：日志定义多了以后，逐行点"档位/过滤/认证"是纯体力活。批量栏只在勾选后出现，
  // 提交时**每一行带自己的覆盖值全集**（只有被改的那一列变），不会把别人行的覆盖列清掉。
  it('batch-changes the retention tier of the selected logs in one request', async () => {
    const { batchSaveApplicationServiceLogSettings, getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const { message } = await import('ant-design-vue')
    const successSpy = vi.spyOn(message, 'success').mockImplementation(() => {})
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: configWithTwoLogs() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()

    // 没勾选时没有批量栏（不占版面）。
    expect(wrapper.find('.batch-bar').exists()).toBe(false)
    await selectConfigRows(wrapper)
    expect(wrapper.find('.batch-bar').exists()).toBe(true)
    expect(document.body.textContent).toContain('已选 2 条日志')

    wrapper.vm.openBatchTier()
    await flushPromises()
    // 弹窗必须写清"改档位 = 写新流、旧流不迁移"和会影响几条，再让人点确定。
    expect(document.body.textContent).toContain('应用到 2 条')
    expect(document.body.textContent).toContain('不迁移数据')

    wrapper.vm.batchTierValue = 4
    await wrapper.vm.submitBatchTier()
    await flushPromises()

    expect(batchSaveApplicationServiceLogSettings).toHaveBeenCalledWith(15, [
      // 81 只改档位：开关/过滤保持"不覆盖"。
      {
        log_definition_id: 81, collection_enabled: null, retention_tier: 4,
        collection_filter_rule: null, collection_exclude_filter_rule: null, extra_processors: [],
      },
      // 档位是"这一批都改成同一个值"，但 82 的开关(false)、过滤(1/0)必须原样带回，
      // 否则批量改档位会顺手把这几个覆盖值清掉。
      {
        log_definition_id: 82, collection_enabled: false, retention_tier: 4,
        collection_filter_rule: 1, collection_exclude_filter_rule: 0, extra_processors: [],
      },
    ])
    // 改完即入库 + 重拉配置与下发态（页头"待下发"要跟着变），并清掉勾选。
    expect(getApplicationServiceLogConfig).toHaveBeenCalledTimes(2)
    expect(wrapper.vm.selectedLogKeys).toEqual([])
    expect(wrapper.find('.batch-bar').exists()).toBe(false)
    expect(successSpy).toHaveBeenCalledWith(expect.stringContaining('已调整 2 条日志'))
    successSpy.mockRestore()
    wrapper.unmount()
  })

  // 停止采集是有后果的改动：先确认一次（与逐条开关同一口径）；打开采集是回到默认，不确认。
  it('asks for one confirmation before stopping collection on the selected logs', async () => {
    const { openDeleteConfirm } = await import('@/util/deleteConfirm')
    const { batchSaveApplicationServiceLogSettings, getApplicationServiceLogConfig } = await import('@/api/assets/application')
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: configWithTwoLogs() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    await selectConfigRows(wrapper)

    await wrapper.vm.batchSetCollection(false)
    await flushPromises()

    expect(openDeleteConfirm).toHaveBeenCalledTimes(1)
    expect(openDeleteConfirm.mock.calls[0][0].title).toContain('确认停止采集这 2 条日志')
    expect(batchSaveApplicationServiceLogSettings).toHaveBeenCalledWith(15, [
      { log_definition_id: 81, collection_enabled: false, retention_tier: 3, collection_filter_rule: null, collection_exclude_filter_rule: null, extra_processors: [] },
      { log_definition_id: 82, collection_enabled: false, retention_tier: null, collection_filter_rule: 1, collection_exclude_filter_rule: 0, extra_processors: [] },
    ])
    wrapper.unmount()
  })

  // 批量改采集过滤：按方向只动对应那一列（白名单/黑名单是两个独立的覆盖值）。
  it('batch-sets the include filter without touching the exclude column', async () => {
    const { batchSaveApplicationServiceLogSettings, getApplicationServiceLogConfig } = await import('@/api/assets/application')
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: configWithTwoLogs() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    await selectConfigRows(wrapper)

    wrapper.vm.openBatchFilter()
    await flushPromises()
    // 白名单写窄会永久丢数据：弹窗里必须写出后果。
    expect(document.body.textContent).toContain('被滤掉的日志不会进 ES')

    wrapper.vm.batchFilterForm.direction = 'include'
    wrapper.vm.batchFilterForm.value = 1
    await wrapper.vm.submitBatchFilter()
    await flushPromises()

    expect(batchSaveApplicationServiceLogSettings).toHaveBeenCalledWith(15, [
      { log_definition_id: 81, collection_enabled: null, retention_tier: 3, collection_filter_rule: 1, collection_exclude_filter_rule: null, extra_processors: [] },
      // 82 的 exclude=0（显式关闭）不能被这次白名单改动覆盖掉。
      { log_definition_id: 82, collection_enabled: false, retention_tier: null, collection_filter_rule: 1, collection_exclude_filter_rule: 0, extra_processors: [] },
    ])
    wrapper.unmount()
  })

  // 批量格式认证：交给认证弹窗的是勾选里的那几条，**没挂解析规则的直接跳过并说明**——
  // 静默少认证几条比拒绝更糟（用户以为都验过了）。
  it('hands the verifiable selected logs to the verify dialog and skips the rest', async () => {
    const { getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const { message } = await import('ant-design-vue')
    const infoSpy = vi.spyOn(message, 'info').mockImplementation(() => {})
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: configWithTwoLogs() } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    await selectConfigRows(wrapper)

    wrapper.vm.openBatchVerify()
    await flushPromises()

    const dialog = wrapper.findComponent({ name: 'LogFormatVerifyDialog' })
    expect(dialog.props('targets')).toEqual([{ log_definition: 81, name: 'access.log' }])
    expect(dialog.props('open')).toBe(true)
    // 单条入口要把批量目标清空，否则会把这一条当成上一批的一部分。
    expect(dialog.props('target')).toBeNull()
    expect(infoSpy).toHaveBeenCalledWith(expect.stringContaining('已跳过 1 条'))
    infoSpy.mockRestore()
    wrapper.unmount()
  })

  // 后端逐条拒绝（例如日志定义已不属于本服务模板）时要说清是哪一条没成功，而不是只说"失败了"。
  it('names the log that the backend refused in a batch change', async () => {
    const { batchSaveApplicationServiceLogSettings, getApplicationServiceLogConfig } = await import('@/api/assets/application')
    const { message } = await import('ant-design-vue')
    const errorSpy = vi.spyOn(message, 'error').mockImplementation(() => {})
    getApplicationServiceLogConfig.mockResolvedValueOnce({ data: { data: configWithTwoLogs() } })
    batchSaveApplicationServiceLogSettings.mockRejectedValueOnce({ response: { data: { code: 10001, data: {
      count: 1,
      results: [
        { id: 81, code: 200, ok: true, message: '' },
        { id: 82, code: 404, ok: false, message: '该日志不属于本服务的部署模板' },
      ],
    } } } })
    const wrapper = await mountPage()
    wrapper.findComponent({ name: 'ServiceTree' }).vm.$emit('select', serviceScope)
    await flushPromises()
    await selectConfigRows(wrapper)

    await wrapper.vm.batchSetCollection(true)
    await flushPromises()

    // 失败项用日志名报出来（后端只回日志定义 id，界面要把它翻成用户认识的日志名）。
    expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('error.log'))
    expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('该日志不属于本服务的部署模板'))
    expect(getApplicationServiceLogConfig).toHaveBeenCalledTimes(2)
    errorSpy.mockRestore()
    wrapper.unmount()
  })
})
