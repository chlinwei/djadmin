import { describe, it, expect, vi, beforeEach } from 'vitest'
import { defineComponent, h, KeepAlive, reactive, ref } from 'vue'
import { mount, shallowMount } from '@vue/test-utils'

const routerPush = vi.hoisted(() => vi.fn())
const useIntegratedRouter = vi.hoisted(() => ({ value: false }))

vi.mock('@/api/assets/host/index.js', () => ({
  batchDeleteHost: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
  getHostById: vi.fn(() =>
    Promise.resolve({
      data: {
        code: 200,
        data: {
          id: 101,
          instance_name: 'pvg-esb4-201',
          ip: '10.25.66.201',
          group: 1,
          port: 22,
          remark: '',
        },
      },
    })
  ),
  getHostList: vi.fn(() => Promise.resolve({ data: { code: 200, data: { results: [], count: 0 } } })),
  getHostRetirements: vi.fn(() => Promise.resolve({ data: { code: 200, data: { results: [] } } })),
  getHostStatistics: vi.fn(() => Promise.resolve({ data: { code: 200, data: {
    environments: [{ id: 9, name: '生产' }, { id: 12, name: '测试' }],
  } } })),
  batchRefreshHostInfo: vi.fn(() => Promise.resolve({ data: { code: 200, data: { hosts: [] } } })),
  saveOrCreateHost: vi.fn(() => Promise.resolve({ data: { code: 200, msg: 'success' } })),
  installAgents: vi.fn(() => Promise.resolve({ data: { code: 200, data: { automation_job_id: 1, jobs: [1] } } })),
}))

vi.mock('@/api/assets/agentPackage.js', () => ({
  listAgentPackages: vi.fn(() => Promise.resolve({ data: { code: 200, data: { items: [] } } })),
  uploadAgentPackage: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
  downloadAgentPackage: vi.fn(() => Promise.resolve({ data: new Blob() })),
  batchDeleteAgentPackages: vi.fn(() => Promise.resolve({ data: { code: 200, data: { count: 0, results: [] } } })),
}))

vi.mock('@/api/assets/hostgroup/index.js', () => ({
  getHostGroupTree: vi.fn(() => Promise.resolve({ data: { code: 200, data: [] } })),
  getHostGroupById: vi.fn(() => Promise.resolve({ data: { code: 200, data: { id: 7, name: 'testing', host_count: 0 } } })),
  batchDeleteHostGroups: vi.fn(() => Promise.resolve({ data: { code: 200, data: { results: [{ id: 7, ok: true }] } } })),
}))

vi.mock('@/util/deleteConfirm', async (importOriginal) => ({
  ...await importOriginal(),
  openDeleteConfirm: vi.fn(),
}))

vi.mock('@/api/assets/credential/index.js', () => ({
  getCredentailList: vi.fn(() =>
    Promise.resolve({
      data: {
        code: 200,
        data: {
          results: [
            { id: 1, name: 'esb', username: 'esb', port: 22 },
            { id: 2, name: 'common', username: 'root', port: 22 },
          ],
        },
      },
    })
  ),
}))

vi.mock('@/api/sys/sysconfig.js', () => ({
  getConfigByKey: vi.fn(() => Promise.resolve({ data: { value: '5' } })),
  CONFIG_KEYS: {
    HOST_MANAGE_REFRESH_INTERVAL_SECONDS: 'sys.assets.host.manage.refresh_interval_seconds',
  },
}))

vi.mock('@/api/user/index.js', () => ({
  getToken: vi.fn(() => 'test-token'),
}))

vi.mock('@/util/request', () => ({
  getWebSocketBaseUrl: vi.fn(() => 'ws://localhost:8000'),
  // index.vue 挂载时会经 api/assets/application 拉环境列表，缺 default 导出会让 onMounted 直接抛错。
  default: {
    get: vi.fn(() => Promise.resolve({ data: { code: 200, data: { results: [], count: 0 } } })),
    post: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
    patch: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
    put: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
    del: vi.fn(() => Promise.resolve({ data: { code: 200, data: {} } })),
  },
}))

vi.mock('@/util/timezone', () => ({
  formatTimeWithTimezone: vi.fn((value) => value),
}))

vi.mock('@/store', () => ({
  default: {
    state: {
      perms: ['assets:hosts:view', 'assets:hosts:create', 'assets:hosts:update', 'assets:hosts:execute', 'assets:hostgroups:view', 'assets:hostgroups:create', 'assets:hostgroups:update', 'assets:hostgroups:delete', 'sys:config:list'],
      role_codes: ['operator'],
      user: {
        timezone: 'Asia/Shanghai',
      },
    },
  },
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class Terminal {
    loadAddon() {}
    open() {}
    focus() {}
    dispose() {}
    onData() {
      return { dispose() {} }
    }
    onResize() {
      return { dispose() {} }
    }
    attachCustomKeyEventHandler() {}
  },
}))

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class FitAddon {
    fit() {}
  },
}))

vi.mock('vue-router', async () => {
  const actual = await vi.importActual('vue-router')
  const route = reactive({ query: {}, path: '/assets/hosts/index', name: '主机管理' })
  return {
    ...actual,
    useRoute: () => useIntegratedRouter.value ? actual.useRoute() : route,
    useRouter: () => useIntegratedRouter.value ? actual.useRouter() : ({
      push: routerPush,
      resolve: vi.fn(() => ({ href: '/assets/hosts/webssh' })),
      replace: vi.fn(() => Promise.resolve()),
    }),
  }
})

