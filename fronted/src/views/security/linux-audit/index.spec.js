import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import dayjs from 'dayjs'
import LinuxAudit from './index.vue'
import HostAuditEvents from './events.vue'
import HostAuditArchive from './archive.vue'
import HostAuditDialog from './HostAuditDialog.vue'
import store from '@/store'
import * as api from '@/api/linuxAudit'
import { getHostById, getHostList } from '@/api/assets/host'
import { checkPermission } from '@/directives/permission/permission'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { Form, Menu, Modal, Select, Table, message } from 'ant-design-vue'
import { RouterLink, useRouter } from 'vue-router'

vi.mock('@/api/linuxAudit', () => ({
  listAuditRules: vi.fn(), getAuditRule: vi.fn(), createAuditRule: vi.fn(), updateAuditArchiveTier: vi.fn(),
  batchDeleteAuditRules: vi.fn(), applyAuditRule: vi.fn(), revokeAuditRule: vi.fn(), inspectAuditHost: vi.fn(),
  queryAuditEvents: vi.fn(), queryAuditArchiveEvents: vi.fn(), listAuditArchiveTiers: vi.fn(),
  syncAuditArchive: vi.fn(),
  auditResponseData: vi.fn(async (response) => (await response).data.data),
}))
vi.mock('@/api/assets/host', () => ({ getHostList: vi.fn(), getHostById: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: vi.fn(), RouterLink: { props: ['to'], template: '<a><slot /></a>' } }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))
vi.mock('@/util/deleteConfirm', () => ({ openDeleteConfirm: vi.fn() }))
vi.mock('ant-design-vue', async () => ({
  Form: (await vi.importActual('ant-design-vue')).Form,
  Menu: (await vi.importActual('ant-design-vue')).Menu,
  Select: (await vi.importActual('ant-design-vue')).Select,
  Table: (await vi.importActual('ant-design-vue')).Table,
  message: { success: vi.fn(), info: vi.fn(), error: vi.fn() },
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
  template: `<select :value="value" :multiple="mode === 'multiple'" :disabled="disabled" @change="$emit('update:value', mode === 'multiple' ? Array.from($event.target.selectedOptions, o => options.find(option => String(option.value) === o.value)?.value) : options.find(o => String(o.value) === $event.target.value)?.value); $emit('change')">
    <option value=""></option><option v-for="o in options" :key="o.value" :value="o.value">{{o.label}}</option>
  </select>`,
}
const rangePicker = { props: { value: Array, showTime: Object, presets: Array }, emits: ['update:value', 'openChange'], template: '<div />' }
const table = {
  props: ['dataSource', 'columns', 'pagination', 'rowKey', 'rowSelection'],
  emits: ['change'],
  template: `<div><div v-for="(row, index) in dataSource" :key="index">
    {{ row.name }} {{ row.ip }}
    <slot v-for="col in columns.filter(c => ['action','assigned_hosts','archive_sync_status','task_error'].includes(c.key))" :key="col.key" name="bodyCell" :column="col" :record="row" />
  </div></div>`,
}
const stubs = {
  'a-menu': Menu, 'a-menu-item': Menu.Item,
  'a-pagination': { emits: ['change'], template: '<div />' },
  'a-card': slot, 'a-space': slot, 'a-table': table, 'a-alert': true, 'a-modal': modal, 'a-form': Form,
  'a-form-item': slot, 'a-button': button, 'a-select': select, 'a-range-picker': rangePicker, 'a-input': input, 'a-tag': slot, 'a-tooltip': slot,
  'a-spin': slot, 'a-descriptions': slot, 'a-descriptions-item': slot,
  'a-empty': { props: ['description'], template: '<p>{{ description }}</p>' }, FontAwesomeIcon: true,
}
const active = { id: 2, name: 'SSH', path: '/etc/ssh/sshd_config', key: 'current-key', permissions: 'wa', version: 2, archived: false,
  rule_type: 'file', rule_config: {} }
active.assigned_hosts = [{ id: 7, name: 'node-07', ip: '10.0.0.7' }, { id: 8, name: 'node-08' }]
const archived = { ...active, id: 4, name: 'Archived SSH', key: 'archive-key', archived: true, assigned_hosts: [] }
const historicalKey = 'dj0123456789abcdef01234567'
const push = vi.fn()
const all = ['view', 'create', 'update', 'delete', 'deploy', 'events']
const grant = (actions = all, hosts = true) => checkPermission.mockImplementation((code) =>
  actions.some((action) => code === `security:linux-audit:${action}`) || (hosts && code === 'assets:hosts:view'))
const mountView = (component = LinuxAudit, props) => mount(component, { props, global: { stubs } })
const click = (wrapper, text) => wrapper.findAll('button').find((el) => el.text() === text).trigger('click')
const hostTable = (dialog) => dialog.find('[aria-label="候选主机"]').findComponent(table)
async function selectHosts(dialog, keys) {
  hostTable(dialog).props('rowSelection').onChange(keys)
  await dialog.vm.$nextTick()
}
const selectRule = async (wrapper, key) => {
  await wrapper.findAll('[role="menuitem"]').find(el => el.text().includes(key === archived.id ? archived.name : active.name) &&
    (key === archived.id || !el.text().includes(archived.name))).trigger('click')
  await flushPromises()
}
const initialUser = store.state.user

beforeEach(() => {
  vi.resetAllMocks()
  useRouter.mockReturnValue({ push })
  api.auditResponseData.mockImplementation(async (response) => (await response).data.data)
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
  it('已绑定主机实际分页，跨页勾选后批量确认包含两页选中的主机', async () => {
    const assigned = Array.from({ length: 28 }, (_, index) => ({ id: index + 1, name: `host-${index + 1}` }))
    api.listAuditRules.mockResolvedValue({ results: [{ ...active, assigned_hosts: assigned }, { ...archived, assigned_hosts: assigned }], count: 2 })
    const computedStyle = window.getComputedStyle.bind(window)
    vi.spyOn(window, 'getComputedStyle').mockImplementation((element) => computedStyle(element))
    const wrapper = mount(LinuxAudit, { global: { stubs: { ...stubs, 'a-select': Select, 'a-table': Table, 'a-pagination': false } } })
    try {
      await flushPromises()
      const pane = wrapper.get('.audit-host-pane')
      const rows = () => pane.findAll('tbody tr[data-row-key]')
      expect(rows()).toHaveLength(10)
      expect(rows()[0].text()).toContain('host-1')
      expect(pane.text()).toContain('共 28 条记录')
      await rows()[0].get('input[type="checkbox"]').setValue(true)
      await pane.get('.ant-pagination-item-2').trigger('click')
      expect(rows()[0].text()).toContain('host-11')
      await rows()[0].get('input[type="checkbox"]').setValue(true)
      await click(wrapper, '批量解除绑定')
      const targets = Modal.confirm.mock.lastCall[0].content.children.find(node => node.type === 'ul')
      expect(targets.children.map(node => node.children)).toEqual(['host-1', 'host-11'])
      expect(api.revokeAuditRule).not.toHaveBeenCalled()
      await selectRule(wrapper, archived.id)
      expect(rows()[0].text()).toContain('host-1')
    } finally {
      wrapper.unmount()
    }
  })

  it('历史规则通过同一个删除入口清理，且只提交选中的规则', async () => {
    grant(['view', 'delete', 'archive'])
    api.batchDeleteAuditRules.mockRejectedValueOnce(new Error('归档存储不可用'))
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.text()).not.toContain('永久删除已删除规则')
    await selectRule(wrapper, archived.id)
    await wrapper.find('[aria-label="删除"]').trigger('click')
    const { items, onConfirm } = openDeleteConfirm.mock.calls[0][0]
    expect(items).toEqual(['#4 Archived SSH（/etc/ssh/sshd_config）'])
    expect(api.batchDeleteAuditRules).not.toHaveBeenCalled()
    await expect(onConfirm()).rejects.toThrow('归档存储不可用')
    expect(api.batchDeleteAuditRules.mock.calls).toEqual([[[archived.id]]])
    expect(message.error).toHaveBeenCalledWith('归档存储不可用')
    expect(message.success).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([[['view', 'delete'], true], [['view', 'archive'], true], [['view', 'delete', 'archive'], false]])(
    '缺少永久删除所需任一权限时不显示删除按钮：%j / %s', async (actions, hosts) => {
      grant(actions, hosts)
      const wrapper = mountView()
      await flushPromises()
      expect(wrapper.find('[aria-label="删除"]').exists()).toBe(false)
      wrapper.unmount()
    },
  )

  it('按所选规则同步归档，分别显示主机回执与离线状态', async () => {
    grant(['view', 'archive'])
    api.syncAuditArchive.mockResolvedValue({ results: [
      { host_id: 7, name: 'node-07', status: 'configured', detail: 'Agent 已确认应用归档配置' },
      { host_id: 8, name: 'node-08', status: 'offline', detail: '当前 API 未连接到该主机的 Agent' },
    ] })
    const wrapper = mountView()
    await flushPromises()
    const pane = wrapper.find('.audit-host-pane')
    expect(pane.text()).toContain('未同步')
    api.listAuditRules.mockResolvedValue({ results: [{ ...active, assigned_hosts: [
      { ...active.assigned_hosts[0], archive_sync_status: 'configured' },
      { ...active.assigned_hosts[1], archive_sync_status: 'offline' },
    ] }, archived], count: 40 })
    await click(wrapper, '同步归档配置')
    await flushPromises()
    expect(api.syncAuditArchive).toHaveBeenCalledWith(active.id)
    expect(api.applyAuditRule).not.toHaveBeenCalled()
    const result = wrapper.find('[data-title="同步归档配置 · SSH"]')
    expect(result.text()).toMatch(/node-07：\s*已配置/)
    expect(result.text()).toMatch(/node-08：\s*Agent 离线/)
    for (const action of ['已配置', 'Agent 离线']) expect(pane.text()).toContain(action)
    await click(wrapper, '刷新')
    await flushPromises()
    expect(pane.text()).toMatch(/node-07[^]*已配置[^]*node-08[^]*Agent 离线/)
    wrapper.unmount()
  })

  it('主列表区分全部绑定主机与未绑定，部署完成后重新加载当前关系', async () => {
    const wrapper = mountView()
    await flushPromises()
    const pane = wrapper.find('.audit-host-pane')
    expect(pane.find('.audit-rule-overview').text()).not.toMatch(/使用中|未归档|已删除/)
    expect(wrapper.find('.audit-rule-pane').text()).not.toContain('node-07')
    expect(pane.text()).toContain('node-07')
    expect(pane.text()).toContain('10.0.0.7')
    expect(pane.text()).toContain('node-08')
    await selectRule(wrapper, archived.id)
    expect(pane.text()).toContain('已删除（保留历史）')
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
        name: active.name, rule_type: 'file', path: active.path, permissions: active.permissions,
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
    expect(wrapper.text()).not.toContain('同步归档配置')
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

  it('当前和历史规则均使用只读表单，仍保留绑定与日志入口', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[aria-label="编辑"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('创建绑定')
    expect(wrapper.find('[aria-label="删除"]').exists()).toBe(false)
    expect(wrapper.findAll('button').filter((el) => el.text() === '查看日志')).toHaveLength(2)
    await selectRule(wrapper, archived.id)
    await click(wrapper, '查看')
    await flushPromises()
    expect(wrapper.text()).toContain(archived.key)
    expect(wrapper.findAll('input').every((element) => element.element.disabled)).toBe(true)
    await click(wrapper, '关闭')

    await selectRule(wrapper, active.id)
    await click(wrapper, '查看')
    await flushPromises()
    expect(wrapper.find('[aria-label="文件路径"]').element).toMatchObject({ value: active.path, disabled: true })
    expect(wrapper.text()).not.toContain('保存')
    await wrapper.find('form').trigger('submit')
    expect(api.createAuditRule).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([
    ['directory', '', { path: '/srv/app', permissions: 'x' }],
    ['command', '', { preset: 'privileged_exec' }],
    ['command', 'user_exec', { preset: 'user_exec' }],
    ['command', 'no_login_exec', { preset: 'no_login_exec' }],
    ['permission', 'account_config', { preset: 'account_config', targets: ['/etc/passwd', '/etc/sudoers.d'] }],
    ['permission', 'file_ownership', { preset: 'file_ownership', path: '/srv/app', changes: 'owner' }],
    ['permission', 'file_ownership', { preset: 'file_ownership', path: '/tmp/a.txt', changes: 'mode', target_type: 'file' }],
  ])('新增 %s %s 只提交该类型的规则配置', async (type, preset, config) => {
    api.createAuditRule.mockResolvedValue({})
    const wrapper = mountView()
    await flushPromises()
    await click(wrapper, '新增')
    await wrapper.find('[aria-label="规则名称"]').setValue('审计测试')
    await wrapper.find('[aria-label="文件路径"]').setValue('/not-used')
    await wrapper.find('[aria-label="规则类型"]').setValue(type)
    if (preset) await wrapper.find(`[aria-label="${type === 'command' ? '命令' : '权限'}审计预设"]`).setValue(preset)
    if (config.target_type) await wrapper.find('[aria-label="目标类型"]').setValue(config.target_type)
    if (config.path) await wrapper.find(`[aria-label="${config.target_type === 'file' ? '文件' : '目录'}路径"]`).setValue(config.path)
    else expect(wrapper.find('[aria-label="文件路径"]').exists()).toBe(false)
    if (config.permissions) await wrapper.find('[aria-label="目录审计权限"]').setValue(config.permissions)
    if (config.targets) {
      await wrapper.find('form').trigger('submit')
      expect(api.createAuditRule).not.toHaveBeenCalled()
      await wrapper.find('[aria-label="审计目标"]').setValue(config.targets)
    }
    if (config.changes) await wrapper.find('[aria-label="审计变更"]').setValue(config.changes)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.createAuditRule).toHaveBeenCalledTimes(1)
    expect(api.createAuditRule).toHaveBeenCalledWith({ name: '审计测试', rule_type: type, rule_config: config })
    wrapper.unmount()
  })

  it('复制目录规则沿用审计条件，但不复用原名称、归档档位、绑定或版本', async () => {
    const directory = { ...active, archive_tier: '7d', rule_type: 'directory', path: '', permissions: '',
      rule_config: { path: '/srv/app', permissions: 'a' }, tasks: [] }
    api.getAuditRule.mockResolvedValue(directory)
    grant(['view', 'update'])
    const readOnly = mountView()
    await flushPromises()
    await click(readOnly, '查看')
    await flushPromises()
    expect(readOnly.find('[aria-label="目录路径"]').element).toMatchObject({ value: '/srv/app', disabled: true })
    expect(readOnly.text()).not.toContain('复制为新规则')
    readOnly.unmount()

    grant(['view', 'create', 'archive'])
    api.createAuditRule.mockResolvedValue({})
    api.listAuditArchiveTiers.mockResolvedValue([{ code: '7d', label: '7d' }])
    const editor = mountView()
    await flushPromises()
    await click(editor, '查看')
    await flushPromises()
    await click(editor, '复制为新规则')
    await flushPromises()
    expect(editor.find('[aria-label="规则类型"]').element).toMatchObject({ value: 'directory', disabled: false })
    expect(editor.find('[aria-label="目录路径"]').element.value).toBe('/srv/app')
    expect(editor.find('[aria-label="规则名称"]').element.value).toBe('')
    expect(editor.find('[aria-label="归档保留档位"]').element.value).toBe('')
    await editor.find('[aria-label="规则名称"]').setValue('新目录规则')
    await editor.find('[aria-label="目录路径"]').setValue('/srv/new')
    await editor.find('form').trigger('submit')
    await flushPromises()
    expect(api.createAuditRule).toHaveBeenCalledWith({
      name: '新目录规则', rule_type: 'directory', rule_config: { path: '/srv/new', permissions: 'a' },
    })
    expect(api.applyAuditRule).not.toHaveBeenCalled()
    editor.unmount()
  })

  it('自定义 syscall 拒绝 all，提交多个调用并保留 UID 0、失败和负返回码', async () => {
    api.createAuditRule.mockResolvedValue({})
    const wrapper = mountView()
    await flushPromises()
    await click(wrapper, '新增')
    await wrapper.find('[aria-label="规则名称"]').setValue('打开失败')
    await wrapper.find('[aria-label="规则类型"]').setValue('syscall')
    await wrapper.find('[aria-label="系统调用"]').setValue('all')
    await wrapper.find('form').trigger('submit')
    expect(api.createAuditRule).not.toHaveBeenCalled()
    await wrapper.find('[aria-label="目标架构"]').setValue('aarch64')
    await wrapper.find('[aria-label="系统调用"]').setValue('openat, openat2')
    await wrapper.find('[aria-label="登录 UID"]').setValue('0')
    await wrapper.find('[aria-label="可执行文件"]').setValue('/usr/bin/cat')
    await wrapper.find('[aria-label="调用结果"]').setValue('no')
    await wrapper.find('[aria-label="内核返回码"]').setValue('-13')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.createAuditRule).toHaveBeenCalledWith({ name: '打开失败', rule_type: 'syscall', rule_config: {
      architecture: 'aarch64', syscalls: ['openat', 'openat2'], auid: 0, exe: '/usr/bin/cat', success: false, exit: -13,
    } })
    wrapper.unmount()
  })

  it('规则分页使用 page_size；共用删除确认展示目标，并由批删 API 提交', async () => {
    grant([...all, 'archive'])
    api.batchDeleteAuditRules.mockResolvedValue({ count: 1, results: [{ id: active.id, ok: true }] })
    const wrapper = mountView()
    await flushPromises()
    const actions = wrapper.find('.audit-rule-overview .audit-rule-actions').findAll('button')
    expect(actions.map(button => button.attributes('aria-label') || button.text()).slice(-3))
      .toEqual(['归档设置', '同步归档配置', '删除'])
    expect(api.listAuditRules).toHaveBeenLastCalledWith({ page: 1, page_size: 10 })
    wrapper.findComponent(stubs['a-pagination']).vm.$emit('change', 2, 10)
    await flushPromises()
    expect(api.listAuditRules).toHaveBeenLastCalledWith({ page: 2, page_size: 10 })
    await wrapper.find('[aria-label="删除"]').trigger('click')
    expect(api.batchDeleteAuditRules).not.toHaveBeenCalled()
    const { items, summary, onConfirm } = openDeleteConfirm.mock.calls[0][0]
    expect(items[0]).toContain(active.path)
    expect(summary).toContain('不可恢复')
    api.listAuditRules.mockResolvedValueOnce({ results: [], count: 10 })
      .mockResolvedValueOnce({ results: [archived], count: 10 })
    await onConfirm()
    expect(api.batchDeleteAuditRules).toHaveBeenCalledWith([active.id])
    expect(message.success).toHaveBeenCalledWith('规则已永久删除')
    expect(api.listAuditRules).toHaveBeenLastCalledWith({ page: 1, page_size: 10 })
    wrapper.unmount()
  })

  it('只有日志查看权限时，可从绑定行跳到独立日志路由，不能部署', async () => {
    grant(['view', 'events'])
    const wrapper = mountView()
    await flushPromises()
    const rows = wrapper.findComponent(table)
    expect(wrapper.text()).toContain('全部主机日志')
    expect(rows.text()).not.toContain('重新下发')
    expect(rows.text()).not.toContain('解除绑定')
    expect(wrapper.findComponent(table).props('rowSelection')).toBeUndefined()
    await rows.findAll('button').filter(el => el.text() === '查看日志')[1].trigger('click')
    await flushPromises()
    expect(push).toHaveBeenCalledWith({ name: '规则全部主机日志', params: { ruleId: active.id }, query: { host_id: '8' } })
    expect(wrapper.findComponent(HostAuditDialog).exists()).toBe(false)
    expect(api.queryAuditEvents).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('全部主机本机日志保留可读结果，标出离线和截断的主机', async () => {
    api.getAuditRule.mockResolvedValue({ ...active, assigned_hosts: [
      { id: 7, name: 'node-07' }, { id: 8, name: 'node-08' }, { id: 9, name: 'node-09' },
    ] })
    api.queryAuditEvents.mockImplementation(async (id) => {
      if (id === 8) throw new Error('Agent 离线')
      return { events: [{ id: 'same', time: `2026-12-01T04:0${id}:00Z` }], output: '', truncated: id === 7 }
    })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', allHosts: true, rule: { ...active, archive_tier: '' } })
    try {
      expect(api.queryAuditEvents).not.toHaveBeenCalled()
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(api.getAuditRule).toHaveBeenCalledWith(active.id, { include: 'assigned_hosts' }, expect.any(AbortSignal))
      expect(api.queryAuditEvents.mock.calls.map(([id]) => id)).toEqual([7, 8, 9])
      expect(wrapper.findComponent(table).props('dataSource').map(event => event.host_id)).toEqual([9, 7])
      expect(wrapper.findAll('a-alert-stub').some(alert => alert.attributes('description')?.includes('node-08：Agent 离线'))).toBe(true)
      expect(wrapper.findAll('a-alert-stub').some(alert => alert.attributes('description')?.includes('主机：node-07'))).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('同一规则日志页可限制到单台主机，清空后重新查全部绑定', async () => {
    api.getAuditRule.mockResolvedValue(active)
    api.queryAuditEvents.mockResolvedValue({ events: [], output: '' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', allHosts: true, rule: { ...active, archive_tier: '' }, selectedRuleHost: 8 })
    try {
      await flushPromises()
      expect(api.queryAuditEvents.mock.calls.map(([id]) => id)).toEqual([8])
      expect(wrapper.find('select').attributes('placeholder')).toBe('全部主机')
      await wrapper.find('select').setValue('')
      expect(wrapper.emitted('change-rule-host')).toEqual([[undefined]])
      await wrapper.setProps({ selectedRuleHost: undefined })
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(api.queryAuditEvents.mock.calls.map(([id]) => id)).toEqual([8, 7, 8])
    } finally {
      wrapper.unmount()
    }
  })

  it('全部主机归档按全局时间分页，不遗漏跨主机的同编号事件', async () => {
    api.getAuditRule.mockResolvedValue({ ...active, assigned_hosts: [{ id: 7, name: 'A' }, { id: 8, name: 'B' }] })
    const event = (sec) => ({ id: `${sec}`, time: new Date(Date.UTC(2026, 11, 1, 0, 0, sec)).toISOString() })
    api.queryAuditArchiveEvents.mockImplementation(async (host, params) => {
      if (host === 8) return { events: [event(55), event(1)], next_cursor: '' }
      if (params.cursor) return { events: [event(7), event(6)], next_cursor: '' }
      return { events: Array.from({ length: 50 }, (_, index) => event(57 - index)), next_cursor: 'older-a' }
    })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', allHosts: true, rule: { ...active, archive_tier: 'hot' } })
    const rows = () => wrapper.findComponent(table).props('dataSource')
    try {
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(rows()).toHaveLength(50)
      expect(rows().filter(e => e.id === '55').map(e => e.host_id)).toEqual([7, 8])
      await click(wrapper, '下一页')
      await flushPromises()
      expect(rows().map(e => [e.host_id, e.id])).toEqual([[7, '8'], [7, '7'], [7, '6'], [8, '1']])
      expect(api.queryAuditArchiveEvents.mock.calls.map(([host, params]) => [host, params.cursor])).toEqual([
        [7, undefined], [8, undefined], [7, 'older-a'],
      ])
      expect(api.getAuditRule).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('执行记录展示完整的主机操作错误，不提供审计事件链接', async () => {
    const error = 'Agent 未确认本地审计归档已清理，请检查 Agent 版本后重试'
    api.getAuditRule.mockResolvedValue({ ...archived, tasks: [
      { host_id: 8, key: historicalKey, action: 'revoke', status: 'unknown', error, started_at: '2026-12-01T04:00:00Z' },
    ] })
    const wrapper = mountView()
    await flushPromises()
    await selectRule(wrapper, archived.id)
    await click(wrapper, '查看')
    await flushPromises()
    const detail = wrapper.find('[data-title="查看审计规则"]')
    expect(detail.text()).toContain(error)
    expect(detail.text()).not.toContain('查看日志')
    expect(push).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('独立日志页直接访问时加载主机和历史规则，不依赖列表内存状态', async () => {
    grant(['view', 'events'])
    api.getAuditRule.mockResolvedValue({ ...archived, tasks: [], version_keys: [historicalKey] })
    getHostById.mockResolvedValue({ data: { data: { id: 8, instance_name: 'node-08', ip: '10.0.0.8' } } })
    api.queryAuditEvents.mockResolvedValue({ output: '', events: [] })
    const wrapper = mountView(HostAuditEvents, { ruleId: '4', hostId: '8', auditKey: historicalKey })
    await flushPromises()
    expect(wrapper.text()).toContain('node-08（10.0.0.8）')
    const archiveLink = wrapper.findAllComponents(RouterLink).find(link => link.text() === '查询本机跨规则归档')
    expect(archiveLink?.props('to')).toEqual({ name: '主机跨规则归档', params: { hostId: '8' } })
    expect(wrapper.find('[aria-label="来源"] option[value="combined"]').exists()).toBe(false)
    expect(wrapper.find('[data-title="主机审计日志"]').exists()).toBe(false)
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(api.queryAuditEvents).toHaveBeenCalledWith(8, expect.objectContaining({ key: historicalKey }))
    expect(getHostList).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([
    { ruleId: '4', hostId: '8', auditKey: historicalKey },
    { hostId: '8', combined: true },
  ])('直接打开日志页也不能绕过日志查看权限（%j）', async (props) => {
    grant(['view'])
    const wrapper = mountView(HostAuditEvents, props)
    await flushPromises()
    expect(wrapper.find('a-alert-stub').attributes('message')).toContain('没有主机审计日志查看权限')
    expect(api.getAuditRule).not.toHaveBeenCalled()
    expect(getHostById).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('规则归档配置', () => {
  it('独立归档设置允许清空档位，不提交规则字段或向主机重新下发规则', async () => {
    grant(['view', 'update', 'archive'])
    api.listAuditRules.mockResolvedValue({ results: [{ ...active, archive_tier: '7d' }], count: 1 })
    api.listAuditArchiveTiers.mockResolvedValue([{ code: '7d', label: '7d · 保留 7 天' }])
    api.updateAuditArchiveTier.mockResolvedValue({ ...active, archive_tier: '' })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.findComponent(table).text()).not.toContain('归档配置')
    await click(wrapper, '归档设置')
    await flushPromises()
    const tier = wrapper.find('[aria-label="归档保留档位"]')
    expect(tier.element.value).toBe('7d')
    await tier.setValue('')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.updateAuditArchiveTier).toHaveBeenCalledWith(active.id, '')
    expect(api.applyAuditRule).not.toHaveBeenCalled()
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

  it.each([[['view', 'update'], true], [['view', 'archive'], true], [['view', 'update', 'archive'], false]])(
    '缺少归档设置权限时只能查看已配置档位：%j / %s', async (actions, hosts) => {
    grant(actions, hosts)
    api.getAuditRule.mockResolvedValue({ ...active, archive_tier: '7d', tasks: [] })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === '归档设置')).toBe(false)
    await click(wrapper, '查看')
    await flushPromises()
    const tier = wrapper.find('[aria-label="归档保留档位"]')
    expect(tier.element.value).toBe('7d')
    expect(tier.element.disabled).toBe(true)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.listAuditArchiveTiers).not.toHaveBeenCalled()
    expect(api.updateAuditArchiveTier).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('主机审计', () => {
  const archivedEvent = {
    id: '1796267494.080:375856517', time: '2026-12-03T03:11:34.080Z', paths: ['/tmp/a.txt'], process: 'vi', pid: 1003410,
    exe: '/usr/bin/vim.basic',
  }

  it('已配置归档的规则打开时自动查该主机最近一小时归档，仍可切回本机', async () => {
    api.queryAuditArchiveEvents.mockResolvedValue({ events: [archivedEvent], next_cursor: '' })
    api.queryAuditEvents.mockResolvedValue({ output: '本机记录', events: [] })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: { ...active, archive_tier: '7d' }, targetHost: { id: 8 } })
    await flushPromises()
    expect(wrapper.find('[aria-label="来源"] option[value="archive"]').text()).toBe('归档')
    expect(api.queryAuditEvents).not.toHaveBeenCalled()
    expect(api.queryAuditArchiveEvents).toHaveBeenCalledTimes(1)
    const [hostId, { key, from, to }] = api.queryAuditArchiveEvents.mock.calls[0]
    expect([hostId, key]).toEqual([8, active.key])
    expect(Date.parse(to) - Date.parse(from)).toBe(60 * 60_000)
    expect(wrapper.findComponent(table).props('dataSource')).toEqual([archivedEvent])
    const columns = wrapper.findComponent(table).props('columns')
    const login = columns.find(({ dataIndex }) => dataIndex === 'user').customRender
    expect(login({ text: '', record: { auid: 4294967295 } })).toBe('无登录身份')
    expect(login({ text: '', record: { uid: 0 } })).toBe('未记录')
    expect(login({ text: 'root', record: { auid: 0 } })).toBe('root')
    const execution = columns.find(({ dataIndex }) => dataIndex === 'euid').customRender
    expect(execution({ text: 1011 })).toBe('UID 1011')
    expect(execution({ text: 0 })).toBe('UID 0')
    expect(execution({ text: undefined })).toBe('未记录')
    const process = columns.find(({ dataIndex }) => dataIndex === 'process')
    expect(process.customRender({ text: archivedEvent.process, record: archivedEvent })).toBe('vi（PID 1003410）')
    const executable = columns.find(({ dataIndex }) => dataIndex === 'exe')
    expect(executable.customRender({ text: archivedEvent.exe })).toBe('/usr/bin/vim.basic')
    expect(executable.customRender({ text: undefined })).toBe('—')
    expect(wrapper.find('pre').exists()).toBe(false)
    await wrapper.find('[aria-label="来源"]').setValue('local')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenCalledWith(8, expect.objectContaining({ key: active.key }))
    expect(wrapper.find('pre').text()).toBe('本机记录')
    wrapper.unmount()
  })

  it('归档可查过去一年及 366 天边界，切换到本机仍限制为 24 小时', async () => {
    store.state.user = { timezone: 'Asia/Shanghai' }
    api.queryAuditArchiveEvents.mockResolvedValue({ events: [], next_cursor: '' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: { ...active, archive_tier: '7d' }, targetHost: { id: 8 } })
    await flushPromises()
    const picker = wrapper.findComponent(rangePicker)
    picker.vm.$emit('openChange', true)
    await wrapper.vm.$nextTick()
    const year = picker.props('presets').find(({ label }) => label === '过去 1 年')
    expect(year).toBeDefined()
    picker.vm.$emit('update:value', year.value)
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditArchiveEvents).toHaveBeenLastCalledWith(8, {
      key: active.key, from: year.value[0].toISOString(), to: year.value[1].toISOString(),
    })

    const start = dayjs.utc('2024-01-01T00:00:00')
    const end = dayjs.utc('2025-01-01T00:00:00')
    picker.vm.$emit('update:value', [start, end])
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditArchiveEvents).toHaveBeenLastCalledWith(8, {
      key: active.key, from: '2023-12-31T16:00:00.000Z', to: '2024-12-31T16:00:00.000Z',
    })
    picker.vm.$emit('update:value', [start, end.add(1, 'second')])
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditArchiveEvents).toHaveBeenCalledTimes(3)
    expect(wrapper.find('a-alert-stub').attributes('description')).toContain('不得超过 366 天')

    await wrapper.find('[aria-label="来源"]').setValue('local')
    picker.vm.$emit('openChange', true)
    await wrapper.vm.$nextTick()
    expect(picker.props('presets').map(({ label }) => label)).not.toContain('过去 1 年')
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditEvents).not.toHaveBeenCalled()
    expect(wrapper.find('a-alert-stub').attributes('description')).toContain('不得超过 24 小时')
    wrapper.unmount()
  })

  it('归档翻页固定时间窗，原文只在点击时单独加载', async () => {
    api.queryAuditArchiveEvents
      .mockResolvedValueOnce({ events: [archivedEvent], next_cursor: 'cursor-2' })
      .mockResolvedValueOnce({ output: '归档记录' })
      .mockResolvedValueOnce({ events: [], next_cursor: '' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: { ...active, archive_tier: '7d' }, targetHost: { id: 8 } })
    await flushPromises()
    const [host, params] = api.queryAuditArchiveEvents.mock.calls[0]
    expect([host, params.key]).toEqual([8, active.key])
    expect(wrapper.find('pre').exists()).toBe(false)
    await click(wrapper, '原文')
    await flushPromises()
    expect(api.queryAuditArchiveEvents).toHaveBeenLastCalledWith(8, { ...params, event: archivedEvent.id })
    expect(wrapper.find('pre').text()).toBe('归档记录')
    await click(wrapper, '下一页')
    await flushPromises()
    expect(api.queryAuditArchiveEvents).toHaveBeenLastCalledWith(8, { ...params, cursor: 'cursor-2' })
    expect(wrapper.find('pre').exists()).toBe(false)
    wrapper.unmount()
  })

  it('命令本机和归档结果分列显示登录和执行身份，旧归档不推断执行身份', async () => {
    const command = { id: archivedEvent.id, time: archivedEvent.time, auid: 0, euid: 1011, pid: 7, syscall: 'execve', success: false }
    const { euid, ...historicalCommand } = { ...command, id: '1796267494.081:375856518' }
    api.queryAuditEvents.mockResolvedValue({ events: [command] })
    api.queryAuditArchiveEvents.mockResolvedValue({ events: [command, historicalCommand], next_cursor: '' })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: { ...active, rule_type: 'command', archive_tier: '7d' },
      targetHost: { id: 8 } })
    await flushPromises()
    await wrapper.find('[aria-label="来源"]').setValue('local')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    const render = (field, text) => wrapper.findComponent(table).props('columns').find(col => col.dataIndex === field)
      .customRender({ text, record: command })
    expect(render('user')).toBe('UID 0')
    expect(render('euid', euid)).toBe('UID 1011')
    expect(render('operation')).toBe('execve')
    expect(render('success', false)).toBe('失败')
    expect(wrapper.text()).not.toContain('没有匹配')
    await wrapper.find('[aria-label="来源"]').setValue('archive')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    const results = wrapper.findComponent(table)
    expect(results.props('dataSource')).toEqual([command, historicalCommand])
    const execution = results.props('columns').find(({ dataIndex }) => dataIndex === 'euid').customRender
    expect(results.props('dataSource').map(record => execution({ text: record.euid }))).toEqual(['UID 1011', '未记录'])
    expect(wrapper.text()).not.toContain('原文')
    wrapper.unmount()
  })

  it('独立跨规则归档页只加载主机，校验键并固定翻页范围，不读取原文', async () => {
    grant(['view', 'events'])
    const commandKey = 'dj222222222222222222222222'
    const command = { id: archivedEvent.id, time: archivedEvent.time, auid: 0, euid: 0, pid: 7, syscall: 'execve', success: true }
    const directory = { ...archivedEvent, directory: { action: 'rename', incomplete: true,
      path_records: [{ path: '/tmp/old', role: 'source' }, { path: '/tmp/new', role: 'destination' }] } }
    api.queryAuditEvents.mockResolvedValue({ output: '', events: [] })
    getHostById.mockResolvedValue({ data: { data: { id: 8, instance_name: 'node-08' } } })
    api.queryAuditArchiveEvents.mockResolvedValueOnce({ events: [
      { key: historicalKey, rule_type: 'directory', summary: directory }, { key: commandKey, rule_type: 'command', command },
    ], next_cursor: 'next' }).mockResolvedValueOnce({ events: [], next_cursor: '' })
    const wrapper = mountView(HostAuditArchive, { hostId: '8' })
    await flushPromises()
    expect(wrapper.text()).toContain('node-08')
    expect(wrapper.find('[aria-label="来源"]').exists()).toBe(false)
    expect(api.getAuditRule).not.toHaveBeenCalled()
    expect(api.queryAuditEvents).not.toHaveBeenCalled()
    expect(api.queryAuditArchiveEvents).not.toHaveBeenCalled()
    const keys = wrapper.find('[aria-label="跨规则归档审计键"]')
    expect(keys.element.value).toBe('')
    await keys.setValue(`${historicalKey}, ${historicalKey}`)
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditArchiveEvents).not.toHaveBeenCalled()
    await keys.setValue(`${historicalKey}, ${commandKey}`)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    const [host, params] = api.queryAuditArchiveEvents.mock.lastCall
    expect(host).toBe(8)
    expect(params).toEqual({ keys: [historicalKey, commandKey], from: expect.any(String), to: expect.any(String) })
    const results = wrapper.findComponent(table)
    const [directoryRow, commandRow] = results.props('dataSource')
    const rowKey = results.props('rowKey')
    expect(rowKey(directoryRow)).not.toBe(rowKey(commandRow))
    expect(directoryRow).toMatchObject({ key: historicalKey, id: commandRow.id })
    expect(commandRow.key).toBe(commandKey)
    expect(results.props('columns').find(col => col.dataIndex === 'euid').customRender({ text: commandRow.euid })).toBe('UID 0')
    expect(results.props('columns').find(col => col.dataIndex === 'paths').customRender({ record: directoryRow }))
      .toBe('源：/tmp/old；目标：/tmp/new；路径记录不完整')
    expect(wrapper.text()).not.toContain('原文')
    await click(wrapper, '下一页')
    expect(api.queryAuditArchiveEvents).toHaveBeenLastCalledWith(8, { ...params, cursor: 'next' })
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
    expect(wrapper.find('[aria-label="来源"] option[value="archive"]').exists()).toBe(false)
    const [target, params] = api.queryAuditEvents.mock.calls[0]
    expect(target).toBe(7)
    expect(params.key).toBe(archived.key)
    expect(new Date(params.to) - new Date(params.from)).toBe(15 * 60_000)
    const picker = wrapper.findComponent(rangePicker)
    picker.vm.$emit('openChange', true)
    await wrapper.vm.$nextTick()
    const presets = picker.props('presets')
    expect(presets.map(({ label }) => label)).toContain('过去 1 小时')
    expect(presets.map(({ label }) => label)).not.toContain('过去 7 天')
    const range = presets.find(({ label }) => label === '过去 1 小时').value
    picker.vm.$emit('update:value', range)
    resolveOld({ output: 'old request', events: [] })
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)

    const raw = '\nnode=host <b>literal</b>\n'
    api.queryAuditEvents.mockResolvedValueOnce({ output: raw, events: [] })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenLastCalledWith(7, { key: archived.key, from: range[0].toISOString(), to: range[1].toISOString() })
    expect(wrapper.find('pre').element.textContent).toBe(raw)
    expect(wrapper.find('b').exists()).toBe(false)
    api.queryAuditEvents.mockRejectedValueOnce(new Error('主机不可达'))
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)
    expect(wrapper.find('a-alert-stub').attributes('message')).toBe('查询审计日志失败')
    expect(wrapper.text()).not.toContain('没有匹配的审计日志')
    api.queryAuditEvents.mockResolvedValueOnce({ output: '', events: [] })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('a-alert-stub').exists()).toBe(false)
    expect(wrapper.text()).toContain('没有匹配的本机审计日志')
    wrapper.unmount()
  })

  it('本机超限时保留日志行并提示，超限无行不显示为无匹配，重新查询后清除提示', async () => {
    const events = [{ id: '1795737600.001:7', exe: '/usr/bin/uname' }]
    api.queryAuditEvents
      .mockResolvedValueOnce({ output: '完整事件', events, truncated: true })
      .mockResolvedValueOnce({ output: '', events: [], truncated: true })
      .mockResolvedValueOnce({ output: '', events: [], truncated: false })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: active, targetHost: { id: 7 } })
    await flushPromises()
    expect(wrapper.findComponent(table).props('dataSource')).toEqual(events)
    const warning = () => wrapper.find('a-alert-stub[type="warning"]')
    expect(warning().attributes('description')).toContain('仅显示部分结果')

    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(warning().attributes('description')).toContain('没有可显示的事件')
    expect(wrapper.text()).not.toContain('没有匹配的本机审计日志')

    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(warning().exists()).toBe(false)
    expect(wrapper.text()).toContain('没有匹配的本机审计日志')
    wrapper.unmount()
  })

  it('仅选日期时按用户时区提交自然日边界；清空后恢复最近15分钟并丢弃旧请求', async () => {
    store.state.user = { timezone: 'America/New_York' }
    const now = Date.parse('2026-12-02T07:00:00Z')
    vi.spyOn(Date, 'now').mockReturnValue(now)
    let resolveOld
    api.queryAuditEvents.mockResolvedValueOnce({ output: '', events: [] })
    api.queryAuditEvents.mockReturnValueOnce(new Promise((resolve) => { resolveOld = resolve }))
    api.queryAuditEvents.mockResolvedValueOnce({ output: 'current', events: [] })
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: archived, targetHost: { id: 7 } })
    await flushPromises()
    const picker = wrapper.findComponent(rangePicker)
    const [startDefault, endDefault] = picker.props('showTime').defaultValue
    expect([startDefault.format('HH:mm:ss'), endDefault.format('HH:mm:ss')]).toEqual(['00:00:00', '23:59:59'])
    expect(wrapper.text()).toContain('America/New_York')
    picker.vm.$emit('update:value', [
      dayjs.utc(`2026-03-08T${startDefault.format('HH:mm:ss')}`),
      dayjs.utc(`2026-03-08T${endDefault.format('HH:mm:ss')}`),
    ])
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    await wrapper.find('form').trigger('submit')
    expect(api.queryAuditEvents).toHaveBeenLastCalledWith(7, {
      key: archived.key, from: '2026-03-08T05:00:00.000Z', to: '2026-03-09T03:59:59.000Z',
    })

    picker.vm.$emit('update:value', null)
    resolveOld({ output: 'stale', events: [] })
    await flushPromises()
    expect(wrapper.find('pre').exists()).toBe(false)
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(2)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenLastCalledWith(7, {
      key: archived.key, from: '2026-12-02T06:45:00.000Z', to: '2026-12-02T07:00:00.000Z',
    })
    expect(wrapper.find('pre').text()).toBe('current')
    expect(wrapper.text()).toContain('2026-12-02 02:00:00')
    wrapper.unmount()
  })

  it('拒绝用户时区中因夏令时跳过的时间或超过 24 小时的范围', async () => {
    store.state.user = { timezone: 'America/New_York' }
    const wrapper = mountView(HostAuditDialog, { mode: 'events', rule: archived, targetHost: { id: 7 } })
    await flushPromises()
    const picker = wrapper.findComponent(rangePicker)
    picker.vm.$emit('update:value', [dayjs.utc('2026-03-08T01:15:12'), dayjs.utc('2026-03-08T02:15:12')])
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(wrapper.find('a-alert-stub').attributes('description')).toContain('在用户时区不存在')
    picker.vm.$emit('update:value', [dayjs.utc('2026-03-01T00:00:00'), dayjs.utc('2026-03-02T00:00:01')])
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.queryAuditEvents).toHaveBeenCalledTimes(1)
    expect(wrapper.find('a-alert-stub').attributes('description')).toContain('不得超过 24 小时')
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

    const rule = status === 'applied' ? active : { ...active, path: '', permissions: '',
      rule_type: 'command', rule_config: { preset: 'privileged_exec' } }
    const deployer = mountView(HostAuditDialog, { mode: 'deploy', rule: { ...rule, assigned_hosts: [] } })
    await flushPromises()
    await selectHosts(deployer, [7, 8])
    await click(deployer, '确认绑定')
    expect(api.applyAuditRule).not.toHaveBeenCalled()
    expect(Modal.confirm.mock.lastCall[0].content).toContain('node-07')
    await Modal.confirm.mock.lastCall[0].onOk()
    expect(api.applyAuditRule).toHaveBeenCalledWith(rule.id, 7, rule.version, rule.rule_type)
    expect(api.applyAuditRule).toHaveBeenCalledWith(rule.id, 8, rule.version, rule.rule_type)
    expect(deployer.find('a-alert-stub').attributes('message')).toContain('node-07')
    expect(deployer.find('a-alert-stub').attributes('message')).toContain('主机不可达')
    expect(deployer.findAll('a-alert-stub')[1].attributes('message')).toContain(notice)
    expect(deployer.text()).toContain('完成')
    deployer.unmount()
  })

  it('所选主机时钟偏差只提示，不禁止绑定', async () => {
    getHostList.mockResolvedValueOnce({ data: { data: { totalPages: 1, results: [
      { id: 7, instance_name: 'node-07', agent_online: true, agent_clock: { status: 'critical', offset_ms: 27000 } },
      { id: 8, instance_name: 'node-08', agent_online: true, agent_clock: null },
    ] } } })
    api.applyAuditRule.mockResolvedValueOnce({ status: 'applied_runtime' })
    const deployer = mountView(HostAuditDialog, { mode: 'deploy', rule: { ...active, assigned_hosts: [] } })
    try {
      await flushPromises()
      await selectHosts(deployer, [8])
      expect(deployer.find('a-alert-stub').exists()).toBe(false)
      await selectHosts(deployer, [7])
      expect(deployer.find('a-alert-stub').attributes('description')).toContain('node-07：时钟快 27 秒')
      await click(deployer, '确认绑定')
      await Modal.confirm.mock.lastCall[0].onOk()
      expect(api.applyAuditRule).toHaveBeenCalledWith(active.id, 7, active.version, active.rule_type)
    } finally {
      deployer.unmount()
    }
  })

  it('按名称或 IP 筛选候选主机，已选主机不因搜索而丢失', async () => {
    const dialog = mountView(HostAuditDialog, { mode: 'deploy', rule: { ...active, assigned_hosts: [] } })
    await flushPromises()
    const search = dialog.get('input[aria-label="搜索候选主机"]')
    await search.setValue('10.0.0.7')
    expect(hostTable(dialog).props('dataSource').map(({ value }) => value)).toEqual([7])
    await selectHosts(dialog, [7])
    hostTable(dialog).props('pagination').onChange(1, 20)
    await search.setValue('NODE-08')
    expect(hostTable(dialog).props('pagination')).toMatchObject({ current: 1, pageSize: 20 })
    expect(hostTable(dialog).props('dataSource').map(({ value }) => value)).toEqual([8])
    expect(hostTable(dialog).props('rowSelection')).toMatchObject({ selectedRowKeys: [7], preserveSelectedRowKeys: true })
    expect(dialog.text()).toContain('已选 1 台主机')
    await selectHosts(dialog, [7, 8])
    await click(dialog, '确认绑定')
    expect(Modal.confirm.mock.lastCall[0].content).toContain('node-07 (10.0.0.7)、node-08')
    dialog.unmount()
  })

  it('批量解除绑定逐台处理，失败后仍继续，并保留失败主机供重试', async () => {
    let failRevoke
    const [first, second] = active.assigned_hosts
    api.listAuditRules
      .mockResolvedValueOnce({ results: [active], count: 1 })
      .mockResolvedValueOnce({ results: [{ ...active, assigned_hosts: [first] }], count: 1 })
    api.revokeAuditRule
      .mockReturnValueOnce(new Promise((_, reject) => { failRevoke = reject }))
      .mockResolvedValueOnce({ status: 'revoked' })
    Modal.confirm.mockReturnValue({ update: vi.fn() })
    const wrapper = mountView()
    await flushPromises()
    const batchButton = () => wrapper.findAll('button').find(button => button.text() === '批量解除绑定')
    expect(batchButton().attributes('disabled')).toBeDefined()
    wrapper.findComponent(table).props('rowSelection').onChange([first.id, second.id])
    await wrapper.vm.$nextTick()
    await click(wrapper, '批量解除绑定')
    expect(api.revokeAuditRule).not.toHaveBeenCalled()
    const { content, onOk } = Modal.confirm.mock.lastCall[0]
    expect(content.children[1].children.map(item => item.children)).toEqual([
      'node-07（10.0.0.7）', 'node-08',
    ])
    const request = onOk()
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('button').filter(button => button.text() === '解除绑定中')).toHaveLength(2)
    await onOk()
    expect(api.revokeAuditRule).toHaveBeenCalledTimes(1)
    failRevoke(new Error('主机不可达'))
    await request
    expect(api.revokeAuditRule.mock.calls).toEqual([
      [active.id, first.id, active.version, active.rule_type],
      [active.id, second.id, active.version, active.rule_type],
    ])
    expect(api.listAuditRules).toHaveBeenCalledTimes(2)
    expect(wrapper.find('a-alert-stub').attributes('message')).toContain('成功 1 台，失败 1 台')
    expect(wrapper.text()).toContain('node-07（10.0.0.7）：主机不可达')
    expect(wrapper.findComponent(table).props('rowSelection').selectedRowKeys).toEqual([first.id])
    wrapper.unmount()
  })

  it('已绑定主机不再可选，从对应行解除绑定不需要选择主机', async () => {
    const rule = { ...active, path: '', permissions: '', rule_type: 'directory',
      rule_config: { path: '/srv/app', permissions: 'wa' } }
    api.listAuditRules.mockResolvedValue({ results: [rule], count: 1 })
    let finishRevoke
    api.revokeAuditRule.mockReturnValue(new Promise(resolve => { finishRevoke = resolve }))
    const update = vi.fn()
    Modal.confirm.mockReturnValue({ update })
    const wrapper = mountView()
    await flushPromises()
    await click(wrapper, '创建绑定')
    await flushPromises()
    const dialog = wrapper.findComponent(HostAuditDialog)
    expect(hostTable(dialog).props('dataSource')).toEqual([])
    dialog.vm.$emit('close')
    await flushPromises()
    await click(wrapper, '解除绑定')
    expect(api.revokeAuditRule).not.toHaveBeenCalled()
    expect(Modal.confirm.mock.lastCall[0].content).toContain('node-07')
    const { onOk } = Modal.confirm.mock.lastCall[0]
    const request = onOk()
    await wrapper.vm.$nextTick()
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ title: '解除绑定中' }))
    const pending = wrapper.findAll('button').find(button => button.text() === '解除绑定中')
    expect(pending.attributes('disabled')).toBeDefined()
    await onOk()
    expect(api.revokeAuditRule).toHaveBeenCalledTimes(1)
    expect(api.revokeAuditRule).toHaveBeenCalledWith(rule.id, 7, rule.version, rule.rule_type)
    finishRevoke({ status: 'revoked' })
    await request
    expect(wrapper.text()).not.toContain('解除绑定中')
    wrapper.unmount()
  })
})
