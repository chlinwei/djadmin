import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import Antd from 'ant-design-vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/assets/application', () => ({
  batchDeleteApplication: vi.fn(() => Promise.resolve({ data: { data: null } })),
  controlApplicationDeployment: vi.fn((_id, action) => Promise.resolve({
    data: { data: {
      output: action === 'status' ? 'active' : '',
      runtime_status: action === 'status' ? 'running' : 'unknown',
    } },
  })),
  batchDeleteBusinessSystems: vi.fn(() => Promise.resolve({ data: { data: null } })),
  batchDeleteBusinessEnvironments: vi.fn(() => Promise.resolve({ data: { data: null } })),
  batchDeleteApplicationServices: vi.fn(() => Promise.resolve({ data: { data: null } })),
  batchDeleteClusterProfiles: vi.fn(() => Promise.resolve({ data: { data: null } })),
  batchDeleteApplicationDeployments: vi.fn(() => Promise.resolve({ data: { data: null } })),
  getBusinessSystemList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 1, name: '订单系统', code: 'order-system', deployment_count: 2 }], count: 1 } },
  })),
  getProjectList: vi.fn(() => Promise.resolve({
    data: { data: { results: [], count: 0 } },
  })),
  getBusinessEnvironmentList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 71, name: '生产环境', code: 'production', business_system: 1, business_system_name: '订单系统', service_count: 0, deployment_count: 0, enabled: true }], count: 1 } },
  })),
  getApplicationServiceList: vi.fn(() => Promise.resolve({
    data: { data: { results: [], count: 0 } },
  })),
  getClusterProfileList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 9, name: 'Redis 集群', code: 'redis', profile_type: 'builtin', cluster_type: 'redis', enabled: true }], count: 1 } },
  })),
  getApplicationDeploymentList: vi.fn(() => Promise.resolve({
    data: { data: { results: [
      { id: 1, instance_name: 'tomcat-prod', application_name: 'Tomcat', control_type: 'systemd' },
      { id: 2, instance_name: 'ha-prod', application_name: 'HA App', control_type: 'external_ha' },
    ], count: 2 } },
  })),
  getApplicationList: vi.fn(() => Promise.resolve({
    data: { data: { results: [{ id: 1, name: 'Tomcat', versions: [], enabled: true }], count: 1 } },
  })),
  SaveOrCreateApplication: vi.fn(async () => ({ data: { data: { id: 1 } } })),
  getApplicationVersionList: vi.fn(async () => ({ data: { data: { results: [], count: 0 } } })),
  saveApplicationVersion: vi.fn(async () => ({ data: { data: { id: 1, version: '1.0' } } })),
  batchDeleteApplicationVersions: vi.fn(),
}))

vi.mock('@/api/monitor', () => ({
  getLogProcessingRules: vi.fn(async () => ({ data: { data: { results: [] } } })),
  getLogCollectionFilterRules: vi.fn(async () => ({ data: { data: { results: [] } } })),
}))

vi.mock('@/store', () => ({
  default: { state: { user: { timezone: 'Asia/Shanghai' }, perms: [], role_codes: ['admin'] } },
}))

vi.mock('@/util/timezone', () => ({
  formatTimeWithTimezone: vi.fn((value) => value),
}))

vi.mock('@/util/deleteConfirm', () => ({
  openDeleteConfirm: vi.fn(),
}))

import * as applicationApi from '@/api/assets/application'
import ApplicationWorkspace from './ApplicationWorkspace.vue'
import ApplicationDialog from './Dialog.vue'
import VersionDialog from './VersionDialog.vue'
function mountWorkspace(props = {}, stubs = {}, router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: ApplicationWorkspace }],
})) {
  return mount(ApplicationWorkspace, {
    props,
    attachTo: document.body,
    global: {
      plugins: [Antd, router],
      stubs: {
        Dialog: true,
        VersionDialog: true,
        DeploymentDialog: true,
        ApplicationServiceDialog: true,
        ClusterProfileDialog: true,
        FontAwesomeIcon: true,
        ...stubs,
      },
      directives: {
        permission: () => {},
      },
    },
  })
}

async function clickTab(wrapper, label) {
  const tab = wrapper.findAll('.ant-tabs-tab').find((item) => item.text().includes(label))
  expect(tab).toBeTruthy()
  await tab.trigger('click')
  await flushPromises()
}

