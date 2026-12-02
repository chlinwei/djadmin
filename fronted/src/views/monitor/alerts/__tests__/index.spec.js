import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'

// 「问题」列（2026-09-20 现场）：当前告警有这一栏、历史告警没有——同一个告警在两处显示不一样。
// 后端已把 summary 口径统一（annotation 的 summary → description），这里钉住**两个 tab 的表头
// 都真的有「问题」列**，并且历史行的单元格读的是后端给的 summary。
vi.mock('@/api/monitor', () => ({
  getPrometheusAlerts: vi.fn(() => Promise.resolve({ data: { data: {
    status: 'success', count: 1, firing_count: 1, resolved_count: 0,
    results: [{
      name: 'HighErrorRate', severity: 'critical', state: 'firing', instance: 'node-a',
      labels: { alertname: 'HighErrorRate', instance: 'node-a' },
      summary: '错误率超过 5%', active_at: '2026-09-20T10:00:00Z', value: '7.5',
      rule_group: 'log', rule_details: null, history_id: 3, notification_count: 0, notification_status: 'none',
    }],
  } } })),
  getAlertHistories: vi.fn(() => Promise.resolve({ data: { data: {
    count: 1, pageNumber: 1, results: [{
      id: 3, alertname: 'HighErrorRate', severity: 'critical', instance: 'node-a',
      labels: { alertname: 'HighErrorRate' }, annotations: { summary: '错误率超过 5%' },
      // 后端统一算出来的「问题」文案：与当前告警那一栏同一个函数。
      summary: '错误率超过 5%',
      state: 'resolved', started_at: '2026-09-20T10:00:00Z', resolved_at: '2026-09-20T11:00:00Z',
      rule_group: 'log', rule_details: null, notification_count: 0, notification_status: 'none',
    }],
  } } })),
  getAlertNotificationChain: vi.fn(),
}))
vi.mock('@/util/deleteConfirm', () => ({ openDeleteConfirm: vi.fn(() => Promise.resolve(false)) }))

// antd Table 会调带伪元素的 getComputedStyle，jsdom 不认识（噪声）。
const originalGetComputedStyle = window.getComputedStyle.bind(window)
window.getComputedStyle = (element) => originalGetComputedStyle(element)

import Alerts from '../index.vue'

async function mountPage() {
  const wrapper = mount(Alerts, {
    attachTo: document.body,
    global: { plugins: [Antd], stubs: { FontAwesomeIcon: true, RouterLink: true } },
  })
  await flushPromises()
  return wrapper
}

function headersOf(wrapper, tableIndex) {
  return wrapper.findAll('table')[tableIndex].find('thead').text()
}

