import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import dayjs from 'dayjs'
import LinuxAudit from './index.vue'
import HostAuditDialog from './HostAuditDialog.vue'
import store from '@/store'
import * as api from '@/api/linuxAudit'
import { getHostList } from '@/api/assets/host'
import { checkPermission } from '@/directives/permission/permission'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { Form, Menu, Modal } from 'ant-design-vue'

vi.mock('@/api/linuxAudit', () => ({
  listAuditRules: vi.fn(), getAuditRule: vi.fn(), createAuditRule: vi.fn(), updateAuditRule: vi.fn(),
  batchDeleteAuditRules: vi.fn(), applyAuditRule: vi.fn(), revokeAuditRule: vi.fn(), inspectAuditHost: vi.fn(),
  queryAuditEvents: vi.fn(), queryAuditArchiveEvents: vi.fn(), listAuditArchiveTiers: vi.fn(),
  auditResponseData: vi.fn(async (response) => response.data.data),
}))
vi.mock('@/api/assets/host', () => ({ getHostList: vi.fn() }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))
vi.mock('@/util/deleteConfirm', () => ({ openDeleteConfirm: vi.fn() }))
vi.mock('ant-design-vue', async () => ({
  Form: (await vi.importActual('ant-design-vue')).Form,
  Menu: (await vi.importActual('ant-design-vue')).Menu,
  message: { success: vi.fn() },
  Modal: { confirm: vi.fn() },
}))

const slot = { template: '<div><slot /></div>' }
const modal = { props: ['open', 'title'], template: '<div v-if="open" :data-title="title"><slot /></div>' }
const button = { props: ['htmlType'], template: '<button :type="htmlType || \'button\'"><slot /></button>' }
const input = {
  props: ['value', 'disabled'], emits: ['update:value'],
  template: '<input :value="value" :disabled="disabled" @input="$emit(\'update:value\', $event.target.value)" />',
}
const select = {
  props: ['value', 'options', 'disabled', 'mode'], emits: ['update:value', 'change'],
  template: `<select :value="value" :multiple="mode === 'multiple'" :disabled="disabled" @change="$emit('update:value', mode === 'multiple' ? Array.from($event.target.selectedOptions, o => +o.value) : options.find(o => String(o.value) === $event.target.value)?.value); $emit('change')">
    <option value=""></option><option v-for="o in options" :key="o.value" :value="o.value">{{o.label}}</option>
  </select>`,
}
const datePicker = { props: { value: Object, showTime: Boolean, showNow: Boolean }, emits: ['update:value'], template: '<div />' }
const table = {
  props: ['dataSource', 'columns', 'pagination'],
  emits: ['change'],
  template: `<div><div v-for="(row, index) in dataSource" :key="index">
    {{ row.name }} {{ row.ip }}
    <slot v-for="col in columns.filter(c => ['action','assigned_hosts'].includes(c.key))" :key="col.key" name="bodyCell" :column="col" :record="row" />
  </div></div>`,
}
const stubs = {
  'a-menu': Menu, 'a-menu-item': Menu.Item,
  'a-pagination': { emits: ['change'], template: '<div />' },
  'a-card': slot, 'a-space': slot, 'a-table': table, 'a-alert': true, 'a-modal': modal, 'a-form': Form,
  'a-form-item': slot, 'a-button': button, 'a-select': select, 'a-date-picker': datePicker, 'a-input': input, 'a-tag': slot, 'a-tooltip': slot,
  'a-spin': slot, 'a-descriptions': slot, 'a-descriptions-item': slot,
  'a-empty': { props: ['description'], template: '<p>{{ description }}</p>' }, FontAwesomeIcon: true,
}
const active = { id: 2, name: 'SSH', path: '/etc/ssh/sshd_config', key: 'current-key', permissions: 'wa', version: 2, archived: false }
active.assigned_hosts = [{ id: 7, name: 'node-07', ip: '10.0.0.7' }, { id: 8, name: 'node-08' }]
const archived = { ...active, id: 4, name: 'Archived SSH', key: 'archive-key', archived: true, assigned_hosts: [] }
const all = ['view', 'create', 'update', 'delete', 'deploy', 'events']
const grant = (actions = all, hosts = true) => checkPermission.mockImplementation((code) =>
  actions.some((action) => code === `security:linux-audit:${action}`) || (hosts && code === 'assets:hosts:view'))
