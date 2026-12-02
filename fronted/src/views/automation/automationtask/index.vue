<template>
  <div class="automation-page">
    <TaskListCard
      :task-keyword="taskKeyword"
      :task-loading="taskLoading"
      :playbook-loading="playbookLoading"
      :task-columns="taskColumns"
      :tasks="tasks"
      :task-pagination="taskPagination"
      :can-view-task="canViewTask"
      :can-edit-task="canEditTask"
      :task-status-updating-id="taskStatusUpdatingId"
      :running-task-id="runningTaskId"
      :timezone="userTimezone"
      :format-env-var-cell="formatEnvVarCell"
      :format-env-var-cell-full-text="formatEnvVarCellFullText"
      :format-update-time="formatUpdateTime"
      @update:taskKeyword="taskKeyword = $event; schedule($event)"
      @search="submitNow"
      @create="openCreateModal"
      @reload="reloadAll"
      @table-change="handleTaskTableChange"
      @edit="openEditModal"
      @status-change="onChangeTaskStatus"
      @goto-template="goToPlaybookTemplate"
      @goto-inventory="goToInventory"
      @open-scope-preview="openScopePreviewModal"
      @run-now="openRunNowModal"
      @logs="viewTaskLogs"
      @delete="openDeleteTaskConfirm"
    />

    <TaskFormModal
      :read-only="taskReadOnly"
      :is-create-mode="isCreateMode"
      :open="taskModalVisible"
      :confirm-loading="modalSubmitting"
      :task-form="taskForm"
      :get-task-modal-popup-container="getTaskModalPopupContainer"
      :task-template-options="taskTemplateOptions"
      :task-template-loading="taskTemplateLoading"
      :task-template-placeholder="taskTemplatePlaceholder"
      :inventory-options="inventoryOptions"
      :limit-input-placeholder="LIMIT_INPUT_PLACEHOLDER"
      :task-limit-precheck-ok="taskLimitPrecheckOk"
      :task-limit-prechecking="taskLimitPrechecking"
      :task-limit-precheck-text="taskLimitPrecheckText"
      :task-limit-all-hosts="taskLimitAllHosts"
      :task-limit-matched-hosts="taskLimitMatchedHosts"
      :task-env-vars-label="taskEnvVarsLabel"
      :task-env-vars-placeholder="taskEnvVarsPlaceholder"
      @submit="submitTask"
      @cancel="taskModalVisible = false"
      @task-limit-host-click="handleTaskLimitHostClick"
      @task-limit-toggle="handleTaskLimitToggle"
      @task-limit-remove-token="handleTaskLimitRemoveToken"
    />

    <RunNowModal
      :open="runNowModalVisible"
      :confirm-loading="runNowSubmitting"
      :precheck-ok="runNowPrecheckOk"
      :prechecking="runNowPrechecking"
      :precheck-text="runNowPrecheckText"
      :run-now-limit="runNowLimit"
      :all-hosts="runNowAllHosts"
      :matched-hosts="runNowMatchedHosts"
      :limit-input-placeholder="LIMIT_INPUT_PLACEHOLDER"
      @update:runNowLimit="(value) => (runNowLimit = value)"
      @confirm="confirmRunNow"
      @cancel="closeRunNowModal"
      @host-click="handleRunNowHostClick"
      @toggle-limit-host="handleRunNowLimitToggle"
      @remove-limit-token="handleRunNowRemoveToken"
    />

    <ExecutionScopePreviewModal
      :title="scopePreviewTitle"
      :open="scopePreviewModalVisible"
      :hosts="scopePreviewHosts"
      :total="scopePreviewTotal"
      @close="closeScopePreviewModal"
      @host-click="handleScopePreviewHostClick"
    />
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { createPagination } from '@/util/tableStyle'
import { useListFilter } from '@/util/listFilter'
import { message } from 'ant-design-vue'
import { useRoute, useRouter } from 'vue-router'
import { formatTimeWithTimezone } from '@/util/timezone'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import store from '@/store'
import {
  getPlaybookList,
  getInventoryList,
  getTask,
  getTaskList,
  createTask,
  batchDeleteTasks,
  updateTask,
  precheckTaskRun,
  runTaskNow,
  precheckInventoryLimit,
} from '@/api/sys/automation'
import { checkPermission } from '@/directives/permission/permission'
import { buildAutomationInventoryRoute, buildAutomationTemplateRoute } from '../utils/navigation'
import ExecutionScopePreviewModal from '../components/ExecutionScopePreviewModal.vue'
import TaskListCard from './components/TaskListCard/index.vue'
import RunNowModal from './components/RunNowModal/index.vue'
import TaskFormModal from './components/TaskFormModal/index.vue'
import {
  buildRunNowPayload,
  resolveTaskSubmitErrorMessage,
} from './controller'
import './style.css'
import { assertBatchDeleteSucceeded, openDeleteConfirm } from '@/util/deleteConfirm'
import {
  LIMIT_INPUT_PLACEHOLDER,
  removeLimitToken,
  resolveMatchedHostLimitToken,
  toggleLimitToken,
} from '../utils/scopeHelpers'
import {
  ASSET_HOST_ROUTE_CANDIDATES,
  TASK_COLUMNS,
  resolveTaskListOrdering,
  parseJsonObjectText,
  formatEnvVarCellText,
} from '../utils/automationTaskHelpers'

