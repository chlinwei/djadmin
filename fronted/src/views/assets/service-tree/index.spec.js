import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/assets/application', () => ({
  batchDeleteBusinessSystems: vi.fn(() => Promise.resolve({ data: { data: null } })),
  batchDeleteApplicationServices: vi.fn(() => Promise.resolve({ data: { data: { results: [{ id: 21, ok: true }] } } })),
}))

vi.mock('@/util/deleteConfirm', () => ({
  openDeleteConfirm: vi.fn(),
}))

vi.mock('echarts', () => ({
  init: vi.fn(() => ({ setOption: vi.fn(), resize: vi.fn(), dispose: vi.fn() })),
}))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn(() => true) }))

import * as applicationApi from '@/api/assets/application'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { init as initChart } from 'echarts'
import ServiceTreePage from './index.vue'
import { checkPermission } from '@/directives/permission/permission'

let panelObserver
beforeEach(() => {
  checkPermission.mockReturnValue(true)
  initChart.mockClear()
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback) {
      this.callback = callback
      this.observe = vi.fn()
      this.disconnect = vi.fn()
      panelObserver = this
    }
  })
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function mockChartSize(width = 400, height = 220) {
  const size = { width, height }
  for (const [property, dimension] of [['clientWidth', 'width'], ['clientHeight', 'height']]) {
    const getter = Object.getOwnPropertyDescriptor(Element.prototype, property).get
    vi.spyOn(Element.prototype, property, 'get').mockImplementation(function () {
      return this.classList.contains('service-tree-right-chart') ? size[dimension] : getter.call(this)
    })
  }
  return size
}

const ServiceTreeStub = {
  name: 'ServiceTree',
  emits: ['select', 'stats-change'],
  template: '<div class="service-tree-stub" />',
  methods: { refresh: vi.fn() },
}
const ServiceTreeNodeContentStub = {
  name: 'ServiceTreeNodeContent',
  props: ['scope'],
  emits: ['navigate', 'edit-business-system', 'delete-business-system', 'edit-service', 'delete-service'],
  template: '<div class="node-content-stub" />',
  methods: { refresh: vi.fn() },
}

it.each([true, false])('toolbar refresh uses the existing runtime check permission (%s)', async (allowed) => {
  checkPermission.mockImplementation((permission) => permission !== 'assets:applications:update' || allowed)
  const wrapper = await mountPage()
  try {
    const refresh = ServiceTreeNodeContentStub.methods.refresh
    refresh.mockClear()
    await wrapper.findAll('button').find((button) => button.text() === '刷新').trigger('click')
    await flushPromises()
    expect(refresh.mock.calls).toEqual(allowed ? [[{ checkRuntime: true }]] : [[]])
  } finally {
    wrapper.unmount()
  }
})
const BusinessSystemDialogStub = {
  name: 'BusinessSystemDialog',
  props: ['open', 'systemId', 'initialProjectId', 'readOnly'],
  template: '<div class="business-system-dialog-stub" />',
}
const ApplicationServiceDialogStub = {
  name: 'ApplicationServiceDialog',
  props: ['open', 'serviceId', 'initialBusinessSystemId', 'initialEnvironmentId', 'readOnly'],
  template: '<div class="application-service-dialog-stub" />',
}
const ServiceDependencyWorkspaceStub = {
  name: 'ServiceDependencyWorkspace',
  props: ['scope'],
  template: '<div class="dependency-workspace-stub" />',
  methods: { refresh: vi.fn() },
}

async function mountPage(query = {}, { keepAlive = false } = {}) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/assets/service-tree', component: ServiceTreePage },
      { path: '/other', component: { template: '<div />' } },
    ],
  })
  router.push({ path: '/assets/service-tree', query })
  await router.isReady()
  return mount(keepAlive ? {
    template: '<router-view v-slot="{ Component }"><keep-alive><component :is="Component" /></keep-alive></router-view>',
  } : ServiceTreePage, {
    global: {
      plugins: [Antd, router],
      stubs: {
        ServiceTree: ServiceTreeStub,
        ServiceTreeNodeContent: ServiceTreeNodeContentStub,
        BusinessSystemDialog: BusinessSystemDialogStub,
        ApplicationServiceDialog: ApplicationServiceDialogStub,
        ServiceDependencyWorkspace: ServiceDependencyWorkspaceStub,
        FontAwesomeIcon: true,
      },
      directives: {
        permission: () => {},
      },
    },
  })
}

