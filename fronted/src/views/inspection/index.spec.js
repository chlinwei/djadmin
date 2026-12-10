import { flushPromises, mount } from '@vue/test-utils'
import Antd, { Select } from 'ant-design-vue'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import InspectionPage from './index.vue'
import request from '@/util/request'
import store from '@/store'
import permission from '@/directives/permission'

vi.mock('@/store', () => ({ default: { state: { perms: [], role_codes: [], user: { timezone: 'Asia/Shanghai' } } } }))
vi.mock('@/util/request', () => ({ default: { get: vi.fn(), post: vi.fn(), patch: vi.fn() } }))

const group = {
  id: 2, name: '数据库检查', application: 8, application_name: '数据库', category: 'application',
  params: [{ name: 'SID' }], checks: [{ name: '配置', config: { input_files: [{ key: 'config', path: '/etc/example', parse: 'lines' }], policy: 'package baseline' } }],
}
const task = {
  id: 7, name: '测试巡检', inspection_name: '夜间检查', cron_expression: '0 1 * * *',
  project_id: 1, environment_id: 5, project_name: '项目 A', environment_name: '测试',
  target_name: '项目 A · 业务 B @ 测试 · 逻辑服务 C', groups: [
    { ...group, application_id: group.application, service_id: 9, mount_type: 'service', param_values: { SID: { value: 'testing' } } },
  ],
}
const multiTask = {
  ...task,
  groups: [
    { ...task.groups[0], binding_id: 71, instance_mode: 'once', target_name: task.target_name },
    { ...task.groups[0], binding_id: 72, service_id: 10, instance_mode: 'all', target_name: '项目 A · 业务 D @ 测试 · 逻辑服务 E',
      param_values: JSON.stringify({ SID: { ref: 'SECOND_SID' } }) },
  ],
}
const treeLists = {
  'assets/projects/': [{ id: 1, name: '项目 A' }],
  'assets/business-systems/': [{ id: 3, project: 1, name: '业务 B' }, { id: 4, project: 1, name: '业务 D' }],
  'assets/business-environments/': [{ id: 5, name: '测试' }, { id: 6, name: '生产' }],
  'assets/application-services/': [
    { id: 9, business_system: 3, environment: 5, application: 8, name: '逻辑服务 C' },
    { id: 10, business_system: 4, environment: 5, application: 8, name: '逻辑服务 E' },
    { id: 11, business_system: 4, environment: 5, application: 12, name: '另一应用' },
    { id: 12, business_system: 3, environment: 6, application: 8, name: '逻辑服务 F' },
  ],
}
const treePermissions = ['assets:applications:view', 'assets:service-tree:view']
let wrapper, router
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = ''; vi.clearAllMocks() })
async function loadPage(perms, { taskDetail = task, taskList = [], groupDetail = group, groupList = [group], executionDetail, executionList = [], url = '/sys/inspection' } = {}) {
  store.state.perms = perms
  request.get.mockImplementation(async (url, params = {}) => ({ data: { data: url.endsWith('groups/2/') ? groupDetail :
    url.endsWith('tasks/7/') ? taskDetail : url.endsWith('executions/42/') ? executionDetail :
      url.endsWith('/inspection/executions/') ? { results: executionList, count: executionList.length } :
      url.endsWith('/inspection/tasks/') ? {
        results: taskList.slice(((params?.page ?? 1) - 1) * (params?.page_size ?? 10), (params?.page ?? 1) * (params?.page_size ?? 10)),
        count: taskList.length, totalPages: Math.ceil(taskList.length / (params?.page_size ?? 10)),
      } : { results: url.endsWith('/inspection/groups/') ? groupList : (treeLists[url] || []) } } }))
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/sys/inspection', component: InspectionPage }] })
  await router.push(url)
  wrapper = mount(InspectionPage, {
    attachTo: document.body, global: { plugins: [Antd, router], directives: { permission }, stubs: { FontAwesomeIcon: true } },
  })
  await flushPromises()
}

it.each([
  [[], false, false],
  [['inspection:tasks:run', 'inspection:tasks:update'], true, false],
  [['inspection:credentials:authorize'], false, false],
  [['inspection:tasks:run', 'inspection:tasks:update', 'inspection:credentials:authorize'], true, true],
])('按任务区分普通操作权限与用密权限：%j', async (perms, ordinary, protectedTask) => {
  const protectedRecord = { ...task, requires_credential_permission: true }
  await loadPage(['inspection:view', ...perms], { taskDetail: protectedRecord })
  expect(wrapper.vm.mayRunTask(task)).toBe(ordinary)
  expect(wrapper.vm.mayRunTask(protectedRecord)).toBe(protectedTask)
  await wrapper.vm.openScheduleModal(protectedRecord)
  expect(wrapper.vm.scheduleReadOnly).toBe(!protectedTask)
})

it('仅查看巡检任务、组和调度：详情提供关联路径、参数、应用及检查配置', async () => {
  await loadPage(['inspection:view'])
  const listReads = request.get.mock.calls.map(([url]) => url)
  expect(listReads.sort()).toEqual(['sys/inspection/executions/', 'sys/inspection/groups/', 'sys/inspection/tasks/'])
  request.get.mockClear()
  await wrapper.vm.openTaskEditor({ id: 7 })
  await flushPromises()
  const editor = wrapper.get('.task-editor')
  expect(editor.text()).toContain(task.target_name)
  expect(editor.findAll('.ant-select-selection-item').map((item) => item.text())).toEqual(
    expect.arrayContaining([task.project_name, task.environment_name]),
  )
  expect(editor.text()).toContain(group.name)
  expect(editor.findAll('input').some(({ element }) => element.value === 'testing' && element.disabled)).toBe(true)
  expect(editor.findAll('button').map((button) => button.text())).not.toContain('保存')
  await wrapper.vm.submitTask()
  await editor.findAll('button').find((button) => button.text() === '返回任务列表').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks')
  expect(wrapper.find('.task-editor').exists()).toBe(false)
  await wrapper.vm.openGroupEditor({ id: 2 })
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks&group=2')
  expect(wrapper.get('.group-editor h1').text()).toBe('查看巡检组')
  expect(wrapper.vm.groupReadOnly).toBe(true)
  expect(wrapper.vm.groupForm.checks[0].config.input_files[0].path).toBe('/etc/example')
  expect(document.body.textContent).not.toContain('添加采集命令')
  expect(document.body.textContent).toContain('数据库')
  await wrapper.vm.submitGroup()
  await wrapper.get('.group-editor button').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks')
  await wrapper.vm.openScheduleModal({ id: 7 })
  expect(wrapper.vm.scheduleReadOnly).toBe(true)
  expect(wrapper.vm.scheduleForm.cron_expression).toBe('0 1 * * *')
  await wrapper.vm.submitSchedule()
  expect(request.get.mock.calls.map(([url]) => url)).toEqual(['sys/inspection/tasks/7/', 'sys/inspection/groups/2/', 'sys/inspection/tasks/7/'])
  expect(request.patch).not.toHaveBeenCalled()
  expect(request.post).not.toHaveBeenCalled()
})