const route = useRoute()
const router = useRouter()
const getTaskModalPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const canViewTask = computed(() => checkPermission('automation:tasks:view'))
const taskReadOnly = computed(() => !isCreateMode.value && !canEditTask.value)
const canEditTask = computed(() => checkPermission('automation:tasks:update'))
const tasks = ref([])
const taskLoading = ref(false)
const taskKeyword = ref('')
const taskPagination = reactive(createPagination())

const playbooks = ref([])
const playbookLoading = ref(false)
const playbookOptions = ref([])
const inventories = ref([])
const inventoryOptions = ref([])

const taskModalVisible = ref(false)
const scopePreviewModalVisible = ref(false)
const scopePreviewTitle = ref('执行范围主机预览')
const scopePreviewHosts = ref([])
const scopePreviewTotal = ref(0)
const modalSubmitting = ref(false)
const isCreateMode = ref(true)
const editingTaskId = ref(null)
const runningTaskId = ref(null)
const taskStatusUpdatingId = ref(null)
const runNowModalVisible = ref(false)
const runNowSubmitting = ref(false)
const runNowPrechecking = ref(false)
const runNowTask = ref(null)
const runNowLimit = ref('')
const runNowHostCount = ref(0)
const runNowEffectiveLimit = ref('')
const runNowAllHosts = ref([])
const runNowMatchedHosts = ref([])
const runNowPrecheckOk = ref(false)
const runNowPrecheckMessage = ref('请输入 Limit，系统将实时预检匹配结果')
let runNowPrecheckTimer = null
let runNowPrecheckSeq = 0
const taskLimitPrechecking = ref(false)
const taskLimitPrecheckOk = ref(false)
const taskLimitPrecheckMessage = ref('请选择 Inventory 后输入 Limit，系统将实时预检')
const taskLimitAllHosts = ref([])
const taskLimitMatchedHosts = ref([])
let taskLimitPrecheckTimer = null
let taskLimitPrecheckSeq = 0

const taskForm = reactive({
  name: '',
  template: null,
  inventory: null,
  default_limit: '',
  execution_timeout_seconds: 600,
  env_vars_text: '',
  enabled: true,
  remark: '',
  // 执行身份配置：dj-agent 以 root 运行，任务实际执行时 setuid/setgid 降权到 run_as_user/run_as_group
  run_as_user: '',
  run_as_group: '',
  work_directory: '/tmp',
})

const taskColumns = TASK_COLUMNS
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')

function formatUpdateTime(timeText, timezone) {
  if (!timeText) {
    return '-'
  }
  return formatTimeWithTimezone(timeText, timezone || 'Asia/Shanghai')
}

const taskTemplateOptions = computed(() => {
  return playbookOptions.value
})

const taskTemplateLoading = computed(() => {
  return playbookLoading.value
})

const taskTemplatePlaceholder = computed(() => {
  return '请选择 Playbook 模板'
})

const taskEnvVarsLabel = computed(() => {
  return 'Playbook 变量 JSON（可选）'
})

const taskEnvVarsPlaceholder = computed(() => {
  return '{"env":"prod","batch":20}'
})

const taskSort = reactive({
  field: null,
  order: null,
})


function resolveTaskOrdering() {
  return resolveTaskListOrdering(taskSort)
}

