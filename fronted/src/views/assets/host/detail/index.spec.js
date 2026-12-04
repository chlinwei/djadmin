import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { init } from 'echarts'
import { getHostById, refreshHostInfo } from '@/api/assets/host/index.js'
import { queryPrometheusRange } from '@/api/monitor'
import { checkPermission } from '@/directives/permission/permission'
import HostDetail from './index.vue'
import HostMetricChart from './components/HostMetricChart.vue'

vi.mock('echarts', () => ({ init: vi.fn() }))
vi.mock('@/api/assets/host/index.js', () => ({ getHostById: vi.fn(), refreshHostInfo: vi.fn() }))
vi.mock('@/api/monitor', () => ({ queryPrometheusRange: vi.fn() }))
vi.mock('@/api/sys/sysconfig', () => ({ getConfigByKey: vi.fn(), CONFIG_KEYS: {} }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn(() => false) }))
vi.mock('@/store', () => ({ default: { state: { user: { timezone: 'Asia/Shanghai' } } } }))
vi.mock('./components/HostServiceTree.vue', () => ({ default: { template: '<div />' } }))

let wrapper

afterEach(() => {
    wrapper?.unmount()
    vi.unstubAllGlobals()
    checkPermission.mockReturnValue(false)
})

it.each([
    [['security:linux-login:view'], false],
    [['assets:hosts:view', 'security:linux-login:view'], true],
])('shows the SSH audit link only with both read permissions (%j)', async (perms, visible) => {
    checkPermission.mockImplementation((code) => perms.includes(code))
    getHostById.mockResolvedValue({ data: { code: 200, data: { id: 7 } } })
    const router = createRouter({ history: createMemoryHistory(), routes: [
        { path: '/host/:id', component: HostDetail },
        { path: '/sys/security/linux-login', component: { template: '<div />' } },
    ] })
    await router.push('/host/7')
    wrapper = mount({
        components: { HostDetail },
        template: '<KeepAlive><HostDetail /></KeepAlive>',
    }, { global: { plugins: [Antd, router], stubs: ['FontAwesomeIcon'] } })
    await flushPromises()
    const link = wrapper.find('a[href="/sys/security/linux-login?host_id=7"]')
    expect(link.exists()).toBe(visible)
})

it('queries all performance charts for the same selected window only on release', async () => {
    const chart = { setOption: vi.fn(), resize: vi.fn(), dispose: vi.fn(), containPixel: () => true }
    chart.convertToPixel = (_, time) => (time - originalStart) / 6000
    let originalStart
    init.mockReturnValue(chart)
    vi.stubGlobal('ResizeObserver', class {
        observe() {}
        disconnect() {}
    })
    getHostById.mockResolvedValue({ data: {
        code: 200,
        data: { id: 1, ip: '192.0.2.1', monitors: [{ name: 'node_exporter', enabled: true }] },
    } })
    refreshHostInfo.mockResolvedValue({ data: { code: 200, data: {} } })
    queryPrometheusRange.mockResolvedValue({ data: { data: { result: [] } } })
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/host/:id', component: HostDetail }] })
    await router.push('/host/1')
    wrapper = mount({
        components: { HostDetail },
        template: '<KeepAlive><HostDetail /></KeepAlive>',
    }, { global: { plugins: [Antd, router], stubs: ['FontAwesomeIcon'] } })
    await flushPromises()
    await wrapper.get('[role="tab"][id$="-tab-performance"]').trigger('click')
    await flushPromises()

    const charts = wrapper.findAllComponents(HostMetricChart)
    expect(charts.length).toBeGreaterThan(1)
    const [start, end] = charts[0].props('timeWindow')
    originalStart = start
    const selected = [start + (end - start) / 4, start + (end - start) * 3 / 4].map(Math.round)
    queryPrometheusRange.mockClear()
    const plot = charts[0].get('.time-range-chart-canvas')
    plot.element.setPointerCapture = vi.fn()
    const pointer = (type, x) => plot.trigger(type, {
        pointerType: 'mouse', pointerId: 1, clientX: x, clientY: 100, button: 0,
    })
    await pointer('pointerdown', 150)
    await pointer('pointermove', 450)
    expect(charts[0].find('.time-range-chart-selection').exists()).toBe(true)
    expect(queryPrometheusRange).not.toHaveBeenCalled()

    await pointer('pointerup', 450)
    await flushPromises()
    expect(queryPrometheusRange).toHaveBeenCalledTimes(charts.length)
    const requestedWindows = queryPrometheusRange.mock.calls.map(([params]) => [Date.parse(params.start), Date.parse(params.end)])
    expect(requestedWindows).toEqual(charts.map(() => selected))
    expect(charts.map((component) => component.props('timeWindow'))).toEqual(charts.map(() => selected))
    expect(wrapper.getComponent({ name: 'ARangePicker' }).props('value').map(Number)).toEqual(selected)
})