it('有任务更新权限时可保存计划；详情显示计划已删除时不再打开', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:update'])
  await wrapper.vm.openScheduleModal({ id: 7 })
  expect(wrapper.vm.scheduleReadOnly).toBe(false)
  wrapper.vm.scheduleForm.cron_expression = '0 2 * * *'
  await wrapper.vm.submitSchedule()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/tasks/7/', {
    id: 7, inspection_name: '夜间检查', cron_expression: '0 2 * * *',
  })
  request.get.mockResolvedValueOnce({ data: { data: { ...task, cron_expression: '' } } })
  await wrapper.vm.openScheduleModal(task)
  expect(wrapper.vm.scheduleModalOpen).toBe(false)
})

it('创建任务时重复使用同一巡检组，每行独立选择目标、模式和参数，未完成的行阻止保存', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:create', ...treePermissions])
  await wrapper.vm.openTaskEditor()
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks&task=new')
  wrapper.vm.taskForm.name = '数据库巡检'
  wrapper.vm.changeTaskScope(1, 5)
  const { bindings } = wrapper.vm.taskForm
  wrapper.vm.changeTaskBindingGroup(bindings[0], group.id)
  wrapper.vm.changeTaskBindingTarget(bindings[0], 'svc-9')
  bindings[0].instance_mode = 'once'
  bindings[0].paramAssignments[0].literal = 'first'
  await flushPromises()
  await wrapper.get('.task-editor').findAll('button').find((button) => button.text().includes('添加绑定')).trigger('click')
  expect(wrapper.get('.task-binding-detail').text()).toContain('绑定 2')
  wrapper.vm.changeTaskBindingGroup(bindings[1], group.id)
  wrapper.vm.changeTaskBindingTarget(bindings[1], 'svc-11')
  expect(bindings[1].targetKey).toBeUndefined()
  wrapper.vm.changeTaskBindingTarget(bindings[1], 'svc-12')
  expect(bindings[1].targetKey).toBeUndefined()
  await wrapper.get('.task-binding-list').findAll('[role="menuitem"]')[0].trigger('click')
  const search = wrapper.get('input[aria-label="按巡检组或对象搜索"]')
  await search.setValue('逻辑服务 C')
  await wrapper.vm.submitTask()
  expect(request.post).not.toHaveBeenCalled()
  await flushPromises()
  expect(search.element.value).toBe('')
  expect(wrapper.get('.task-binding-detail').text()).toContain('绑定 2')

  wrapper.vm.changeTaskBindingTarget(bindings[1], 'svc-10')
  Object.assign(bindings[1].paramAssignments[0], { mode: 'ref', refName: ' SECOND_SID ' })
  wrapper.vm.addTaskBinding()
  wrapper.vm.changeTaskBindingGroup(bindings[2], group.id)
  wrapper.vm.changeTaskBindingTarget(bindings[2], 'svc-9')
  bindings[2].paramAssignments[0].literal = 'third'
  await wrapper.vm.submitTask()
  expect(request.post).toHaveBeenCalledWith('sys/inspection/tasks/', {
    name: '数据库巡检', concurrency: 20, timeout_seconds: 60, enabled: true, project_id: 1, environment_id: 5,
    bindings: [
      { group_id: 2, mount_type: 'service', service_id: 9, instance_mode: 'once', param_values: { SID: { value: 'first' } } },
      { group_id: 2, mount_type: 'service', service_id: 10, instance_mode: 'all', param_values: { SID: { ref: 'SECOND_SID' } } },
      { group_id: 2, mount_type: 'service', service_id: 9, instance_mode: 'all', param_values: { SID: { value: 'third' } } },
    ],
  })
})

it('只读任务可按组名或目标路径筛选绑定，清空后恢复全部绑定', async () => {
  await loadPage(['inspection:view'], { taskDetail: multiTask, url: '/sys/inspection?tab=tasks&task=7' })
  const editor = wrapper.get('.task-editor')
  const search = editor.get('input[aria-label="按巡检组或对象搜索"]')
  const items = () => editor.findAll('.task-binding-list [role="menuitem"]')

  expect(search.element.disabled).toBe(false)
  expect(items()[0].find('button[aria-label="下移"]').exists()).toBe(false)
  await search.setValue('  逻辑服务 e  ')
  expect(items().map((item) => item.text())).toEqual([expect.stringContaining('2. 数据库检查')])
  expect(editor.get('#task-binding-detail-title').text()).toContain('绑定 2')
  await search.setValue('数据库')
  expect(items()).toHaveLength(2)
  await search.setValue('不存在')
  expect(editor.text()).toContain('没有匹配的巡检绑定')
  expect(editor.find('.task-binding-detail').exists()).toBe(false)
  await search.setValue('')
  expect(items()).toHaveLength(2)
  expect(editor.get('#task-binding-detail-title').text()).toContain('绑定 1')
})

it('巡检绑定可上下移动，保存新顺序时保留绑定 ID 和参数', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:update'], { taskDetail: multiTask, url: '/sys/inspection?tab=tasks&task=7' })
  const editor = wrapper.get('.task-editor')
  const rows = () => editor.findAll('.task-binding-list [role="menuitem"]')
  const move = (index, label) => rows()[index].get(`button[aria-label="${label}"]`)
  expect(move(0, '上移').element.disabled).toBe(true)
  expect(move(1, '下移').element.disabled).toBe(true)
  const search = editor.get('input[aria-label="按巡检组或对象搜索"]')
  await search.setValue('逻辑服务 E')
  expect(move(0, '上移').element.disabled).toBe(true)
  await search.setValue('')
  await move(1, '上移').trigger('click')
  expect(rows()[0].text()).toContain('逻辑服务 E')
  expect(editor.get('#task-binding-detail-title').text()).toContain('绑定 1')
  expect(request.patch).not.toHaveBeenCalled()
  await wrapper.vm.submitTask()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/tasks/7/', expect.objectContaining({
    bindings: [
      expect.objectContaining({ binding_id: 72, service_id: 10, param_values: { SID: { ref: 'SECOND_SID' } } }),
      expect.objectContaining({ binding_id: 71, service_id: 9, param_values: { SID: { value: 'testing' } } }),
    ],
  }))
})

