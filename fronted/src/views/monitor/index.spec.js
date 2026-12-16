import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { checkPermission } from '@/directives/permission/permission'
import request from '@/util/request'
import Monitor from './index.vue'

vi.mock('@/util/keepAliveRefresh', () => ({ useKeepAliveRefreshLifecycle: vi.fn() }))
vi.mock('@/util/request', () => ({
  default: { get: vi.fn(), post: vi.fn(), patch: vi.fn(), del: vi.fn(), fileUpload: vi.fn() },
  getMediaUrl: vi.fn(),
}))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))

const response = (data) => ({ data: { code: 200, data } })
const result = (exitCode) => response({ status: exitCode === 0 ? 'success' : 'failed', exit_code: exitCode })
const originalGetComputedStyle = window.getComputedStyle.bind(window)
window.getComputedStyle = (element) => originalGetComputedStyle(element)

let wrapper
let router
let installStatus
let managedEnabled
let serviceStatus
let promTargets
let additionalExporters
let additionalHosts
function exporter() {
  return { id: 8, exporter_type: 'node_exporter', scrape_port: 9100, managed_enabled: managedEnabled, install_status: installStatus }
}

beforeEach(() => {
  checkPermission.mockReturnValue(false)
  installStatus = 'success'
  managedEnabled = true
  serviceStatus = () => Promise.resolve(result(4))
  promTargets = []
  additionalExporters = []
  additionalHosts = []
  request.get.mockImplementation((url, params) => {
    if (url === 'monitor/targets/exporter-options/') return Promise.resolve(response([{ name: 'node_exporter', default_port: 9100 }]))
    if (url === 'monitor/targets/prometheus/targets/') return Promise.resolve(response({ results: promTargets }))
    if (url === 'monitor/vmalert/status/') return Promise.resolve(response({
      process: { requested: 'evaluator-version', running: 'evaluator-version', healthy: true, store_dir: '/var/lib/evaluator' },
      published_version: 'release-1', loaded: true,
    }))
    if (url === 'monitor/targets/host-overview/') {
      return Promise.resolve(response({ count: 1 + additionalHosts.length, results: [{
        host_id: 7, host_name: 'host-129', host_ip: '10.25.66.129', host_agent_online: true,
        exporters: [exporter(), ...additionalExporters],
        ...(params?.exporter_type ? { ...exporter(), managed: true } : {}),
      }, ...additionalHosts] }))
    }
    if (url === 'monitor/targets/8/check-service-status/') return serviceStatus()
    if (url === 'monitor/targets/host-group-tree/') return Promise.resolve(response({ groups: [] }))
    return Promise.resolve(response({ results: [] }))
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
  vi.clearAllMocks()
})

const dashboardPath = '/monitor/alerting/dashboard'

async function mountPage(tab = 'managed-targets', query = {}) {
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: dashboardPath, component: Monitor }] })
  await router.push({ path: dashboardPath, query: { ...query, ...(tab ? { tab } : {}) } })
  wrapper = mount(Monitor, {
    attachTo: document.body,
    global: { plugins: [Antd, router], stubs: { FontAwesomeIcon: true, RouterLink: true } },
  })
  await flushPromises()
  return wrapper
}

describe('智能监控标签页链接', () => {
  it('直接打开 vmalert 链接显示加载状态，切换标签保留其他参数并可后退', async () => {
    await mountPage('vmalert', { from: 'rules' })
    expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('vmalert 评估器')
    expect(wrapper.get('[role="tabpanel"]:not([aria-hidden="true"])').text()).toContain('已加载')
    expect(wrapper.text()).toContain('release-1')
    expect(wrapper.findAll('button').some((button) => button.text().includes('上传 vmalert'))).toBe(false)

    await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '软件仓库').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tab: 'packages', from: 'rules' })
    expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('软件仓库')

    router.back()
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('vmalert')
    expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('vmalert 评估器')
  })

  it.each(['', 'unknown'])('未指定有效标签（%s）时打开 Prometheus 采集目标', async (tab) => {
    await mountPage(tab)
    expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('Prometheus 采集目标')
    expect(request.get.mock.calls.some(([url]) => url === 'monitor/vmalert/status/')).toBe(false)
  })
})

function deferred() {
  let resolve
  const promise = new Promise((done) => { resolve = done })
  return { promise, resolve }
}