function formatEnvVarCell(value) {
  return formatEnvVarCellText(value)
}

function formatEnvVarCellFullText(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return '-'
  }
  const entries = Object.entries(value)
  if (!entries.length) {
    return '{}'
  }
  const isFlat = entries.every(([key, item]) => {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(String(key))) {
      return false
    }
    const itemType = typeof item
    return item == null || itemType === 'string' || itemType === 'number' || itemType === 'boolean'
  })
  return isFlat
    ? entries.map(([key, item]) => `${key}=${String(item ?? '')}`).join('; ')
    : JSON.stringify(value)
}

function openScopePreviewModal(record) {
  scopePreviewHosts.value = Array.isArray(record?.limit_preview_hosts) ? [...record.limit_preview_hosts] : []
  scopePreviewTotal.value = Number(record?.limit_preview_total || 0)
  scopePreviewTitle.value = `执行范围主机预览 / ${record?.name || '-'}`
  scopePreviewModalVisible.value = true
}

function closeScopePreviewModal() {
  scopePreviewModalVisible.value = false
}

function handleScopePreviewHostClick(item) {
  goToAssetHost(item?.host_id, item?.host_name)
}

async function loadPlaybooks() {
  playbookLoading.value = true
  try {
    // 只列「通用」模板：software_package / agent 是系统托管模板（由监控软件仓库、Agent 安装/更新
    // 各自派发），不应在自动化任务里手动选择执行，否则会绕过它们自己的参数与生命周期。
    const res = await getPlaybookList({ page: 1, page_size: 200, ordering: '-id', category: 'general' })
    const data = res?.data?.data || {}
    playbooks.value = data.results || []
    playbookOptions.value = playbooks.value
      .map((item) => ({ value: item.id, label: item.name }))
  } finally {
    playbookLoading.value = false
  }
}

async function loadInventories() {
  const res = await getInventoryList({ page: 1, page_size: 500, ordering: '-id' })
  const data = res?.data?.data || {}
  inventories.value = data.results || []
  inventoryOptions.value = inventories.value
    .map((item) => ({ value: item.id, label: item.name }))
}

const { schedule, submitNow } = useListFilter(() => loadTasks(true))
let taskRequest = 0
async function loadTasks(resetPage = false) {
  const request = ++taskRequest
  if (resetPage) {
    taskPagination.current = 1
  }
  taskLoading.value = true
  try {
    const normalizedKeyword = String(taskKeyword.value || '').trim()
    const exactTaskId = /^\d+$/.test(normalizedKeyword) ? Number(normalizedKeyword) : 0
    const res = await getTaskList({
      page: taskPagination.current,
      page_size: taskPagination.pageSize,
      ordering: resolveTaskOrdering(),
      search: exactTaskId > 0 ? undefined : (normalizedKeyword || undefined),
      task_id: exactTaskId > 0 ? String(exactTaskId) : undefined,
    })
    if (request !== taskRequest) return
    const data = res?.data?.data || {}
    tasks.value = data.results || []
    taskPagination.total = data.count || 0
  } finally {
    if (request === taskRequest) taskLoading.value = false
  }
}

async function initializeTaskList() {
  const rawTaskId = Array.isArray(route.query.task_id) ? route.query.task_id[0] : route.query.task_id
  const taskId = Number(rawTaskId)
  if (!Number.isInteger(taskId) || taskId <= 0) {
    return loadTasks(true)
  }

  taskKeyword.value = String(taskId)
  await submitNow()

  await openEditModal({ id: taskId })

  const nextQuery = { ...route.query }
  delete nextQuery.task_id
  await router.replace({ path: route.path, query: nextQuery })
}

function resolveAssetHostListPath() {
  for (const path of ASSET_HOST_ROUTE_CANDIDATES) {
    const resolved = router.resolve({ path })
    if (Array.isArray(resolved?.matched) && resolved.matched.length > 0) {
      return path
    }
  }
  return ''
}

function goToAssetHost(hostId, hostName = '') {
  const normalizedHostId = Number(hostId)
  if (!Number.isInteger(normalizedHostId) || normalizedHostId <= 0) {
    return
  }

  const hostListPath = resolveAssetHostListPath()
  if (!hostListPath) {
    message.warning('未找到资产主机页面路由')
    return
  }

  const searchText = String(hostName || '').trim()
  router.push({
    path: hostListPath,
    query: {
      host_id: String(normalizedHostId),
      ...(searchText ? { search: searchText } : {}),
    },
  })
}