describe('ApplicationWorkspace tab switching', () => {
  it('creates an application and a version using real modal portals', async () => {
    const application = { id: 1, name: 'Tomcat', versions: [], enabled: true }
    const versionedApplication = { ...application, versions: [{ id: 1, version: '1.0' }] }
    applicationApi.getApplicationList
      .mockResolvedValueOnce({ data: { data: { results: [], count: 0 } } })
      .mockResolvedValueOnce({ data: { data: { results: [application], count: 1 } } })
      .mockResolvedValueOnce({ data: { data: { results: [versionedApplication], count: 1 } } })
    const wrapper = mountWorkspace({}, {
      Dialog: false, VersionDialog: false,
      transition: false, 'transition-group': false,
    })
    try {
      await flushPromises()
      wrapper.vm.openCurrentTabCreateDialog()
      await flushPromises()
      const applicationDialog = wrapper.findComponent(ApplicationDialog)
      Object.assign(applicationDialog.vm.form, { name: 'Tomcat', code: 'tomcat' })
      applicationDialog.vm.handleOk()
      await flushPromises()
      expect(applicationApi.SaveOrCreateApplication).toHaveBeenCalledTimes(1)
      wrapper.vm.openVersions(wrapper.vm.rows[0])
      await flushPromises()
      const versionDialog = wrapper.findComponent(VersionDialog)
      versionDialog.vm.versionForm.version = '1.0'
      await versionDialog.vm.saveVersion()
      await flushPromises()
      versionDialog.vm.$emit('update:open', false)
      await flushPromises()
      expect(applicationApi.saveApplicationVersion).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })

  it.each([
    ['集群模型', 'getClusterProfileList'],
    ['应用定义', 'getApplicationList'],
  ])('%s 输入暂停后自动搜索，清空后恢复列表', async (label, apiName) => {
    const wrapper = mountWorkspace()
    await flushPromises()
    await clickTab(wrapper, label)
    vi.useFakeTimers()
    try {
      const request = applicationApi[apiName]
      request.mockClear()
      await wrapper.find('input.ant-input').setValue('redis')
      expect(request).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(350)
      expect(request).toHaveBeenCalledTimes(1)
      expect(request).toHaveBeenLastCalledWith(expect.objectContaining({ search: 'redis', page: 1 }))
      await wrapper.get('.ant-input-clear-icon').trigger('click')
      expect(request).toHaveBeenLastCalledWith(expect.objectContaining({ search: '', page: 1 }))
      await vi.advanceTimersByTimeAsync(350)
      expect(request).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  beforeEach(() => {
    vi.clearAllMocks()
    applicationApi.getApplicationDeploymentList.mockResolvedValue({
      data: { data: { results: [
        { id: 1, instance_name: 'tomcat-prod', application_name: 'Tomcat', control_type: 'systemd' },
        {
          id: 2, instance_name: 'ha-prod', application_name: 'HA App', control_type: 'external_ha',
          enabled: false, runtime_status: 'error', runtime_status_output: 'Agent gRPC 通道未连接',
        },
      ], count: 2 } },
    })
    document.body.innerHTML = ''
  })

  it('switches tables and create action without component update errors', async () => {
    const wrapper = mountWorkspace()
    await flushPromises()

    expect(wrapper.text()).toContain('新增应用')
    expect(applicationApi.getApplicationList).toHaveBeenCalledTimes(1)

    await clickTab(wrapper, '集群模型')
    expect(wrapper.text()).toContain('新增自定义集群')
    expect(applicationApi.getClusterProfileList).toHaveBeenCalledTimes(1)

    await clickTab(wrapper, '应用定义')

    wrapper.unmount()
  })

  it('navigates to a separate template manager URL for the selected application', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: ApplicationWorkspace },
        { path: '/assets/applications/:applicationId/deployment-templates', name: '部署模板管理', component: { template: '<div />' } },
      ],
    })
    const wrapper = mountWorkspace({}, {}, router)
    await flushPromises()

    await wrapper.find('[data-manage-application-templates]').trigger('click')

    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/assets/applications/1/deployment-templates')

    wrapper.unmount()
  })

  it('displays cache and message queue category labels', async () => {
    applicationApi.getApplicationList.mockResolvedValueOnce({
      data: { data: { results: [
        { id: 2, name: 'Redis', category: 'cache', versions: [], enabled: true },
        { id: 3, name: 'IBM MQ', category: 'message_queue', versions: [], enabled: true },
      ], count: 2 } },
    })
    const wrapper = mountWorkspace()
    await flushPromises()

    const labels = wrapper.findAll('.ant-tag').map((tag) => tag.text())
    expect(labels).toContain('缓存')
    expect(labels).toContain('消息中间件')
    expect(labels).not.toContain('cache')
    expect(labels).not.toContain('message_queue')

    wrapper.unmount()
  })

  it('creates a cluster directly from a built-in profile', async () => {
    const wrapper = mountWorkspace()
    await flushPromises()
    await clickTab(wrapper, '集群模型')

    const actions = wrapper.findAllComponents({ name: 'ATooltip' }).filter(item => ['查看', '编辑'].includes(item.props('title')))
    expect(actions.map(item => item.props('title'))).toEqual(['查看'])
    await actions[0].find('button').trigger('click')
    const profileDialog = wrapper.findComponent({ name: 'ClusterProfileDialog' })
    expect(profileDialog.props()).toMatchObject({ open: true, profileId: 9, readOnly: true })
    profileDialog.vm.$emit('update:open', false)
    await wrapper.find('[data-create-cluster-profile]').trigger('click')
    const serviceDialog = wrapper.findComponent({ name: 'ApplicationServiceDialog' })
    expect(serviceDialog.props('open')).toBe(true)
    expect(serviceDialog.props('clusterProfileId')).toBe(9)

    serviceDialog.vm.$emit('saved')
    await flushPromises()
    expect(wrapper.findAll('.ant-tag').some((tag) => tag.text().includes('模型：'))).toBe(false)

    wrapper.unmount()
  })

})