describe('全部 Exporter 批量操作', () => {
  it('已卸载的目标可以重新安装并保留原目标记录', async () => {
    checkPermission.mockReturnValue(true)
    managedEnabled = false
    request.post.mockResolvedValue(response({ results: [{ id: 8, ok: true }] }))
    await mountPage()
    const button = wrapper.findAll('button').find((item) => item.text() === '安装 Exporter')
    expect(button.element.disabled).toBe(false)
    await button.trigger('click')
    const dialog = [...document.body.querySelectorAll('.ant-modal')].find((item) => item.textContent.includes('纳管并安装 Exporter'))
    expect(dialog.querySelector('input[value^="可安装"]').value).toBe('可安装 1 台，跳过 0 台')
    dialog.querySelector('.ant-modal-footer .ant-btn-primary').click()
    await flushPromises()
    expect(request.post).toHaveBeenCalledWith('monitor/targets/batch-create/', {
      host_ids: [7], exporter_type: 'node_exporter', scrape_port: 9100, install_now: true,
    }, null, expect.any(Object))
  })

  it('混选新主机和已卸载目标时通过同一请求安装', async () => {
    checkPermission.mockReturnValue(true)
    managedEnabled = false
    additionalHosts = [{ host_id: 9, host_name: 'new-host', host_agent_online: true, exporters: [] }]
    request.post.mockResolvedValue(response({ results: [{ id: 8, ok: true }] }))
    await mountPage()
    await wrapper.get('thead input[type=checkbox]').setValue(true)
    await wrapper.findAll('button').find((button) => button.text().startsWith('批量安装')).trigger('click')
    const dialog = [...document.body.querySelectorAll('.ant-modal')].find((item) => item.textContent.includes('纳管并安装 Exporter'))
    expect(dialog.querySelector('input[value^="可安装"]').value).toBe('可安装 2 台，跳过 0 台')
    dialog.querySelector('.ant-modal-footer .ant-btn-primary').click()
    await flushPromises()
    expect(request.post).toHaveBeenCalledWith('monitor/targets/batch-create/', {
      host_ids: [7, 9], exporter_type: 'node_exporter', scrape_port: 9100, install_now: true,
    }, null, expect.any(Object))
  })

  it.each(['pending', 'no-update'])('卸载任务未结束或缺少修改权限（%s）时不能重新安装', async (condition) => {
    managedEnabled = false
    if (condition === 'pending') installStatus = 'pending'
    checkPermission.mockImplementation((permission) => condition !== 'no-update' || permission !== 'monitor:update')
    await mountPage()
    expect(wrapper.findAll('button').find((item) => item.text() === '安装 Exporter').element.disabled).toBe(true)
  })

  it('仅启用 node_exporter 且所选主机已运行时，禁用行内和批量安装', async () => {
    checkPermission.mockReturnValue(true)
    serviceStatus = () => Promise.resolve(result(0))
    await mountPage()
    await wrapper.get('thead input[type=checkbox]').setValue(true)
    expect(wrapper.text()).toContain('运行中')
    const buttons = wrapper.findAll('button')
    expect(buttons.find((button) => button.text() === '安装 Exporter').element.disabled).toBe(true)
    expect(buttons.find((button) => button.text().startsWith('批量安装')).element.disabled).toBe(true)
  })

  it('混选已纳管和未纳管主机时，只向未纳管的在线主机下发安装', async () => {
    checkPermission.mockReturnValue(true)
    additionalHosts = [
      { host_id: 9, host_name: 'new-host', host_agent_online: true, exporters: [] },
      { host_id: 10, host_name: 'offline-host', host_agent_online: false, exporters: [] },
    ]
    request.post.mockResolvedValue(response({ results: [{ id: 9, ok: true }] }))
    await mountPage()
    await wrapper.get('thead input[type=checkbox]').setValue(true)
    await wrapper.findAll('button').find((button) => button.text().startsWith('批量安装')).trigger('click')
    const dialog = [...document.body.querySelectorAll('.ant-modal')].find((item) => item.textContent.includes('纳管并安装 Exporter'))
    expect(dialog.querySelector('input[value^="可安装"]').value).toBe('可安装 1 台，跳过 2 台')
    dialog.querySelector('.ant-modal-footer .ant-btn-primary').click()
    await flushPromises()
    expect(request.post).toHaveBeenCalledTimes(1)
    expect(request.post).toHaveBeenCalledWith('monitor/targets/batch-create/', {
      host_ids: [9], exporter_type: 'node_exporter', scrape_port: 9100, install_now: true,
    }, null, expect.any(Object))
  })

  it.each([
    ['停止', '批量停止 Exporter', 'batch-stop-service'],
    ['卸载', '批量下发卸载任务', 'batch-uninstall'],
  ])('点击%s后只发送预览中所选类型的目标 ID', async (action, title, endpoint) => {
    checkPermission.mockReturnValue(true)
    additionalExporters = [{ ...exporter(), id: 18, exporter_type: 'blackbox_exporter' }]
    additionalHosts = [{
      host_id: 99, host_name: 'offline-host', host_agent_online: false,
      exporters: [{ ...exporter(), id: 98, exporter_type: 'blackbox_exporter' }],
    }]
    request.post.mockResolvedValue(response({ results: [{ id: 18, ok: true }] }))
    await mountPage()
    await wrapper.get('thead input[type=checkbox]').setValue(true)
    const button = wrapper.findAll('button').find((candidate) => candidate.text().replace(/\s/g, '') === action)
    expect(button.element.disabled).toBe(false)
    await button.trigger('click')

    const dialog = [...document.body.querySelectorAll('.ant-modal')].find((item) => item.textContent.includes(title))
    const confirm = dialog.querySelector('.ant-modal-footer .ant-btn-primary')
    expect(confirm.disabled).toBe(true)
    expect(request.post).not.toHaveBeenCalled()
    dialog.querySelector('.ant-select-selector').dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await flushPromises()
    const option = [...document.body.querySelectorAll('.ant-select-item-option')]
      .find((item) => item.textContent.trim() === 'blackbox_exporter')
    option.click()
    await flushPromises()
    expect([...dialog.querySelectorAll('li')].map((item) => item.textContent)).toEqual(['host-129'])
    confirm.click()
    await flushPromises()
    expect(request.post).toHaveBeenCalledTimes(1)
    expect(request.post).toHaveBeenCalledWith(`monitor/targets/${endpoint}/`, { ids: [18] }, null, expect.any(Object))
  })
})