function resetTaskForm() {
  taskForm.name = ''
  taskForm.template = null
  taskForm.inventory = null
  taskForm.default_limit = ''
  taskForm.execution_timeout_seconds = 600
  taskForm.env_vars_text = ''
  taskForm.enabled = true
  taskForm.remark = ''
  // 执行身份配置
  taskForm.run_as_user = ''
  taskForm.run_as_group = ''
  taskForm.work_directory = '/tmp'
  clearTaskLimitPrecheckTimer()
  taskLimitPrecheckSeq += 1
  taskLimitPrechecking.value = false
  taskLimitPrecheckOk.value = false
  taskLimitAllHosts.value = []
  taskLimitMatchedHosts.value = []
  taskLimitPrecheckMessage.value = '请选择 Inventory 后输入 Limit，系统将实时预检'
}

async function openCreateModal() {
  if (!checkPermission('automation:tasks:create')) return
  await Promise.all([loadPlaybooks(), loadInventories()])
  isCreateMode.value = true
  editingTaskId.value = null
  resetTaskForm()
  taskModalVisible.value = true
  scheduleTaskLimitPrecheck(0)
}

async function openEditModal(record) {
  if (!canViewTask.value) return
  record = (await getTask(record.id)).data.data
  if (canEditTask.value) {
    await Promise.all([loadPlaybooks(), loadInventories()])
  } else {
    playbookOptions.value = record.playbook_template ? [{ value: record.playbook_template, label: record.template_name }] : []
    inventoryOptions.value = record.inventory ? [{ value: record.inventory, label: record.inventory_name }] : []
  }
  isCreateMode.value = false
  editingTaskId.value = record.id
  taskForm.name = record.name || ''
  taskForm.template = Number(record.playbook_template || 0) || null
  taskForm.env_vars_text = JSON.stringify(record.env_vars || {}, null, 2)
  taskForm.inventory = record.inventory || null
  // 分页候选中没有某项并不说明关联已删除；详情才是已选值的依据。
  if (taskForm.inventory && !inventoryOptions.value.some(opt => opt.value === taskForm.inventory)) {
    inventoryOptions.value.push({ value: taskForm.inventory, label: record.inventory_name })
  }
  if (taskForm.template && !playbookOptions.value.some(opt => opt.value === taskForm.template)) {
    playbookOptions.value.push({ value: taskForm.template, label: record.template_name })
  }
  taskForm.default_limit = record.default_limit || ''
  taskForm.execution_timeout_seconds = Number(record.execution_timeout_seconds) > 0
    ? Number(record.execution_timeout_seconds)
    : 600
  taskForm.enabled = !!record.enabled
  taskForm.remark = record.remark || ''
  // 执行身份配置
  taskForm.run_as_user = record.run_as_user || ''
  taskForm.run_as_group = record.run_as_group || ''
  taskForm.work_directory = record.work_directory || '/tmp'
  taskModalVisible.value = true
  if (!taskReadOnly.value) {
    scheduleTaskLimitPrecheck(0)
  }
}

async function submitTask() {
  if (taskReadOnly.value || !checkPermission(isCreateMode.value ? 'automation:tasks:create' : 'automation:tasks:update')) return
  if (!taskForm.name || !String(taskForm.name).trim()) {
    message.error('请输入任务名称')
    return
  }
  if (!taskForm.template) {
    message.error('请选择模板')
    return
  }

  let envVars = {}
  try {
    envVars = parseJsonObjectText(taskForm.env_vars_text, 'Playbook 变量 JSON')
  } catch (error) {
    message.error(error.message)
    return
  }

  const timeoutSeconds = Number(taskForm.execution_timeout_seconds)
  if (!Number.isInteger(timeoutSeconds) || timeoutSeconds < 1 || timeoutSeconds > 14400) {
    message.error('执行超时必须是 1-14400 之间的整数秒')
    return
  }

  const runAsUser = String(taskForm.run_as_user || '').trim()
  if (!runAsUser) {
    message.error('请输入执行用户（dj-agent 以 root 运行，任务必须显式指定降权执行的系统用户）')
    return
  }

  const payload = {
    name: String(taskForm.name).trim(),
    playbook_template: Number(taskForm.template),
    inventory: Number(taskForm.inventory) > 0 ? Number(taskForm.inventory) : null,
    default_limit: String(taskForm.default_limit || '').trim(),
    execution_timeout_seconds: timeoutSeconds,
    env_vars: envVars,
    enabled: !!taskForm.enabled,
    remark: taskForm.remark || '',
    // 执行身份配置
    run_as_user: runAsUser,
    run_as_group: String(taskForm.run_as_group || '').trim(),
    work_directory: String(taskForm.work_directory || '').trim() || '/tmp',
  }

  modalSubmitting.value = true
  try {
    if (isCreateMode.value) {
      await createTask(payload)
      message.success('任务创建成功')
    } else {
      await updateTask(editingTaskId.value, payload)
      message.success('任务更新成功')
    }
    taskModalVisible.value = false
    await loadTasks(false)
  } catch (error) {
    message.error(resolveTaskSubmitErrorMessage(error))
  } finally {
    modalSubmitting.value = false
  }
}

