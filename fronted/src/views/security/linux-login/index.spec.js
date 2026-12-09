import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { defineComponent, h, KeepAlive } from 'vue'
import Antd from 'ant-design-vue'
import dayjs from 'dayjs'
import LinuxLogin from './index.vue'
import CurrentLoginSessions from './CurrentLoginSessions.vue'
import BatchLoginSettings from '@/views/assets/host/components/BatchLoginSettings.vue'
import store from '@/store'
import * as api from '@/api/linuxLogin'
import { getHostList, getHostStatistics } from '@/api/assets/host/index.js'
import { linuxLoginPath } from '@/util/linuxLoginPermissions'

vi.mock('@/api/linuxLogin', async (importOriginal) => ({
  ...await importOriginal(),
  listLinuxLoginEvents: vi.fn(),
  getLinuxLoginStatistics: vi.fn(),
  getCurrentLinuxLoginSessions: vi.fn(),
  listLinuxLoginHistoryHosts: vi.fn(),
  getLinuxLoginSettings: vi.fn(),
  enableLinuxLoginIfNotEnabled: vi.fn(),
  updateLinuxLoginSettings: vi.fn(),
}))
vi.mock('@/api/assets/host/index.js', () => ({ getHostList: vi.fn(), getHostStatistics: vi.fn() }))

const view = ['security:linux-login:view', 'assets:hosts:view']
const configure = 'security:linux-login:configure'
const slot = { template: '<div><slot /></div>' }
const select = {
  props: ['value', 'options', 'disabled'], emits: ['update:value', 'change'],
  template: `<select :value="value" :disabled="disabled" @change="$emit('update:value', options.find(o => String(o.value) === $event.target.value)?.value); $emit('change')">
    <option value=""></option><option v-for="o in options" :key="o.value" :value="o.value">{{o.label}}</option>
  </select>`,
}
const range = { props: ['value', 'showTime', 'presets'], emits: ['update:value', 'change', 'openChange'], template: '<div />' }
const stubs = {
  'a-card': slot, 'a-space': slot, 'a-spin': slot, 'a-modal': slot, 'a-tooltip': slot,
  'a-tabs': {
    emits: ['change'],
    template: `<div><button @click="$emit('change', 'events')">登录明细</button>
      <button @click="$emit('change', 'statistics')">登录统计</button>
      <button @click="$emit('change', 'sessions')">当前会话</button><slot /></div>`,
  },
  'a-tab-pane': slot,
  'a-statistic': { template: '<div><slot name="formatter" /></div>' },
  'a-progress': true,
  'a-checkbox': true,
  'a-descriptions': slot, 'a-descriptions-item': slot, 'a-form-item': slot,
  'a-alert': { props: ['message'], template: '<div>{{ message }}<slot name="action" /></div>' },
  'a-empty': { props: ['description'], template: '<p>{{ description }}</p>' },
  'a-button': { props: ['htmlType'], template: '<button :type="htmlType || \'button\'"><slot /></button>' },
  'a-form': { template: '<form><slot /></form>' },
  'a-select': select, 'a-range-picker': range,
  'a-input-search': {
    props: ['value'], emits: ['update:value', 'search'],
    template: '<input :value="value" @input="$emit(\'update:value\', $event.target.value)" @keydown.enter="$emit(\'search\')" />',
  },
  'a-table': {
    name: 'AuditTableStub',
    props: ['dataSource', 'columns', 'locale', 'rowKey', 'pagination'], emits: ['change'],
    template: `<div><p v-if="!dataSource.length">{{ locale.emptyText }}</p>
      <div v-for="record in dataSource" :key="record[rowKey]">
        <span v-for="column in columns.filter(c => c.customRender)" :key="column.dataIndex">
          {{ column.customRender({ text: record[column.dataIndex], record }) }}
        </span>
        <slot name="bodyCell" :column="columns.at(-1)" :record="record" />
      </div>
    </div>`,
  },
  FontAwesomeIcon: true,
}
const click = (wrapper, text) => wrapper.findAll('button').find((button) => button.text() === text).trigger('click')
const eventPage = (results = [], extra = {}) => ({
  configured: true, results, count: results.length, matchedCount: results.length, pageNumber: 1, pageSize: 50, ...extra,
})
const initialState = { user: store.state.user, perms: store.state.perms, role_codes: store.state.role_codes }
let wrapper