it('切换任务环境后清空越界目标，保留各绑定的组和参数，未重新选择时不能保存', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:update', ...treePermissions], { taskDetail: multiTask })
  await wrapper.vm.openTaskEditor(multiTask)
  await flushPromises()
  wrapper.vm.changeTaskScope(1, 6)
  const [first, second] = wrapper.vm.taskForm.bindings
  expect([first.targetKey, second.targetKey]).toEqual([undefined, undefined])
  await wrapper.vm.submitTask()
  expect(request.patch).not.toHaveBeenCalled()

  wrapper.vm.changeTaskBindingTarget(first, 'svc-12')
  wrapper.vm.changeTaskBindingTarget(second, 'svc-12')
  await wrapper.vm.submitTask()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/tasks/7/', expect.objectContaining({
    project_id: 1, environment_id: 6,
    bindings: [
      { binding_id: 71, group_id: 2, mount_type: 'service', service_id: 12, instance_mode: 'once', param_values: { SID: { value: 'testing' } } },
      { binding_id: 72, group_id: 2, mount_type: 'service', service_id: 12, instance_mode: 'all', param_values: { SID: { ref: 'SECOND_SID' } } },
    ],
  }))
})

it('编辑任务时从绑定还原多个目标，修改第二行目标时保留两行原有参数', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:update', ...treePermissions], { taskDetail: multiTask })
  await wrapper.vm.openTaskEditor(multiTask)
  await flushPromises()
  const [first, second] = wrapper.vm.taskForm.bindings
  expect([first.targetKey, second.targetKey]).toEqual(['svc-9', 'svc-10'])
  wrapper.vm.changeTaskBindingTarget(second, 'env-4-5')
  await wrapper.vm.submitTask()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/tasks/7/', {
    id: 7, name: task.name, concurrency: 20, timeout_seconds: 60, enabled: true, project_id: 1, environment_id: 5,
    bindings: [
      { binding_id: 71, group_id: 2, mount_type: 'service', service_id: 9, instance_mode: 'once', param_values: { SID: { value: 'testing' } } },
      { binding_id: 72, group_id: 2, mount_type: 'business', business_system_id: 4, environment_id: 5, instance_mode: 'all', param_values: { SID: { ref: 'SECOND_SID' } } },
    ],
  })
})

it('任务详情参数不是数组时不打开可能丢失参数的编辑表单', async () => {
  const taskDetail = { ...task, groups: [{ ...task.groups[0], params: '[]' }] }
  await loadPage(['inspection:view', 'inspection:tasks:update'], { taskDetail })
  await wrapper.vm.openTaskEditor(task)
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks')
  expect(wrapper.find('.task-editor').exists()).toBe(false)
  expect(request.patch).not.toHaveBeenCalled()
})

it('只读用户总览八条绑定并逐条查看实际目标和参数，无需查询资产', async () => {
  const bindings = Array.from({ length: 8 }, (_, index) => ({
    ...multiTask.groups[index % 2], binding_id: 81 + index, target_name: `项目 A · 业务 B · 逻辑服务 ${index + 1}`,
  }))
  await loadPage(['inspection:view'], { taskDetail: { ...multiTask, groups: bindings } })
  request.get.mockClear()
  await wrapper.vm.openTaskEditor(multiTask)
  await flushPromises()
  const editor = wrapper.get('.task-editor')
  const rows = editor.findAll('[role="menuitem"]')
  expect(rows).toHaveLength(8)
  expect(editor.findAll('.task-binding-detail')).toHaveLength(1)
  expect(editor.get('.task-binding-detail').text()).toContain(bindings[0].target_name)
  await rows[7].trigger('click')
  const detail = editor.get('.task-binding-detail')
  expect(detail.text()).toContain(bindings[7].target_name)
  expect(detail.get('.ant-tree-select.ant-select-disabled').exists()).toBe(true)
  expect(detail.get('input[value="SECOND_SID"]').element.disabled).toBe(true)
  expect(editor.text()).not.toContain('添加绑定')
  await wrapper.vm.submitTask()
  expect(request.get.mock.calls.map(([url]) => url)).toEqual(['sys/inspection/tasks/7/'])
  expect(request.patch).not.toHaveBeenCalled()
})

it('任务导航默认展开至环境，按任务所属范围筛选后再分页', async () => {
  const taskList = [
    ...Array.from({ length: 30 }, (_, index) => ({ ...task, id: index + 100 })),
    { ...multiTask, id: 301, environment_id: 6 },
    { ...task, id: 302, environment_id: 6, groups: [{ ...task.groups[0], service_id: 12 }] },
    { ...task, id: 303, groups: [{ mount_type: 'environment', project_id: 1, environment_id: 5 }] },
  ]
  await loadPage(['inspection:view', ...treePermissions], { taskList })
  const tree = wrapper.get('.ant-tree')
  expect(tree.findAll('.service-tree-node-label').map((node) => node.text())).toEqual([
    '全部任务', '项目 A', '测试', '生产',
  ])
  wrapper.vm.handleTaskTableChange({ current: 3, pageSize: 10 })
  await tree.findAll('.ant-tree-node-content-wrapper').find((node) => node.text() === '生产').trigger('click')
  await flushPromises()
  expect(wrapper.findAll('tr[data-row-key]').map((row) => row.attributes('data-row-key'))).toEqual(['301', '302'])
  expect(wrapper.vm.taskPagination).toMatchObject({ total: 2, current: 1 })
  wrapper.vm.handleTaskNodeSelect(['project-environment-1-5'])
  await flushPromises()
  expect(wrapper.vm.visibleTasks.filter(({ id }) => id >= 301).map(({ id }) => id)).toEqual([303])
  expect(wrapper.vm.taskPagination.total).toBe(31)
})

it('只读任务列表展示项目和环境，不把业务显示为任务属性', async () => {
  const scope = { project_name: '项目 A', business_system_name: '业务 B', environment_name: '测试' }
  await loadPage(['inspection:view'], { taskList: [
    { ...task, id: 6, groups: [{ mount_type: 'environment' }] },
    { ...multiTask, groups: [
      { ...multiTask.groups[0], ...scope },
      { ...multiTask.groups[0], ...scope, binding_id: 73 },
      { ...multiTask.groups[1], ...scope, business_system_name: '业务 D', environment_name: '生产' },
    ] },
  ] })
  const header = wrapper.findAll('thead th').map((cell) => cell.text())
  expect(header).not.toContain('业务名')
  const namesAt = (id) => ['项目名', '环境名'].map((title) =>
    wrapper.get(`tr[data-row-key="${id}"]`).findAll('td')[header.indexOf(title)].text())
  expect(namesAt(6)).toEqual(['项目 A', '测试'])
  expect(namesAt(7)).toEqual(['项目 A', '测试'])
  expect(request.get.mock.calls.some(([url]) => url.startsWith('assets/'))).toBe(false)
})