async function removeTask(record) {
  const response = await batchDeleteTasks([record.id])
  assertBatchDeleteSucceeded(response, [record.id])
  message.success('任务已删除')
  await loadTasks(false)
}

async function onChangeTaskStatus(checked, record) {
  if (!record?.id) {
    return
  }

  if (!canEditTask.value) {
    message.warning('没有状态修改权限')
    return
  }

  const targetEnabled = checked === true
  const originalEnabled = record.enabled === true
  if (targetEnabled === originalEnabled) {
    return
  }

  taskStatusUpdatingId.value = record.id
  record.enabled = targetEnabled
  try {
    await updateTask(record.id, { enabled: targetEnabled })
    message.success('状态修改成功')
  } catch (error) {
    record.enabled = originalEnabled
    message.error(error?.response?.data?.msg || error?.message || '状态修改失败')
  } finally {
    taskStatusUpdatingId.value = null
  }
}

function openDeleteTaskConfirm(record) {
  const taskName = String(record?.name || '').trim() || `#${record?.id || '-'}`
  openDeleteConfirm({
    title: '确认删除任务',
    summary: '删除任务定义，保留执行历史与日志；存在未结束作业时不能删除。',
    items: [`任务: ${taskName}`],
    onConfirm: () => removeTask(record),
  })
}

function clearRunNowPrecheckTimer() {
  if (runNowPrecheckTimer) {
    clearTimeout(runNowPrecheckTimer)
    runNowPrecheckTimer = null
  }
}

function clearTaskLimitPrecheckTimer() {
  if (taskLimitPrecheckTimer) {
    clearTimeout(taskLimitPrecheckTimer)
    taskLimitPrecheckTimer = null
  }
}

const taskLimitPrecheckText = computed(() => {
  if (taskLimitPrechecking.value && taskLimitPrecheckMessage.value === '正在预检...') {
    return '正在预检...'
  }
  return taskLimitPrecheckMessage.value
})

async function doTaskLimitPrecheck() {
  if (!taskModalVisible.value || taskReadOnly.value) {
    return
  }

  const inventoryId = Number(taskForm.inventory)
  if (!Number.isInteger(inventoryId) || inventoryId <= 0) {
    taskLimitPrecheckOk.value = false
    taskLimitPrechecking.value = false
    taskLimitAllHosts.value = []
    taskLimitMatchedHosts.value = []
    taskLimitPrecheckMessage.value = '请选择 Inventory 后输入 Limit，系统将实时预检'
    return
  }

  const currentSeq = ++taskLimitPrecheckSeq
  taskLimitPrechecking.value = true
  try {
    const limitText = String(taskForm.default_limit || '').trim()
    const baseRes = await precheckInventoryLimit(inventoryId, { limit: '' })
    if (currentSeq !== taskLimitPrecheckSeq) {
      return
    }

    let data = baseRes?.data?.data || {}
    if (limitText) {
      const narrowedRes = await precheckInventoryLimit(inventoryId, { limit: limitText })
      if (currentSeq !== taskLimitPrecheckSeq) {
        return
      }
      data = narrowedRes?.data?.data || {}
    }

    const baseData = baseRes?.data?.data || {}
    taskLimitPrecheckOk.value = !!data.ok
    taskLimitAllHosts.value = Array.isArray(baseData.matched_hosts_preview) ? baseData.matched_hosts_preview : []
    taskLimitMatchedHosts.value = Array.isArray(data.matched_hosts_preview) ? data.matched_hosts_preview : []
    taskLimitPrecheckMessage.value = data.message || '预检完成'
  } catch (error) {
    if (currentSeq !== taskLimitPrecheckSeq) {
      return
    }
    taskLimitPrecheckOk.value = false
    taskLimitAllHosts.value = []
    taskLimitMatchedHosts.value = []
    taskLimitPrecheckMessage.value = error?.message || '预检失败，请稍后重试'
  } finally {
    if (currentSeq === taskLimitPrecheckSeq) {
      taskLimitPrechecking.value = false
    }
  }
}

