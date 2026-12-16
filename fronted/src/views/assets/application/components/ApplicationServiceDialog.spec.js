import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import store from '@/store'

const originalRoles = store.state.role_codes
beforeEach(() => { store.state.role_codes = ['admin'] })
afterEach(() => { store.state.role_codes = originalRoles })

vi.mock('@/api/assets/application', () => ({
  getApplicationDeploymentList: vi.fn(() => Promise.resolve({
    data: { data: { results: [
      { id: 11, instance_name: 'redis-1', application_id: 2, host_name: 'node-1' },
      { id: 12, instance_name: 'mysql-1', application_id: 1, host_name: 'node-2' },
      { id: 13, instance_name: 'tomcat-1', application_id: 5, host_name: 'node-3' },
      { id: 14, instance_name: 'tomcat-2', application_id: 5, host_name: 'node-4' },
    ] } },
  })),
  getApplicationList: vi.fn(() => Promise.resolve({
    data: { data: { results: [
      { id: 1, name: 'MySQL' },
      { id: 2, name: 'Redis' },
      { id: 5, name: 'Tomcat' },
    ] } },
  })),
  getApplicationVersionList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 51, application: 2, version: '1.0' }] } },
  })),
  // 列表接口**不带 logs**（真实契约：logs 是嵌套结构，只有详情接口给，列表只给 log_count）。
  // 这里故意照实模拟——上一版 mock 里塞了 logs，于是"从列表记录的 logs 铺模板日志表"这个 bug
  // 在测试里看不出来（真实环境永远读到空数组 → 新建服务时这张表一直空着）。
  getApplicationDeploymentTemplateList: vi.fn(() => Promise.resolve(baseTemplateListPayload())),
  // 模板详情：logs / macro_definitions 这类嵌套结构只从这里来。
  getApplicationDeploymentTemplate: vi.fn((id) => Promise.resolve(baseTemplateDetailPayload(id))),
  getApplicationService: vi.fn(() => Promise.resolve({
    data: { data: {
      id: 20,
      name: 'tomcat-group',
      code: 'tomcat-group',
      business_system: 3,
      environment: 31,
      application: 5,
      deployment_template: 62,
      topology_type: 'cluster',
      cluster_profile: 4,
      member_instances: [
        { deployment: 13, port: null },
        { deployment: 14, port: null },
      ],
    } },
  })),
  getApplicationServiceAlertGroupOptions: vi.fn(async () => ({ data: { data: { results: [] } } })),
  getBusinessSystemList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 3, name: '订单系统' }] } },
  })),
  getBusinessEnvironmentList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 31, business_system: 3, name: '生产环境', code: 'production', enabled: true }] } },
  })),
  getClusterProfileList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{
      id: 9,
      name: 'Redis 集群',
      application: 2,
      application_name: 'Redis',
      cluster_type: 'redis',
      enabled: true,
    }, {
      id: 4,
      name: 'HA 集群',
      application: null,
      application_name: null,
      cluster_type: 'ha',
      enabled: true,
    }] } },
  })),
  getApplicationServiceLogConfig: vi.fn(() => Promise.resolve({ data: { data: { logs: [{
    log_definition: 81,
    name: 'application.log',
    resolved_path: '/srv/tomcat/logs/application.log',
    collection_enabled: null,
    collection_filter_rule_id: 91,
    // 解析规则只来自模板日志定义：服务侧只读展示。
    template_processing_rule_id: 91,
    template_processing_rule_name: 'error | failed | critical | fatal',
    retention_tier: null,
    data_stream: 'logs-production-order-std',
  }] } } })),
  saveApplicationService: vi.fn(),
  verifyApplicationServiceLogFormat: vi.fn(() => Promise.resolve({ data: { data: {
    passed: true,
    source: 'instance',
    missing_fields: [],
    format_state: 'verified',
    format_fingerprint: 'abc123',
    format_verified_at: '2026-09-19T10:00:00Z',
    format_verified_source: 'instance',
    format_verified_by: 'zhangsan',
  } } })),
}))

vi.mock('@/api/monitor', () => ({
  getLogRetentionTiers: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 3, code: 'std', name: '标准', retention_days: 30, enabled: true },
    { id: 4, code: 'short', name: '短期', retention_days: 2, enabled: true },
    { id: 1, code: 'hot', name: '热', retention_days: 7, enabled: true, is_default: true },
  ] } } })),
  getLogProcessingRules: vi.fn(() => Promise.resolve({ data: { data: { results: [] } } })),
  getLogCollectionFilterRules: vi.fn(() => Promise.resolve({ data: { data: { results: [
    { id: 91, name: 'error | failed | critical | fatal', enabled: true, application: null, filter_pattern: '(?i)(error|failed|critical|fatal)' },
  ] } } })),
}))