it('任务列表仅展示多绑定摘要，单绑定仍分行显示组和目标', async () => {
  const combined = {
    ...multiTask,
    groups: Array.from({ length: 8 }, (_, index) => ({
      ...multiTask.groups[0], binding_id: 81 + index, name: `巡检组 ${index + 1}`,
      category: index === 0 ? 'general' : 'application',
    })),
  }
  await loadPage(['inspection:view'], { taskDetail: combined, taskList: [{ ...task, id: 6 }, combined] })
  const single = wrapper.get('tr[data-row-key="6"] .task-binding-summary')
  expect(single.get('a').text()).toBe(group.name)
  expect(single.get('.task-binding-summary-note').text()).toBe(task.target_name)
  const summary = wrapper.get('tr[data-row-key="7"] .task-binding-summary')
  expect(summary.get('a').text()).toBe('8 项绑定')
  expect(summary.get('.task-binding-summary-note').text()).toBe('通用 1 · 应用 7')
  expect(summary.text()).not.toContain('巡检组 1')
  await summary.get('a').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks&task=7')
  expect(wrapper.get('.task-binding-list').findAll('[role="menuitem"]')).toHaveLength(8)
  expect(wrapper.get('.task-binding-detail').text()).toContain('巡检组详情')
})

it('刷新可按 URL 恢复标签或任务配置，浏览器历史可恢复标签', async () => {
  await loadPage(['inspection:view'], { url: '/sys/inspection?tab=schedules' })
  expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('定时任务')
  await wrapper.findAll('[role="tab"]').find((tab) => tab.text() === '巡检组').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=groups')
  router.back()
  await flushPromises()
  expect(wrapper.get('[role="tab"][aria-selected="true"]').text()).toBe('定时任务')
  wrapper.unmount()
  await loadPage(['inspection:view'], { url: '/sys/inspection?tab=tasks&task=7' })
  expect(wrapper.get('.task-editor h1').text()).toBe('查看巡检任务')
  expect(wrapper.get('.task-binding-detail').text()).toContain(task.target_name)
})

it('直接打开新增地址仍需要任务创建权限', async () => {
  await loadPage(['inspection:view'], { url: '/sys/inspection?tab=tasks&task=new' })
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks')
  expect(wrapper.find('.task-editor').exists()).toBe(false)
})

it('巡检组独立地址可刷新编辑并保存，返回巡检组列表', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update'], { url: '/sys/inspection?tab=groups&group=2' })
  const editor = wrapper.get('.group-editor')
  expect(editor.get('h1').text()).toBe('编辑巡检组')
  expect(wrapper.get('.workspace-tabs').isVisible()).toBe(false)
  await editor.get('input').setValue('更新后的巡检组')
  await editor.findAll('button').find((button) => /^保\s*存$/.test(button.text())).trigger('click')
  await flushPromises()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/groups/2/', expect.objectContaining({ name: '更新后的巡检组' }))
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=groups')
  expect(wrapper.find('.group-editor').exists()).toBe(false)
})

it('巡检组新增地址受创建权限保护，授权后可直接进入独立新增页', async () => {
  const url = '/sys/inspection?tab=groups&group=new'
  await loadPage(['inspection:view'], { url })
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=groups')
  expect(wrapper.find('.group-editor').exists()).toBe(false)
  wrapper.unmount()
  await loadPage(['inspection:view', 'inspection:groups:create'], { url })
  expect(wrapper.get('.group-editor h1').text()).toBe('新增巡检组')
  expect(wrapper.findAll('.group-editor .check-editor')).toHaveLength(1)
})

it('巡检组列表可组合左侧应用筛选与右侧名称搜索，并先筛选再分页', async () => {
  const groupList = [
    ...Array.from({ length: 11 }, (_, index) => ({ ...group, id: index + 10, name: `数据库巡检 ${index + 1}` })),
    { ...group, id: 30, name: 'TIB 巡检' },
    { ...group, id: 31, name: 'TIB 主机巡检', category: 'general', application: null },
  ]
  await loadPage(['inspection:view'], { groupList, url: '/sys/inspection?tab=groups' })
  request.get.mockClear()
  const nav = wrapper.get('input[aria-label="搜索分类或应用"]')
  const search = wrapper.get('input[aria-label="搜索巡检组名称"]')
  const nodes = () => wrapper.findAll('.service-tree-node-label')
  const rows = () => wrapper.findAll('tr[data-row-key]').map((row) => row.attributes('data-row-key'))
  await nav.setValue(' 数据库 ')
  expect(nodes().map((node) => node.text())).toEqual(['全部组', '数据库（12）'])
  await nodes()[1].trigger('click')
  await wrapper.get('.ant-pagination-item-2').trigger('click')
  expect(rows()).toEqual(['20', '30'])
  await search.setValue('  tib  ')
  expect(rows()).toEqual(['30'])
  await nav.setValue('通用')
  expect(nodes().map((node) => node.text())).toEqual(['全部组', '通用（1）'])
  expect(rows()).toEqual(['30', '31'])
  await nodes()[1].trigger('click')
  expect(rows()).toEqual(['31'])
  await search.setValue('')
  await nav.setValue('')
  expect(nodes()).toHaveLength(3)
  expect(rows()).toEqual(['31'])
  expect(request.get).not.toHaveBeenCalled()
})

const groupWithEnvironment = {
  ...group,
  shared_env: [{ name: 'APP_PASSWORD', credential: true }, { name: 'EMPTY', value: '' }],
  checks: [
    { ...group.checks[0], enabled: true, config: { ...group.checks[0].config, environment: [
      { name: 'APP_PASSWORD', shared: true }, { name: 'LC_ALL', value: '' },
    ], input_commands: [
      { key: 'locale', exec: 'locale', parse: 'raw', env: { LEGACY: 'unused' }, credential_env: ['OLD_SLOT'] },
      { key: 'version', exec: 'version', parse: 'raw' },
    ] } },
    { ...group.checks[0], enabled: false, name: '另一项', config: { ...group.checks[0].config } },
  ],
}
const environmentPage = { groupDetail: groupWithEnvironment, url: '/sys/inspection?tab=groups&group=2' }

