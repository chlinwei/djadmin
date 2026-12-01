import { flushPromises, mount } from '@vue/test-utils'
import Antd, { message } from 'ant-design-vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { init } from 'echarts'
import PrometheusChart from './PrometheusChart.vue'

vi.mock('echarts', () => ({ init: vi.fn() }))

const chart = {
  resize: vi.fn(),
  setOption: vi.fn(),
  dispose: vi.fn(),
  containPixel: vi.fn(),
  convertToPixel: vi.fn(),
}
const previousFullscreen = Object.getOwnPropertyDescriptor(document, 'fullscreenElement')
let fullscreenElement
let wrapper
let panel
let notifyPlotResize
const observe = vi.fn()
const disconnect = vi.fn()

function changeFullscreen(element) {
  fullscreenElement = element
  document.dispatchEvent(new Event('fullscreenchange'))
}

beforeEach(() => {
  vi.clearAllMocks()
  init.mockReturnValue(chart)
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback) { notifyPlotResize = callback }
    observe(element) { observe(element) }
    disconnect() { disconnect() }
  })
  fullscreenElement = null
  Object.defineProperty(document, 'fullscreenElement', { configurable: true, get: () => fullscreenElement })
  wrapper = mount(PrometheusChart, {
    global: { plugins: [Antd] },
    props: { resultData: { result: [
      { metric: { instance: 'host-a' }, values: [[1700000000, '10']] },
      { metric: { instance: 'host-b' }, values: [[1700000000, '20']] },
    ] } },
  })
  panel = wrapper.element
})

afterEach(() => {
  wrapper.unmount()
  if (previousFullscreen) Object.defineProperty(document, 'fullscreenElement', previousFullscreen)
  else delete document.fullscreenElement
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

it('resizes the same chart on entry and Esc while retaining the selected series', async () => {
  panel.requestFullscreen = vi.fn(async () => changeFullscreen(panel))
  const legends = wrapper.findAll('.prometheus-legend-item')
  await legends[0].trigger('click')

  const tooltip = wrapper.getComponent({ name: 'ATooltip' })
  expect(tooltip.props('placement')).toBe('top')
  expect(tooltip.props('getPopupContainer')()).toBe(panel)
  await wrapper.get('button[aria-label="全屏显示"]').trigger('click')
  await flushPromises()
  expect(panel.requestFullscreen).toHaveBeenCalledTimes(1)
  expect(wrapper.get('button[aria-label="退出全屏"]').isVisible()).toBe(true)
  notifyPlotResize()
  expect(chart.resize).toHaveBeenCalledTimes(1)

  changeFullscreen(null)
  await flushPromises()
  expect(wrapper.get('button[aria-label="全屏显示"]').isVisible()).toBe(true)
  notifyPlotResize()
  expect(chart.resize).toHaveBeenCalledTimes(2)
  expect(init).toHaveBeenCalledTimes(1)
  expect(legends[1].classes()).toContain('is-hidden')
})

it('resizes the plot after the returned series add a legend without a window resize', async () => {
  const { resultData } = wrapper.props()
  await wrapper.setProps({ resultData: { result: [] } })
  const plot = wrapper.get('.time-range-chart-canvas').element
  expect(observe).toHaveBeenCalledWith(plot)

  const measurements = []
  chart.resize.mockImplementationOnce(() => measurements.push(plot.clientHeight))
  await wrapper.setProps({ resultData })
  expect(wrapper.findAll('.prometheus-legend-item')).toHaveLength(2)
  Object.defineProperty(plot, 'clientHeight', { value: 330 })
  notifyPlotResize()

  expect(measurements).toEqual([330])
  expect(init).toHaveBeenCalledTimes(1)
})

it('reports when the browser refuses fullscreen without changing the button state', async () => {
  const notify = vi.spyOn(message, 'error').mockImplementation(() => {})
  panel.requestFullscreen = vi.fn().mockRejectedValue(new Error('用户拒绝'))
  await wrapper.get('button[aria-label="全屏显示"]').trigger('click')
  await flushPromises()
  expect(notify).toHaveBeenCalledWith('切换全屏失败：用户拒绝')
  expect(wrapper.get('button[aria-label="全屏显示"]').isVisible()).toBe(true)
  expect(chart.resize).not.toHaveBeenCalled()
})

async function prepareSelection() {
  const start = 1700000000000
  await wrapper.setProps({ timeWindow: [start, start + 600000] })
  chart.containPixel.mockReturnValue(true)
  chart.convertToPixel.mockImplementation((_, value) => (value - start) / 1000)
  const plot = wrapper.get('.time-range-chart-canvas')
  Object.defineProperty(plot.element, 'clientHeight', { value: 400 })
  plot.element.setPointerCapture = vi.fn()
  return (type, x, button = 0) => plot.trigger(type, {
    pointerType: 'mouse', pointerId: 1, clientX: x, clientY: 100, button,
  })
}

it.each([
  [180, 420],
  [420, 180],
])('draws the selected interval without moving the chart (%s to %s)', async (from, to) => {
  const pointer = await prepareSelection()
  chart.setOption.mockClear()
  await pointer('pointerdown', from)
  await pointer('pointermove', to)
  const selection = wrapper.get('.time-range-chart-selection').element
  expect(selection.style.left).toBe('180px')
  expect(selection.style.width).toBe('240px')
  expect(selection.style.height).toBe('310px')
  expect(chart.setOption).not.toHaveBeenCalled()
  expect(wrapper.emitted('select-range')).toBeUndefined()
  await pointer('pointerup', to)
  expect(wrapper.emitted('select-range')).toEqual([[[1700000180000, 1700000420000]]])
  expect(wrapper.find('.time-range-chart-selection').exists()).toBe(false)
})

it('does not select on right click, a click without dragging, or a cancelled drag', async () => {
  const pointer = await prepareSelection()
  await pointer('pointerdown', 300, 2)
  await pointer('pointerup', 420, 2)
  await pointer('pointerdown', 300)
  await pointer('pointerup', 301)
  await pointer('pointerdown', 300)
  await pointer('pointermove', 420)
  await pointer('pointercancel', 420)
  expect(wrapper.emitted('select-range')).toBeUndefined()
  expect(wrapper.find('.time-range-chart-selection').exists()).toBe(false)
})

it('clips a drag released outside the plot to the visible time window', async () => {
  const pointer = await prepareSelection()
  await pointer('pointerdown', 420)
  await pointer('pointermove', 800)
  expect(wrapper.get('.time-range-chart-selection').element.style.width).toBe('180px')
  await pointer('pointerup', 800)
  expect(wrapper.emitted('select-range')).toEqual([[[1700000420000, 1700000600000]]])
})