describe('service-tree capacity charts', () => {
  it('waits for positive width and height, then initializes with the latest data on layout resize', async () => {
    const size = mockChartSize(0, 0)
    const wrapper = await mountPage()
    await flushPromises()
    wrapper.findComponent(ServiceTreeStub).vm.$emit('stats-change', {
      cpuRows: [{ name: 'API', value: 12 }], memoryRows: [], totalCpu: 12,
    })
    await flushPromises()
    expect(initChart).not.toHaveBeenCalled()
    size.width = 400
    panelObserver.callback()
    await flushPromises()
    expect(initChart).not.toHaveBeenCalled()
    size.height = 220
    panelObserver.callback()
    await flushPromises()
    expect(initChart).toHaveBeenCalledTimes(2)
    const charts = initChart.mock.results.map((result) => result.value)
    expect(charts[0].setOption.mock.calls.at(-1)[0].series[0].data).toEqual([{ name: 'API', value: 12 }])
    charts.forEach((chart) => chart.resize.mockClear())
    size.width = 0
    panelObserver.callback()
    expect(charts.every((chart) => chart.resize.mock.calls.length === 0)).toBe(true)
    size.width = 500
    panelObserver.callback()
    expect(initChart).toHaveBeenCalledTimes(2)
    expect(charts.every((chart) => chart.resize.mock.calls.length === 1)).toBe(true)
    wrapper.unmount()
    expect(charts.every((chart) => chart.dispose.mock.calls.length === 1)).toBe(true)
  })

  it('does not draw hidden service/deployment or dependency panels and redraws when statistics return', async () => {
    mockChartSize()
    const wrapper = await mountPage({ application_service_id: '21' })
    await flushPromises()
    const tree = wrapper.findComponent(ServiceTreeStub)
    tree.vm.$emit('stats-change', { cpuRows: [], memoryRows: [] })
    await flushPromises()
    panelObserver.callback()
    expect(initChart).not.toHaveBeenCalled()
    tree.vm.$emit('select', { nodeType: 'deployment', applicationServiceId: 21, deploymentId: 31 })
    await flushPromises()
    expect(initChart).not.toHaveBeenCalled()
    tree.vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()
    expect(initChart).toHaveBeenCalledTimes(2)
    const charts = initChart.mock.results.map((result) => result.value)
    charts.forEach((chart) => { chart.setOption.mockClear(); chart.resize.mockClear() })
    await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '依赖关系').trigger('click')
    tree.vm.$emit('stats-change', { cpuRows: [{ name: 'Latest', value: 8 }], memoryRows: [] })
    await flushPromises()
    panelObserver.callback()
    expect(charts.every((chart) => chart.setOption.mock.calls.length === 0 && chart.resize.mock.calls.length === 0)).toBe(true)
    await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '服务信息').trigger('click')
    await flushPromises()
    expect(initChart).toHaveBeenCalledTimes(2)
    expect(charts[0].setOption.mock.calls.at(-1)[0].series[0].data).toEqual([{ name: 'Latest', value: 8 }])
    wrapper.unmount()
  })

  it('pauses drawing while cached and redraws latest data on activation without recreating charts', async () => {
    mockChartSize()
    const wrapper = await mountPage({}, { keepAlive: true })
    await flushPromises()
    const tree = wrapper.findComponent(ServiceTreeStub)
    const observer = panelObserver
    expect(initChart).toHaveBeenCalledTimes(2)
    const charts = initChart.mock.results.map((result) => result.value)
    await wrapper.vm.$router.push('/other')
    await flushPromises()
    charts.forEach((chart) => { chart.setOption.mockClear(); chart.resize.mockClear() })
    tree.vm.$emit('stats-change', { cpuRows: [{ name: 'Cached', value: 6 }], memoryRows: [] })
    await flushPromises()
    observer.callback()
    expect(charts.every((chart) => chart.setOption.mock.calls.length === 0 && chart.resize.mock.calls.length === 0)).toBe(true)
    expect(charts.every((chart) => chart.dispose.mock.calls.length === 0)).toBe(true)
    await wrapper.vm.$router.push('/assets/service-tree')
    await flushPromises()
    expect(initChart).toHaveBeenCalledTimes(2)
    expect(charts[0].setOption.mock.calls.at(-1)[0].series[0].data).toEqual([{ name: 'Cached', value: 6 }])
    expect(charts.every((chart) => chart.resize.mock.calls.length > 0)).toBe(true)
    wrapper.unmount()
    expect(charts.every((chart) => chart.dispose.mock.calls.length === 1)).toBe(true)
  })

  it('opens dependencies in the existing tree scope and unmounts status-checking details while hidden', async () => {
    const wrapper = await mountPage()
    const tree = wrapper.findComponent(ServiceTreeStub)
    tree.vm.$emit('select', { nodeType: 'service', applicationServiceId: 21, businessSystemId: 10, environment: 3 })
    await flushPromises()
    const tabs = wrapper.findAll('[role="tab"]')
    await tabs.find((tab) => tab.text() === '依赖关系').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ServiceTreeNodeContentStub).exists()).toBe(false)
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).props('scope').applicationServiceId).toBe(21)
    expect(wrapper.findComponent(ServiceTreeStub).vm).toBe(tree.vm)
    await tabs.find((tab) => tab.text() === '服务信息').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).exists()).toBe(false)
    expect(wrapper.findComponent(ServiceTreeNodeContentStub).props('scope').applicationServiceId).toBe(21)
    wrapper.unmount()
  })
  it('refreshes the new scope instead of requesting the deleted service', async () => {
    const wrapper = await mountPage()
    await flushPromises()
    const tree = wrapper.findComponent(ServiceTreeStub)
    const content = wrapper.findComponent(ServiceTreeNodeContentStub)
    tree.vm.$emit('select', { nodeType: 'service', applicationServiceId: 21, nodeTitle: '订单 API' })
    await flushPromises()
    const scopes = []
    ServiceTreeNodeContentStub.methods.refresh.mockImplementation(function () {
      scopes.push(this.scope.nodeType)
    })
    try {
      content.vm.$emit('delete-service', { id: 21, name: '订单 API' })
      await flushPromises()
      await openDeleteConfirm.mock.calls.at(-1)[0].onConfirm()
      expect(scopes).toEqual(['all'])
      expect(content.props('scope').nodeType).toBe('all')
    } finally {
      ServiceTreeNodeContentStub.methods.refresh.mockReset()
      wrapper.unmount()
    }
  })

  describe('service-tree panel layout', () => {
    async function mountSizedPage(width = 1200) {
      const wrapper = await mountPage()
      Object.defineProperty(wrapper.find('.service-tree-page').element, 'clientWidth', { configurable: true, value: width })
      panelObserver.callback()
      await flushPromises()
      return wrapper
    }

    it('enlarges and restores the manual width, clamping keyboard changes to available space', async () => {
      const wrapper = await mountSizedPage()
      const divider = wrapper.get('[role="separator"]')
      expect(divider.attributes('aria-valuenow')).toBe('260')
      await divider.trigger('keydown', { key: 'ArrowRight' })
      expect(divider.attributes('aria-valuenow')).toBe('280')
      await wrapper.get('[aria-label="放大面板"]').trigger('click')
      expect(divider.attributes('aria-valuenow')).toBe('640')
      await wrapper.get('[aria-label="还原宽度"]').trigger('click')
      expect(divider.attributes('aria-valuenow')).toBe('280')
      await divider.trigger('keydown', { key: 'End' })
      await divider.trigger('keydown', { key: 'ArrowRight' })
      expect(divider.attributes('aria-valuenow')).toBe('640')
      Object.defineProperty(wrapper.find('.service-tree-page').element, 'clientWidth', { value: 800 })
      panelObserver.callback()
      await flushPromises()
      expect(divider.attributes('aria-valuenow')).toBe('424')
      await divider.trigger('keydown', { key: 'Home' })
      await divider.trigger('keydown', { key: 'ArrowLeft' })
      expect(divider.attributes('aria-valuenow')).toBe('260')
      wrapper.unmount()
      expect(panelObserver.disconnect).toHaveBeenCalled()
    })

    it('hides without remounting the tree or losing the selected scope and width', async () => {
      const wrapper = await mountSizedPage()
      const tree = wrapper.findComponent(ServiceTreeStub)
      tree.vm.$emit('select', { nodeType: 'service', applicationServiceId: 21, nodeTitle: '订单 API' })
      await wrapper.get('[role="separator"]').trigger('keydown', { key: 'ArrowRight' })
      await wrapper.get('[aria-label="收起树面板"]').trigger('click')
      expect(wrapper.get('#service-tree-navigation').attributes('style')).toContain('display: none')
      expect(wrapper.find('[role="separator"]').exists()).toBe(false)
      expect(wrapper.findComponent(ServiceTreeStub).vm).toBe(tree.vm)
      expect(wrapper.findComponent(ServiceTreeNodeContentStub).props('scope').applicationServiceId).toBe(21)
      await wrapper.get('[aria-label="展开树面板"]').trigger('click')
      expect(wrapper.findComponent(ServiceTreeStub).vm).toBe(tree.vm)
      expect(wrapper.get('[role="separator"]').attributes('aria-valuenow')).toBe('280')
      wrapper.unmount()
    })

    it('drags with pointer capture, bounds width, and releases capture on unmount', async () => {
      const wrapper = await mountSizedPage()
      const divider = wrapper.get('[role="separator"]')
      divider.element.setPointerCapture = vi.fn()
      divider.element.hasPointerCapture = vi.fn(() => true)
      divider.element.releasePointerCapture = vi.fn()
      await divider.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 260 })
      expect(divider.element.setPointerCapture).toHaveBeenCalledWith(1)
      await divider.trigger('pointermove', { pointerId: 1, clientX: 400 })
      expect(divider.attributes('aria-valuenow')).toBe('400')
      await divider.trigger('pointermove', { pointerId: 1, clientX: 2000 })
      expect(divider.attributes('aria-valuenow')).toBe('640')
      await divider.trigger('pointerup', { pointerId: 1 })
      expect(divider.element.releasePointerCapture).toHaveBeenCalledWith(1)
      await divider.trigger('pointermove', { pointerId: 1, clientX: 300 })
      expect(divider.attributes('aria-valuenow')).toBe('640')
      await divider.trigger('pointerdown', { button: 0, pointerId: 2, clientX: 640 })
      wrapper.unmount()
      expect(divider.element.releasePointerCapture).toHaveBeenCalledWith(2)
    })
  })

  it('preserves pie charts while showing deduplicated totals and explaining overlapping groups', async () => {
    mockChartSize()
    const wrapper = await mountPage()
    await flushPromises()
    const tree = wrapper.findComponent(ServiceTreeStub)
    tree.vm.$emit('stats-change', {
      cpuRows: [{ name: 'API', value: 12 }, { name: 'DB', value: 12 }],
      memoryRows: [{ name: 'API', value: 16 }, { name: 'DB', value: 16 }],
      totalCpu: 12, totalMemory: 16,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('去重总 CPU 12.00 核')
    expect(wrapper.text()).toContain('去重总内存 16.00 GB')
    expect(wrapper.text()).toContain('组间可能重叠')
    expect(wrapper.text()).toContain('饼图百分比以各组容量之和为分母')
    const charts = initChart.mock.results.slice(-2).map((result) => result.value)
    for (const [index, values] of [[0, [12, 12]], [1, [16, 16]]]) {
      const option = charts[index].setOption.mock.calls.at(-1)[0]
      expect(option.series[0].type).toBe('pie')
      expect(option.series[0].radius).toEqual(['40%', '72%'])
      expect(option.series[0].data).toEqual([
        { name: 'API', value: values[0] }, { name: 'DB', value: values[1] },
      ])
      expect(option.tooltip.formatter({ name: 'API', value: values[0], percent: 50 })).toContain('归集占比 50%')
    }
    tree.vm.$emit('stats-change', { cpuRows: [], memoryRows: [], totalCpu: 0, totalMemory: 0 })
    await flushPromises()
    expect(charts[0].setOption.mock.calls.at(-1)[0].series[0].data).toEqual([])
    expect(wrapper.text()).toContain('去重总 CPU 0.00 核')
    wrapper.unmount()
  })
})