it('保存组共享变量和每个检查项的环境变量，保留空字符串且不再提交逐命令环境变量', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update', 'inspection:credentials:authorize'], environmentPage)
  const multilineCommand = 'locale\nlocale -a'
  await wrapper.get('textarea[aria-label="采集命令"]').setValue(multilineCommand)
  const checkEnvironment = wrapper.get('section[aria-label="检查项环境变量"]')
  expect(checkEnvironment.text()).toContain('APP_PASSWORD（应用密码凭据）')
  expect(checkEnvironment.get('textarea[aria-label="固定值"]').element.value).toBe('')
  const addVariable = checkEnvironment.findAll('button').find((button) => button.text().includes('添加变量'))
  await addVariable.trigger('click')
  await checkEnvironment.findAll('input[aria-label="变量名"]').at(-1).setValue('LOCAL')
  await checkEnvironment.findAll('textarea[aria-label="固定值"]').at(-1).setValue(' value ')
  await addVariable.trigger('click')
  await checkEnvironment.findAll('textarea[aria-label="固定值"]').at(-1).setValue('discard this')
  const selects = (label) => wrapper.findAllComponents(Select).filter((select) => select.attributes('aria-label') === label)
  selects('变量来源').at(-1).vm.$emit('change', 'shared')
  await flushPromises()
  const sharedSelect = selects('引用组共享变量').at(-1)
  expect(sharedSelect.props('options')).toContainEqual({ value: 'EMPTY', label: 'EMPTY' })
  sharedSelect.vm.$emit('update:value', 'EMPTY')
  await wrapper.vm.submitGroup()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/groups/2/', expect.objectContaining({
    shared_env: groupWithEnvironment.shared_env,
    checks: [
      expect.objectContaining({ enabled: true, config: expect.objectContaining({
        environment: [
          ...groupWithEnvironment.checks[0].config.environment,
          { name: 'LOCAL', value: ' value ' }, { name: 'EMPTY', shared: true },
        ],
        input_commands: [{ key: 'locale', exec: multilineCommand, parse: 'raw' }, { key: 'version', exec: 'version', parse: 'raw' }],
      }) }),
      expect.objectContaining({ enabled: false, config: expect.objectContaining({ environment: [] }) }),
    ],
  }))
})

it('拒绝无效名称、重复变量或未定义的共享引用，并定位未选中的出错检查项', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update', 'inspection:credentials:authorize'], environmentPage)
  const { shared_env, checks } = wrapper.vm.groupForm
  shared_env[1].name = 'BAD-NAME'
  await wrapper.vm.submitGroup()
  expect(request.patch).not.toHaveBeenCalled()
  shared_env[1].name = ' APP_PASSWORD '
  await wrapper.vm.submitGroup()
  expect(request.patch).not.toHaveBeenCalled()
  shared_env[1].name = 'EMPTY'
  checks[1].config.environment = [{ name: 'MISSING', shared: true }]
  await wrapper.vm.submitGroup()
  expect(request.patch).not.toHaveBeenCalled()
  expect(wrapper.get('#group-check-detail-title').text()).toBe('检查项 2')
  checks[1].config.environment = [{ name: 'EMPTY', shared: true }, { name: 'EMPTY', value: '' }]
  await wrapper.vm.submitGroup()
  expect(request.patch).not.toHaveBeenCalled()
})

it('只读巡检组可查看共享凭据和检查项引用，但无法修改', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update'], environmentPage)
  expect(wrapper.get('.group-editor h1').text()).toBe('查看巡检组')
  const command = wrapper.get('textarea[aria-label="采集命令"]').element
  expect(command.value).toBe('locale')
  expect(command.readOnly).toBe(true)
  const sharedEnvironment = wrapper.get('section[aria-label="组共享环境变量"]')
  expect(sharedEnvironment.text()).toContain('应用密码凭据')
  expect(sharedEnvironment.get('input[aria-label="变量名"]').element.value).toBe('APP_PASSWORD')
  expect(sharedEnvironment.get('textarea[aria-label="固定值"]').element.readOnly).toBe(true)
  const checkEnvironment = wrapper.get('section[aria-label="检查项环境变量"]')
  expect(checkEnvironment.text()).toContain('APP_PASSWORD（应用密码凭据）')
  expect(checkEnvironment.get('[aria-label="引用组共享变量"] input').element.disabled).toBe(true)
  expect(checkEnvironment.find('button').exists()).toBe(false)
})

it('逻辑服务明确转换旧授权，命令版本变化后仍显示服务授权并可撤销', async () => {
  const page = { taskDetail: multiTask, url: '/sys/inspection?tab=tasks&task=7' }
  await loadPage(['inspection:view', 'inspection:tasks:update'], page)
  expect(wrapper.text()).not.toContain('查看已保存绑定的授权')
  wrapper.unmount()
  await loadPage(['inspection:view', 'inspection:tasks:update', 'inspection:credentials:authorize'], page)
  const path = 'sys/inspection/tasks/7/bindings/71/credentials/'
  const references = { APP_PASSWORD: 19 }
  const review = { slots: ['APP_PASSWORD'], version: 'current', mount: { mount_type: 'service' }, checks: [],
    grant: { version: 'old', references, authorized_by: 'operator' }, options: [{ id: 19, name: '应用密码' }] }
  request.get.mockResolvedValueOnce({ data: { data: review } })
  request.post.mockResolvedValueOnce({ data: { data: { ...review, grant: { ...review.grant, service_id: 17, version: 'current' } } } })
  const click = (name) => wrapper.findAll('button').find((button) => button.text() === name).trigger('click')
  await click('查看已保存绑定的授权')
  await flushPromises()
  expect(request.get).toHaveBeenCalledWith(path)
  expect(wrapper.text()).toContain('版本授权待更新')
  await click('授权此服务绑定')
  await flushPromises()
  expect(request.post).toHaveBeenCalledWith(path, { version: 'current', references })
  request.get.mockResolvedValueOnce({ data: { data: { ...review, version: 'after-edit', grant: { ...review.grant, service_id: 17 } } } })
  await click('查看已保存绑定的授权')
  await flushPromises()
  expect(wrapper.text()).toContain('已授权（operator）')
  request.post.mockResolvedValueOnce({ data: { data: { grant: null } } })
  await click('撤销授权')
  await flushPromises()
  expect(request.post).toHaveBeenLastCalledWith(path, { references: {} })
  expect(wrapper.text()).toContain('未授权')
})