import ApplicationServiceDialog from './ApplicationServiceDialog.vue'
import DeploymentDialog from './DeploymentDialog.vue'

// 这两个 mock 的实现在 afterEach 里要还原（见 restoreTemplateMocks），所以要拿到模块引用。
import { getApplicationDeploymentList, getApplicationDeploymentTemplate, getApplicationDeploymentTemplateList, getApplicationService, getApplicationServiceAlertGroupOptions, saveApplicationService } from '@/api/assets/application'

const tomcatAlertGroup = { id: 'cab008f6-59ea-4bdb-b4ff-7a8ea1524b19', name: 'Tomcat 错误率' }
const redisAlertGroup = { id: '152c4239-8c37-4606-acbe-508dfcd3d621', name: 'Redis 健康检查' }
const anotherRedisAlertGroup = { id: '3b98e2e8-e9f2-4c65-b11b-8667aba2d4d1', name: 'Redis 延迟' }
const alertGroupSelect = (wrapper) => wrapper.findAllComponents({ name: 'AFormItem' })
  .find((item) => item.props('name') === 'alert_group_ids').findComponent({ name: 'ASelect' })

// 两个模板的基础 fixtures（默认 mock 用它们）。62 是 external_ha：HA 拓扑的用例要它出现在
// 模板候选里（templateOptions 按拓扑过滤 control_type）。
function baseTemplateListPayload() {
  return { data: { data: { results: [
    { id: 61, application: 2, name: 'Redis Template', enabled: true, log_count: 1 },
    { id: 62, application: 5, name: 'Tomcat Template', control_type: 'external_ha', enabled: true, log_count: 1 },
  ] } } }
}

function baseTemplateDetailPayload(id) {
  return { data: { data: id === 61
    ? {
      id: 61, application: 2, name: 'Redis Template', enabled: true,
      logs: [{ id: 81, name: 'redis.log', path_pattern: '/var/log/redis/*.log', processing_rule: null }],
    }
    : {
      id: 62, application: 5, name: 'Tomcat Template', control_type: 'external_ha', enabled: true,
      logs: [{ id: 82, name: 'application.log', path_pattern: '/srv/tomcat/logs/application.log', processing_rule: null }],
    } } }
}

// 本文件里多处按需重设模板接口的 mock，而 `vi.clearAllMocks()` 只清调用记录、**不清实现**，
// 于是前面用例设过的实现会留给后面的用例（曾经把 HA 用例的模板选择搞没了）。
// afterEach 统一还原成基础 fixtures，单条用例可以放心临时改。
function restoreTemplateMocks() {
  getApplicationDeploymentTemplateList.mockImplementation(() => Promise.resolve(baseTemplateListPayload()))
  getApplicationDeploymentTemplate.mockImplementation((id) => Promise.resolve(baseTemplateDetailPayload(id)))
}

// 单机拓扑下可用的模板对（不带 control_type，见上方 templateOptions 的拓扑过滤）：
// 用来测"日志表怎么铺"的用例把契约钉死——列表**不带 logs**，logs 只在详情里。
function plainTemplateListPayload() {
  return { data: { data: { results: [
    { id: 61, application: 2, name: 'Redis Template', enabled: true, log_count: 1 },
    { id: 62, application: 5, name: 'Tomcat Template', enabled: true, log_count: 1 },
  ] } } }
}

function plainTemplateDetailPayload(id) {
  const plain = baseTemplateDetailPayload(id)
  delete plain.data.data.control_type
  return plain
}

