import { flushPromises, shallowMount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ServiceTreeNodeContent from './ServiceTreeNodeContent.vue'
import store from '@/store'
import {
  getApplicationService, getApplicationServiceLogConfig, getApplicationDeployment, getApplicationDeploymentList,
  getDeploymentRuntimeSnapshots, refreshApplicationDeploymentRuntimeStatus,
} from '@/api/assets/application'

const lifecycle = vi.hoisted(() => ({ start: null, stop: null }))
vi.mock('@/util/keepAliveRefresh', () => ({
  useKeepAliveRefreshLifecycle: (start, stop) => { lifecycle.start = start; lifecycle.stop = stop },
}))
vi.mock('vue-router', () => ({ useRouter: () => ({ resolve: vi.fn() }) }))
vi.mock('@/store', () => ({
  default: { state: { user: {}, perms: ['assets:applications:view'], role_codes: ['operator'] } },
}))
vi.mock('@/api/assets/host', () => ({ getHostById: vi.fn() }))
vi.mock('@/api/assets/application', () => ({
  getApplicationService: vi.fn(), getApplicationServiceLogConfig: vi.fn(),
  getApplicationDeployment: vi.fn(), getApplicationDeploymentList: vi.fn(),
  getApplicationDeploymentTemplate: vi.fn(),
  getApplicationServiceList: vi.fn(), getBusinessEnvironmentList: vi.fn(),
  getBusinessSystem: vi.fn(), getBusinessSystemList: vi.fn(), getProjectList: vi.fn(),
  getDeploymentRuntimeSnapshots: vi.fn(), refreshApplicationDeploymentRuntimeStatus: vi.fn(),
}))

const response = (data) => ({ data: { data } })
const scope = (id) => ({ nodeType: 'service', applicationServiceId: id, nodeTitle: `service-${id}` })
const deployment = (id, status = 'stopped', ageSeconds = 0) => ({
  id, instance_name: `instance-${id}`, runtime_status: status, enabled: true,
  runtime_status_output: `output-${status}`, last_status_check_time: new Date(Date.now() - ageSeconds * 1000).toISOString(),
})
const list = (items) => response({ results: items, totalPages: 1 })

describe('service-tree runtime snapshots', () => {
  let wrapper
  beforeEach(() => {
    vi.resetAllMocks()
    store.state.perms = ['assets:applications:view']
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    getApplicationService.mockImplementation((id) => Promise.resolve(response({ id, member_instances: [] })))
    getApplicationServiceLogConfig.mockResolvedValue(response({ logs: [] }))
    getApplicationDeploymentList.mockImplementation(({ application_service }) => Promise.resolve(list([deployment(application_service * 10)])))
  })
  afterEach(() => {
    wrapper?.unmount()
    vi.useRealTimers()
  })
  function mountNode(nodeScope = scope(1)) {
    wrapper = shallowMount(ServiceTreeNodeContent, {
      props: { scope: nodeScope },
      global: {
        plugins: [Antd], directives: { permission: () => {} }, renderStubDefaultSlot: true,
        stubs: { FontAwesomeIcon: true, ATooltip: { inheritAttrs: false, template: '<span><slot /></span>' } },
      },
    })
    lifecycle.start()
  }
  async function tick() {
    vi.advanceTimersByTime(60000)
    await flushPromises()
  }

  it('initially renders the saved state; a read-only user polls only snapshots once a minute', async () => {
    getDeploymentRuntimeSnapshots.mockResolvedValue(list([deployment(10, 'running')]))
    mountNode()
    await flushPromises()
    expect(wrapper.vm.descendants[0].runtime_status).toBe('stopped')
    vi.advanceTimersByTime(59999)
    expect(getDeploymentRuntimeSnapshots).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    await flushPromises()
    expect(getDeploymentRuntimeSnapshots.mock.calls).toEqual([[[10]]])
    expect(wrapper.vm.descendants[0].runtime_status).toBe('running')
    expect(getApplicationDeploymentList).toHaveBeenCalledTimes(1)
    expect(refreshApplicationDeploymentRuntimeStatus).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('状态检查中')
  })

  it('retains the snapshot after a read failure and stops treating stale running state as normal', async () => {
    getApplicationDeploymentList.mockResolvedValue(list([deployment(10, 'running', 125)]))
    getDeploymentRuntimeSnapshots.mockRejectedValueOnce(new Error('offline'))
    mountNode()
    await flushPromises()
    expect(wrapper.text()).toContain('运行正常')
    await tick()
    expect(wrapper.text()).toContain('状态读取失败')
    expect(wrapper.text()).toContain('状态过期（1）')
    expect(wrapper.text()).not.toContain('运行正常')
    expect(wrapper.vm.descendants[0].runtime_status_output).toBe('output-running')
  })

  it('manually checks only enabled deployments in scope and applies the returned status and timestamp', async () => {
    store.state.perms.push('assets:applications:update')
    getApplicationDeploymentList.mockResolvedValue(list([deployment(10), { ...deployment(11), enabled: false }]))
    const checked = deployment(10, 'running', 0)
    refreshApplicationDeploymentRuntimeStatus.mockResolvedValue(list([checked]))
    mountNode()
    await flushPromises()

    await wrapper.vm.refresh({ checkRuntime: true })
    expect(refreshApplicationDeploymentRuntimeStatus.mock.calls).toEqual([[[10]]])
    expect(wrapper.vm.descendants[0]).toMatchObject(checked)
    expect(wrapper.vm.descendants[1].runtime_status).toBe('stopped')
  })

  it('does not send a manual Agent request with only view permission', async () => {
    mountNode()
    await flushPromises()
    await wrapper.vm.refresh({ checkRuntime: true })
    expect(getApplicationDeploymentList).toHaveBeenCalledTimes(2)
    expect(refreshApplicationDeploymentRuntimeStatus).not.toHaveBeenCalled()
  })

  it('ignores a previous node response and stops polling while inactive', async () => {
    let finish
    getDeploymentRuntimeSnapshots.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    mountNode()
    await flushPromises()
    await tick()
    await wrapper.setProps({ scope: scope(2) })
    await flushPromises()
    finish(list([deployment(10, 'running')]))
    await flushPromises()
    expect(wrapper.vm.descendants.map(({ id, runtime_status }) => [id, runtime_status])).toEqual([[20, 'stopped']])
    lifecycle.stop()
    await tick()
    expect(getDeploymentRuntimeSnapshots).toHaveBeenCalledTimes(1)
  })

  it('shows the complete operating-system version from reactive host snapshots instead of deployment version', async () => {
    mountNode()
    await flushPromises()
    await wrapper.setProps({
      hostSnapshots: [{ id: 100, os_type: 'Red Hat Enterprise Linux', os_version: '8.10 (Ootpa)', system: { hostname: 'node-100' } }],
    })
    const column = wrapper.vm.columns.find((item) => item.key === 'host_os_version')
    expect(column.title).toBe('操作系统')
    expect(column.width).toBe(300)
    expect(column.customRender({ record: { host_id: '100', version: '1.0' } })).toBe('Red Hat Enterprise Linux 8.10 (Ootpa)')
    expect(column.customRender({ record: { host: 100 } })).toBe('Red Hat Enterprise Linux 8.10 (Ootpa)')
    expect(column.customRender({ record: { host: 999 } })).toBe('-')
    expect(wrapper.vm.columns.some((item) => item.key === 'version')).toBe(false)
    expect(wrapper.vm.columns.find((item) => item.key === 'deployment_action')).toBeUndefined()
    expect(wrapper.vm.tableWidth).toBe(1460)
    await wrapper.setProps({ hostSnapshots: [{ id: 100, os_version: null, system: { hostname: 'node-100' } }] })
    expect(column.customRender({ record: { host: 100 } })).toBe('-')
    await wrapper.setProps({ hostSnapshots: [{ id: 100, os_type: 'Ubuntu', os_version: '24.04 LTS' }] })
    expect(column.customRender({ record: { host: 100 } })).toBe('Ubuntu 24.04 LTS')
    await wrapper.setProps({ hostSnapshots: [{ id: 100, os_version: '8.10 (Ootpa)' }] })
    expect(column.customRender({ record: { host: 100 } })).toBe('8.10 (Ootpa)')
  })

  it.each([undefined, 'redis', 'ha'])('shows the deployment HA metric only for HA clusters (%s)', async (clusterType) => {
    getApplicationDeployment.mockResolvedValue(response({
      ...deployment(10, 'running'), ha_role: 'unknown', cluster_type: clusterType,
    }))
    mountNode({ nodeType: 'deployment', deploymentId: 10 })
    await flushPromises()
    expect(wrapper.vm.metrics.some((item) => item.label === '主备状态')).toBe(clusterType === 'ha')
    expect(wrapper.vm.metrics.some((item) => item.label === '运行状态')).toBe(true)
    expect(wrapper.vm.metrics.some((item) => item.label === '监听端口')).toBe(false)
    expect(wrapper.text()).not.toContain('监听端口')
    expect(wrapper.find('.metric-band').classes()).toContain('metric-band--instance')
    expect(wrapper.findAll('.metric-item')).toHaveLength(clusterType === 'ha' ? 2 : 1)
    if (clusterType === 'ha') {
      expect(wrapper.vm.metrics.find((item) => item.label === '主备状态').value).toBe('未知')
    } else {
      expect(wrapper.text()).not.toContain('未知')
    }
  })

  it('keeps template port descriptions on the logical-service page', async () => {
    getApplicationService.mockResolvedValue(response({
      id: 1, member_instances: [], ports: [{ name: 'main', protocol: 'tcp', port: 8080 }],
    }))
    mountNode()
    await flushPromises()
    expect(wrapper.text()).toContain('监听端口')
    expect(wrapper.text()).toContain('main · TCP 8080')
    expect(wrapper.find('.metric-band').classes()).not.toContain('metric-band--instance')
  })
})