it('检查项可逐项上移和下移，保持原选择并保存新顺序', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update', 'inspection:credentials:authorize'], environmentPage)
  const editor = wrapper.get('.group-editor')
  const rows = () => editor.findAll('.group-check-layout [role="menuitem"]')
  const button = (index, label) => rows()[index].get(`button[aria-label="${label}"]`)
  expect(button(0, '上移').element.disabled).toBe(true)
  expect(button(1, '下移').element.disabled).toBe(true)
  const search = editor.get('input[aria-label="按检查项名称搜索"]')
  await search.setValue('另一项')
  expect(button(0, '上移').element.disabled).toBe(true)
  await search.setValue('')
  await button(1, '上移').trigger('click')
  expect(rows()[0].text()).toContain('1. 另一项')
  await button(0, '下移').trigger('click')
  expect(rows()[1].text()).toContain('2. 另一项')
  await button(0, '下移').trigger('click')
  expect(editor.get('#group-check-detail-title').text()).toBe('检查项 1')
  expect(editor.get('.group-check-detail input').element.value).toBe('另一项')
  expect(request.patch).not.toHaveBeenCalled()
  await wrapper.vm.submitGroup()
  expect(request.patch).toHaveBeenCalledWith('sys/inspection/groups/2/', expect.objectContaining({
    checks: [
      expect.objectContaining({ name: '另一项', order: 0 }),
      expect.objectContaining({ name: groupWithEnvironment.checks[0].name, order: 1 }),
    ],
  }))
})

it('巡检组可按名称筛选和切换检查项，保留右侧未保存的输入', async () => {
  await loadPage(['inspection:view', 'inspection:groups:update'], { url: '/sys/inspection?tab=groups&group=2' })
  const editor = wrapper.get('.group-editor')
  const detail = () => editor.get('.group-check-detail')
  const items = () => editor.findAll('.group-check-layout [role="menuitem"]')
  const search = editor.get('input[aria-label="按检查项名称搜索"]')
  expect(detail().get('textarea').element.value).toBe('package baseline')
  await detail().get('input').setValue('Database 配置')
  expect(items()[0].get('strong').text()).toBe('1. Database 配置(停用)')
  const label = () => items()[0].get('.group-check-status')
  expect(label().classes()).not.toContain('group-check-status-enabled')
  await detail().get('[role="switch"]').trigger('click')
  expect(items()[0].get('strong').text()).toBe('1. Database 配置(启用)')
  expect(label().classes()).toContain('group-check-status-enabled')
  await detail().get('textarea').setValue('package baseline # 未保存')
  await editor.findAll('button').find((button) => button.text().includes('添加检查项')).trigger('click')
  expect(items()).toHaveLength(2)
  expect(detail().get('#group-check-detail-title').text()).toBe('检查项 2')
  expect(detail().get('textarea').element.value).not.toContain('未保存')
  await search.setValue('不存在')
  expect(items()).toHaveLength(0)
  expect(editor.text()).toContain('没有匹配的检查项')
  await search.setValue('  dataBASE  ')
  expect(items()).toHaveLength(1)
  expect(items()[0].text()).toContain('Database 配置')
  expect(detail().get('textarea').element.value).toBe('package baseline # 未保存')
  await detail().get('input').setValue('更新后的检查项')
  expect(detail().get('input').element.value).toBe('更新后的检查项')
  expect(editor.findAll('.group-check-detail')).toHaveLength(1)
  await wrapper.vm.submitGroup()
  expect(detail().get('#group-check-detail-title').text()).toBe('检查项 2')
  expect(search.element.value).toBe('')
  expect(request.patch).not.toHaveBeenCalled()
})

it('从任务配置打开巡检组后返回，未保存的任务内容仍在', async () => {
  await loadPage(['inspection:view', 'inspection:tasks:update'], { url: '/sys/inspection?tab=tasks&task=7' })
  const editor = wrapper.get('.task-editor')
  await editor.get('input').setValue('未保存的任务名')
  await editor.findAll('a').find((link) => link.text() === '巡检组详情').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks&task=7&group=2')
  expect(editor.isVisible()).toBe(false)
  expect(wrapper.get('.group-editor h1').text()).toBe('查看巡检组')
  await wrapper.get('.group-editor button').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=tasks&task=7')
  expect(editor.get('input').element.value).toBe('未保存的任务名')
})

it('执行详情区分同组绑定并显示跳过原因，每条结果标记所属绑定', async () => {
  const executionDetail = {
    id: 42, task_name: task.name, status: 'success',
    service_snapshot: { mounts: [
      { binding_id: 71, group_name: group.name, target_name: '逻辑服务 C' },
      { binding_id: 72, group_name: group.name, target_name: '逻辑服务 E' },
      { binding_id: 73, group_name: group.name, target_name: '逻辑服务 F', skipped: '挂载点没有解析到部署实例' },
    ] },
    targets: [{ id: 8, target_name: '主机 C', passed: true, results: [
      { binding_id: 71, group_name: group.name, check_key: 'same-check', name: '检查配置', status: 'pass', actual_value: 'A' },
      { binding_id: 72, group_name: group.name, check_key: 'same-check', name: '检查配置', status: 'pass', actual_value: 'B' },
    ] }],
  }
  await loadPage(['inspection:view'], {
    executionDetail, executionList: [executionDetail], url: '/sys/inspection?tab=executions',
  })
  await wrapper.get('[aria-label="查看巡检执行详情"]').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=executions&execution=42')
  expect(wrapper.get('.workspace-tabs').isVisible()).toBe(false)
  const page = wrapper.get('.execution-detail-page')
  expect(page.get('h1').text()).toBe('巡检执行详情')
  expect(page.text()).toContain('逻辑服务 E')
  expect(page.text()).toContain('已跳过：挂载点没有解析到部署实例')
  const rows = page.findAll('.ant-table-tbody tr[data-row-key]')
  expect(rows.map((row) => row.text())).toEqual([
    expect.stringContaining('绑定 #71'),
    expect.stringContaining('绑定 #72'),
  ])
  await rows[0].get('.goss-detail-badge').trigger('click')
  expect(page.findAll('.result-value-card pre').map((node) => node.text())).toEqual(['A'])
  router.back()
  await flushPromises()
  expect(wrapper.find('.execution-detail-page').exists()).toBe(false)
  expect(wrapper.get('.workspace-tabs').isVisible()).toBe(true)
  router.forward()
  await flushPromises()
  expect(wrapper.get('.execution-detail-page').text()).toContain('执行 #42')
  await wrapper.get('.execution-detail-page button').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/sys/inspection?tab=executions')
})