function scheduleTaskLimitPrecheck(delay = 300) {
  clearTaskLimitPrecheckTimer()
  taskLimitPrecheckTimer = setTimeout(() => {
    doTaskLimitPrecheck()
  }, delay)
}

function handleTaskLimitHostClick(item) {
  goToAssetHost(item?.host_id, item?.host_name)
}

function handleTaskLimitToggle(item) {
  const token = resolveMatchedHostLimitToken(item)
  taskForm.default_limit = toggleLimitToken(taskForm.default_limit, token)
}

function handleTaskLimitRemoveToken(token) {
  taskForm.default_limit = removeLimitToken(taskForm.default_limit, token)
}

async function doRunNowPrecheck() {
  if (!runNowModalVisible.value || !runNowTask.value?.id) {
    return
  }

  // 检查任务是否有inventory，没有则不能预检
  if (!runNowTask.value.inventory) {
    runNowPrecheckOk.value = false
    runNowHostCount.value = 0
    runNowAllHosts.value = []
    runNowMatchedHosts.value = []
    runNowPrechecking.value = false
    runNowPrecheckMessage.value = '任务未配置 Inventory，无法执行'
    return
  }

  const currentSeq = ++runNowPrecheckSeq
  runNowPrechecking.value = true

  try {
    const limitText = String(runNowLimit.value || '').trim()
    const baseRes = await precheckTaskRun(runNowTask.value.id, { limit: '' })
    if (currentSeq !== runNowPrecheckSeq) {
      return
    }

    let precheckData = baseRes?.data?.data || {}
    if (limitText) {
      const narrowedRes = await precheckTaskRun(runNowTask.value.id, { limit: limitText })
      if (currentSeq !== runNowPrecheckSeq) {
        return
      }
      precheckData = narrowedRes?.data?.data || {}
    }

    const baseData = baseRes?.data?.data || {}
    const hostCount = Number(precheckData.resolved_host_count || 0)
    runNowHostCount.value = hostCount
    runNowEffectiveLimit.value = String(precheckData.effective_limit || limitText)
    runNowAllHosts.value = Array.isArray(baseData.matched_hosts_preview)
      ? baseData.matched_hosts_preview
      : []
    runNowMatchedHosts.value = Array.isArray(precheckData.matched_hosts_preview)
      ? precheckData.matched_hosts_preview
      : []

    if (precheckData.ok) {
      runNowPrecheckOk.value = true
      // 直接使用后端 message，包含离线主机等警告信息
      runNowPrecheckMessage.value = precheckData.message || `预检通过，可执行主机 ${hostCount} 台`
    } else {
      runNowPrecheckOk.value = false
      runNowPrecheckMessage.value = precheckData.message || '任务预检未通过'
    }
  } catch (error) {
    if (currentSeq !== runNowPrecheckSeq) {
      return
    }
    runNowPrecheckOk.value = false
    runNowHostCount.value = 0
    runNowAllHosts.value = []
    runNowMatchedHosts.value = []
    runNowPrecheckMessage.value = error?.message || '预检失败，请稍后重试'
  } finally {
    if (currentSeq === runNowPrecheckSeq) {
      runNowPrechecking.value = false
    }
  }
}

function scheduleRunNowPrecheck(delay = 300) {
  clearRunNowPrecheckTimer()
  runNowPrecheckTimer = setTimeout(() => {
    doRunNowPrecheck()
  }, delay)
}

function handleRunNowHostClick(item) {
  goToAssetHost(item?.host_id, item?.host_name)
}