import * as hostApi from '@/api/assets/host/index.js'
import { listAgentPackages } from '@/api/assets/agentPackage.js'
import * as hostGroupApi from '@/api/assets/hostgroup/index.js'
import store from '@/store'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import Antd, { Button, Col, Empty, Input, RadioButton, RadioGroup, Row, Spin, Table, Tooltip, message } from 'ant-design-vue'
import { createMemoryHistory, createRouter, RouterView, useRoute } from 'vue-router'
import permission from '@/directives/permission'
import HostPage from './index.vue'
import BatchLoginSettings from './components/BatchLoginSettings.vue'
import HostLoginAuditSettings from './components/HostLoginAuditSettings.vue'

const flushPromises = async () => {
  await Promise.resolve()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

describe('Host Agent 凭证安装与主机编辑保存', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('弹窗展开下拉后保存主机并提交 Agent 跳转，缓存切换无 DOM 锚点报错', async () => {
    const renderError = vi.fn()
    const host = { id: 101, instance_name: 'host-101', ip: '192.0.2.10', agent_online: true }
    let rows = [host]
    hostApi.getHostList.mockImplementation(() => Promise.resolve({ data: { code: 200, data: { results: rows, count: 1 } } }))
    hostApi.getHostById.mockResolvedValueOnce({ data: { code: 200, data: host } })
    hostApi.saveOrCreateHost.mockImplementationOnce(async (form) => {
      rows = [{ ...host, instance_name: form.instance_name, agent_online: false }]
      return { data: { code: 200 } }
    })
    hostApi.installAgents.mockResolvedValueOnce({ data: { code: 200, data: { automation_job_id: 1023 } } })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/assets/hosts/index', name: '主机管理', component: HostPage },
        { path: '/sys/automation/logs', name: '运行记录中心', component: defineComponent({
          setup: () => {
            const route = useRoute()
            return () => h('p', `运行记录 ${route.query.job_id}`)
          },
        }) },
      ],
    })
    const App = defineComponent({
      setup: () => () => h(RouterView, null, {
        default: ({ Component, route }) => h(KeepAlive, null, {
          default: () => h(Component, { key: route.path }),
        }),
      }),
    })
    await router.push('/assets/hosts/index')
    useIntegratedRouter.value = true
    const wrapper = mount(App, {
      attachTo: document.body,
      global: { plugins: [router, Antd], stubs: { FontAwesomeIcon: true, transition: false }, directives: { permission },
        config: { errorHandler: renderError } },
    })
    try {
      await flushPromises()
      const state = wrapper.getComponent(HostPage).vm.$.setupState
      const hostRoot = wrapper.get('.host-page-root').element
      await state.onSaveOrCreate(101)
      await flushPromises()
      const editDialog = [...document.querySelectorAll('.ant-modal-content')]
        .find((element) => element.querySelector('.ant-modal-title')?.textContent === '编辑主机')
      editDialog.querySelector('.ant-select-selector').dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      await flushPromises()
      expect(editDialog.querySelector('.ant-select-dropdown')).not.toBeNull()
      state.form.instance_name = 'host-renamed'
      await state.handleOk()
      await vi.waitFor(() => expect(wrapper.text()).toContain('host-renamed'))
      expect(renderError.mock.calls.map(([error]) => error.stack)).toEqual([])
      state.onSelectChange([101])
      state.openAgentManage()
      await flushPromises()
      state.agentManageOperation = 'install'
      state.agentManageCredentialId = 2
      await state.submitAgentManage()
      expect(hostApi.installAgents).toHaveBeenCalledWith({ host_ids: [101], operation: 'install', credential_id: 2 })
      await vi.waitFor(() => {
        expect(renderError.mock.calls.map(([error]) => error.stack)).toEqual([])
        expect(wrapper.text()).toContain('运行记录 1023')
      })
      expect(hostRoot.isConnected).toBe(false)
      await router.push('/assets/hosts/index')
      await flushPromises()
      expect(wrapper.getComponent(HostPage).vm.$.setupState).toBe(state)
      expect(wrapper.get('.host-page-root').element).toBe(hostRoot)
      expect(wrapper.find('.selectedItems').exists()).toBe(false)
      expect(wrapper.text()).toContain('host-renamed')
      expect(renderError.mock.calls.map(([error]) => error.stack)).toEqual([])
    } finally {
      wrapper.unmount()
      useIntegratedRouter.value = false
      hostApi.getHostList.mockImplementation(() => Promise.resolve({ data: { code: 200, data: { results: [], count: 0 } } }))
    }
  })

  it('主机弹窗统一保存，审计下发未确认时保留弹窗', async () => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view', 'assets:hosts:update', 'security:linux-login:view', 'security:linux-login:configure']
    const save = vi.fn().mockResolvedValue(false)
    const wrapper = mount(HostPage, {
      global: {
        stubs: { HostLoginAuditSettings: { setup(_, { expose }) {
          expose({ needsSave: true, validate: () => true, save })
          return () => h('div')
        } }, Dialog: true, FontAwesomeIcon: true },
        directives: { permission },
      },
    })
    try {
      const state = wrapper.vm.$.setupState
      await state.onSaveOrCreate(101)
      await flushPromises()
      state.formRef = { validate: vi.fn().mockResolvedValue() }
      await state.handleOk()
      expect(hostApi.saveOrCreateHost).toHaveBeenCalledOnce()
      expect(save).toHaveBeenCalledOnce()
      expect(save.mock.invocationCallOrder[0]).toBeGreaterThan(hostApi.saveOrCreateHost.mock.invocationCallOrder[0])
      expect(state.dialogVisible).toBe(true)
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it('主机查看弹窗传入当前主机，新增弹窗不加载审计表单', async () => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view', 'assets:hosts:create', 'security:linux-login:view']
    const wrapper = mount(HostPage, {
      global: { stubs: { HostLoginAuditSettings: true, Dialog: true, FontAwesomeIcon: true }, directives: { permission } },
    })
    try {
      const state = wrapper.vm.$.setupState
      await state.onSaveOrCreate(101)
      await flushPromises()
      expect(state.hostReadOnly).toBe(true)
      expect(wrapper.getComponent(HostLoginAuditSettings).props('hostId')).toBe(101)
      state.handleCancel()
      await state.handleAdd()
      await flushPromises()
      expect(wrapper.findComponent(HostLoginAuditSettings).exists()).toBe(false)
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it.each([false, true])('配置权限=%s 时批量入口使用主机表格勾选', async (allowed) => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view', 'security:linux-login:view', ...(allowed ? ['security:linux-login:configure'] : [])]
    hostApi.getHostList.mockResolvedValueOnce({
      data: { code: 200, data: { results: [{ id: 7, instance_name: 'node-7', ip: '192.0.2.7' }], count: 1 } },
    })
    const wrapper = mount(HostPage, {
      global: {
        components: { AButton: Button, ACol: Col, ARow: Row, ASpin: Spin, ATable: Table, ATooltip: Tooltip, AEmpty: Empty },
        stubs: {
          BatchLoginSettings: true, Dialog: true, FontAwesomeIcon: true,
          ADropdown: { template: '<div><slot /><slot name="overlay" /></div>' },
          AMenu: { template: '<div><slot /></div>' },
          AMenuItem: { template: '<button><slot /></button>' },
        },
        directives: { permission },
      },
    })
    try {
      await flushPromises()
      const getButton = (text) => wrapper.findAll('button').find((button) => button.text() === text)
      if (!allowed) {
        expect(getButton('批量登录审计')).toBeUndefined()
        expect(getButton('批量关闭')).toBeUndefined()
        return
      }
      expect(getButton('批量登录审计').attributes()).toHaveProperty('disabled')
      wrapper.vm.$.setupState.onSelectChange([7, 8])
      await wrapper.vm.$nextTick()
      await getButton('批量开启').trigger('click')
      expect(wrapper.getComponent(BatchLoginSettings).props('hosts')).toEqual([
        { value: 7, label: 'node-7 (192.0.2.7)' }, { value: 8, label: '#8' },
      ])
      expect(wrapper.getComponent(BatchLoginSettings).props('disable')).toBe(false)
      wrapper.getComponent(BatchLoginSettings).vm.$emit('close')
      await wrapper.vm.$nextTick()
      await getButton('批量关闭').trigger('click')
      expect(wrapper.getComponent(BatchLoginSettings).props('disable')).toBe(true)
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it('主机关键词和精确 ID 共用防抖，非法 ID 不查询，清空即时恢复', async () => {
    const wrapper = mount(HostPage, {
      global: {
        components: { AInputSearch: Input.Search },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      vi.useFakeTimers()
      hostApi.getHostList.mockClear()
      const state = wrapper.vm.$.setupState
      state.pagination.current = 3
      const keyword = wrapper.get('input[placeholder*="Agent ID"]')
      const id = wrapper.get('input[placeholder="按ID查找"]')
      await keyword.setValue('stale')
      await id.setValue('bad')
      await vi.advanceTimersByTimeAsync(350)
      expect(hostApi.getHostList).not.toHaveBeenCalled()
      await id.setValue('42')
      await vi.advanceTimersByTimeAsync(350)
      expect(hostApi.getHostList.mock.calls.map(([p]) => [p.page, p.host_id, p.search])).toEqual([[1, 42, '']])
      await keyword.setValue('host')
      await keyword.trigger('keydown', { key: 'Enter', keyCode: 13 })
      await vi.advanceTimersByTimeAsync(350)
      expect(hostApi.getHostList.mock.calls.map(([p]) => [p.host_id, p.search])).toEqual([[42, ''], [undefined, 'host']])
      await wrapper.get('.host-list-panel .ant-input-clear-icon').trigger('click')
      expect(hostApi.getHostList.mock.calls.map(([p]) => p.search)).toEqual(['', 'host', ''])
    } finally { wrapper.unmount(); vi.useRealTimers() }
  })

  it.each([false, true])('缓存切换后监控入口在管理权限=%s 时保持默认弹层、顶部提示和可点击行为', async (canUpdate) => {
    const originalPermissions = store.state.perms
    const permissions = ['assets:hosts:view', ...(canUpdate ? ['assets:hosts:update', 'assets:hosts:execute'] : [])]
    store.state.perms = permissions
    hostApi.getHostList.mockResolvedValueOnce({
      data: { code: 200, data: { results: [{ id: 7, agent_online: false, instance_name: 'host-7' }], count: 1 } },
    })
    const active = ref(true)
    const CachedHostPage = defineComponent({
      setup: () => () => h(KeepAlive, null, { default: () => active.value ? h(HostPage) : h('div') }),
    })
    const wrapper = mount(CachedHostPage, {
      attachTo: document.body,
      global: {
        components: { AButton: Button, ACol: Col, ARow: Row, ASpin: Spin, ATable: Table, ATooltip: Tooltip, AEmpty: Empty },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission },
      },
    })
    try {
      await flushPromises()
      const entries = wrapper.findAll('.host-detail-action')
      expect(entries).toHaveLength(1)
      const entry = entries[0]
      expect(entry.classes()).toContain('ant-btn-link')
      expect(entry.classes()).toContain('detail-action')
      expect(entry.text()).toBe('监控')
      expect(entry.get('font-awesome-icon-stub').attributes('icon')).toBe('fas,eye')
      const tooltip = wrapper.findAllComponents(Tooltip).find((item) => item.props('title') === '查看监控')
      expect(tooltip.props('placement')).toBe('top')
      for (const actionTooltip of wrapper.findAllComponents(Tooltip)) {
        expect(actionTooltip.props('getPopupContainer')).toBeUndefined()
      }
      const instanceId = wrapper.findComponent(HostPage).vm.$.uid
      for (let cycle = 0; cycle < 3; cycle += 1) {
        await entry.trigger('mouseenter')
        await new Promise((resolve) => setTimeout(resolve, 150))
        await flushPromises()
        const popup = Array.from(document.querySelectorAll('.ant-tooltip'))
          .find((element) => element.textContent === '查看监控' && !element.classList.contains('ant-tooltip-hidden'))
        expect(popup).toBeTruthy()
        expect(document.body.contains(popup)).toBe(true)
        expect(wrapper.element.contains(popup)).toBe(false)
        await entry.trigger('click')
        await flushPromises()
        expect(routerPush).toHaveBeenLastCalledWith({ path: '/assets/hosts/detail/7' })
        active.value = false
        await flushPromises()
        active.value = true
        await flushPromises()
        expect(wrapper.findComponent(HostPage).vm.$.uid).toBe(instanceId)
        await entry.trigger('mouseleave')
        await new Promise((resolve) => setTimeout(resolve, 150))
      }
      expect(store.state.perms).toEqual(permissions)
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it.each([false, true])('主机列表不预取管理数据，管理权限=%s 时按需加载 Agent 包', async (canUpdate) => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view', ...(canUpdate ? ['assets:hosts:update'] : [])]
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      expect(listAgentPackages).not.toHaveBeenCalled()
      if (canUpdate) {
        const state = wrapper.vm.$.setupState
        state.state.selectedRowKeys = [101]
        state.datasources = [{ id: 101, instance_name: 'host-101', agent_online: false }]
        state.openAgentManage()
        await flushPromises()
        expect(listAgentPackages).toHaveBeenCalledOnce()
      }
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it('只读用户打开主机列表时仍刷新在线主机的当前信息', async () => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view']
    hostApi.getHostList.mockResolvedValueOnce({
      data: { code: 200, data: { results: [{ id: 7, agent_online: true, instance_name: 'host-7' }], count: 1 } },
    })
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      expect(hostApi.batchRefreshHostInfo).toHaveBeenCalledWith([7])
      const state = wrapper.vm.$.setupState
      expect(state.columns.at(-1)).toMatchObject({ key: 'action', fixed: 'right' })
      hostApi.getHostById.mockResolvedValueOnce({ data: { code: 200, data: {
        id: 7, group: 9, group_name: '生产组', environment: 12, environment_name: '停用环境',
      } } })
      await state.onSaveOrCreate(7)
      await flushPromises()
      expect(state.hostReadOnly).toBe(true)
      expect(state.selectedGroupOptions).toEqual([{ label: '生产组', value: 9 }])
      expect(state.selectedEnvironmentOptions).toEqual([{ label: '停用环境', value: 12 }])
      expect(hostGroupApi.getHostGroupTree).not.toHaveBeenCalled()
      const { default: request } = await import('@/util/request')
      expect(request.get).not.toHaveBeenCalledWith(expect.stringContaining('business-environments'), expect.anything())
      state.formRef = { validate: vi.fn().mockResolvedValue() }
      state.handleOk()
      await flushPromises()
      expect(hostApi.saveOrCreateHost).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it('显示在线主机的时钟偏差并服务端筛选，保留筛选结果总数', async () => {
    const abnormal = { id: 7, instance_name: 'node-07', agent_online: true,
      agent_clock: { status: 'critical', offset_ms: 27000, rtt_ms: 100, measured_at: '2026-12-04T09:00:00Z' } }
    const unknown = { id: 8, instance_name: 'node-08', agent_online: true, agent_clock: null }
    hostApi.getHostList.mockResolvedValueOnce({ data: { code: 200, data: { results: [abnormal, unknown], count: 2 } } })
    const wrapper = mount(HostPage, {
      global: {
        components: { AButton: Button, ACol: Col, ARow: Row, ASpin: Spin, ATable: Table, ATooltip: Tooltip,
          AEmpty: Empty, ARadioButton: RadioButton, ARadioGroup: RadioGroup },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('时钟快 27 秒')
      expect(wrapper.text()).toContain('时钟未测')
      hostApi.getHostList.mockResolvedValueOnce({ data: { code: 200, data: { results: [abnormal], count: 21 } } })
      await wrapper.get('input[value="clock_abnormal"]').setValue(true)
      await flushPromises()
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ agent_status: 'clock_abnormal', page: 1 }))
      expect(wrapper.text()).not.toContain('时钟未测')
      expect(wrapper.vm.$.setupState.pagination.total).toBe(21)
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['online', 'offline'])('统计下钻 %s 复用状态筛选，保留分页范围且不自动采集', async (agentStatus) => {
    const route = useRoute()
    route.query = { environment: '9', group_id: '3', agent_status: agentStatus }
    hostApi.getHostList.mockResolvedValueOnce({ data: { code: 200, data: {
      results: [{ id: 7, agent_online: agentStatus === 'online', environment: 9, environment_name: '生产' }], count: 21,
    } } })
    const wrapper = mount(HostPage, {
      global: {
        components: { AButton: Button, ACol: Col, ARow: Row, ASpin: Spin, ATable: Table, ATooltip: Tooltip,
          AEmpty: Empty, ARadioButton: RadioButton, ARadioGroup: RadioGroup },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      const scope = { environment: 9, group_id: 3, agent_status: agentStatus }
      const state = wrapper.vm.$.setupState
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ ...scope, page: 1 }))
      expect(wrapper.get(`input[value="${agentStatus}"]`).element.checked).toBe(true)
      expect(state.pagination.total).toBe(21)
      await state.handleTableChange({ current: 2, pageSize: 10 }, {}, {})
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ ...scope, page: 2 }))
      await wrapper.get('input[value="all"]').setValue(true)
      await flushPromises()
      const [params] = hostApi.getHostList.mock.lastCall
      expect(params).toMatchObject({ environment: 9, group_id: 3, page: 1 })
      expect(params).not.toHaveProperty('agent_status')
      expect(hostApi.batchRefreshHostInfo).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      route.query = {}
    }
  })

  it('只读用户可从列表叠加环境、分组和状态筛选，清空环境保留其他条件', async () => {
    const originalPermissions = store.state.perms
    store.state.perms = ['assets:hosts:view']
    const SelectStub = {
      props: ['value', 'options'],
      emits: ['dropdownVisibleChange', 'change'],
      template: `<select :value="value ?? ''" @focus="$emit('dropdownVisibleChange', true)"
        @change="$emit('change', $event.target.value ? Number($event.target.value) : undefined)">
        <option value="">全部环境</option><option v-for="item in options" :key="item.value" :value="item.value">{{ item.label }}</option>
      </select>`,
    }
    const wrapper = shallowMount(HostPage, {
      global: { stubs: { ASelect: SelectStub, Dialog: true }, directives: { permission } },
    })
    try {
      await flushPromises()
      const state = wrapper.vm.$.setupState
      await state.onGroupSelect({ key: 3, name: 'wuhan' })
      state.agentStatusFilter = 'offline'
      state.pagination.current = 2
      const select = wrapper.get('select[aria-label="按环境筛选"]')
      expect(hostApi.getHostStatistics).not.toHaveBeenCalled()
      await select.trigger('focus')
      await flushPromises()
      expect(hostApi.getHostStatistics).toHaveBeenCalledOnce()
      expect(select.text()).toContain('生产')
      await select.setValue('9')
      await flushPromises()
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({
        environment: 9, group_id: 3, agent_status: 'offline', page: 1,
      }))
      await select.setValue('')
      await flushPromises()
      expect(hostApi.getHostList.mock.lastCall[0]).toMatchObject({ group_id: 3, agent_status: 'offline', page: 1 })
      expect(hostApi.getHostList.mock.lastCall[0]).not.toHaveProperty('environment')
      await select.setValue('12')
      await flushPromises()
      await state.resetAllFilters()
      expect(hostApi.getHostList.mock.lastCall[0]).not.toHaveProperty('environment')
      expect(hostApi.getHostList.mock.lastCall[0]).not.toHaveProperty('group_id')
    } finally {
      wrapper.unmount()
      store.state.perms = originalPermissions
    }
  })

  it('主机分组可收起展开，列表占满宽度且筛选、分页和勾选不变', async () => {
    const wrapper = mount(HostPage, {
      global: {
        components: { AButton: Button, ACol: Col, ARow: Row, ASpin: Spin, ATooltip: Tooltip, AEmpty: Empty },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      const state = wrapper.vm.$.setupState
      state.selectedGroupId = 7
      state.selectedGroupName = 'testing'
      state.groupSearchText = 'test'
      state.searchText = 'host-01'
      state.activeSearchText = 'host-01'
      state.pagination.current = 3
      state.state.selectedRowKeys = [101]
      state.groupContextMenu.visible = true
      await wrapper.vm.$nextTick()
      const hostRequests = hostApi.getHostList.mock.calls.length
      const groupRequests = hostGroupApi.getHostGroupTree.mock.calls.length
      const panel = wrapper.find('.host-group-panel')
      const list = wrapper.find('.host-list-panel')
      const groupScroll = panel.get('.group-list-scroll .ant-spin-container')
      expect(groupScroll.element.closest('.host-group-panel')).toBe(panel.element)
      expect(list.element.closest('.group-list-scroll')).toBeNull()
      const button = wrapper.find(`button[aria-controls="${state.groupPanelId}"]`)
      const tooltip = wrapper.findAllComponents(Tooltip).find((item) => item.props('title') === '收起主机分组')
      expect(panel.isVisible()).toBe(true)
      expect(button.classes()).toContain('group-panel-toggle')
      expect(button.element.parentElement).toBe(wrapper.find('.host-page').element)
      expect(panel.element.nextElementSibling).toBe(button.element)
      expect(button.element.nextElementSibling).toBe(list.element)
      expect(list.element.style.flex).toBe('1')
      expect(button.text()).toBe('◀')
      expect(button.attributes('aria-expanded')).toBe('true')
      expect(button.attributes('aria-label')).toBe('收起主机分组')
      expect(tooltip.props('placement')).toBe('top')
      await button.trigger('mouseenter')
      await new Promise((resolve) => setTimeout(resolve, 200))
      expect(document.querySelector('.ant-tooltip-inner')?.textContent).toBe('收起主机分组')
      await button.trigger('click')
      expect(panel.isVisible()).toBe(false)
      expect(list.element.style.flex).toBe('1')
      expect(button.isVisible()).toBe(true)
      expect(button.text()).toBe('▶')
      expect(button.attributes('aria-expanded')).toBe('false')
      expect(button.attributes('aria-label')).toBe('展开主机分组')
      expect(tooltip.props('title')).toBe('展开主机分组')
      expect(state.groupContextMenu.visible).toBe(false)
      await button.trigger('click')
      expect(panel.isVisible()).toBe(true)
      expect(button.text()).toBe('◀')
      expect(state.selectedGroupId).toBe(7)
      expect(state.selectedGroupName).toBe('testing')
      expect(state.groupSearchText).toBe('test')
      expect(state.searchText).toBe('host-01')
      expect(state.activeSearchText).toBe('host-01')
      expect(state.pagination.current).toBe(3)
      expect(state.state.selectedRowKeys).toEqual([101])
      expect(hostApi.getHostList).toHaveBeenCalledTimes(hostRequests)
      expect(hostGroupApi.getHostGroupTree).toHaveBeenCalledTimes(groupRequests)
    } finally {
      wrapper.unmount()
    }
  })

  it('使用真实 Empty 组件渲染空分组和搜索无结果，加载时不展示空状态', async () => {
    const wrapper = mount(HostPage, {
      global: {
        components: { AEmpty: Empty },
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    try {
      await flushPromises()
      const state = wrapper.vm.$.setupState
      expect(state.filteredGroups.map(({ name }) => name)).toEqual(['未分组'])
      expect(wrapper.findComponent(Empty).exists()).toBe(false)
      state.groupSearchText = 'no-match'
      await wrapper.vm.$nextTick()
      expect(wrapper.find('.ant-empty-description').text()).toBe('暂无分组')
      state.groupLoading = true
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent(Empty).exists()).toBe(false)
      state.groupLoading = false
      state.groupSearchText = ''
      state.groups = [{ key: 7, name: 'testing', host_count: 2 }]
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent(Empty).exists()).toBe(false)
      state.groupSearchText = 'no-match'
      await wrapper.vm.$nextTick()
      expect(wrapper.find('.ant-empty-description').text()).toBe('暂无分组')
      state.groupSearchText = ''
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent(Empty).exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('分组为单层列表，支持搜索、准确筛选和全部分组', async () => {
    hostGroupApi.getHostGroupTree.mockResolvedValueOnce({ data: { code: 200, data: [
      { id: 7, name: 'Testing', host_count: 2 },
      { id: 8, name: 'Production', host_count: 3 },
    ] } })
    const wrapper = shallowMount(HostPage, {
      global: { stubs: { Dialog: true, FontAwesomeIcon: true }, directives: { permission: () => {} } },
    })
    await flushPromises()
    const state = wrapper.vm.$.setupState
    expect(state.groups).toHaveLength(2)
    expect(state.groupOptions).toEqual([{ label: 'Testing', value: 7 }, { label: 'Production', value: 8 }])
    state.groupSearchText = ' test '
    expect(state.filteredGroups.map((group) => group.key)).toEqual([7])
    await state.onGroupSelect(state.groups[0])
    expect(state.selectedGroupName).toBe('Testing')
    expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 7, page: 1 }))
    state.groupSearchText = '未分组'
    expect(state.filteredGroups.map(({ name }) => name)).toEqual(['未分组'])
    state.pagination.current = 3
    await state.onGroupSelect(state.filteredGroups[0])
    expect(state.selectedGroupName).toBe('未分组')
    expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 'ungrouped', page: 1 }))
    expect(state.groupOptions.map(({ value }) => value)).toEqual([7, 8])
    await state.selectAllGroups()
    expect(state.selectedGroupId).toBe(0)
    expect(hostApi.getHostList.mock.calls.at(-1)[0]).not.toHaveProperty('group_id')
    wrapper.unmount()
  })

  it('点击分组名称筛选主机，右键编辑才打开分组表单', async () => {
    hostGroupApi.getHostGroupTree.mockResolvedValueOnce({ data: { code: 200, data: [
      { id: 7, name: 'wuhan', host_count: 71 },
    ] } })
    const wrapper = mount(HostPage, {
      global: { plugins: [Antd], stubs: { Dialog: true, FontAwesomeIcon: true }, directives: { permission: () => {} } },
    })
    try {
      await flushPromises()
      const groupRow = wrapper.findAll('.group-list-scroll [role="menuitem"]').find((row) => row.text().includes('wuhan'))
      const groupName = groupRow.findAll('a, span').find((element) => element.text() === 'wuhan')
      await groupName.trigger('click')
      await flushPromises()
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 7, page: 1 }))
      const state = wrapper.vm.$.setupState
      expect(state.groupDialogVisible).toBe(false)

      await groupName.trigger('contextmenu')
      await wrapper.findAll('.group-context-menu [role="menuitem"]').find((item) => item.text() === '编辑').trigger('click')
      expect(state.groupDialogVisible).toBe(true)
      expect(state.groupDialogId).toBe(7)
    } finally {
      wrapper.unmount()
    }
  })

  it('未分组列表请求失败时显示接口原因，刷新可恢复', async () => {
    const wrapper = mount(HostPage, {
      global: { plugins: [Antd], stubs: { Dialog: true, FontAwesomeIcon: true }, directives: { permission: () => {} } },
    })
    try {
      await flushPromises()
      hostApi.getHostList.mockRejectedValueOnce(Object.assign(new Error('Request failed'), {
        response: { data: { code: 400, msg: '无效请求参数' } },
      }))
      const groupRow = wrapper.findAll('.group-list-scroll [role="menuitem"]').find((row) => row.text() === '未分组')
      await groupRow.trigger('click')
      await flushPromises()
      expect(wrapper.get('.host-card [role="alert"]').text()).toContain('无效请求参数')
      expect(wrapper.find('.host-card .ant-table').exists()).toBe(false)

      await wrapper.findAll('button.refresh-btn').find((button) => button.text().replace(/\s/g, '') === '刷新' &&
        !button.element.closest('.host-group-panel')).trigger('click')
      await flushPromises()
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 'ungrouped' }))
      expect(wrapper.find('.host-card [role="alert"]').exists()).toBe(false)
      expect(wrapper.find('.host-card .ant-table').exists()).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('非空分组不可删除，空分组通过公共确认并检查逐项结果', async () => {
    const warning = vi.spyOn(message, 'warning').mockImplementation(() => {})
    const wrapper = shallowMount(HostPage, {
      global: { stubs: { Dialog: true, FontAwesomeIcon: true }, directives: { permission: () => {} } },
    })
    await flushPromises()
    const state = wrapper.vm.$.setupState
    hostGroupApi.getHostGroupById.mockResolvedValueOnce({ data: { code: 200, data: { id: 7, name: 'testing', host_count: 2 } } })
    await state.openGroupDeleteConfirm({ key: 7 })
    expect(warning).toHaveBeenCalledWith(expect.stringContaining('2 台主机'))
    expect(openDeleteConfirm).not.toHaveBeenCalled()
    await state.openGroupDeleteConfirm({ key: 7 })
    expect(openDeleteConfirm).toHaveBeenCalledWith(expect.objectContaining({
      items: ['分组: testing (ID: 7)'], onConfirm: expect.any(Function),
    }))
    state.selectedGroupId = 7
    await openDeleteConfirm.mock.calls[0][0].onConfirm()
    expect(hostGroupApi.batchDeleteHostGroups).toHaveBeenCalledWith([7])
    expect(state.selectedGroupId).toBe(0)
    hostGroupApi.batchDeleteHostGroups.mockResolvedValueOnce({
      data: { code: 200, data: { results: [{ id: 7, ok: false, message: '分组仍被引用' }] } },
    })
    await expect(state.deleteGroup(7)).rejects.toThrow('分组仍被引用')
    warning.mockRestore()
    wrapper.unmount()
  })

  it('主机列表不展示 ID，保留内部选中 ID 和创建时间列', () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    const state = wrapper.vm.$.setupState
    expect(state.columns.some((column) => column.key === 'id' || column.dataIndex === 'id')).toBe(false)
    expect(state.columns[0]).toMatchObject({ title: '实例名', dataIndex: 'instance_name' })
    state.onSelectChange([101])
    expect(state.state.selectedRowKeys).toEqual([101])
    expect(state.columns.at(-2)).toMatchObject({
      title: '创建时间', dataIndex: 'create_time', key: 'create_time', width: 190,
      sorter: true,
    })
    expect(state.columns.at(-1)).toMatchObject({ key: 'action', fixed: 'right' })
    expect(state.formatDateTime('2026-10-22T00:00:00Z')).toBe('2026-10-22T00:00:00Z')
    expect(state.formatDateTime(null)).toBe('-')
    wrapper.unmount()
  })

  it('创建时间排序跨页保留，切换及取消排序回到第一页', async () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: { Dialog: true, FontAwesomeIcon: true },
        directives: { permission: () => {} },
      },
    })
    await flushPromises()
    const state = wrapper.vm.$.setupState
    for (const [order, expected] of [['ascend', 'create_time'], ['descend', '-create_time'], [undefined, '']]) {
      await state.handleTableChange({ current: 3, pageSize: 10 }, {}, { field: 'create_time', order })
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({
        page: 1, ordering: expected,
      }))
      await state.handleTableChange({ current: 2, pageSize: 10 }, {}, { field: 'create_time', order })
      expect(hostApi.getHostList).toHaveBeenLastCalledWith(expect.objectContaining({
        page: 2, ordering: expected,
      }))
    }
    wrapper.unmount()
  })

  it('编辑主机并保存应提交正确的表单字段', async () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: {
          Dialog: true,
          FontAwesomeIcon: true,
        },
        directives: {
          permission: () => {},
        },
      },
    })

    await flushPromises()

    const setupState = wrapper.vm.$.setupState

    await setupState.onSaveOrCreate(101)
    await flushPromises()

    expect(setupState.form.id).toBe(101)
    expect(setupState.form.instance_name).toBe('pvg-esb4-201')
    expect(setupState.form.ip).toBe('10.25.66.201')

    setupState.form.instance_name = 'pvg-esb4-201-renamed'
    setupState.formRef = {
      validate: vi.fn(() => Promise.resolve()),
    }

    setupState.handleOk()
    await flushPromises()

    expect(hostApi.saveOrCreateHost).toHaveBeenCalledTimes(1)
    const payload = hostApi.saveOrCreateHost.mock.calls[0][0]
    expect(payload.id).toBe(101)
    expect(payload.instance_name).toBe('pvg-esb4-201-renamed')
    expect(payload).not.toHaveProperty('monitors')
    expect(wrapper.find('[label="监控设置"]').exists()).toBe(false)
    await setupState.handleCloneHost({ id: 101 })
    await flushPromises()
    expect(setupState.form.instance_name).toBe('pvg-esb4-201-copy')
    expect(setupState.form).not.toHaveProperty('monitors')
    wrapper.unmount()
  })

  it('Agent 安装弹窗选择 SSH 凭证后提交应携带 credential_id', async () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: {
          'a-modal': { template: '<div><slot /></div>' },
          'a-form': { template: '<form><slot /></form>' },
          'a-form-item': { template: '<div><slot /></div>' },
          'a-select': true,
          Dialog: true,
          FontAwesomeIcon: true,
        },
        directives: {
          permission: () => {},
        },
      },
    })

    await flushPromises()

    const setupState = wrapper.vm.$.setupState
    setupState.state.selectedRowKeys = [101]
    setupState.datasources = [{ id: 101, instance_name: 'host-101', agent_online: false }]

    setupState.openAgentManage()
    await flushPromises()

    expect(setupState.agentManageVisible).toBe(true)
    setupState.agentManageCredentialId = 2

    await setupState.submitAgentManage()
    await flushPromises()

    expect(hostApi.installAgents).toHaveBeenCalledTimes(1)
    const payload = hostApi.installAgents.mock.calls[0][0]
    expect(payload.host_ids).toEqual([101])
    expect(payload.credential_id).toBe(2)
    expect(payload.operation).toBe('install')
    expect(routerPush).toHaveBeenCalledWith({ path: '/sys/automation/logs', query: { job_id: '1' } })
    wrapper.unmount()
  })

  it('blocks update submission when the selected host agent is offline', async () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: {
          'a-modal': { template: '<div><slot /></div>' },
          'a-form': { template: '<form><slot /></form>' },
          'a-form-item': { template: '<div><slot /></div>' },
          'a-select': true,
          Dialog: true,
          FontAwesomeIcon: true,
        },
        directives: {
          permission: () => {},
        },
      },
    })

    await flushPromises()

    const setupState = wrapper.vm.$.setupState
    setupState.state.selectedRowKeys = [101]
    setupState.datasources = [{ id: 101, instance_name: 'host-101', agent_online: false }]

    setupState.openAgentManage()
    await flushPromises()

    // 离线主机的默认操作是 install；这里显式切到 update 以验证提交守卫。
    setupState.agentManageOperation = 'update'
    setupState.agentManageCredentialId = 2

    await setupState.submitAgentManage()
    await flushPromises()

    expect(hostApi.installAgents).not.toHaveBeenCalled()
  })

  it('updates an online host without requiring an SSH credential', async () => {
    const wrapper = shallowMount(HostPage, {
      global: {
        stubs: {
          'a-modal': { template: '<div><slot /></div>' },
          'a-form': { template: '<form><slot /></form>' },
          'a-form-item': { template: '<div><slot /></div>' },
          'a-select': true,
          Dialog: true,
          FontAwesomeIcon: true,
        },
        directives: {
          permission: () => {},
        },
      },
    })

    await flushPromises()

    const setupState = wrapper.vm.$.setupState
    setupState.state.selectedRowKeys = [101]
    setupState.datasources = [{ id: 101, instance_name: 'host-101', agent_online: true }]

    setupState.openAgentManage()
    await flushPromises()

    expect(setupState.agentManageOperation).toBe('update')
    // 更新不需要选 SSH 凭证：不设置 agentManageCredentialId 也应该能提交成功。

    await setupState.submitAgentManage()
    await flushPromises()

    expect(hostApi.installAgents).toHaveBeenCalledTimes(1)
    const payload = hostApi.installAgents.mock.calls[0][0]
    expect(payload.operation).toBe('update')
    expect(payload.credential_id).toBeUndefined()
  })
})
