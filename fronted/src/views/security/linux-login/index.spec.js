import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { defineComponent, h, KeepAlive } from 'vue'
import Antd from 'ant-design-vue'
import dayjs from 'dayjs'
import LinuxLogin from './index.vue'
import BatchLoginSettings from '@/views/assets/host/components/BatchLoginSettings.vue'
import store from '@/store'
import * as api from '@/api/linuxLogin'
import { linuxLoginPath } from '@/util/linuxLoginPermissions'

vi.mock('@/api/linuxLogin', async (importOriginal) => ({
  ...await importOriginal(),
  listLinuxLoginEvents: vi.fn(),
  getLinuxLoginStatistics: vi.fn(),
  listLinuxLoginHistoryHosts: vi.fn(),
  getLinuxLoginSettings: vi.fn(),
  enableLinuxLoginIfNotEnabled: vi.fn(),
  updateLinuxLoginSettings: vi.fn(),
}))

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
      <button @click="$emit('change', 'statistics')">登录统计</button><slot /></div>`,
  },
  'a-tab-pane': slot,
  'a-statistic': { template: '<div><slot name="formatter" /></div>' },
  'a-progress': true,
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

  it('登录统计按范围聚合，点击时间段或失败来源回到带筛选的明细', async () => {
    const from = '2026-03-08T12:00:00.000Z'
    const to = '2026-03-08T12:04:59.999Z'
    api.getLinuxLoginStatistics.mockResolvedValue({
      configured: true, success: 10001, failure: 3,
      trend: [{ from, to, success: 10001, failure: 3 }],
      source_ips: [{ key: '192.0.2.1', label: '192.0.2.1', count: 3 }], hosts: [],
    })
    await open({ host_id: 7 })
    expect(api.getLinuxLoginStatistics).not.toHaveBeenCalled()
    await wrapper.get('select[aria-label="认证结果"]').setValue('success')
    await click(wrapper, '登录统计')
    await flushPromises()
    expect(api.getLinuxLoginStatistics.mock.calls[0][0]).toMatchObject({ host_id: 7 })
    expect(api.getLinuxLoginStatistics.mock.calls[0][0]).not.toHaveProperty('outcome')
    expect(wrapper.get('[aria-label="查看认证事件总数明细"]').text()).toBe('10004')
    const timeLink = wrapper.findAll('a').find((link) => link.text().includes('2026-03-08 08:00:00'))
    await timeLink.trigger('click')
    await flushPromises()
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