function handleRunNowLimitToggle(item) {
  const token = resolveMatchedHostLimitToken(item)
  runNowLimit.value = toggleLimitToken(runNowLimit.value, token)
}

function handleRunNowRemoveToken(token) {
  runNowLimit.value = removeLimitToken(runNowLimit.value, token)
}

function openRunNowModal(record) {
  runNowTask.value = record
  runNowLimit.value = String(record?.default_limit || '').trim()
  runNowHostCount.value = 0
  runNowEffectiveLimit.value = ''
  runNowAllHosts.value = []
  runNowMatchedHosts.value = []
  runNowPrecheckOk.value = false
  runNowPrecheckMessage.value = '正在预检...'
  runNowModalVisible.value = true
  scheduleRunNowPrecheck(0)
}

function closeRunNowModal() {
  runNowModalVisible.value = false
  runNowSubmitting.value = false
  runNowTask.value = null
  runNowAllHosts.value = []
  runNowMatchedHosts.value = []
  clearRunNowPrecheckTimer()
  runNowPrecheckSeq += 1
}

const runNowPrecheckText = computed(() => {
  if (runNowPrechecking.value && runNowPrecheckMessage.value === '正在预检...') {
    return '正在预检...'
  }
  return runNowPrecheckMessage.value
})

async function confirmRunNow() {
  if (!runNowTask.value?.id) {
    return
  }
  if (!runNowPrecheckOk.value) {
    message.error(runNowPrecheckMessage.value || '任务预检未通过，无法执行')
    return
  }

  runningTaskId.value = runNowTask.value.id
  runNowSubmitting.value = true
  try {
    const payload = buildRunNowPayload(runNowLimit.value)

    const res = await runTaskNow(runNowTask.value.id, payload)
    const createdJobId = Number(res?.data?.data?.id || 0)
    // 作业改为后台执行：接口只负责派发，不再等跑完。状态与输出在运行记录中心看。
    message.success('任务已下发，正在执行；可在运行记录中心查看状态与日志')
    goToLogs(runNowTask.value, createdJobId)
    closeRunNowModal()
  } finally {
    runningTaskId.value = null
    runNowSubmitting.value = false
  }
}

function goToLogs(record = null, jobId = null) {
  if (record && record.id) {
    const query = {
      task_id: String(record.id),
      task_name: record.name || '',
    }
    if (Number.isInteger(Number(jobId)) && Number(jobId) > 0) {
      query.job_id = String(Number(jobId))
    }
    router.push({ path: '/sys/automation/logs', query })
    return
  }
  if (Number.isInteger(Number(jobId)) && Number(jobId) > 0) {
    router.push({ path: '/sys/automation/logs', query: { job_id: String(Number(jobId)) } })
    return
  }
  router.push('/sys/automation/logs')
}

function goToPlaybookTemplate(record) {
  router.push(buildAutomationTemplateRoute(record))
}

function goToInventory(record) {
  router.push(buildAutomationInventoryRoute(record))
}

function viewTaskLogs(record) {
  goToLogs(record)
}

function handleTaskTableChange(page, _filters, sorter) {
  taskPagination.current = page.current
  taskPagination.pageSize = page.pageSize

  const nextSorter = Array.isArray(sorter) ? sorter[0] : sorter
  const allowedFields = ['name', 'enabled', 'update_time']
  if (nextSorter?.field && allowedFields.includes(nextSorter.field) && nextSorter.order) {
    taskSort.field = nextSorter.field
    taskSort.order = nextSorter.order
  } else {
    taskSort.field = null
    taskSort.order = null
  }

  loadTasks(false)
}

function reloadAll() {
  loadTasks(false)
}

watch(runNowLimit, () => {
  if (!runNowModalVisible.value) {
    return
  }
  runNowPrecheckMessage.value = '正在预检...'
  scheduleRunNowPrecheck(300)
})

watch(
  () => [taskForm.default_limit, taskForm.inventory, taskModalVisible.value],
  () => {
    if (!taskModalVisible.value || taskReadOnly.value) {
      return
    }
    taskLimitPrecheckMessage.value = '正在预检...'
    scheduleTaskLimitPrecheck(300)
  }
)

onBeforeUnmount(() => {
  clearRunNowPrecheckTimer()
  clearTaskLimitPrecheckTimer()
})

onMounted(initializeTaskList)
</script>
<style scoped src="./style.css"></style>