const mountView = (component = LinuxAudit, props) => mount(component, { props, global: { stubs } })
const click = (wrapper, text) => wrapper.findAll('button').find((el) => el.text() === text).trigger('click')
const selectRule = async (wrapper, key) => {
  await wrapper.findAll('[role="menuitem"]').find(el => el.text().includes(key === archived.id ? archived.name : active.name) &&
    (key === archived.id || !el.text().includes(archived.name))).trigger('click')
  await flushPromises()
}
const initialUser = store.state.user

beforeEach(() => {
  vi.resetAllMocks()
  api.auditResponseData.mockImplementation(async (response) => response.data.data)
  grant()
  api.listAuditRules.mockResolvedValue({ results: [active, archived], count: 40 })
  api.getAuditRule.mockImplementation(async (id) => ({ ...(id === archived.id ? archived : active), tasks: [] }))
  getHostList.mockResolvedValue({ data: { data: { results: [
    { id: 7, instance_name: 'node-07', ip: '10.0.0.7' }, { id: 8, system: { hostname: 'node-08' } },
  ], totalPages: 1 } } })
})

afterEach(() => {
  store.state.user = initialUser
  vi.restoreAllMocks()
})

describe('Linux 审计规则', () => {
  it('主列表区分全部绑定主机与未绑定，部署完成后重新加载当前关系', async () => {
    const wrapper = mountView()
    await flushPromises()
    const pane = wrapper.find('.audit-host-pane')
    expect(wrapper.find('.audit-rule-pane').text()).not.toContain('node-07')
    expect(pane.text()).toContain('node-07')
    expect(pane.text()).toContain('10.0.0.7')
    expect(pane.text()).toContain('node-08')
    await selectRule(wrapper, archived.id)
    expect(pane.text()).toContain('绑定主机（0）')
    expect(pane.text()).not.toContain('node-07')
    await selectRule(wrapper, active.id)
    expect(api.getAuditRule).not.toHaveBeenCalled()
    await click(wrapper, '创建绑定')
    api.listAuditRules.mockResolvedValueOnce({ results: [{ ...active, assigned_hosts: [] }], count: 1 })
    wrapper.findComponent(HostAuditDialog).vm.$emit('deployment-finished')
    await flushPromises()
    expect(wrapper.findComponent(table).text()).not.toContain('node-07')
    expect(pane.text()).toContain('绑定主机（0）')
    wrapper.unmount()
  })

  it('点击保存先提示无效字段，填写后创建规则并关闭弹窗', async () => {
    api.createAuditRule.mockResolvedValue(active)
    const wrapper = mount(LinuxAudit, { attachTo: document.body, global: { stubs } })
    try {
      await flushPromises()
      await click(wrapper, '新增')
      await click(wrapper, '保存')
      expect(wrapper.find('a-alert-stub').attributes('message')).toContain('规则名称')
      expect(api.createAuditRule).not.toHaveBeenCalled()

      await wrapper.find('[aria-label="规则名称"]').setValue(active.name)
      await wrapper.find('[aria-label="文件路径"]').setValue(active.path)
      await click(wrapper, '保存')
      await flushPromises()

      expect(api.createAuditRule).toHaveBeenCalledTimes(1)
      expect(api.createAuditRule).toHaveBeenCalledWith({
        name: active.name, path: active.path, permissions: active.permissions,
      })
      expect(wrapper.find('[data-title="新增审计规则"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('无查看权限不加载；仅查看可读详情，但无任何修改或主机入口', async () => {
    grant(['update', 'delete', 'deploy', 'events'])
    const denied = mountView()
    await flushPromises()
    expect(api.listAuditRules).not.toHaveBeenCalled()
    denied.unmount()

    grant(['view'], false)
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[aria-label="编辑"]').exists()).toBe(false)
    expect(wrapper.find('[aria-label="删除"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('检查主机审计')
    expect(wrapper.text()).not.toContain('node-07')
    await click(wrapper, '查看')
    await flushPromises()
    expect(api.getAuditRule).toHaveBeenCalledWith(active.id)
    expect(wrapper.findAll('input').every((element) => element.element.disabled)).toBe(true)
    expect(wrapper.text()).not.toContain('保存')
    expect(wrapper.text()).not.toContain('执行记录')
    expect(getHostList).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('归档规则总是只读且带日志入口，编辑时拒绝不安全路径并只提交约定字段', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.findAll('[aria-label="编辑"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('创建绑定')
    expect(wrapper.findAll('[aria-label="删除"]')).toHaveLength(1)
    expect(wrapper.findAll('button').filter((el) => el.text() === '查看日志')).toHaveLength(2)
    await selectRule(wrapper, archived.id)
    await click(wrapper, '查看')
    await flushPromises()
    expect(wrapper.text()).toContain(archived.key)
    expect(wrapper.findAll('input').every((element) => element.element.disabled)).toBe(true)
    await click(wrapper, '关闭')

    await selectRule(wrapper, active.id)
    await wrapper.find('[aria-label="编辑"]').trigger('click')
    await flushPromises()
    const path = wrapper.findAll('input')[1]
    for (const invalid of ['etc/ssh', '/etc/../shadow', '/etc/my file', '/$(id)', '/etc//ssh']) {
      await path.setValue(invalid)
      await wrapper.find('form').trigger('submit')
    }
    expect(api.updateAuditRule).not.toHaveBeenCalled()
    await path.setValue('/etc/ssh/ssh_config')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.updateAuditRule).toHaveBeenCalledWith(active.id, {
      name: active.name, path: '/etc/ssh/ssh_config', permissions: active.permissions, version: active.version,
    })
    wrapper.unmount()
  })

  it('规则分页使用 page_size；共用删除确认展示目标，并由批删 API 提交', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(api.listAuditRules).toHaveBeenLastCalledWith({ page: 1, page_size: 10 })
    wrapper.findComponent(stubs['a-pagination']).vm.$emit('change', 2, 10)
    await flushPromises()
    expect(api.listAuditRules).toHaveBeenLastCalledWith({ page: 2, page_size: 10 })
    await wrapper.find('[aria-label="删除"]').trigger('click')
    expect(api.batchDeleteAuditRules).not.toHaveBeenCalled()
    const { items, onConfirm } = openDeleteConfirm.mock.calls[0][0]
    expect(items[0]).toContain(active.path)
    await onConfirm()
    expect(api.batchDeleteAuditRules).toHaveBeenCalledWith([active.id])
    wrapper.unmount()
  })

  it('只有日志查看权限时，可从绑定行查询该主机而不显示部署操作', async () => {
    grant(['view', 'events'])
    const wrapper = mountView()
    await flushPromises()
    const rows = wrapper.findComponent(table)
    expect(rows.text()).not.toContain('重新下发')
    expect(rows.text()).not.toContain('解除绑定')
    await rows.findAll('button').filter(el => el.text() === '查看日志')[1].trigger('click')
    await flushPromises()
    const dialog = wrapper.findComponent(HostAuditDialog)
    expect(dialog.text()).toContain('node-08')
    expect(dialog.find('[aria-label="主机"]').exists()).toBe(false)
    expect(getHostList).not.toHaveBeenCalled()
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(api.queryAuditEvents).toHaveBeenCalledWith(8, expect.objectContaining({ key: active.key }))
    wrapper.unmount()
  })

  it('从执行记录直接加载对应主机和旧版本审计键的日志', async () => {
    api.getAuditRule.mockResolvedValue({ ...archived, tasks: [
      { host_id: 8, key: 'previous-key', status: 'applied', started_at: '2026-12-01T04:00:00Z' },
    ] })
    api.queryAuditEvents.mockResolvedValue({ output: '' })
    const wrapper = mountView()
    await flushPromises()
    await selectRule(wrapper, archived.id)
    await click(wrapper, '查看')
    await flushPromises()
    await click(wrapper.find('[data-title="查看审计规则"]'), '查看日志')
    await flushPromises()
    const dialog = wrapper.findComponent(HostAuditDialog)
    expect(dialog.text()).toContain('#8')
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(api.queryAuditEvents).toHaveBeenCalledWith(8, expect.objectContaining({ key: 'previous-key' }))
    wrapper.unmount()
  })
})

describe('规则归档配置', () => {
  it('编辑规则时可以清空保留档位，主机行不再提供归档设置', async () => {
    grant(['view', 'update', 'archive'])
    api.getAuditRule.mockResolvedValue({ ...active, archive_tier: '7d', tasks: [] })
    api.listAuditArchiveTiers.mockResolvedValue([{ code: '7d', label: '7d · 保留 7 天' }])
    api.updateAuditRule.mockResolvedValue({ ...active, archive_tier: '' })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('.audit-host-pane').text()).not.toContain('归档配置')
    await wrapper.find('[aria-label="编辑"]').trigger('click')
    await flushPromises()
    const tier = wrapper.find('[aria-label="归档保留档位"]')
    expect(tier.element.value).toBe('7d')
    await tier.setValue('')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.updateAuditRule).toHaveBeenCalledWith(active.id, expect.objectContaining({ archive_tier: '', version: active.version }))
    expect(getHostList).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('新增规则时可以选择保留档位，不需要选择主机', async () => {
    grant(['view', 'create', 'archive'])
    api.listAuditArchiveTiers.mockResolvedValue([{ code: '7d', label: '7d · 保留 7 天' }])
    api.createAuditRule.mockResolvedValue({ ...active, archive_tier: '7d' })
    const wrapper = mountView()
    await flushPromises()
    await click(wrapper, '新增')
    await flushPromises()
    await wrapper.find('[aria-label="规则名称"]').setValue(active.name)
    await wrapper.find('[aria-label="文件路径"]').setValue(active.path)
    await wrapper.find('[aria-label="归档保留档位"]').setValue('7d')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.createAuditRule).toHaveBeenCalledWith(expect.objectContaining({ archive_tier: '7d' }))
    expect(getHostList).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('只有编辑权限时可查看已配置档位，但不发档位查询或更新', async () => {
    grant(['view', 'update'])
    api.getAuditRule.mockResolvedValue({ ...active, archive_tier: '7d', tasks: [] })
    api.updateAuditRule.mockResolvedValue(active)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[aria-label="编辑"]').trigger('click')
    await flushPromises()
    const tier = wrapper.find('[aria-label="归档保留档位"]')
    expect(tier.element.value).toBe('7d')
    expect(tier.element.disabled).toBe(true)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.listAuditArchiveTiers).not.toHaveBeenCalled()
    expect(api.updateAuditRule.mock.lastCall[1]).not.toHaveProperty('archive_tier')
    wrapper.unmount()
  })
})

describe('主机审计', () => {
  it('归档查询复用当前主机和审计键，不重新选择主机', async () => {
    api.queryAuditEvents.mockResolvedValue({ output: '本机记录' })
    api.queryAuditArchiveEvents.mockResolvedValue({ output: '归档记录' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: active, targetHost: { id: 8 } })
    await flushPromises()
    await wrapper.find('[aria-label="来源"]').setValue('archive')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditArchiveEvents).toHaveBeenCalledWith(8, expect.objectContaining({ key: active.key }))
    expect(wrapper.find('pre').text()).toBe('归档记录')
    wrapper.unmount()
  })

  it.each([
    ['inspect', [], true],
    ['events', ['view'], true],
    ['events', ['view', 'events'], false],
    ['deploy', ['view'], true],
    ['deploy', ['view', 'deploy'], false],
  ])('缺少必要权限的 %s 不获取主机选项', async (mode, actions, hosts) => {
    grant(actions, hosts)
    const wrapper = mountView(HostAuditDialog, { mode, rule: active, targetHost: { id: 7 } })
    await flushPromises()
    expect(getHostList).not.toHaveBeenCalled()
    expect(api.queryAuditEvents).not.toHaveBeenCalled()
    expect(wrapper.find('form').exists()).toBe(false)
    wrapper.unmount()
  })

  it('打开后加载最近15分钟，支持调整范围并区分原文、无匹配和失败', async () => {
    let resolveOld
    api.queryAuditEvents.mockReturnValueOnce(new Promise((resolve) => { resolveOld = resolve }))
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: archived, targetHost: { id: 7 } })
    await flushPromises()
    const [target, params] = api.queryAuditEvents.mock.calls[0]
    expect(target).toBe(7)
    expect(params.key).toBe(archived.key)
    expect(new Date(params.to) - new Date(params.from)).toBe(15 * 60_000)
    await wrapper.find('[aria-label="时间范围"]').setValue('1440')
    resolveOld({ output: 'old request' })
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)

    const raw = '\nnode=host <b>literal</b>\n'
    api.queryAuditEvents.mockResolvedValueOnce({ output: raw })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('pre').element.textContent).toBe(raw)
    expect(wrapper.find('b').exists()).toBe(false)
    api.queryAuditEvents.mockRejectedValueOnce(new Error('主机不可达'))
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)
    expect(wrapper.find('a-alert-stub').attributes('message')).toBe('查询审计日志失败')
    expect(wrapper.text()).not.toContain('没有匹配的审计日志')
    api.queryAuditEvents.mockResolvedValueOnce({ output: '' })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('a-alert-stub').exists()).toBe(false)
    expect(wrapper.text()).toContain('没有匹配的审计日志')
    wrapper.unmount()
  })

  it('以用户时区解释历史截止时间，清空后使用提交时的当前时间，并丢弃旧请求', async () => {
    store.state.user = { timezone: 'America/New_York' }
    const now = Date.parse('2026-12-02T07:00:00Z')
    vi.spyOn(Date, 'now').mockReturnValue(now)
    let resolveOld
    api.queryAuditEvents.mockResolvedValueOnce({ output: '' })
    api.queryAuditEvents.mockReturnValueOnce(new Promise((resolve) => { resolveOld = resolve }))
    api.queryAuditEvents.mockResolvedValueOnce({ output: 'current' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: archived, targetHost: { id: 7 } })
    await flushPromises()
    const picker = wrapper.findComponent(datePicker)
    expect(picker.props('showTime')).toBe(true)
    expect(wrapper.text()).toContain('America/New_York')
    await wrapper.find('[aria-label="时间范围"]').setValue('1440')
    picker.vm.$emit('update:value', dayjs('2026-03-08T03:15:12'))
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditEvents).toHaveBeenLastCalledWith(7, {
      key: archived.key, from: '2026-03-07T07:15:12.000Z', to: '2026-03-08T07:15:12.000Z',
    })

    picker.vm.$emit('update:value', null)
    resolveOld({ output: 'stale' })
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(2)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenLastCalledWith(7, {
      key: archived.key, from: '2026-12-01T07:00:00.000Z', to: '2026-12-02T07:00:00.000Z',
    })
    expect(wrapper.find('pre').text()).toBe('current')
    expect(wrapper.text()).toContain('2026-12-02 02:00:00')
    wrapper.unmount()
  })

  it('拒绝用户时区中因夏令时跳过的截止时间', async () => {
    store.state.user = { timezone: 'America/New_York' }
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: archived, targetHost: { id: 7 } })
    await flushPromises()
    wrapper.findComponent(datePicker).vm.$emit('update:value', dayjs.utc('2026-03-08T02:15:12'))
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(wrapper.find('a-alert-stub').attributes('description')).toContain('在所选时区不存在')
    wrapper.unmount()
  })

  it.each([
    ['applied', '已应用（持久化）'],
    ['applied_runtime', '重启或审计规则重载后需重新下发'],
  ])('检查显示主机锁定状态；多选绑定逐台显示 %s 和失败原因', async (status, notice) => {
    api.inspectAuditHost.mockResolvedValue({ enabled: 2, rules: ['-w /etc/ssh/sshd_config -p wa'] })
    api.applyAuditRule.mockRejectedValueOnce(new Error('主机不可达')).mockResolvedValueOnce({ status })
    const inspector = mountView(HostAuditDialog, { mode: 'inspect' })
    await flushPromises()
    await inspector.find('select').setValue('7')
    await inspector.find('form').trigger('submit')
    await flushPromises()
    expect(api.inspectAuditHost).toHaveBeenCalledWith(7)
    expect(inspector.text()).toContain('已启用（锁定）')
    expect(inspector.find('pre').text()).toContain('/etc/ssh/sshd_config')
    inspector.unmount()

    const deployer = mountView(HostAuditDialog, { mode: 'deploy', rule: { ...active, assigned_hosts: [] } })
    await flushPromises()
    await deployer.find('select').setValue(['7', '8'])
    await click(deployer, '确认绑定')
    expect(api.applyAuditRule).not.toHaveBeenCalled()
    expect(Modal.confirm.mock.lastCall[0].content).toContain('node-07')
    await Modal.confirm.mock.lastCall[0].onOk()
    expect(api.applyAuditRule).toHaveBeenCalledWith(active.id, 7, active.version)
    expect(api.applyAuditRule).toHaveBeenCalledWith(active.id, 8, active.version)
    expect(deployer.find('a-alert-stub').attributes('message')).toContain('node-07')
    expect(deployer.find('a-alert-stub').attributes('message')).toContain('主机不可达')
    expect(deployer.findAll('a-alert-stub')[1].attributes('message')).toContain(notice)
    expect(deployer.text()).toContain('完成')
    deployer.unmount()
  })

  it('已绑定主机不再可选，从对应行解除绑定不需要选择主机', async () => {
    api.revokeAuditRule.mockResolvedValue({ status: 'revoked' })
    const wrapper = mountView()
    await flushPromises()
    await click(wrapper, '创建绑定')
    await flushPromises()
    const dialog = wrapper.findComponent(HostAuditDialog)
    expect(dialog.find('select').text()).not.toContain('node-07')
    dialog.vm.$emit('close')
    await flushPromises()
    await click(wrapper, '解除绑定')
    expect(api.revokeAuditRule).not.toHaveBeenCalled()
    expect(Modal.confirm.mock.lastCall[0].content).toContain('node-07')
    await Modal.confirm.mock.lastCall[0].onOk()
    expect(api.revokeAuditRule).toHaveBeenCalledWith(active.id, 7, active.version)
    wrapper.unmount()
  })
})