describe('Prometheus 采集目标', () => {
  it('点击第 2 页切换显示的目标，刷新后仍显示第 2 页', async () => {
    promTargets = Array.from({ length: 12 }, (_, index) => ({
      job: 'node', instance: `target-${index + 1}:9100`, health: 'up',
    }))
    await mountPage('prom-targets')
    const instances = () => wrapper.findAll('tbody tr[data-row-key]').map((row) => row.attributes('data-row-key'))
    const targetRequests = () => request.get.mock.calls.filter(([url]) => url === 'monitor/targets/prometheus/targets/')
    expect(instances()).toEqual(promTargets.slice(0, 10).map(({ instance }) => instance))
    const secondPage = promTargets.slice(10).map(({ instance }) => instance)

    await wrapper.get('.ant-pagination-item-2').trigger('click')
    expect(instances()).toEqual(secondPage)
    expect(targetRequests()).toHaveLength(1)

    await wrapper.get('.right-actions button.ant-btn').trigger('click')
    await flushPromises()
    expect(targetRequests()).toHaveLength(2)
    expect(instances()).toEqual(secondPage)
  })
})

describe('Exporter 安装状态', () => {
  it('卸载成功且服务不存在时显示未安装，摘要和类型筛选视图一致', async () => {
    managedEnabled = false
    await mountPage()
    expect(wrapper.text()).toContain('node_exporter:9100（未安装）')
    expect(wrapper.text()).not.toContain('服务不存在')

    wrapper.vm.exporterFilterType = 'node_exporter'
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('未安装')
    expect(wrapper.text()).not.toContain('服务不存在')

    serviceStatus = () => Promise.resolve(result(0))
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('运行中')
    expect(wrapper.text()).not.toContain('未安装')
  })

  it('安装期间显示进度，完成后等待新查询并展示真实服务状态', async () => {
    await mountPage()
    expect(wrapper.text()).toContain('服务不存在')
    const callsBefore = request.get.mock.calls.filter(([url]) => url.includes('check-service-status')).length

    installStatus = 'pending'
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('安装中')
    expect(wrapper.text()).not.toContain('服务不存在')
    expect(request.get.mock.calls.filter(([url]) => url.includes('check-service-status'))).toHaveLength(callsBefore)
    expect(wrapper.vm.exporterStatusInfo({ ...exporter(), managed_enabled: false }).text).toBe('卸载中')
    wrapper.vm.exporterFilterType = 'node_exporter'
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('安装中')
    expect(wrapper.text()).not.toContain('服务不存在')

    installStatus = 'success'
    const check = deferred()
    serviceStatus = () => check.promise
    const loading = wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('状态待确认')
    expect(wrapper.text()).not.toContain('运行中')
    check.resolve(result(0))
    await loading
    await flushPromises()
    expect(wrapper.text()).toContain('运行中')

    serviceStatus = () => Promise.resolve(result(4))
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('服务不存在')
  })

  it('忽略安装开始前晚返回的查询；新查询失败时不虚报运行中', async () => {
    const oldCheck = deferred()
    serviceStatus = () => oldCheck.promise
    await mountPage()
    installStatus = 'pending'
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('安装中')

    installStatus = 'success'
    serviceStatus = () => Promise.reject(new Error('offline'))
    await wrapper.vm.loadOverviewHosts()
    oldCheck.resolve(result(4))
    await flushPromises()
    expect(wrapper.text()).toContain('状态待确认')
    expect(wrapper.text()).not.toContain('服务不存在')
    expect(wrapper.text()).not.toContain('运行中')

    installStatus = 'failed'
    await wrapper.vm.loadOverviewHosts()
    await flushPromises()
    expect(wrapper.text()).toContain('安装失败')
  })

  it('安装期间手动查询的旧结果不能覆盖完成后的新结果', async () => {
    installStatus = 'pending'
    await mountPage()
    const oldCheck = deferred()
    serviceStatus = () => oldCheck.promise
    const manualCheck = wrapper.vm.handleCheckServiceStatus({ id: 8 })

    installStatus = 'success'
    serviceStatus = () => Promise.resolve(result(0))
    await wrapper.vm.loadOverviewHosts()
    oldCheck.resolve(result(4))
    await manualCheck
    await flushPromises()
    expect(wrapper.text()).toContain('运行中')
    expect(wrapper.text()).not.toContain('服务不存在')
  })
})