describe('service-tree/index.vue 业务系统 CRUD 入口', () => {
  it.each([
    [[], true, true],
    [['assets:service-tree:manage'], false, true],
    [['assets:applications:update'], true, true],
    [['assets:service-tree:manage', 'assets:applications:update'], false, false],
  ])('将查看或编辑模式传给共享配置表单：%j', async (actions, businessReadOnly, serviceReadOnly) => {
    checkPermission.mockImplementation(code => code.endsWith(':view') || actions.includes(code))
    const wrapper = await mountPage()
    try {
      const content = wrapper.findComponent(ServiceTreeNodeContentStub)
      content.vm.$emit('edit-business-system', { id: 7 })
      await flushPromises()
      expect(wrapper.findComponent(BusinessSystemDialogStub).props()).toMatchObject({ open: true, systemId: 7, readOnly: businessReadOnly })
      content.vm.$emit('edit-service', { id: 21 })
      await flushPromises()
      expect(wrapper.findComponent(ApplicationServiceDialogStub).props()).toMatchObject({ open: true, serviceId: 21, readOnly: serviceReadOnly })
    } finally { wrapper.unmount() }
  })
  it('全部业务/项目节点显示新增业务系统按钮，其他节点隐藏', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    expect(wrapper.text()).toContain('新增业务系统')

    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', {
      nodeType: 'businessSystem', businessSystemId: 7, businessSystemName: '订单系统', nodeTitle: '订单系统',
    })
    await flushPromises()
    expect(wrapper.text()).not.toContain('新增业务系统')

    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', {
      nodeType: 'project', projectId: 5, nodeTitle: '示例项目',
    })
    await flushPromises()
    expect(wrapper.text()).toContain('新增业务系统')
  })

  it('新增业务系统在项目节点下会预填所属项目，其余场景不预填', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    const createButton = wrapper.findAll('button').find((btn) => btn.text().includes('新增业务系统'))
    await createButton.trigger('click')
    await flushPromises()
    let dialog = wrapper.findComponent(BusinessSystemDialogStub)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('systemId')).toBeNull()
    expect(dialog.props('initialProjectId')).toBeNull()

    await dialog.vm.$emit('update:open', false)
    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', { nodeType: 'project', projectId: 5, nodeTitle: '示例项目' })
    await flushPromises()
    await wrapper.findAll('button').find((btn) => btn.text().includes('新增业务系统')).trigger('click')
    await flushPromises()
    dialog = wrapper.findComponent(BusinessSystemDialogStub)
    expect(dialog.props('systemId')).toBeNull()
    expect(dialog.props('initialProjectId')).toBe(5)
  })

  it('子内容触发编辑事件后打开对话框并回填 systemId', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    await wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('edit-business-system', { id: 7, name: '订单系统' })
    await flushPromises()

    const dialog = wrapper.findComponent(BusinessSystemDialogStub)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('systemId')).toBe(7)
  })

  it('子内容触发删除事件后调用删除确认，确认后请求删除接口并刷新树', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    await wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('delete-business-system', { id: 7, name: '订单系统' })
    await flushPromises()

    expect(openDeleteConfirm).toHaveBeenCalledWith(expect.objectContaining({
      title: '删除业务系统',
      items: ['订单系统'],
    }))

    const { onConfirm } = openDeleteConfirm.mock.calls.at(-1)[0]
    await onConfirm()

    expect(applicationApi.batchDeleteBusinessSystems).toHaveBeenCalledWith([7])
  })
})