it.each([
  [['inspection:groups:update'], '编辑巡检组', '服务状态'],
  [[], '查看巡检组', 'artemis3 · 服务状态'],
])('执行结果按权限打开对应检查项（%j），返回时保留筛选', async (permissions, title, resultName) => {
  const url = '/sys/inspection?tab=executions&execution=42'
  await loadPage(['inspection:view', ...permissions], {
    url,
    groupDetail: { ...group, checks: [...group.checks, { ...group.checks[0], name: '服务状态' }] },
    executionDetail: { id: 42, targets: [{ id: 8, target_name: '主机 C', results: [
      { group_id: 2, group_name: '执行时的组名', name: resultName, status: 'error' },
      { group_name: '历史组', name: '历史检查', status: 'pass' },
    ] }] },
  })
  const page = () => wrapper.get('.execution-detail-page')
  expect(page().findAll('.ant-table-tbody a').map((link) => link.text())).toEqual(['执行时的组名'])
  expect(page().text()).toContain('历史组')
  const search = () => page().get('input[aria-label="搜索主机名或 IP"]')
  await search().setValue('主机 C')
  const link = page().get('.ant-table-tbody a')
  expect(new URL(link.attributes('href'), 'http://localhost').searchParams.get('check')).toBe(resultName)
  await link.trigger('click')
  await flushPromises()

  expect(router.currentRoute.value.query).toEqual({ tab: 'executions', execution: '42', group: '2', check: resultName })
  expect(wrapper.find('.execution-detail-page').exists()).toBe(false)
  expect(wrapper.get('#group-editor-title').text()).toBe(title)
  expect(wrapper.get('.group-check-detail input').element.value).toBe('服务状态')
  expect(wrapper.get('.group-editor').findAll('button').some((button) => button.text().replace(/\s/g, '') === '保存')).toBe(permissions.length > 0)
  await wrapper.get('.group-editor button').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe(url)
  expect(search().element.value).toBe('主机 C')
  expect(request.get.mock.calls.filter(([path]) => path.endsWith('executions/42/'))).toHaveLength(1)
})

it('历史检查项找不到时保留巡检组配置，但不选中其他检查项', async () => {
  await loadPage(['inspection:view'], {
    url: '/sys/inspection?tab=executions&execution=42&group=2&check=removed',
    executionDetail: { id: 42, targets: [] },
  })
  const editor = wrapper.get('.group-editor')
  expect(editor.find('.group-check-detail').exists()).toBe(false)
  expect(editor.text()).toContain('请选择检查项')
  await editor.get('.task-binding-list [role="menuitem"]').trigger('click')
  expect(editor.get('.group-check-detail input').element.value).toBe(group.checks[0].name)
})

it('执行详情直接显示 OPA 断言的实际值和预期值，不显示策略和采集元数据', async () => {
  const executionDetail = {
    id: 42, task_name: task.name, status: 'success',
    targets: [{ id: 8, target_name: '主机 C', results: [
      { name: '磁盘', status: 'pass', expected_value: { query: 'data.baseline.assertions', policy: 'package baseline' },
        actual_value: { details: [{ property: 'assertion', title: '磁盘使用率', actual: '12%', expected: '< 85%' }] } },
      { name: '复合检查', status: 'pass', actual_value: { details: [
        { property: 'assertion', title: '计数', actual: 0, expected: 0 },
        { property: 'assertion', title: '状态', actual: false, expected: false },
        { property: 'assertion', title: '第三项', actual: 3, expected: 3 },
      ] } },
      { name: '采集失败', status: 'error', actual_value: null, expected_value: null },
    ] }],
  }
  await loadPage(['inspection:view'], { executionDetail, url: '/sys/inspection?tab=executions&execution=42' })
  expect(request.get.mock.calls.map(([url]) => url)).toContain('sys/inspection/executions/42/')
  expect(request.get.mock.calls.map(([url]) => url)).not.toContain('sys/inspection/executions/')
  const page = wrapper.get('.execution-detail-page')
  expect(page.findAll('th').map((cell) => cell.text())).toEqual(expect.arrayContaining(['实际值', '预期值']))
  expect(page.findAll('.result-cell-value').map((cell) => cell.text())).toEqual([
    '12%', '< 85%', '计数：0\n状态：false\n另有 1 条，展开查看', '计数：0\n状态：false\n另有 1 条，展开查看', '—', '—',
  ])
})

it('可组合主机状态、名称或 IP 与检查项结果，且不重新请求', async () => {
  const executionDetail = {
    id: 42, task_name: task.name, targets: [
      { id: 8, target_name: 'App-01', host_ip_snapshot: '192.0.2.10', status: 'failed', results: [
        { name: '成功检查', status: 'pass' },
        { name: '断言失败检查', status: 'fail', severity: 'warning' },
        { name: '执行错误检查', status: 'error' },
      ] },
      { id: 9, target_name: 'App-02', status: 'success', raw_result: { checks: [{ key: 'disk', name: '原始成功检查', status: 'pass' }] } },
      { id: 10, target_name: 'DB-01', host_ip_snapshot: '192.0.2.30', status: 'failed', error_message: '连接失败' },
      { id: 11, target_name: '192.0.2.40', host_ip_snapshot: '192.0.2.40', status: 'skipped', passed: false },
    ],
  }
  await loadPage(['inspection:view'], { executionDetail, url: '/sys/inspection?tab=executions&execution=42' })
  request.get.mockClear()
  const page = wrapper.get('.execution-detail-page')
  const selectStatus = async (label, status) => {
    const select = page.findAllComponents({ name: 'ASelect' }).find((control) => control.attributes('aria-label') === label)
    select.vm.$emit('update:value', status)
    await flushPromises()
  }
  const hosts = () => page.findAll('.execution-host-list [role="menuitem"]').map((host) => host.text())
  const search = page.get('input[aria-label="搜索主机名或 IP"]')
  expect(hosts()).toEqual(['App-01(192.0.2.10)', 'App-02', 'DB-01(192.0.2.30)', '192.0.2.40'])
  await selectStatus('按主机状态筛选', 'failed')
  expect(hosts()).toEqual(['App-01(192.0.2.10)', 'DB-01(192.0.2.30)'])
  await selectStatus('按检查项结果筛选', 'fail')
  expect(hosts()).toEqual(['App-01(192.0.2.10)', 'DB-01(192.0.2.30)'])
  expect(page.text()).toContain('断言失败检查')
  expect(page.text()).not.toMatch(/成功检查|执行错误检查/)
  await search.setValue(' 192.0.2.30 ')
  expect(hosts()).toEqual(['DB-01(192.0.2.30)'])
  expect(page.text()).toContain('连接失败')
  expect(page.text()).toContain('没有符合筛选条件的检查项')
  await search.setValue('app-02')
  expect(hosts()).toEqual([])
  expect(page.text()).toContain('没有符合条件的主机')
  await selectStatus('按主机状态筛选', 'all')
  expect(hosts()).toEqual(['App-02'])
  await selectStatus('按检查项结果筛选', 'pass')
  expect(page.get('#execution-check-list-title').text()).toBe('检查项 · App-02')
  expect(page.text()).toContain('原始成功检查')
  expect(page.text()).not.toMatch(/断言失败检查|执行错误检查/)
  await search.setValue('')
  await page.findAll('.execution-host-list [role="menuitem"]')[0].trigger('click')
  await selectStatus('按检查项结果筛选', 'error')
  expect(page.text()).toContain('执行错误检查')
  expect(page.text()).not.toContain('断言失败检查')
  expect(request.get).not.toHaveBeenCalled()
})