describe('ApplicationServiceDialog', () => {
  it('HA 集群可使用 Systemd 或外部 HA 模板，且只列出当前应用的启用模板', async () => {
    const payload = baseTemplateListPayload()
    payload.data.data.results.push(
      { id: 63, application: 5, name: 'Tomcat Systemd', control_type: 'systemd', enabled: true },
      { id: 64, application: 5, name: 'Disabled Systemd', control_type: 'systemd', enabled: false },
    )
    getApplicationDeploymentTemplateList.mockResolvedValue(payload)
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: true, clusterProfileId: 4 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' }, FontAwesomeIcon: true } },
    })
    try {
      await flushPromises()
      wrapper.vm.form.application = 5
      await flushPromises()
      const select = wrapper.findAllComponents({ name: 'AFormItem' })
        .find((item) => item.props('name') === 'deployment_template').getComponent({ name: 'ASelect' })
      expect(select.props('options').map(({ value }) => value)).toEqual([62, 63])
      wrapper.vm.form.deployment_template = 63
      wrapper.vm.form.topology_type = 'standalone'
      await flushPromises()
      expect(select.props('options').map(({ value }) => value)).toEqual([63])
      expect(wrapper.vm.form.deployment_template).toBe(63)
    } finally {
      wrapper.unmount()
    }
  })

  it('中文输入法候选文本的校验提示不会残留，保存仍校验最终编码', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' }, FontAwesomeIcon: true } },
    })
    try {
      await wrapper.setProps({ open: true })
      await flushPromises()
      const input = wrapper.get('input[placeholder="例如 订单缓存-生产"]')
      await input.setValue('Nginx 微服务')
      await input.trigger('blur')
      await vi.waitFor(() => expect(wrapper.text()).toContain('编码仅支持中文'))
      await expect(wrapper.vm.formRef.validate(['code'])).rejects.toMatchObject({
        errorFields: [{ name: ['code'] }],
      })
      await Promise.all([input.setValue("Nginxwei'fu'wu"), input.setValue('Nginx微服务')])
      await vi.waitFor(() => expect(wrapper.text()).not.toContain('编码仅支持中文'))
      await input.trigger('blur')
      await flushPromises()
      expect(wrapper.text()).not.toContain('编码仅支持中文')
      await expect(wrapper.vm.formRef.validate(['code'])).resolves.toEqual({ code: 'Nginx微服务' })
      await input.setValue('订单缓存-生产_v2')
      await expect(wrapper.vm.formRef.validate(['code'])).resolves.toEqual({ code: '订单缓存-生产_v2' })
    } finally {
      wrapper.unmount()
    }
  })

  it('查看服务仅加载已关联资源，宏脱敏，查看成员不保存父服务或打开创建入口', async () => {
    getApplicationService.mockResolvedValueOnce({ data: { data: {
      id: 20, name: '订单服务', application: 5, application_name: 'Tomcat', business_system: 3,
      business_system_name: '订单系统', environment: 31, environment_name: '生产',
      application_version: 51, application_version_name: '9.1', deployment_template: 62,
      member_instances: [13], macro_values: { DB_PASSWORD: 'private-override' },
      alert_group_ids: [tomcatAlertGroup.id], alert_groups: [tomcatAlertGroup],
    } } })
    getApplicationDeploymentTemplate.mockResolvedValueOnce({ data: { data: {
      id: 62, name: '订单模板', application: 5, macro_definitions: [{ name: 'DB_PASSWORD', value: 'private-default' }],
    } } })
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: true, serviceId: 20, readOnly: true },
      global: { plugins: [Antd], stubs: {
        AModal: { template: '<div><slot /><footer><slot name="footer" /></footer></div>' },
        DeploymentDialog: true, FontAwesomeIcon: true,
      } },
    })
    try {
      await flushPromises()
      expect(getApplicationDeploymentList).toHaveBeenCalledWith(expect.objectContaining({ application_service: 20 }))
      expect(getApplicationDeploymentTemplateList).not.toHaveBeenCalled()
      expect(getApplicationServiceAlertGroupOptions).not.toHaveBeenCalled()
      expect(alertGroupSelect(wrapper).props()).toMatchObject({ disabled: true, mode: 'multiple', value: [tomcatAlertGroup.id] })
      expect(wrapper.text()).toContain(tomcatAlertGroup.name)
      expect(wrapper.text()).toContain('订单系统')
      expect(wrapper.text()).toContain('订单模板')
      expect(wrapper.text()).not.toMatch(/新增部署实例|重置为默认|新建应用|删除|编辑/)
      expect(wrapper.find('footer').text().replace(/\s/g, '')).toBe('关闭')
      const values = wrapper.findAll('input').map(input => input.element.value)
      expect(values).toContain('••••••')
      expect(values).not.toContain('private-override')
      expect(wrapper.findAll('input,textarea,button[role="switch"]').every(el => el.element.disabled)).toBe(true)
      await wrapper.find('.member-row .detail-action').trigger('click')
      expect(wrapper.findComponent(DeploymentDialog).props()).toMatchObject({ open: true, readOnly: true, deploymentId: 13 })
      wrapper.vm.confirmDeleteDeployment(13)
      wrapper.vm.handleDeploymentSaved({ id: 99 })
      await wrapper.vm.openDeploymentDialog()
      await wrapper.vm.submit()
      expect(wrapper.vm.selectedDeploymentIds).toEqual([13])
      expect(saveApplicationService).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it('only offers groups from the current application and saves optional UUID selections, ignoring stale options', async () => {
    const source = (await getApplicationService()).data.data
    getApplicationService.mockResolvedValueOnce({ data: { data: {
      ...source, alert_group_ids: [tomcatAlertGroup.id], alert_groups: [tomcatAlertGroup],
    } } })
    let resolveTomcat
    getApplicationServiceAlertGroupOptions
      .mockImplementationOnce(() => new Promise(resolve => { resolveTomcat = resolve }))
      .mockResolvedValueOnce({ data: { data: { results: [redisAlertGroup, anotherRedisAlertGroup] } } })
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: true, serviceId: 20 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    try {
      await flushPromises()
      expect(getApplicationServiceAlertGroupOptions).toHaveBeenNthCalledWith(1, 5)
      expect(alertGroupSelect(wrapper).props('value')).toEqual([tomcatAlertGroup.id])
      wrapper.vm.form.application = 2
      await flushPromises()
      expect(getApplicationServiceAlertGroupOptions).toHaveBeenNthCalledWith(2, 2)
      expect(alertGroupSelect(wrapper).props('value')).toEqual([])
      resolveTomcat({ data: { data: { results: [tomcatAlertGroup] } } })
      await flushPromises()
      expect(alertGroupSelect(wrapper).props('options')).toEqual([
        { value: redisAlertGroup.id, label: redisAlertGroup.name },
        { value: anotherRedisAlertGroup.id, label: anotherRedisAlertGroup.name },
      ])
      const selected = [redisAlertGroup.id, anotherRedisAlertGroup.id]
      alertGroupSelect(wrapper).vm.$emit('update:value', selected)
      vi.spyOn(wrapper.vm.formRef, 'validate').mockResolvedValue()
      await wrapper.vm.submit()
      expect(saveApplicationService).toHaveBeenLastCalledWith(expect.objectContaining({ application: 2, alert_group_ids: selected }))
      expect(saveApplicationService.mock.calls.at(-1)[0]).not.toHaveProperty('alert_groups')

      wrapper.vm.form.application = 1
      await flushPromises()
      await wrapper.vm.submit()
      expect(saveApplicationService).toHaveBeenLastCalledWith(expect.objectContaining({ application: 1, alert_group_ids: [] }))
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps linked names and shows a safe message if alert group options cannot load', async () => {
    const source = (await getApplicationService()).data.data
    getApplicationService.mockResolvedValueOnce({ data: { data: {
      ...source, alert_group_ids: [tomcatAlertGroup.id], alert_groups: [tomcatAlertGroup],
    } } })
    getApplicationServiceAlertGroupOptions.mockRejectedValueOnce(new Error('internal options diagnostic'))
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: true, serviceId: 20 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('告警规则组选项加载失败')
      expect(wrapper.text()).toContain(tomcatAlertGroup.name)
      expect(wrapper.text()).not.toContain('internal options diagnostic')
      expect(alertGroupSelect(wrapper).props('disabled')).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })
  it('只提供新增部署实例，切换环境不查询候选且保留已关联成员', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    try {
      await wrapper.setProps({ open: true })
      await flushPromises()
      expect(wrapper.findAllComponents({ name: 'ASelect' }).some((select) => select.props('placeholder') === '从已有实例中选择')).toBe(false)
      expect(wrapper.find('.add-deployment-button').text()).toBe('新增部署实例')
      expect(wrapper.vm.selectedDeploymentIds).toEqual([13, 14])
      const calls = getApplicationDeploymentList.mock.calls.length
      wrapper.vm.form.environment = 32
      await flushPromises()
      expect(getApplicationDeploymentList).toHaveBeenCalledTimes(calls)
      expect(wrapper.vm.selectedDeploymentIds).toEqual([13, 14])
    } finally {
      wrapper.unmount()
    }
  })

  it('已有成员可打开编辑，不校验或保存父服务', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' }, DeploymentDialog: true },
      },
    })
    try {
      await wrapper.setProps({ open: true })
      await flushPromises()
      wrapper.vm.form.application_version = null
      wrapper.vm.form.deployment_template = null
      await flushPromises()
      const validate = vi.spyOn(wrapper.vm.formRef, 'validate').mockRejectedValue({ errorFields: [] })
      await wrapper.vm.openDeploymentDialog(13)
      expect(validate).not.toHaveBeenCalled()
      expect(saveApplicationService).not.toHaveBeenCalled()
      expect(wrapper.findComponent(DeploymentDialog).props()).toMatchObject({ open: true, deploymentId: 13, deferSave: true })
      expect(wrapper.vm.selectedDeploymentIds).toContain(13)
    } finally {
      wrapper.unmount()
    }
  })

  it('新增部署实例校验失败时保留表单反馈且不抛出拒绝', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false },
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' } },
      },
    })
    try {
      await wrapper.setProps({ open: true })
      await flushPromises()
      const validate = vi.spyOn(wrapper.vm.formRef, 'validate')
      validate.mockRejectedValueOnce({ errorFields: [{ name: ['name'], errors: ['必填'] }], outOfDate: false })
      await expect(wrapper.vm.openDeploymentDialog()).resolves.toBeUndefined()
      expect(saveApplicationService).not.toHaveBeenCalled()
      expect(wrapper.vm.deploymentDialogOpen).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('新建服务中确定实例后，关闭外层不会保存服务或留下成员草稿', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: true },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' }, DeploymentDialog: true } },
    })
    try {
      await flushPromises()
      vi.spyOn(wrapper.vm.formRef, 'validate').mockResolvedValue({})
      await wrapper.vm.openDeploymentDialog()
      const dialog = wrapper.findComponent(DeploymentDialog)
      expect(dialog.props()).toMatchObject({ open: true, deferSave: true })
      dialog.vm.$emit('saved', { host: 8, instance_name: 'only-a-draft' })
      dialog.vm.$emit('update:open', false)
      await flushPromises()
      expect(wrapper.text()).toContain('only-a-draft')
      expect(saveApplicationService).not.toHaveBeenCalled()
      expect(wrapper.emitted('saved')).toBeUndefined()
      await wrapper.setProps({ open: false })
      await wrapper.setProps({ open: true })
      await flushPromises()
      expect(wrapper.vm.selectedDeploymentIds).toEqual([])
      expect(saveApplicationService).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('copies configuration into a new service without identity, members or collection state', async () => {
    const source = (await getApplicationService()).data.data
    source.macro_values = { QMGR_NAME: 'QM1', API_TOKEN: 'not-for-copy' }
    source.log_collection_enabled = true
    source.log_settings = [{ log_definition: 82 }]
    getApplicationService.mockResolvedValueOnce({ data: { data: source } })
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, copyServiceId: 20 },
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' } },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(wrapper.vm.form).toMatchObject({
      id: null, name: 'tomcat-group-copy', code: 'tomcat-group-copy', business_system: 3, environment: 31,
      application: 5, deployment_template: 62, topology_type: 'cluster',
      cluster_profile: 4, log_collection_enabled: false,
    })
    expect(wrapper.vm.selectedDeploymentIds).toEqual([])
    expect(wrapper.vm.form).not.toHaveProperty('member_instances')
    expect(wrapper.vm.form).not.toHaveProperty('log_settings')
    expect(wrapper.vm.form.macro_values).toEqual({ QMGR_NAME: 'QM1' })
    wrapper.vm.form.macro_values.QMGR_NAME = 'QM2'
    expect(source.macro_values.QMGR_NAME).toBe('QM1')
    expect(saveApplicationService).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  afterEach(() => {
    document.body.innerHTML = ''
    restoreTemplateMocks()
    vi.clearAllMocks()
  })

  it('pre-fills business system and environment from the tree scope when creating fresh', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, initialBusinessSystemId: 3, initialEnvironmentId: 31 },
      attachTo: document.body,
      global: {
        plugins: [Antd],
        stubs: {
          AModal: { template: '<div><slot /></div>' },
        },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(wrapper.vm.form.business_system).toBe(3)
    expect(wrapper.vm.form.environment).toBe(31)
    expect(wrapper.findComponent(DeploymentDialog).props('environmentId')).toBe(31)
    for (const name of ['business_system', 'environment']) {
      const field = wrapper.findAllComponents({ name: 'AFormItem' }).find((item) => item.props('name') === name)
      expect(field.findComponent({ name: 'ASelect' }).props('disabled')).toBe(true)
    }
    wrapper.unmount()
  })

  it('locks the persisted business system and environment when editing an existing service', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(wrapper.vm.form.business_system).toBe(3)
    expect(wrapper.vm.form.environment).toBe(31)
    for (const name of ['business_system', 'environment']) {
      const field = wrapper.findAllComponents({ name: 'AFormItem' }).find((item) => item.props('name') === name)
      expect(field.findComponent({ name: 'ASelect' }).props('disabled')).toBe(true)
    }
    expect(wrapper.vm.selectedDeploymentIds).toEqual([13, 14])
    wrapper.unmount()
  })

  it('allows environment selection when creating without an environment scope', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false },
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()
    for (const name of ['business_system', 'environment']) {
      const field = wrapper.findAllComponents({ name: 'AFormItem' }).find((item) => item.props('name') === name)
      expect(field.findComponent({ name: 'ASelect' }).props('disabled')).toBe(false)
    }
    const environment = wrapper.findAllComponents({ name: 'AFormItem' }).find((item) => item.props('name') === 'environment')
    environment.findComponent({ name: 'ASelect' }).vm.$emit('update:value', 31)
    await flushPromises()
    expect(wrapper.findComponent(DeploymentDialog).props('environmentId')).toBe(31)
    wrapper.unmount()
  })

  it('keeps an HA cluster application and its member instances when editing', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' } },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(document.body.textContent).toContain('Tomcat')
    expect(document.body.textContent).toContain('tomcat-1 (node-3)')
    expect(document.body.textContent).toContain('tomcat-2 (node-4)')
    expect(document.body.textContent).toContain('成员实例（至少 2 个）')
    wrapper.unmount()
  })

  // 回归用例：已绑定的实例不能因为"派生的应用不同"而从成员列表里消失。
  //
  // 2026-09-18 现场：yilake nginx（应用 15）绑定了实例 yilake-nginx-105，但该实例最早挂在
  // redis 下，后端派生的 application_id 是 8 ≠ 15；旧版 availableDeploymentOptions 只用
  // 应用相等来过滤，两个 watcher 又拿它去删 selectedDeploymentIds，于是库里关联还在，
  // 编辑弹窗里成员却是空的，用户以为"绑定的实例丢了"。
  it('keeps a bound instance whose derived application differs from the service application', async () => {
    // 该实例（id=12）的派生 application_id=1，而服务 20 的应用是 5 —— 必须仍然显示。
    const { getApplicationService } = await import('@/api/assets/application')
    getApplicationService.mockResolvedValueOnce({
      data: { data: {
        id: 20,
        name: 'tomcat-group',
        code: 'tomcat-group',
        application: 5,
        deployment_template: 62,
        topology_type: 'cluster',
        cluster_profile: 4,
        member_instances: [
          { deployment: 12, port: null },
          { deployment: 13, port: null },
        ],
      } },
    })

    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' } },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(wrapper.vm.selectedDeploymentIds).toEqual([12, 13])
    expect(document.body.textContent).toContain('mysql-1 (node-2)')
    expect(document.body.textContent).toContain('tomcat-1 (node-3)')
    wrapper.unmount()
  })

  it('keeps new and edited member drafts local until the outer save, and discards them on close', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' }, DeploymentDialog: true },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    vi.spyOn(wrapper.vm.formRef, 'validate').mockResolvedValue({})
    await wrapper.vm.openDeploymentDialog()
    wrapper.vm.handleDeploymentSaved({ host: 8, instance_name: 'new-instance', host_name: 'node-2', enabled: true })
    const draftId = wrapper.vm.selectedDeploymentIds.at(-1)
    await wrapper.vm.openDeploymentDialog(draftId)
    wrapper.vm.handleDeploymentSaved({ host: 8, instance_name: 'updated-instance', host_name: 'node-2', enabled: true })
    await wrapper.vm.openDeploymentDialog(13)
    wrapper.vm.handleDeploymentSaved({ host: 9, instance_name: 'edited-existing' })
    wrapper.vm.deploymentDialogOpen = false
    await flushPromises()
    expect(wrapper.vm.selectedDeploymentIds).toEqual([13, 14, draftId])
    expect(document.body.textContent).toContain('updated-instance (node-2)')
    expect(saveApplicationService).not.toHaveBeenCalled()
    saveApplicationService.mockRejectedValueOnce(new Error('保存被拒绝'))
    await wrapper.vm.submit()
    expect(saveApplicationService).toHaveBeenCalledTimes(1)
    expect(saveApplicationService).toHaveBeenCalledWith(expect.objectContaining({
      member_configs: [
        expect.objectContaining({ deployment: 13, deployment_config: expect.objectContaining({ host: 9, instance_name: 'edited-existing' }) }),
        { deployment: 14, enabled: true },
        { enabled: true, deployment_config: expect.objectContaining({ host: 8, instance_name: 'updated-instance' }) },
      ],
    }))
    expect(document.body.textContent).toContain('updated-instance (node-2)')
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(wrapper.vm.selectedDeploymentIds).toEqual([13, 14])
    expect(document.body.textContent).not.toContain('edited-existing')
    wrapper.unmount()
  })

  // 模板没给默认值的宏必须在本服务填，否则保存不了：下发时路径里的 ${VAR} 按
  // 模板默认 → 服务覆盖 → 实例变量 找值，一个都没有时那台主机要么被跳过、要么拼出坏路径
  // （Filebeat 监听不到文件，采集静默为空）。这是"事后才发现"的坑，所以在保存时拦住。
  it('blocks saving while a template macro without a default is left empty', async () => {
    const { getApplicationDeploymentTemplateList, getApplicationService, getApplicationVersionList, saveApplicationService } = await import('@/api/assets/application')
    getApplicationVersionList.mockResolvedValue({ data: { data: { results: [{ id: 51, application: 5, version: '1.0' }] } } })
    // 把表单填成"除了宏以外都合法"（HA 集群还要求 VIP），否则校验会先拦下来，
    // 这条用例就测不到宏这一关。
    getApplicationService.mockResolvedValue({ data: { data: {
      id: 20,
      name: 'tomcat-group',
      code: 'tomcat-group',
      application: 5,
      application_version: 51,
      deployment_template: 62,
      topology_type: 'cluster',
      cluster_profile: 4,
      access_address: '10.0.0.100',
      business_system: 3,
      environment: 31,
      log_retention_tier: 3,
      member_instances: [{ deployment: 13 }, { deployment: 14 }],
    } } })
    getApplicationDeploymentTemplateList.mockResolvedValue({ data: { data: { results: [{
      id: 62,
      application: 5,
      name: 'Tomcat Template',
      control_type: 'external_ha',
      enabled: true,
      macro_definitions: [
        { name: 'APP_HOME', value: '', description: '应用目录' },
        { name: 'LOG_DIR', value: '/var/log/tomcat', description: '日志目录' },
        { name: 'MAIN_PORT', value: '7001', per_instance: true },
      ],
      logs: [{ id: 82, name: 'application.log', path_pattern: '${APP_HOME}/logs/application.log', processing_rule: null }],
    }] } } })

    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: {
        plugins: [Antd],
        stubs: { AModal: { template: '<div><slot /></div>' } },
      },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    // 只有"模板没给默认值"的那条算缺；有默认值的照旧继承。
    expect(wrapper.vm.missingMacros.map((macro) => macro.name)).toEqual(['APP_HOME'])
    expect(wrapper.get('.service-macro-table').text()).not.toContain('MAIN_PORT')
    expect(wrapper.findAll('.member-row').map(row => row.text()).join(' ')).not.toContain('MAIN_PORT')
    expect(wrapper.findComponent(DeploymentDialog).props('instanceMacros')).toEqual([
      expect.objectContaining({ name: 'MAIN_PORT', inherited: '7001' }),
    ])
    expect(wrapper.text()).toContain('以下模板宏当前没有有效值：${APP_HOME}')
    // 表格里要能看见"必填"，而不是显示成"继承"（没有可继承的东西）。
    expect(wrapper.findAll('.ant-tag').map((tag) => tag.text()).join('|')).toContain('必填')

    await wrapper.vm.submit()
    await flushPromises()
    expect(saveApplicationService).not.toHaveBeenCalled()

    // 填上之后红标消失，也能保存了（覆盖值随 payload 提交，模板的默认值不动）。
    wrapper.vm.setMacroValue('APP_HOME', '/opt/tomcat')
    await flushPromises()
    expect(wrapper.vm.missingMacros).toHaveLength(0)
    expect(wrapper.text()).not.toContain('以下模板宏当前没有有效值')
    const logRow = wrapper.findAll('.service-macro-table tbody tr').find((row) => row.text().includes('${LOG_DIR}'))
    const logInput = logRow.find('input')
    expect(logInput.element.value).toBe('/var/log/tomcat')
    await logInput.setValue('')
    await flushPromises()
    expect(logInput.element.value).toBe('')
    expect(wrapper.vm.form.macro_values.LOG_DIR).toBe('')
    expect(wrapper.vm.missingMacros.map((macro) => macro.name)).toEqual(['LOG_DIR'])
    await wrapper.vm.submit()
    expect(saveApplicationService).not.toHaveBeenCalled()
    await logInput.setValue('/srv/custom-logs')
    await flushPromises()
    expect(logInput.element.value).toBe('/srv/custom-logs')
    await logRow.find('button').trigger('click')
    await flushPromises()
    expect(logInput.element.value).toBe('/var/log/tomcat')
    expect(wrapper.vm.hasMacroOverride('LOG_DIR')).toBe(false)
    await logInput.setValue('')
    await logInput.setValue('/srv/custom-logs')
    await flushPromises()
    await wrapper.vm.submit()
    await flushPromises()
    expect(saveApplicationService).toHaveBeenCalled()
    const payload = saveApplicationService.mock.calls.at(-1)[0]
    expect(payload.macro_values.APP_HOME).toBe('/opt/tomcat')
    expect(payload.macro_values.LOG_DIR).toBe('/srv/custom-logs')
    wrapper.unmount()
  })

  // 2026-09-20：编辑弹窗不再编辑逐条日志配置（统一走日志中心「日志配置」），
  // 所以保存时**绝不能提交 log_settings**——那个字段是整表替换语义，提交空集合会把该服务
  // 已有的采集开关/档位/过滤覆盖值全部删掉。字段缺省（null）= 后端整块跳过、一行都不动。
  it('never submits log_settings so saving cannot wipe per-log overrides', async () => {
    const { getApplicationService, getApplicationVersionList, saveApplicationService, getApplicationDeploymentTemplateList } = await import('@/api/assets/application')
    getApplicationVersionList.mockResolvedValue({ data: { data: { results: [{ id: 51, application: 5, version: '1.0' }] } } })
    getApplicationDeploymentTemplateList.mockResolvedValue({ data: { data: { results: [{
      id: 62, application: 5, name: 'Tomcat Template', control_type: 'external_ha', enabled: true, macro_definitions: [],
    }] } } })
    getApplicationService.mockResolvedValue({ data: { data: {
      id: 20, name: 'tomcat-group', code: 'tomcat-group', application: 5, application_version: 51,
      deployment_template: 62, topology_type: 'cluster', cluster_profile: 4,
      access_address: '10.0.0.100', business_system: 3, environment: 31,
      log_retention_tier: 3,
      member_instances: [{ deployment: 13 }, { deployment: 14 }],
    } } })
    saveApplicationService.mockResolvedValue({ data: { data: { id: 20 } } })

    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    wrapper.vm.form.log_retention_tier = null
    await flushPromises()
    await wrapper.vm.submit()
    await flushPromises()
    expect(saveApplicationService).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('请选择默认保留档位')

    wrapper.vm.form.log_retention_tier = 3
    await flushPromises()
    await wrapper.vm.submit()
    await flushPromises()

    expect(saveApplicationService).toHaveBeenCalled()
    const payload = saveApplicationService.mock.calls.at(-1)[0]
    // 关键断言：字段根本不出现在提交体里（不是空数组）——空数组会被后端当成"全量为空"从而删掉覆盖值。
    expect('log_settings' in payload).toBe(false)
    // 服务级的两个日志默认值照旧提交（它们不是逐条覆盖值）。
    expect(payload.log_collection_enabled).toBeDefined()
    expect(payload.log_retention_tier).toBe(3)
    wrapper.unmount()
  })

  // 逐条配置的入口在日志中心：弹窗里要写明去哪儿改，并说清"这里保存不会改动它们"。
  it('points per-log configuration to the log center instead of editing it here', async () => {
    const wrapper = mount(ApplicationServiceDialog, {
      props: { open: false, serviceId: 20 },
      attachTo: document.body,
      global: { plugins: [Antd], stubs: { AModal: { template: '<div><slot /></div>' } } },
    })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(document.body.textContent).toContain('逐条日志配置')
    expect(document.body.textContent).toContain('日志中心')
    expect(document.body.textContent).toContain('不会改动')
    // 旧的「模板日志」表必须真的不在了（列头是它最显眼的标志）。
    expect(document.body.textContent).not.toContain('处理规则（模板）')
    expect(document.body.textContent).not.toContain('采集过滤（保留）')
    wrapper.unmount()
  })

})