describe('service-tree/index.vue 逻辑服务 CRUD 入口', () => {
  it('全部业务/项目/业务系统/环境节点显示新增逻辑服务按钮，service/deployment 节点隐藏', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    expect(wrapper.text()).toContain('新增逻辑服务')

    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', {
      nodeType: 'businessSystem', businessSystemId: 7, businessSystemName: '订单系统', nodeTitle: '订单系统',
    })
    await flushPromises()
    expect(wrapper.text()).toContain('新增逻辑服务')

    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', {
      nodeType: 'service', applicationServiceId: 21, nodeTitle: '订单 API',
    })
    await flushPromises()
    expect(wrapper.text()).not.toContain('新增逻辑服务')
  })

  it('新增逻辑服务按当前树选中的业务系统/环境预填', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    await wrapper.findComponent(ServiceTreeStub).vm.$emit('select', {
      nodeType: 'environment', businessSystemId: 7, businessSystemName: '订单系统', environment: 72, environmentName: '测试环境', nodeTitle: '测试环境',
    })
    await flushPromises()
    await wrapper.findAll('button').find((btn) => btn.text().includes('新增逻辑服务')).trigger('click')
    await flushPromises()

    const dialog = wrapper.findComponent(ApplicationServiceDialogStub)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('serviceId')).toBeNull()
    expect(dialog.props('initialBusinessSystemId')).toBe(7)
    expect(dialog.props('initialEnvironmentId')).toBe(72)
  })

  it('子内容触发编辑事件后打开对话框并回填 serviceId', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    await wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('edit-service', { id: 21, name: '订单 API' })
    await flushPromises()

    const dialog = wrapper.findComponent(ApplicationServiceDialogStub)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('serviceId')).toBe(21)
  })

  it('子内容触发删除事件后调用删除确认，确认后请求删除接口并刷新树', async () => {
    const wrapper = await mountPage()
    await flushPromises()

    await wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('delete-service', { id: 21, name: '订单 API' })
    await flushPromises()

    expect(openDeleteConfirm).toHaveBeenCalledWith(expect.objectContaining({
      title: '删除逻辑服务',
      summary: expect.stringContaining('永久删除该服务所有档位的数据流（data stream）、底层索引及全部日志'),
      items: ['订单 API'],
    }))

    const { onConfirm } = openDeleteConfirm.mock.calls.at(-1)[0]
    await onConfirm()

    expect(applicationApi.batchDeleteApplicationServices).toHaveBeenCalledWith([21])
  })

  it('服务清理失败时保留选中服务并将失败抛给公共确认流程', async () => {
    const wrapper = await mountPage({ application_service_id: '21', service_name: '订单 API' })
    await flushPromises()
    const failure = new Error('agent offline，请重试')
    applicationApi.batchDeleteApplicationServices.mockRejectedValueOnce(failure)
    const refresh = ServiceTreeStub.methods.refresh
    refresh.mockClear()
    wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('delete-service', { id: 21, name: '订单 API' })
    await flushPromises()
    const options = openDeleteConfirm.mock.calls.at(-1)[0]
    expect(options.summary).toContain('共享实例')
    expect(options.summary).toContain('原始日志文件保留')
    await expect(options.onConfirm()).rejects.toThrow('agent offline')
    expect(refresh).toHaveBeenCalled()
    expect(wrapper.findComponent(ServiceTreeNodeContentStub).props('scope').applicationServiceId).toBe(21)
    wrapper.unmount()
  })
})