it('筛选成功主机时检查结果只提供成功，并清除之前的失败筛选', async () => {
  await loadPage(['inspection:view'], {
    url: '/sys/inspection?tab=executions&execution=42',
    executionDetail: { id: 42, targets: [
      { id: 8, target_name: '成功主机', status: 'success', results: [
        { name: '通过检查', status: 'pass' },
        { name: '警告检查', status: 'fail', severity: 'warning' },
      ] },
      { id: 9, target_name: '失败主机', status: 'failed', results: [{ name: '失败检查', status: 'fail' }] },
    ] },
  })
  const page = wrapper.get('.execution-detail-page')
  const select = (label) => page.findAllComponents({ name: 'ASelect' }).find((control) => control.attributes('aria-label') === label)
  const hosts = select('按主机状态筛选')
  const results = select('按检查项结果筛选')
  results.vm.$emit('update:value', 'fail')
  await flushPromises()
  expect(page.text()).toContain('警告检查')

  hosts.vm.$emit('update:value', 'success')
  await flushPromises()
  expect(results.props('options')).toEqual([{ value: 'pass', label: '成功' }])
  expect(results.props('value')).toBe('pass')
  expect(page.text()).toContain('通过检查')
  expect(page.text()).not.toContain('警告检查')

  hosts.vm.$emit('update:value', 'all')
  await flushPromises()
  expect(results.props('value')).toBe('all')
  expect(page.text()).toContain('警告检查')
})

it('巡检组选项跟随主机，合并同组绑定并只保留仍适用的筛选', async () => {
  const executionDetail = {
    id: 42, task_name: task.name,
    service_snapshot: { mounts: [
      { binding_id: 71, group_name: '应用组' },
      { binding_id: 72, group_name: '应用组' },
      { binding_id: 73, group_name: '主机组' },
      { binding_id: 74, group_name: '跳过的组' },
    ] },
    target_snapshot: [{ host_id: 101, binding_ids: [71, 72] }, { host_id: 103, binding_ids: [73] }],
    targets: [
      { id: 8, host_id_snapshot: 101, target_name: 'App-01', results: [
        { binding_id: 71, name: '应用检查 A', status: 'fail' },
        { binding_id: 72, name: '应用检查 B', status: 'fail' },
        { binding_id: 72, name: '应用检查 C', status: 'pass' },
        { group_name: '历史组', name: '历史检查', status: 'fail' },
      ] },
      { id: 9, target_name: 'App-02', results: [{ binding_id: 72, name: '应用检查 D', status: 'fail' }] },
      { id: 10, host_id_snapshot: 103, target_name: 'App-03', status: 'skipped', results: [] },
    ],
  }
  await loadPage(['inspection:view'], { executionDetail, url: '/sys/inspection?tab=executions&execution=42' })
  request.get.mockClear()
  const page = wrapper.get('.execution-detail-page')
  const [groupSelect, statusSelect] = page.get('.execution-results-layout section').findAllComponents({ name: 'ASelect' })
  expect(groupSelect.props('options').map(({ label }) => label)).toEqual(['全部巡检组', '应用组', '历史组'])
  groupSelect.vm.$emit('update:value', '应用组')
  statusSelect.vm.$emit('update:value', 'fail')
  await flushPromises()
  expect(page.text()).toContain('应用检查 A')
  expect(page.text()).toContain('应用检查 B')
  expect(page.text()).not.toMatch(/应用检查 C|历史检查/)
  groupSelect.vm.$emit('update:value', '历史组')
  await flushPromises()
  expect(page.text()).toContain('历史检查')
  expect(page.text()).not.toContain('应用检查')
  groupSelect.vm.$emit('update:value', '应用组')
  const hosts = () => page.findAll('.execution-host-list [role="menuitem"]')
  expect(hosts()).toHaveLength(3)
  await hosts()[1].trigger('click')
  expect(groupSelect.props('options').map(({ label }) => label)).toEqual(['全部巡检组', '应用组'])
  expect(groupSelect.props('value')).toBe('应用组')
  expect(page.text()).toContain('应用检查 D')
  await hosts()[2].trigger('click')
  expect(groupSelect.props('options').map(({ label }) => label)).toEqual(['全部巡检组', '主机组'])
  expect(groupSelect.props('value')).toBe('')
  expect(request.get).not.toHaveBeenCalled()
})

it.each([
  [['inspection:view'], 'execution=0', '巡检执行详情地址无效'],
  [[], 'execution=42', '没有权限查看巡检执行详情'],
])('无效或无权访问的详情地址不请求执行记录 (%s, %s)', async (perms, query, error) => {
  await loadPage(perms, { url: `/sys/inspection?tab=executions&${query}` })
  expect(wrapper.get('.execution-detail-page').text()).toContain(error)
  expect(request.get.mock.calls.some(([url]) => url.includes('/executions/'))).toBe(false)
})

it('切换执行记录时，迟到的响应不会覆盖当前详情或错误', async () => {
  await loadPage(['inspection:view'], { url: '/sys/inspection?tab=executions' })
  let finish
  request.get.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
  await router.push('/sys/inspection?tab=executions&execution=41')
  await flushPromises()
  expect(wrapper.get('.execution-detail-page').text()).toContain('加载巡检执行详情中')
  request.get.mockRejectedValueOnce(new Error('执行记录已删除'))
  await router.push('/sys/inspection?tab=executions&execution=42')
  await flushPromises()
  finish({ data: { data: { id: 41, task_name: '旧执行' } } })
  await flushPromises()
  expect(wrapper.get('.execution-detail-page').text()).toContain('执行记录已删除')
  expect(wrapper.get('.execution-detail-page').text()).not.toContain('旧执行')
})
