import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { getAlertHistory, queryPrometheusInstant, queryPrometheusRange } from '@/api/monitor'
import Explore from './index.vue'
import PrometheusChart from './components/PrometheusChart.vue'

vi.mock('@/api/monitor', () => ({
  getAlertHistory: vi.fn(),
  queryPrometheusInstant: vi.fn(),
  queryPrometheusRange: vi.fn(),
}))
vi.mock('@/store', () => ({ default: { state: { user: { timezone: 'Asia/Shanghai' } } } }))
vi.mock('@/util/request', () => ({ getServerUrl: () => '' }))
vi.mock('./components/PromQLEditor.vue', () => ({
  default: { props: ['modelValue', 'completionRemoteUrl'], template: '<div />' },
}))
vi.mock('./components/PrometheusChart.vue', () => ({
  default: { props: ['timeWindow'], emits: ['select-range'], template: '<div />' },
}))

describe('Explore result pagination', () => {
  const path = '/monitor/alerting/explore'
  async function createExploreRouter(location = path) {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path, component: Explore }] })
    await router.push(location)
    return router
  }
  let wrapper

  afterEach(() => {
    wrapper?.unmount()
    vi.restoreAllMocks()
  })

  it('renders without undefined pagination and paginates query results locally', async () => {
    const warn = vi.spyOn(console, 'warn')
    queryPrometheusInstant.mockResolvedValue({
      data: { data: {
        result_type: 'vector',
        result: Array.from({ length: 25 }, (_, index) => ({
          metric: { instance: `host-${index}` },
          value: [1700000000, String(index)],
        })),
      } },
    })
    wrapper = mount(Explore, {
      global: { plugins: [Antd, await createExploreRouter()] },
    })
    await flushPromises()

    const table = wrapper.findComponent({ name: 'ATable' })
    expect(table.props('pagination')).toMatchObject({ current: 1, pageSize: 10, total: 0 })
    expect(warn.mock.calls.some((args) => args.some((arg) =>
      String(arg).includes('was accessed during render but is not defined'),
    ))).toBe(false)

    wrapper.vm.queryText = 'up'
    await wrapper.vm.runQuery()
    await flushPromises()
    expect(table.props('pagination').total).toBe(25)
    expect(wrapper.findAll('tr.ant-table-row')).toHaveLength(10)

    await wrapper.find('.ant-pagination-next button').trigger('click')
    await flushPromises()
    expect(table.props('pagination').current).toBe(2)
    expect(queryPrometheusInstant).toHaveBeenCalledTimes(1)
    expect(wrapper.find('tr.ant-table-row').text()).toContain('instance=host-10')

    table.vm.$emit('change', { current: 2, pageSize: 20 })
    await flushPromises()
    expect(wrapper.findAll('tr.ant-table-row')).toHaveLength(5)

    await wrapper.vm.runQuery()
    await flushPromises()
    expect(table.props('pagination')).toMatchObject({ current: 1, pageSize: 20, total: 25 })
    expect(wrapper.findAll('tr.ant-table-row')).toHaveLength(20)
  })

  it('loads the alert snapshot and runs its graph around the stored trigger instant', async () => {
    const query = 'up{instance="vm-example:9100"} == 0'
    getAlertHistory.mockResolvedValueOnce({ data: { data: {
      started_at: '2026-01-15T10:00:00+08:00', rule_snapshot: { query },
    } } })
    queryPrometheusRange.mockResolvedValueOnce({ data: { data: { result_type: 'matrix', result: [] } } })
    const router = await createExploreRouter(`${path}?alert_id=372`)
    wrapper = mount(Explore, { global: { plugins: [Antd, router] } })
    await flushPromises()
    expect(getAlertHistory).toHaveBeenLastCalledWith('372')
    expect(wrapper.vm.queryMode).toBe('range')
    expect(queryPrometheusRange).toHaveBeenCalledTimes(1)
    expect(queryPrometheusRange).toHaveBeenLastCalledWith({
      query, start: '2026-01-15T01:30:00.000Z', end: '2026-01-15T02:30:00.000Z', step: '30s',
    })
  })

  it('does not execute a graph when the historical rule is unavailable', async () => {
    queryPrometheusRange.mockClear()
    getAlertHistory.mockResolvedValueOnce({ data: { data: { started_at: '2026-01-15T02:00:00Z' } } })
    wrapper = mount(Explore, { global: { plugins: [Antd, await createExploreRouter(`${path}?alert_id=373`)] } })
    await flushPromises()
    expect(wrapper.text()).toContain('告警缺少规则表达式或触发时间')
    expect(queryPrometheusRange).not.toHaveBeenCalled()
  })

  it('updates the picker and queries the narrower selected interval once on release', async () => {
    const query = 'up'
    queryPrometheusRange.mockClear()
    queryPrometheusRange.mockResolvedValue({ data: { data: { result_type: 'matrix', result: [] } } })
    getAlertHistory.mockResolvedValueOnce({ data: { data: {
      started_at: '2026-01-15T10:00:00+08:00', rule_snapshot: { query },
    } } })
    wrapper = mount(Explore, { global: { plugins: [Antd, await createExploreRouter(`${path}?alert_id=372`)] } })
    await flushPromises()
    const graph = wrapper.getComponent(PrometheusChart)
    const selected = ['2026-01-15T01:45:00Z', '2026-01-15T02:00:00Z'].map(Date.parse)
    graph.vm.$emit('select-range', selected)
    await flushPromises()

    expect(queryPrometheusRange).toHaveBeenCalledTimes(2)
    expect(queryPrometheusRange).toHaveBeenLastCalledWith({
      query, start: '2026-01-15T01:45:00.000Z', end: '2026-01-15T02:00:00.000Z', step: '30s',
    })
    expect(wrapper.findAll('.ant-picker-input input').map(({ element }) => element.value)).toEqual([
      '2026-01-15 09:45:00', '2026-01-15 10:00:00',
    ])
    expect(graph.props('timeWindow')).toEqual(selected)
  })

  it('rejects repeated IDs instead of loading an ambiguous alert', async () => {
    getAlertHistory.mockClear()
    queryPrometheusRange.mockClear()
    const router = await createExploreRouter(`${path}?alert_id=372&alert_id=373`)
    wrapper = mount(Explore, { global: { plugins: [Antd, router] } })
    await flushPromises()
    expect(wrapper.text()).toContain('无效的告警历史 ID')
    expect(getAlertHistory).not.toHaveBeenCalled()
    expect(queryPrometheusRange).not.toHaveBeenCalled()
  })
})