describe('service-tree/index.vue 深链定位', () => {
  it.each([
    { nodeType: 'project', projectId: 1, projectName: '项目', nodeTitle: '项目' },
    { nodeType: 'businessSystem', projectId: 1, businessSystemId: 7, nodeTitle: '订单系统' },
    { nodeType: 'environment', businessSystemId: 7, environment: 72, nodeTitle: '测试环境' },
    { nodeType: 'environment', businessSystemId: 7, environment: null, nodeTitle: '未配置环境' },
    { nodeType: 'service', applicationServiceId: 21, businessSystemId: 7, environment: 72, nodeTitle: '订单 API' },
    { nodeType: 'deployment', applicationServiceId: 21, deploymentId: 31, nodeTitle: '订单实例' },
  ])('restores selected $nodeType and dependency panel from the updated URL', async (scope) => {
    let wrapper = await mountPage({ unrelated: 'keep' })
    wrapper.findComponent(ServiceTreeStub).vm.$emit('select', scope)
    await flushPromises()
    await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '依赖关系').trigger('click')
    await flushPromises()
    const query = { ...wrapper.vm.$router.currentRoute.value.query }
    expect(query).toMatchObject({ node_type: scope.nodeType, panel: 'dependencies', unrelated: 'keep' })
    wrapper.unmount()

    wrapper = await mountPage(query)
    await flushPromises()
    expect(wrapper.findComponent(ServiceTreeNodeContentStub).exists()).toBe(false)
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).props('scope')).toMatchObject(scope)
    wrapper.unmount()
  })

  it('updates location for detail navigation and removes stale IDs when returning to the root', async () => {
    const wrapper = await mountPage({ application_service_id: '21', service_name: '订单 API' })
    wrapper.findComponent(ServiceTreeNodeContentStub).vm.$emit('navigate', {
      nodeType: 'businessSystem', businessSystemId: 7, nodeTitle: '订单系统',
    })
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.query).toMatchObject({ node_type: 'businessSystem', business_system_id: '7' })
    expect(wrapper.vm.$router.currentRoute.value.query.application_service_id).toBeUndefined()
    wrapper.findComponent(ServiceTreeStub).vm.$emit('select', { nodeType: 'all', nodeTitle: '全部业务' })
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.query).toEqual({})
    wrapper.unmount()
  })

  it('keeps temporary root filters when synchronizing a panel change', async () => {
    const wrapper = await mountPage()
    const scope = { nodeType: 'all', nodeTitle: '全部业务', projectIds: [1], environmentIds: [72] }
    wrapper.findComponent(ServiceTreeStub).vm.$emit('select', scope)
    await flushPromises()
    await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '依赖关系').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).props('scope')).toEqual(scope)
    wrapper.unmount()
  })

  it('applies changed links on the same cached page but ignores other routes', async () => {
    const wrapper = await mountPage()
    await wrapper.vm.$router.push({
      path: '/assets/service-tree',
      query: { application_service_id: '22', panel: 'dependencies' },
    })
    await flushPromises()
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).props('scope').applicationServiceId).toBe(22)
    await wrapper.vm.$router.push({ path: '/other', query: { application_service_id: '99' } })
    await flushPromises()
    expect(wrapper.findComponent(ServiceDependencyWorkspaceStub).props('scope').applicationServiceId).toBe(22)
    wrapper.unmount()
  })

  it('带 application_service_id query 挂载时直接定位到该服务节点', async () => {
    const wrapper = await mountPage({
      application_service_id: '21',
      service_name: '订单 API',
      business_system_id: '7',
      environment_id: '72',
      environment_name: '测试环境',
    })
    await flushPromises()
    // 内容面板收到的 scope 应是 service 节点（树的选中态由 scopeKey 反推，用同一份 scope）。
    const scope = wrapper.findComponent(ServiceTreeNodeContentStub).props('scope')
    expect(scope).toEqual(expect.objectContaining({
      nodeType: 'service',
      applicationServiceId: 21,
      nodeTitle: '订单 API',
      businessSystemId: 7,
      environment: 72,
      environmentName: '测试环境',
    }))
    wrapper.unmount()
  })

  it('无 query 挂载保持默认全部业务节点', async () => {
    const wrapper = await mountPage()
    await flushPromises()
    const scope = wrapper.findComponent(ServiceTreeNodeContentStub).props('scope')
    expect(scope.nodeType).toBe('all')
    wrapper.unmount()
  })
})