async function open(query = {}) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: linuxLoginPath, component: LinuxLogin }] })
  await router.push({ path: linuxLoginPath, query })
  wrapper = mount(LinuxLogin, { global: { plugins: [router], stubs } })
  await flushPromises()
  return router
}

beforeEach(() => {
  vi.resetAllMocks()
  Object.assign(store.state, { user: { timezone: 'America/New_York' }, perms: view, role_codes: [] })
  api.listLinuxLoginHistoryHosts.mockResolvedValue([{ host_id: 7, host_name: 'node', host_ip: '192.0.2.7' }])
  api.listLinuxLoginEvents.mockResolvedValue(eventPage())
})

afterEach(() => {
  wrapper?.unmount()
  Object.assign(store.state, initialState)
})

describe('SSH 登录审计', () => {
  it('就地排序本页会话数和主机明细，不把未知值当成 0 或发起新请求', async () => {
    const results = [7, 8, 9].map((id) => ({ id, instance_name: `node-${id}` }))
    getHostList.mockResolvedValue({ data: { code: 200, data: { count: 29, results } } })
    getHostStatistics.mockResolvedValue({ data: { code: 200, data: { environments: [], groups: [] } } })
    const collected_at = '2026-12-08T09:07:00Z'
    api.getCurrentLinuxLoginSessions.mockResolvedValue([
      { host_id: 7, status: 'offline', sessions: null },
      { host_id: 8, status: 'collected', collected_at, sessions: [
        { user: 'z', tty: 'pts/1', login_at: '2026-12-08T06:00:00Z' },
        { user: 'm', tty: 'pts/2' },
        { user: 'a', tty: 'pts/3', login_at: '2026-12-08T05:00:00Z' },
      ] },
      { host_id: 9, status: 'collected', collected_at, sessions: [] },
    ])
    const computedStyle = window.getComputedStyle.bind(window)
    const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation((element) => computedStyle(element))
    try {
      wrapper = mount(CurrentLoginSessions, { props: { timezone: 'America/New_York' }, global: { plugins: [Antd] } })
      await flushPromises()
      const rowKeys = (scope) => scope.findAll('tbody tr[data-row-key]').map((row) => row.attributes('data-row-key'))
      const sort = (scope, title) => scope.findAll('thead th').find((header) => header.text() === title).trigger('click')
      expect(rowKeys(wrapper)).toEqual(['8', '9', '7'])
      await sort(wrapper, '会话数（本页）')
      expect(rowKeys(wrapper)).toEqual(['7', '8', '9'])
      await sort(wrapper, '会话数（本页）')
      expect(rowKeys(wrapper)).toEqual(['9', '8', '7'])
      await sort(wrapper, '会话数（本页）')
      expect(rowKeys(wrapper)).toEqual(['8', '9', '7'])

      await wrapper.get('tr[data-row-key="8"] .ant-table-row-expand-icon').trigger('click')
      const detail = wrapper.get('.ant-table-expanded-row')
      await sort(detail, '登录时间')
      expect(rowKeys(detail)).toEqual(['a:pts/3', 'z:pts/1', 'm:pts/2'])
      await sort(detail, '登录时间')
      expect(rowKeys(detail)).toEqual(['z:pts/1', 'a:pts/3', 'm:pts/2'])
      await sort(detail, '账号')
      expect(rowKeys(detail)).toEqual(['a:pts/3', 'm:pts/2', 'z:pts/1'])
      expect(getHostList).toHaveBeenCalledOnce()
      expect(api.getCurrentLinuxLoginSessions).toHaveBeenCalledOnce()
    } finally {
      styleSpy.mockRestore()
    }
  })

  it('直接打开空主机页时不查询历史或发空采集请求', async () => {
    getHostList.mockResolvedValue({ data: { code: 200, data: { count: 0, results: [] } } })
    getHostStatistics.mockResolvedValue({ data: { code: 200, data: { environments: [], groups: [] } } })
    await open({ tab: 'sessions', host_id: 7 })
    expect(wrapper.findComponent({ name: 'CurrentLoginSessions' }).exists()).toBe(true)
    expect(getHostList).toHaveBeenCalledOnce()
    expect(api.listLinuxLoginEvents).not.toHaveBeenCalled()
    expect(api.listLinuxLoginHistoryHosts).not.toHaveBeenCalled()
    expect(api.getCurrentLinuxLoginSessions).not.toHaveBeenCalled()
  })

  it('页签切换写入 URL 并保留主机参数，后退和前进按 URL 恢复页签', async () => {
    api.getLinuxLoginStatistics.mockResolvedValue({
      configured: true, success: 0, failure: 0, trend: [], source_ips: [], hosts: [],
    })
    const router = await open({ tab: 'statistics', host_id: 7 })
    expect(api.getLinuxLoginStatistics).toHaveBeenCalledWith(expect.objectContaining({ host_id: 7 }))
    expect(api.listLinuxLoginEvents).not.toHaveBeenCalled()

    await click(wrapper, '登录明细')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tab: 'events', host_id: '7' })
    expect(api.listLinuxLoginEvents).toHaveBeenCalledWith(expect.objectContaining({ host_id: 7 }))
    router.back()
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('statistics')
    expect(api.getLinuxLoginStatistics).toHaveBeenCalledTimes(2)
    router.forward()
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('events')
    expect(api.listLinuxLoginEvents).toHaveBeenCalledTimes(2)
  })

  it.each([false, true])('进入页签自动采集，仍可手动重采并按授权显示 WHAT：%s', async (allowed) => {
    if (allowed) store.state.perms = [...view, 'security:linux-login:session-command']
    const success = (data) => ({ data: { code: 200, data } })
    getHostList.mockResolvedValue(success({ count: 3, results: [
      { id: 7, instance_name: 'fidsdb', agent_online: true },
      { id: 8, instance_name: 'empty-node', agent_online: true },
      { id: 9, instance_name: 'offline-node', agent_online: false },
    ] }))
    getHostStatistics.mockResolvedValue(success({ environments: [], groups: [] }))
    const stamp = '2026-12-08T09:07:00Z'
    api.getCurrentLinuxLoginSessions.mockResolvedValue([
      { host_id: 7, status: 'collected', collected_at: stamp, sessions: [{ user: 'root', tty: 'pts/1', what: 'bash -l' }] },
      { host_id: 8, status: 'collected', collected_at: stamp, sessions: [] },
      { host_id: 9, status: 'offline', sessions: null },
    ])
    const router = await open()
    await click(wrapper, '当前会话')
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('sessions')
    expect(getHostList).toHaveBeenCalledWith({ page: 1, size: 10, search: '' })
    expect(api.getCurrentLinuxLoginSessions.mock.calls).toEqual([[[7, 8, 9]]])
    expect(wrapper.find('input[aria-label="账号"]').exists()).toBe(false)
    await click(wrapper, '采集当前页')
    await flushPromises()
    expect(api.getCurrentLinuxLoginSessions.mock.calls).toEqual([[[7, 8, 9]], [[7, 8, 9]]])
    expect(wrapper.text()).toContain('root')
    expect(wrapper.text()).toMatch(/empty-node\s*—\s*—\s*0/)
    expect(wrapper.text()).toMatch(/offline-node\s*—\s*—\s*—\s*—\s*Agent 离线/)
    const current = wrapper.findComponent({ name: 'CurrentLoginSessions' })
    expect(current.vm.$.setupState.sessionColumns.some(({ key }) => key === 'what')).toBe(allowed)
  })

  it('翻页和调整条数自动分批采集，忽略翻页后的旧批次', async () => {
    const hosts = Array.from({ length: 41 }, (_, index) => ({
      id: index + 1, instance_name: `node-${index + 1}`, agent_online: true,
    }))
    getHostList.mockImplementation(async ({ page, size, search }) => {
      const matches = search ? hosts.filter(({ instance_name }) => instance_name === search) : hosts
      return { data: { code: 200, data: { count: matches.length, results: matches.slice((page - 1) * size, page * size) } } }
    })
    getHostStatistics.mockResolvedValue({ data: { code: 200, data: { environments: [], groups: [] } } })
    const receipts = (ids) => ids.map((host_id) => ({
      host_id, status: 'collected', collected_at: '2026-12-08T09:07:00Z', sessions: [],
    }))
    api.getCurrentLinuxLoginSessions.mockImplementation(async (ids) => receipts(ids))
    await open()
    await click(wrapper, '当前会话')
    await flushPromises()
    const table = wrapper.getComponent({ name: 'CurrentLoginSessions' }).getComponent({ name: 'AuditTableStub' })
    table.vm.$emit('change', { current: 3, pageSize: 10 })
    await flushPromises()
    expect(getHostList).toHaveBeenLastCalledWith({ page: 3, size: 10, search: '' })
    expect(api.getCurrentLinuxLoginSessions).toHaveBeenLastCalledWith(hosts.slice(20, 30).map(({ id }) => id))
    api.getCurrentLinuxLoginSessions.mockClear()
    let finishOldBatch
    api.getCurrentLinuxLoginSessions
      .mockImplementationOnce(async (ids) => receipts(ids))
      .mockImplementationOnce((ids) => new Promise((resolve) => { finishOldBatch = () => resolve(receipts(ids)) }))
    table.vm.$emit('change', { current: 2, pageSize: 30 })
    await flushPromises()
    expect(getHostList).toHaveBeenLastCalledWith({ page: 1, size: 30, search: '' })
    expect(api.getCurrentLinuxLoginSessions.mock.calls).toEqual(
      [0, 10].map((offset) => [hosts.slice(offset, offset + 10).map(({ id }) => id)]),
    )
    expect(table.text()).toContain('已采集')
    expect(table.text()).toContain('采集中')

    table.vm.$emit('change', { current: 2, pageSize: 30 })
    await flushPromises()
    expect(getHostList).toHaveBeenLastCalledWith({ page: 2, size: 30, search: '' })
    expect(api.getCurrentLinuxLoginSessions.mock.calls.slice(2)).toEqual(
      [30, 40].map((offset) => [hosts.slice(offset, offset + 10).map(({ id }) => id)]),
    )
    finishOldBatch()
    await flushPromises()
    expect(api.getCurrentLinuxLoginSessions).toHaveBeenCalledTimes(4)
    expect(table.text()).toMatch(/node-31\s*—\s*—\s*0/)

    const search = wrapper.get('input[aria-label="主机名或 IP"]')
    await search.setValue('node-41')
    await search.trigger('keydown.enter')
    await flushPromises()
    expect(getHostList).toHaveBeenLastCalledWith({ page: 1, size: 30, search: 'node-41' })
    expect(api.getCurrentLinuxLoginSessions).toHaveBeenLastCalledWith([41])
  })

  it('真实表格在缓存路由中可从有记录切到加载、空结果再返回', async () => {
    const hostName = 'production-application-node-07'
    api.listLinuxLoginHistoryHosts.mockResolvedValue([{ host_id: 7, host_name: hostName, host_ip: '192.0.2.7' }])
    const event = { time: '2026-03-08T12:00:00Z', host_id: 7, account: 'ops', original: 'sample' }
    api.listLinuxLoginEvents.mockResolvedValueOnce(eventPage([event, { ...event }], { count: 151, matchedCount: 151 }))
    let finish
    api.listLinuxLoginEvents.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    const router = createRouter({ history: createMemoryHistory(), routes: [
      { path: linuxLoginPath, component: LinuxLogin },
      { path: '/other', component: { render: () => h('p', '另一页') } },
    ] })
    api.listLinuxLoginEvents.mockResolvedValue(eventPage([], { configured: false }))
    const layout = defineComponent({
      setup: () => () => h(RouterView, {}, {
        default: ({ Component, route }) => h(KeepAlive, {}, () => Component && h(Component, { key: route.path })),
      }),
    })
    await router.push(linuxLoginPath)
    const computedStyle = window.getComputedStyle.bind(window)
    const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation((element) => computedStyle(element))
    try {
      wrapper = mount(layout, { attachTo: document.body, global: { plugins: [router, Antd], stubs: { FontAwesomeIcon: true } } })
      await flushPromises()
      const keys = wrapper.findAll('tbody tr[data-row-key]').map((row) => row.attributes('data-row-key'))
      expect(new Set(keys).size).toBe(2)
      expect(wrapper.get('.ant-pagination-total-text').text()).toBe('共 151 条记录')
      expect(wrapper.find('.ant-pagination-options-quick-jumper').exists()).toBe(true)
      expect(wrapper.find('.ant-pagination-options-size-changer').exists()).toBe(true)
      await wrapper.get('input[aria-label="账号"]').setValue('ops')
      await click(wrapper, '刷新')
      expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0].account).toBe('ops')
      await router.push('/other')
      finish(eventPage([], { configured: false }))
      await flushPromises()
      expect(wrapper.text()).toContain('另一页')
      await router.push(linuxLoginPath)
      await flushPromises()
      expect(wrapper.text()).toContain('未配置 SSH 登录审计')
      await wrapper.get('.login-audit-host .ant-select-selector').trigger('mousedown')
      await flushPromises()
      const option = new DOMWrapper(document.querySelector('.ant-select-item-option'))
      expect(option.text()).toBe(`${hostName} (192.0.2.7)`)
      await option.trigger('click')
      await flushPromises()
      expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0].host_id).toBe(7)
      await wrapper.get('input[placeholder="开始时间"]').trigger('mousedown')
      await flushPromises()
      const preset = Array.from(document.querySelectorAll('.ant-picker-presets li'))
        .find((item) => item.textContent === '过去 15 分钟')
      expect(preset).toBeDefined()
      await new DOMWrapper(preset).trigger('click')
      await flushPromises()
      const { from, to } = api.listLinuxLoginEvents.mock.calls.at(-1)[0]
      expect(Date.parse(to) - Date.parse(from)).toBe(15 * 60_000)
    } finally {
      styleSpy.mockRestore()
    }
  })

  it('单项查看权限不能加载审计或主机', async () => {
    store.state.perms = [view[0], configure]
    await open({ host_id: 7 })
    expect(api.listLinuxLoginEvents).not.toHaveBeenCalled()
    expect(api.listLinuxLoginHistoryHosts).not.toHaveBeenCalled()
    expect(api.getLinuxLoginStatistics).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('没有 SSH 登录审计查看权限')
  })

  it.each([['成功', 'success', '23'], ['失败', 'failure', '2']])('展示单主机账号统计并按已生效的范围查看认证%s明细', async (label, outcome, count) => {
    api.getLinuxLoginStatistics.mockResolvedValue({
      configured: true, success: 23, failure: 2, trend: [], source_ips: [], hosts: [],
    })
    const router = await open({ tab: 'statistics', host_id: 7 })
    const accountField = wrapper.get('input[aria-label="账号"]')
    await accountField.setValue('root')
    await accountField.trigger('keydown.enter')
    const sourceField = wrapper.get('input[aria-label="来源 IP"]')
    await sourceField.setValue('192.0.2.1')
    await sourceField.trigger('keydown.enter')
    await flushPromises()
    const applied = api.getLinuxLoginStatistics.mock.calls.at(-1)[0]
    expect(applied).toMatchObject({ host_id: 7, account: 'root', source_ip: '192.0.2.1' })
    expect(wrapper.text()).toContain('账号 root 在主机 node (192.0.2.7) 的 SSH 登录统计')
    expect(wrapper.text()).toContain('来源 IP：192.0.2.1')
    expect(wrapper.text()).toContain(dayjs(applied.from).tz('America/New_York').format('YYYY-MM-DD HH:mm:ss'))

    await accountField.setValue('other')
    const link = wrapper.get(`[aria-label="查看认证${label}明细"]`)
    expect(link.text()).toBe(count)
    await link.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('events')
    expect(api.listLinuxLoginEvents).toHaveBeenLastCalledWith({ ...applied, outcome, pageNumber: 1, pageSize: 50 })
  })

  it('登录统计按范围聚合，点击时间段或失败来源回到带筛选的明细', async () => {
    const from = '2026-03-08T12:00:00.000Z'
    const to = '2026-03-08T12:04:59.999Z'
    api.getLinuxLoginStatistics.mockResolvedValue({
      configured: true, success: 10001, failure: 3,
      trend: [{ from, to, success: 10001, failure: 3 }],
      source_ips: [{ key: '192.0.2.1', label: '192.0.2.1', count: 3 }], hosts: [],
    })
    const router = await open({ host_id: 7 })
    expect(api.getLinuxLoginStatistics).not.toHaveBeenCalled()
    await wrapper.get('select[aria-label="认证结果"]').setValue('success')
    await click(wrapper, '登录统计')
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('statistics')
    expect(api.getLinuxLoginStatistics.mock.calls[0][0]).toMatchObject({ host_id: 7 })
    expect(api.getLinuxLoginStatistics.mock.calls[0][0]).not.toHaveProperty('outcome')
    expect(wrapper.get('[aria-label="查看认证事件总数明细"]').text()).toBe('10004')
    const timeLink = wrapper.findAll('a').find((link) => link.text().includes('2026-03-08 08:00:00'))
    await timeLink.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('events')
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).toMatchObject({ from, to, host_id: 7, pageNumber: 1 })
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).not.toHaveProperty('outcome')

    await click(wrapper, '登录统计')
    await flushPromises()
    await wrapper.findAll('a').find((link) => link.text() === '192.0.2.1').trigger('click')
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).toMatchObject({
      from, to, host_id: 7, source_ip: '192.0.2.1', outcome: 'failure', pageNumber: 1,
    })
  })

  it('刷新同步更新历史主机选项，并能按该主机筛选', async () => {
    api.listLinuxLoginHistoryHosts.mockResolvedValueOnce([])
    await open()
    const host = wrapper.get('select[aria-label="主机"]')
    expect(host.findAll('option')).toHaveLength(1)

    api.listLinuxLoginHistoryHosts.mockResolvedValue([{ host_id: 42, host_name: 'history-node' }])
    api.listLinuxLoginEvents.mockResolvedValue(eventPage([{ host_id: 42, host_name: 'history-node' }]))
    await click(wrapper, '刷新')
    await flushPromises()
    expect(host.get('option[value="42"]').text()).toBe('history-node')
    await host.setValue('42')
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).toMatchObject({ host_id: 42, pageNumber: 1 })
  })

  it('从主机链接预筛选，按用户时区显示并允许只读用户查看原始日志', async () => {
    api.listLinuxLoginEvents.mockResolvedValue(eventPage([{
      time: '2026-03-08T12:00:00Z', host_id: 7, host_name: 'node', account: 'ops',
      source_ip: '192.0.2.1', method: 'publickey', pid: 42, source_port: 12345, original: '<raw>sshd</raw>',
    }]))
    const router = await open({ host_id: 7 })
    const [params] = api.listLinuxLoginEvents.mock.calls[0]
    expect(params.host_id).toBe(7)
    expect(Date.parse(params.to) - Date.parse(params.from)).toBe(24 * 60 * 60 * 1000)
    expect(wrapper.text()).toContain('2026-03-08 08:00:00')
    expect(wrapper.text()).not.toContain('配置采集')
    expect(wrapper.text()).not.toContain('批量开启')
    await click(wrapper, '详细日志')
    expect(wrapper.get('pre').text()).toBe('<raw>sshd</raw>')
    expect(wrapper.find('raw').exists()).toBe(false)
    await router.push({ path: linuxLoginPath, query: { host_id: 8 } })
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0].host_id).toBe(8)
    expect(wrapper.get('select[aria-label="主机"]').findAll('option').map((option) => option.element.value)).toEqual(['', '7'])
    expect(wrapper.find('pre').exists()).toBe(false)
  })

  it('跳页保留查询范围，改每页条数或筛选条件回到第一页', async () => {
    api.listLinuxLoginEvents.mockImplementation(async ({ pageNumber, pageSize }) =>
      eventPage([], { count: 10000, matchedCount: 10001, pageNumber, pageSize }))
    await open()
    const [initial] = api.listLinuxLoginEvents.mock.calls[0]
    const table = wrapper.findComponent(stubs['a-table'])
    expect(wrapper.text()).toContain('共 10001 条记录，仅可翻阅前 10000 条')
    expect(table.props('pagination').total).toBe(10000)
    table.vm.$emit('change', { current: 4, pageSize: 50 })
    await flushPromises()
    expect(api.listLinuxLoginEvents).toHaveBeenLastCalledWith({ ...initial, pageNumber: 4 })
    expect(table.props('pagination').current).toBe(4)
    table.vm.$emit('change', { current: 4, pageSize: 30 })
    await flushPromises()
    expect(api.listLinuxLoginEvents).toHaveBeenLastCalledWith({ ...initial, pageNumber: 1, pageSize: 30 })
    table.vm.$emit('change', { current: 3, pageSize: 30 })
    await flushPromises()
    await wrapper.get('input[aria-label="账号"]').setValue(' ops ')
    await wrapper.get('input[aria-label="账号"]').trigger('keydown.enter')
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).toMatchObject({ account: 'ops', pageNumber: 1, pageSize: 30 })
  })

  it('展示失败结果，并在选择或清空认证结果时重新查询', async () => {
    api.listLinuxLoginEvents.mockResolvedValue(eventPage([{ host_id: 7, outcome: 'failure' }]))
    await open()
    expect(wrapper.text()).toContain('认证失败')
    const outcome = wrapper.get('select[aria-label="认证结果"]')
    await outcome.setValue('failure')
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0].outcome).toBe('failure')
    await outcome.setValue('')
    await flushPromises()
    expect(api.listLinuxLoginEvents.mock.calls.at(-1)[0]).not.toHaveProperty('outcome')
  })

  it('统一时间选择器直接展示快捷范围，选中即查，清空后等待重新选择', async () => {
    await open()
    const picker = wrapper.findComponent(range)
    expect(wrapper.find('select[aria-label="查询时间范围"]').exists()).toBe(false)
    expect(picker.exists()).toBe(true)
    picker.vm.$emit('openChange', true)
    await flushPromises()
    const presets = picker.props('presets')
    expect(presets.map(({ label }) => label)).toContain('过去 5 分钟')
    expect(presets.map(({ label }) => label)).toContain('过去 2 天')
    const { value } = presets.find(({ label }) => label === '过去 1 年')
    picker.vm.$emit('update:value', value)
    picker.vm.$emit('change', value)
    await flushPromises()
    expect(api.listLinuxLoginEvents).toHaveBeenLastCalledWith({
      from: value[0].toISOString(), to: value[1].toISOString(), pageNumber: 1, pageSize: 50,
    })
    picker.vm.$emit('update:value', null)
    picker.vm.$emit('change', null)
    await flushPromises()
    expect(api.listLinuxLoginEvents).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('请选择查询日期范围')
  })

  it('自然日查询跨夏令时，并分别展示未配置、无匹配和请求失败', async () => {
    api.listLinuxLoginEvents.mockResolvedValueOnce(eventPage([], { configured: false }))
    await open()
    expect(wrapper.text()).toContain('未配置 SSH 登录审计')
    expect(api.listLinuxLoginEvents).toHaveBeenCalledTimes(1)
    const datePicker = wrapper.findComponent(range)
    const [startDefault, endDefault] = datePicker.props('showTime').defaultValue
    const picked = '2026-03-08'
    datePicker.vm.$emit('update:value', [
      dayjs(`${picked} ${startDefault.format('HH:mm:ss')}`),
      dayjs(`${picked} ${endDefault.format('HH:mm:ss')}`),
    ])
    datePicker.vm.$emit('change')
    await flushPromises()
    expect(api.listLinuxLoginEvents).toHaveBeenLastCalledWith({
      from: '2026-03-08T05:00:00.000Z', to: '2026-03-09T03:59:59.000Z',
      pageNumber: 1, pageSize: 50,
    })
    expect(wrapper.text()).toContain('未找到匹配')
    datePicker.vm.$emit('update:value', [dayjs(picked), dayjs(`${picked} 23:59:59`).add(366, 'day')])
    datePicker.vm.$emit('change')
    await flushPromises()
    expect(wrapper.text()).toContain('查询范围不得超过 366 天')
    expect(api.listLinuxLoginEvents).toHaveBeenCalledTimes(2)
    datePicker.vm.$emit('update:value', [dayjs(picked), dayjs(`${picked} 23:59:59`)])
    api.listLinuxLoginEvents.mockRejectedValueOnce(new Error('offline'))
    await click(wrapper, '刷新')
    await flushPromises()
    expect(wrapper.text()).toContain('暂不可用')
    expect(wrapper.text()).not.toContain('未找到匹配')
  })

  it('有配置权限的用户在登录审计页面也只能查询', async () => {
    store.state.perms = [...view, configure]
    await open({ host_id: 7 })
    expect(wrapper.text()).not.toContain('配置采集')
    expect(wrapper.text()).not.toContain('批量开启')
    expect(api.getLinuxLoginSettings).not.toHaveBeenCalled()
  })

  it('批量开启只需选择档位，逐台展示跳过、失败、未确认和成功', async () => {
    store.state.perms = [...view, configure]
    api.getLinuxLoginSettings.mockResolvedValue({ tiers: [{ id: 3, name: '短期' }] })
    api.enableLinuxLoginIfNotEnabled
      .mockResolvedValueOnce({ skipped: true, enabled: true, applied: true })
      .mockRejectedValueOnce(new Error('Agent 未连接'))
      .mockResolvedValueOnce({ enabled: true, applied: false })
      .mockResolvedValueOnce({ enabled: true, applied: true })
    wrapper = mount(BatchLoginSettings, {
      props: { hosts: [7, 8, 9, 10].map((id) => ({ value: id, label: `node-${id}` })) },
      global: { stubs },
    })
    await flushPromises()
    expect(api.getLinuxLoginSettings).toHaveBeenCalledWith(7)
    await wrapper.get('form').trigger('submit')
    expect(api.enableLinuxLoginIfNotEnabled).not.toHaveBeenCalled()
    expect(wrapper.find('select[aria-label="批量日志来源"]').exists()).toBe(false)
    await wrapper.get('select[aria-label="批量保留档位"]').setValue('3')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.enableLinuxLoginIfNotEnabled.mock.calls).toEqual([7, 8, 9, 10].map((id) =>
      [id, { tier_id: 3 }]))
    expect(wrapper.text()).toContain('node-7：已跳过')
    expect(wrapper.text()).toContain('node-8：失败（Agent 未连接）')
    expect(wrapper.text()).toContain('node-9：未确认')
    expect(wrapper.text()).toContain('node-10：已开启')
  })

  it('批量关闭不加载档位，确认后逐台关闭并显示结果', async () => {
    store.state.perms = [...view, configure]
    api.updateLinuxLoginSettings
      .mockResolvedValueOnce({ enabled: false, applied: true })
      .mockResolvedValueOnce({ enabled: false, applied: false })
      .mockRejectedValueOnce(new Error('Agent 未连接'))
      .mockRejectedValueOnce(Object.assign(new Error('等待 Agent 回执超时'), { code: 504 }))
    wrapper = mount(BatchLoginSettings, {
      props: { disable: true, hosts: [7, 8, 9, 10].map((id) => ({ value: id, label: `node-${id}` })) },
      global: { stubs },
    })
    expect(api.updateLinuxLoginSettings).not.toHaveBeenCalled()
    expect(api.getLinuxLoginSettings).not.toHaveBeenCalled()
    expect(wrapper.find('select[aria-label="批量保留档位"]').exists()).toBe(false)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.updateLinuxLoginSettings.mock.calls).toEqual([7, 8, 9, 10].map((id) =>
      [id, { enabled: false, tier_id: 0 }]))
    expect(api.enableLinuxLoginIfNotEnabled).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('node-7：已关闭')
    expect(wrapper.text()).toContain('node-8：未确认')
    expect(wrapper.text()).toContain('node-9：失败（Agent 未连接）')
    expect(wrapper.text()).toContain('node-10：未确认（等待 Agent 回执超时）')
  })
})