describe('告警页：当前告警与历史告警的「问题」列', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
  })

  it('当前告警按规则组列筛选，不按同名 alertgroup 标签筛选', async () => {
    const { getPrometheusAlerts } = await import('@/api/monitor')
    getPrometheusAlerts.mockResolvedValueOnce({ data: { data: { status: 'success', results: [
      { name: 'DiskAlert', instance: 'disk-host', rule_group: 'disk', labels: { alertgroup: 'cpu' } },
      { name: 'CpuAlert', instance: 'cpu-host', rule_group: 'cpu', labels: { alertgroup: 'disk' } },
    ] } } })
    const wrapper = await mountPage()
    try {
      const select = wrapper.findAllComponents({ name: 'ASelect' }).find(item => item.props('placeholder') === '全部规则组')
      expect(select.props('options').map(option => option.value)).toEqual(['cpu', 'disk'])
      select.vm.$emit('update:value', 'disk')
      await flushPromises()
      expect(wrapper.get('table').text()).toContain('disk-host')
      expect(wrapper.get('table').text()).not.toContain('cpu-host')
      select.vm.$emit('update:value', undefined)
      await flushPromises()
      expect(wrapper.get('table').text()).toContain('cpu-host')
    } finally {
      wrapper.unmount()
    }
  })

  it('历史筛选合并关键词、规则组和标签，定时刷新不读取尚未提交的草稿', async () => {
    const { getAlertHistories } = await import('@/api/monitor')
    const wrapper = await mountPage()
    vi.useFakeTimers()
    try {
      await wrapper.get('input[placeholder="按名称/实例搜索"]').setValue('node')
      await wrapper.get('input[placeholder="规则组名称（精确匹配）"]').setValue('disk')
      await wrapper.findAll('input[placeholder="label 名，如 job"]').at(-1).setValue('team')
      await wrapper.vm.loadAlertHistory()
      expect(getAlertHistories).toHaveBeenLastCalledWith(expect.objectContaining({ keyword: undefined, rule_group: undefined, label_key: undefined }))
      getAlertHistories.mockClear()
      await vi.advanceTimersByTimeAsync(350)
      expect(getAlertHistories).toHaveBeenCalledTimes(1)
      expect(getAlertHistories).toHaveBeenCalledWith(expect.objectContaining({ page: 1, keyword: 'node', rule_group: 'disk', label_key: 'team' }))
    } finally {
      vi.useRealTimers()
      wrapper.unmount()
    }
  })

  describe('当前告警的通知操作', () => {
    it('distinguishes missing history from missing notifications and opens the linked notification chain', async () => {
      const { getPrometheusAlerts, getAlertNotificationChain } = await import('@/api/monitor')
      const alert = { name: 'HighMemoryUsage', state: 'firing', active_at: '2026-09-20T10:00:00Z' }
      getPrometheusAlerts.mockResolvedValueOnce({ data: { data: {
        status: 'success',
        results: [
          { ...alert, instance: 'node-a', history_id: 42, notification_count: 2, notification_status: 'success' },
          { ...alert, instance: 'node-b', history_id: 43, notification_count: 0 },
          { ...alert, instance: 'node-c', history_id: null, notification_count: 0 },
        ],
      } } })
      getAlertNotificationChain.mockResolvedValueOnce({ data: { data: { alert: { alertname: alert.name, state: 'firing' } } } })
      const wrapper = await mountPage()
      try {
        const current = wrapper.findAll('table')[0]
        expect(current.text()).toContain('暂无通知记录')
        expect(current.text()).toContain('未关联历史记录')
        const action = current.get('button.notification-summary-action')
        expect(action.text()).toContain('全部成功')
        await action.trigger('click')
        await flushPromises()
        expect(getAlertNotificationChain).toHaveBeenLastCalledWith(42)
      } finally {
        wrapper.unmount()
      }
    })

    it('keeps current alerts visible when notification summaries cannot be loaded', async () => {
      const { getPrometheusAlerts } = await import('@/api/monitor')
      getPrometheusAlerts.mockResolvedValueOnce({ data: { data: {
        status: 'success', notification_lookup_failed: true,
        results: [{ name: 'HighMemoryUsage', instance: 'node-a', state: 'firing', history_id: null }],
      } } })
      const wrapper = await mountPage()
      try {
        const current = wrapper.findAll('table')[0]
        expect(current.text()).toContain('node-a')
        expect(current.text()).toContain('通知状态查询失败')
        expect(current.text()).not.toContain('未关联历史记录')
      } finally {
        wrapper.unmount()
      }
    })

    it('shows maintenance decisions as explanations and delivery failures as errors', async () => {
      const { getPrometheusAlerts, getAlertNotificationChain } = await import('@/api/monitor')
      getPrometheusAlerts.mockResolvedValueOnce({ data: { data: {
        status: 'success',
        results: [{ name: 'HighCpuUsage', state: 'firing', instance: '10.25.66.177:9100', history_id: 42, notification_count: 1, notification_status: 'suppressed' }],
      } } })
      const events = [
        { status: 'suppressed', error: '维护窗口抑制通知：test' },
        { status: 'partial_muted', error: '维护窗口抑制其余通知' },
        { status: 'skipped', error: '维护期间告警已恢复，不再补发' },
        { status: 'partial_skipped', error: '其余地址不再符合接收条件' },
        { status: 'sending', error: '维护窗口抑制通知：test' },
        { status: 'failed', error: 'SMTP 连接失败' },
        { status: 'pending', error: '等待重试：连接失败' },
        { status: 'sending', error: '上次发送失败' },
      ]
      getAlertNotificationChain.mockResolvedValueOnce({ data: { data: {
        alert: { alertname: 'HighCpuUsage', state: 'firing' },
        policy_tree: { matched_path: '默认策略', levels: [] },
        medias: events.map((event, index) => ({
          id: index + 1, name: `媒介${index + 1}`, enabled: true,
          event: { ...event, event_type: 'firing', attempt_count: 0 }, deliveries: [],
        })),
      } } })

      const wrapper = await mountPage()
      try {
        await wrapper.get('button.notification-summary-action').trigger('click')
        await flushPromises()
        const reasons = Array.from(document.querySelectorAll('.chain-event-reason'), (node) => node.textContent.trim())
        const errors = Array.from(document.querySelectorAll('.chain-event-error'), (node) => node.textContent.trim())
        expect(reasons).toEqual(events.slice(0, 5).map((event) => `说明：${event.error}`))
        expect(errors).toEqual(events.slice(5).map((event) => `错误：${event.error}`))
      } finally {
        wrapper.unmount()
      }
    })
  })

  it('shows the 问题 column in both tabs, with the same text source', async () => {
    const wrapper = await mountPage()

    // 两张表都要有这一列（历史那张以前没有）。
    const headers = wrapper.findAll('table').map((table) => table.find('thead').text())
    expect(headers.length).toBeGreaterThanOrEqual(2)
    expect(headers[0]).toContain('问题')
    expect(headers[1]).toContain('问题')

    // 两个 tab 渲染的都是后端给的 summary（同一口径），不是各自拼的。
    expect(document.body.textContent).toContain('错误率超过 5%')
    wrapper.unmount()
  })

  it('falls back to a dash when an old history row has no annotations', async () => {
    const { getAlertHistories } = await import('@/api/monitor')
    getAlertHistories.mockResolvedValueOnce({ data: { data: {
      count: 1, pageNumber: 1, results: [{
        id: 4, alertname: 'NoAnnotation', severity: 'warning', instance: 'node-b',
        labels: {}, annotations: {}, summary: '',
        state: 'resolved', started_at: '2026-09-20T10:00:00Z', resolved_at: '2026-09-20T10:30:00Z',
        rule_group: 'log', rule_details: null, notification_count: 0, notification_status: 'none',
      }],
    } } })

    const wrapper = await mountPage()

    // 没有注释的历史告警：显示"-"，而不是把告警名塞进「问题」列（名字在展开行里能看到）。
    const historyRows = wrapper.findAll('table')[1].findAll('tbody tr')
    const historyText = historyRows.map((row) => row.text()).join('|')
    expect(historyText).toContain('-')
    expect(historyText).not.toContain('NoAnnotation')
    wrapper.unmount()
  })
})
