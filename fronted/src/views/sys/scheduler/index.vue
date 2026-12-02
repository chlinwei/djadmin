<template>
  <div class="scheduler-page">
    <a-row class="tools" :gutter="16">
      <a-col :flex="1">
        <a-space wrap>
          <a-input-search
            class="tool-item"
            :value="filterText"
            placeholder="搜索任务名称 / 任务编码"
            allow-clear
            enter-button
            @update:value="value => { filterText = value; schedule(value) }"
            @search="submitNow"
            style="width: 280px"
          />
          <a-select
            v-model:value="filterEnabled"
            :getPopupContainer="getPopupContainer"
            :options="enabledFilterOptions"
            allow-clear
            placeholder="启用状态"
            style="width: 120px"
            @change="submitNow"
          />
          <a-select
            v-model:value="filterRunning"
            :getPopupContainer="getPopupContainer"
            :options="runningFilterOptions"
            allow-clear
            placeholder="运行状态"
            style="width: 120px"
            @change="submitNow"
          />
        </a-space>
      </a-col>
      <a-col class="right-actions">
        <a-space>
          <a-tooltip title="刷新">
            <a-button type="primary" ghost :disabled="loading" @click="submitNow">
              <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" :spin="loading" />
              <span>&nbsp;刷新</span>
            </a-button>
          </a-tooltip>
        </a-space>
      </a-col>
    </a-row>

    <!-- 这些任务看着是"启用/就绪"，其实永远不会执行（实现随 Django 后端移出）。
         不提示的话，用户只会看到"最近结果：成功"（那是 Django 时代留下的），然后把它们当成在用。 -->
    <a-alert
      v-if="unsupportedTaskCount"
      type="warning"
      show-icon
      class="unsupported-alert"
      :message="`有 ${unsupportedTaskCount} 个定时任务的实现尚未迁移到 Go：定时调度会跳过它们、手动执行也会失败（列表里标注为「未迁移」，鼠标悬停看说明）。`"
    />

    <a-card size="small" class="task-card">
      <a-table
        :columns="columns"
        :data-source="tasks"
        :loading="loading"
        :pagination="pagination"
        :scroll="{ x: 1850 }"
        rowKey="id"
        size="small"
        :locale="tableLocale"
        @change="handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'enabled'">
            <EnabledSwitch
              :checked="record.enabled === true"
              :disabled="!checkPermission('system:scheduler:update') || record.is_running || statusUpdating[record.id]"
              :loading="statusUpdating[record.id]"
              @change="(checked) => toggleEnable(record, checked)"
            />
          </template>
          <template v-else-if="column.key === 'is_running'">
            <a-tag v-if="record.is_running" color="orange" icon="loading">
              运行中...
            </a-tag>
            <a-tag v-else-if="record.is_pending" color="blue">
              等待执行
            </a-tag>
            <a-tag v-else color="green">
              就绪
            </a-tag>
          </template>
          <template v-else-if="column.key === 'menu_name'">
            <a-button
              v-if="record.menu && record.menu_name"
              type="link"
              size="small"
              @click="goToMenu(record)"
            >
              {{ record.menu_name }}
            </a-button>
            <span v-else>-</span>
          </template>
          <template v-else-if="column.key === 'code'">
            <span>{{ record.code }}</span>
            <!-- 「看着启用的任务其实永远不会跑」不该靠猜：后端给了 supported/support_note，
                 这里标出来 + tooltip 说清"定时调度会跳过、手动执行也失败"。 -->
            <a-tooltip v-if="record.supported === false" :title="record.support_note">
              <a-tag color="default" class="unsupported-tag">未迁移</a-tag>
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space>
              <a-tooltip v-if="canEditTask" title="编辑">
                <a-button size="small" type="primary" @click="openEditModal(record)">
                  <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
                </a-button>
              </a-tooltip>
              <ViewRecordButton v-else-if="checkPermission('system:scheduler:view')" @click="openEditModal(record)" />
              <a-tooltip title="历史记录">
                <a-button size="small" @click="viewLogs(record)">
                  <FontAwesomeIcon :icon="['fas', 'eye']" />
                </a-button>
              </a-tooltip>
              <!-- 没有 Go 实现的历史任务：置灰并说明原因。以前按钮可点，点完只弹一句
                   "任务提交失败: 任务 handler 尚未迁移到 Go"，既不知道是谁的问题也不知道该怎么办。 -->
              <a-tooltip :title="record.supported === false ? record.support_note : '运行'">
                <a-button
                  size="small"
                  type="primary"
                  ghost
                  @click="runNow(record)"
                  v-if="checkPermission('system:scheduler:execute')"
                  :loading="runningTaskId === record.id"
                  :disabled="record.is_running || record.is_pending || runningTaskId === record.id || record.supported === false"
                >
                  <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" />
                  <span>&nbsp;立即执行</span>
                </a-button>
              </a-tooltip>
            </a-space>
          </template>
          <!-- 展示持久化调度游标；逾期可能表示等待调度恢复，不应在前端改算成未来时间。 -->
          <template v-else-if="column.key === 'next_run_time'">
            <a-tooltip :title="nextRunTooltip(record)" placement="top">
              <span>{{ formatTimeDisplay(record.next_run_time) }}</span>
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'last_run_time' || column.key === 'run_time'">
            {{ formatTimeDisplay(record[column.dataIndex]) }}
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal
      :title="canEditTask ? '编辑调度任务' : '查看调度任务'"
      :open="editVisible"
      :width="520"
      :confirmLoading="editLoading"
      @ok="submitTask"
      @cancel="editVisible = false"
    >
      <template v-if="!canEditTask" #footer><a-button @click="editVisible = false">关闭</a-button></template>
      <a-form layout="vertical" :disabled="!canEditTask">
        <a-form-item label="任务名称" required>
          <a-input v-model:value="editForm.name" disabled />
        </a-form-item>
        <a-form-item label="任务编码" required>
          <a-input v-model:value="editForm.code" disabled />
        </a-form-item>
        <a-form-item label="关联菜单">
          <a-select
            v-model:value="editForm.menu"
            :getPopupContainer="getPopupContainer"
            :options="editForm.menu ? [{ label: editForm.menu_name, value: editForm.menu }] : []"
            :virtual="false"
            disabled
            placeholder="可选：关联一个菜单页面"
            allow-clear
            show-search
            optionFilterProp="label"
          />
        </a-form-item>
        <a-form-item label="启用状态">
          <EnabledSwitch v-model:checked="editForm.enabled" :disabled="!canEditTask" />
        </a-form-item>
        <a-form-item label="Cron 表达式" required>
          <a-input
            v-model:value="editForm.cron_expression"
            placeholder="例如：*/15 * * * *"
          />
          <div class="cron-help">使用 5 段 Cron：分 时 日 月 周</div>
        </a-form-item>
        <a-form-item label="备注">
          <a-textarea v-model:value="editForm.description" rows="3" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal
      title="任务执行日志"
      :open="logsVisible"
      :width="1100"
      :footer="null"
      @cancel="logsVisible = false"
    >
      <div class="log-filter-toolbar">
        <a-space>
          <a-button @click="toggleLogFilterPanel">过滤</a-button>
          <a-tag v-if="hasLogFilters" color="blue">已启用筛选</a-tag>
          <a-button v-if="hasLogFilters" type="link" @click="resetLogFilters">重置</a-button>
        </a-space>
      </div>

      <a-card v-if="logFilterVisible" size="small" class="log-filter-panel">
        <a-form layout="inline">
          <a-form-item label="执行状态">
            <a-select
              v-model:value="logFilters.status"
              :getPopupContainer="getPopupContainer"
              :options="logStatusOptions"
              style="width: 140px"
              placeholder="全部"
              allow-clear
            />
          </a-form-item>
          <a-form-item label="日志内容">
            <a-input
              v-model:value="logFilters.content"
              style="width: 220px"
              placeholder="输入关键词匹配日志"
              allow-clear
            />
          </a-form-item>
          <a-form-item label="耗时最小(秒)">
            <a-input-number
              v-model:value="logFilters.durationMin"
              :min="0"
              :max="logFilters.durationMax ?? undefined"
              :precision="2"
              style="width: 140px"
              placeholder="不限"
              @change="handleDurationMinChange"
            />
          </a-form-item>
          <a-form-item label="耗时最大(秒)">
            <a-input-number
              v-model:value="logFilters.durationMax"
              :min="logFilters.durationMin ?? 0"
              :precision="2"
              style="width: 140px"
              placeholder="不限"
              @change="handleDurationMaxChange"
            />
          </a-form-item>
          <a-form-item>
            <a-space>
              <a-button type="primary" @click="applyLogFilters">应用</a-button>
              <a-button @click="resetLogFilters">清空</a-button>
            </a-space>
          </a-form-item>
        </a-form>
      </a-card>

      <a-table
        :columns="logColumns"
        :data-source="logs"
        :pagination="logsPagination"
        rowKey="id"
        size="small"
        :locale="tableLocale"
        :loading="logsLoading"
        :scroll="{ x: 1220 }"
        @change="handleLogTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'run_time'">
            {{ formatTimeDisplay(record.run_time) }}
          </template>
          <template v-if="column.key === 'action'">
            <a-tooltip title="查看详情" placement="top">
              <a-button size="small" type="link" class="detail-action" @click="viewLogDetail(record)">
                <FontAwesomeIcon :icon="['fas', 'eye']" />
                <span>详情</span>
              </a-button>
            </a-tooltip>
          </template>
        </template>
      </a-table>
    </a-modal>

    <a-modal
      title="任务执行详细日志"
      :open="logDetailVisible"
      :width="1100"
      :footer="null"
      @cancel="logDetailVisible = false"
    >
      <div v-if="currentLogDetail">
        <a-descriptions :column="1" size="small" class="mb-3">
          <a-descriptions-item label="执行时间">
            {{ formatTimeDisplay(currentLogDetail.run_time) }}
          </a-descriptions-item>
          <a-descriptions-item label="任务名称">
            {{ currentLogDetail.task_name }}
          </a-descriptions-item>
          <a-descriptions-item label="执行状态">
            <a-tag :color="currentLogDetail.status === '成功' ? 'green' : 'red'">
              {{ currentLogDetail.status }}
            </a-tag>
          </a-descriptions-item>
          <a-descriptions-item label="耗时(秒)">
            {{ currentLogDetail.duration_seconds }}
          </a-descriptions-item>
          <a-descriptions-item label="简述">
            {{ currentLogDetail.message }}
          </a-descriptions-item>
        </a-descriptions>

        <div class="log-detail-actions">
          <a-button type="primary" @click="downloadCurrentLog">
            下载日志
          </a-button>
        </div>

        <div v-if="currentLogDetail.output" class="log-output">
          <div class="log-title">执行日志输出：</div>
          <pre class="log-content">{{ currentLogDetail.output }}</pre>
        </div>
        <div v-else class="text-muted">暂无详细日志输出</div>
      </div>
    </a-modal>
  </div>
</template>

<script setup>
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import { ref, reactive, onMounted, onBeforeUnmount, computed } from 'vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { message } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import { useListFilter } from '@/util/listFilter'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { getTaskList, getTaskLogList, enableTask, disableTask, updateTask, runTaskNow, getTaskStatus } from '@/api/sys/scheduler'
import { getConfigByKey, CONFIG_KEYS } from '@/api/sys/sysconfig'
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'
import { checkPermission } from '@/directives/permission/permission'

const filterText = ref('')
const filterEnabled = ref(undefined)
const filterRunning = ref(undefined)
const enabledFilterOptions = [
  { label: '已启用', value: 'true' },
  { label: '已禁用', value: 'false' },
]
const runningFilterOptions = [
  { label: '运行中', value: 'true' },
  { label: '就绪', value: 'false' },
]
const loading = ref(false)
const logsLoading = ref(false)
const logsVisible = ref(false)
const logDetailVisible = ref(false)
const editVisible = ref(false)
const editLoading = ref(false)
const runningTaskId = ref(null)
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const router = useRouter()
const currentTask = ref(null)
const currentLogDetail = ref(null)
const tasks = ref([])
const statusUpdating = reactive({})
// 未迁移（没有 Go 实现）的任务数：>0 时页面顶部给一条警告。
// 判据只有后端有（supported 字段来自 handler 注册表），前端不自己猜编码清单。
const unsupportedTaskCount = computed(() => tasks.value.filter((task) => task.supported === false).length)
const logs = ref([])
const canEditTask = computed(() => checkPermission('system:scheduler:update'))
const logFilterVisible = ref(false)
const logFilters = reactive({
  status: undefined,
  content: '',
  durationMin: null,
  durationMax: null,
})
const logStatusOptions = [
  { label: '成功', value: 'success' },
  { label: '失败', value: 'failed' },
]
const editForm = reactive({
  id: null,
  name: '',
  code: '',
  menu: undefined,
  menu_name: '',
  enabled: true,
  cron_expression: '',
  interval_minutes: 15,
  description: '',
})

const pagination = reactive(createPagination())

const taskSort = reactive({
  field: null,
  order: null,
})

const logsPagination = reactive(createPagination())

const hasLogFilters = computed(() => {
  return !!(
    logFilters.status ||
    (logFilters.content && String(logFilters.content).trim()) ||
    logFilters.durationMin !== null ||
    logFilters.durationMax !== null
  )
})

const columns = [
  { title: '任务名称', dataIndex: 'name', key: 'name', width: 180 },
  { title: '任务编码', dataIndex: 'code', key: 'code', width: 180 },
  { title: '关联菜单', dataIndex: 'menu_name', key: 'menu_name', width: 180 },
  { title: 'Cron 表达式', dataIndex: 'effective_cron_expression', key: 'effective_cron_expression', width: 180 },
  { title: '启用状态', dataIndex: 'enabled', key: 'enabled', width: 100 },
  { title: '运行状态', dataIndex: 'is_running', key: 'is_running', width: 100 },
  { title: '最近执行时间', dataIndex: 'last_run_time', key: 'last_run_time', width: 180, sorter: true },
  { title: '下次运行时间', dataIndex: 'next_run_time', key: 'next_run_time', width: 180, sorter: true },
  { title: '最近结果', dataIndex: 'last_status', key: 'last_status', width: 120 },
  { title: '备注', dataIndex: 'description', key: 'description' },
  { title: '操作', key: 'action', fixed: 'right', width: 340 },
]

const resolveTaskOrdering = () => {
  if (!taskSort.field || !taskSort.order) {
    return undefined
  }
  const sortPrefix = taskSort.order === 'descend' ? '-' : ''
  return `${sortPrefix}${taskSort.field}`
}

const logColumns = ref([
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
  { title: '执行时间', dataIndex: 'run_time', key: 'run_time', width: 200 },
  { title: '任务名称', dataIndex: 'task_name', key: 'task_name', width: 180 },
  {
    title: '状态',
    dataIndex: 'status',
    key: 'status',
    width: 100,
    sorter: true,
    sortOrder: null,
  },
  {
    title: '耗时(s)',
    dataIndex: 'duration_seconds',
    key: 'duration_seconds',
    width: 100,
    sorter: true,
    sortOrder: null,
  },
  { title: '信息', dataIndex: 'message', key: 'message', width: 150 },
  { title: '操作', key: 'action', fixed: 'right', width: 100 },
])

const logsSort = reactive({
  field: null,
  order: null,
})

const normalizeUtcTime = (timeValue) => {
  if (!timeValue || typeof timeValue !== 'string') {
    return timeValue
  }

  const text = timeValue.trim()
  if (!text) {
    return timeValue
  }

  // 后端若返回无时区字符串（如 2026-06-29 08:00:00），按 UTC 解释后再转用户时区。
  if (/[zZ]$|[+-]\d{2}:\d{2}$/.test(text)) {
    return text
  }
  return `${text.replace(' ', 'T')}Z`
}

// nextRunTooltip 「下次运行时间」这一列的悬停说明。
//
// 两件事要说清：① 空值的原因（停用 / 实现未迁移 / 没有表达式 —— 都不是"数据没取到"）；
// ② cron 的钟点按**调度时区**算，界面上的时间是换算到用户时区之后的同一时刻。
function nextRunTooltip(record) {
  const zone = record.schedule_timezone || '服务器时区'
  if (record.next_run_time) {
    return `数据库保存的下次计划时间（cron 解释时区：${zone}）；逾期表示等待调度处理，停机错过多轮合并补一次。这里显示的是换算到你所在时区的同一时刻。`
  }
  if (record.supported === false) {
    return record.support_note || '该任务的实现尚未迁移到 Go：定时调度会跳过它，所以没有下次运行时间。'
  }
  if (!record.enabled) {
    return '任务已停用：不会被调度，因此没有下次运行时间。'
  }
  return '自动调度已关闭、尚未初始化或没有可用的 cron 表达式，暂无下次计划时间。'
}

const formatTimeDisplay = (timeValue) => {
  if (!timeValue) {
    return '-'
  }

  try {
    return formatTimeWithTimezone(
      normalizeUtcTime(timeValue),
      store.state.user?.timezone || 'Asia/Shanghai',
      'YYYY-MM-DD HH:mm:ss'
    )
  } catch (error) {
    return timeValue
  }
}

let taskSequence = 0
let appliedKeyword = ''
const loadTasks = () => {
  const sequence = ++taskSequence
  loading.value = true
  const params = {
    search: appliedKeyword,
    page: pagination.current,
    page_size: pagination.pageSize,
  }
  if (filterEnabled.value !== undefined && filterEnabled.value !== null && filterEnabled.value !== '') {
    params.enabled = filterEnabled.value
  }
  if (filterRunning.value !== undefined && filterRunning.value !== null && filterRunning.value !== '') {
    params.is_running = filterRunning.value
  }
  const ordering = resolveTaskOrdering()
  if (ordering) {
    params.ordering = ordering
  }
  return getTaskList(params)
    .then((res) => {
      if (sequence !== taskSequence) return
      const data = res?.data?.data
      if (data && typeof data === 'object') {
        tasks.value = data.results || data || []
        pagination.total = data.count || data.length || 0
      } else {
        tasks.value = []
        pagination.total = 0
      }
    })
    .catch((error) => {
      if (sequence !== taskSequence) return
      message.error('加载定时任务列表失败: ' + (error.message || '未知错误'))
      tasks.value = []
      pagination.total = 0
    })
    .finally(() => {
      if (sequence === taskSequence) loading.value = false
    })
}

const loadLogs = (taskId) => {
  logsLoading.value = true
  const params = {
    task_id: taskId,
    page: logsPagination.current,
    page_size: logsPagination.pageSize,
  }
  if (logFilters.status) {
    params.status = logFilters.status
  }
  if (logFilters.content && String(logFilters.content).trim()) {
    params.content = String(logFilters.content).trim()
  }
  if (logFilters.durationMin !== null) {
    params.duration_min = logFilters.durationMin
  }
  if (logFilters.durationMax !== null) {
    params.duration_max = logFilters.durationMax
  }
  if (logsSort.field && logsSort.order) {
    const sortPrefix = logsSort.order === 'descend' ? '-' : ''
    params.ordering = `${sortPrefix}${logsSort.field}`
  }

  getTaskLogList({
    ...params,
  })
    .then((res) => {
      const data = res?.data?.data
      if (data && typeof data === 'object') {
        logs.value = data.results || data || []
        logsPagination.total = data.count || data.length || 0
      } else {
        logs.value = []
        logsPagination.total = 0
      }
    })
    .catch((error) => {
      message.error('加载执行日志失败: ' + (error.message || '未知错误'))
      logs.value = []
      logsPagination.total = 0
    })
    .finally(() => {
      logsLoading.value = false
    })
}

const { schedule, submitNow } = useListFilter(() => {
  appliedKeyword = filterText.value
  pagination.current = 1
  return loadTasks()
})

const handleTableChange = (paginationInfo, _filters, sorter) => {
  pagination.current = paginationInfo.current
  pagination.pageSize = paginationInfo.pageSize

  const nextSorter = Array.isArray(sorter) ? sorter[0] : sorter
  const sortableFields = ['last_run_time', 'next_run_time']
  if (nextSorter?.field && sortableFields.includes(nextSorter.field) && nextSorter.order) {
    taskSort.field = nextSorter.field
    taskSort.order = nextSorter.order
  } else {
    taskSort.field = null
    taskSort.order = null
  }

  loadTasks()
}

const handleLogTableChange = (paginationInfo, _filters, sorter) => {
  logsPagination.current = paginationInfo.current
  logsPagination.pageSize = paginationInfo.pageSize

  const nextSorter = Array.isArray(sorter) ? sorter[0] : sorter
  const sortableFields = ['status', 'duration_seconds']
  if (nextSorter?.field && sortableFields.includes(nextSorter.field) && nextSorter.order) {
    logsSort.field = nextSorter.field
    logsSort.order = nextSorter.order
  } else {
    logsSort.field = null
    logsSort.order = null
  }

  logColumns.value.forEach((column) => {
    if (column.key === logsSort.field) {
      column.sortOrder = logsSort.order
    } else if (column.key === 'status' || column.key === 'duration_seconds') {
      column.sortOrder = null
    }
  })

  if (currentTask.value?.id) {
    loadLogs(currentTask.value.id)
  }
}

const viewLogs = (record) => {
  currentTask.value = record
  logsVisible.value = true
  logsPagination.current = 1
  loadLogs(record.id)
}

const toggleLogFilterPanel = () => {
  logFilterVisible.value = !logFilterVisible.value
}

const applyLogFilters = () => {
  if (
    logFilters.durationMin !== null &&
    logFilters.durationMax !== null &&
    Number(logFilters.durationMin) > Number(logFilters.durationMax)
  ) {
    message.warning('耗时最小值不能大于最大值')
    return
  }

  logsPagination.current = 1
  if (currentTask.value?.id) {
    loadLogs(currentTask.value.id)
  }
}

const handleDurationMinChange = (value) => {
  if (value === null || value === undefined || logFilters.durationMax === null || logFilters.durationMax === undefined) {
    return
  }
  if (Number(value) > Number(logFilters.durationMax)) {
    logFilters.durationMax = value
  }
}

const handleDurationMaxChange = (value) => {
  if (value === null || value === undefined || logFilters.durationMin === null || logFilters.durationMin === undefined) {
    return
  }
  if (Number(value) < Number(logFilters.durationMin)) {
    logFilters.durationMin = value
  }
}

const resetLogFilters = () => {
  logFilters.status = undefined
  logFilters.content = ''
  logFilters.durationMin = null
  logFilters.durationMax = null
  logsPagination.current = 1
  if (currentTask.value?.id) {
    loadLogs(currentTask.value.id)
  }
}

const viewLogDetail = (record) => {
  currentLogDetail.value = record
  logDetailVisible.value = true
}

const toSafeFileSegment = (value) => {
  return String(value || '')
    .replace(/[\\/:*?"<>|\s]+/g, '_')
    .replace(/^_+|_+$/g, '')
}

const downloadCurrentLog = () => {
  if (!currentLogDetail.value) {
    message.warning('暂无可下载的日志')
    return
  }

  const log = currentLogDetail.value
  const displayRunTime = formatTimeDisplay(log.run_time)
  const fileName = [
    'task_log',
    toSafeFileSegment(log.task_name || 'unknown'),
    toSafeFileSegment(displayRunTime === '-' ? Date.now() : displayRunTime),
  ].join('_') + '.txt'

  const content = [
    `任务名称: ${log.task_name || '-'}`,
    `执行时间: ${formatTimeDisplay(log.run_time)}`,
    `执行状态: ${log.status || '-'}`,
    `耗时(秒): ${log.duration_seconds ?? '-'}`,
    `简述: ${log.message || '-'}`,
    '',
    '执行日志输出:',
    log.output || '(无输出)',
  ].join('\n')

  const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = fileName
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}

const goToMenu = (record) => {
  if (!record.menu_path) {
    message.warning('该任务未配置可跳转的菜单路由')
    return
  }
  router.push({ path: record.menu_path })
}

const openEditModal = (record) => {
  if (!checkPermission('system:scheduler:view')) return
  editForm.id = record.id
  editForm.name = record.name
  editForm.code = record.code
  editForm.menu = record.menu || undefined
  editForm.menu_name = record.menu_name || ''
  editForm.enabled = !!record.enabled
  editForm.cron_expression = record.effective_cron_expression || record.cron_expression || ''
  editForm.interval_minutes = record.interval_minutes || 15
  editForm.description = record.description || ''
  editVisible.value = true
}

const submitTask = () => {
  if (!checkPermission('system:scheduler:update')) return
  if (!editForm.name || !String(editForm.name).trim()) {
    message.error('请输入任务名称')
    return
  }
  if (!editForm.code || !String(editForm.code).trim()) {
    message.error('请输入任务编码')
    return
  }
  if (!editForm.cron_expression || !String(editForm.cron_expression).trim()) {
    message.error('请输入有效的 Cron 表达式')
    return
  }

  const payload = {
    name: String(editForm.name).trim(),
    code: String(editForm.code).trim(),
    menu: editForm.menu || null,
    enabled: !!editForm.enabled,
    cron_expression: String(editForm.cron_expression).trim(),
    description: editForm.description,
  }

  editLoading.value = true
  updateTask(editForm.id, payload)
    .then((res) => {
      message.success('保存成功')
      editVisible.value = false
      loadTasks()
    })
    .catch((error) => {
      message.error(error?.response?.data?.msg || error?.response?.data?.error || error?.message || '保存失败')
    })
    .finally(() => {
      editLoading.value = false
    })
}

const toggleEnable = async (record, enable) => {
  if (!checkPermission('system:scheduler:update') || record.is_running || statusUpdating[record.id]) return
  statusUpdating[record.id] = true
  const action = enable ? enableTask : disableTask
  try {
    const res = await action(record.id)
    if (res.data.code !== 200) throw new Error(res.data.msg || '操作失败')
    await loadTasks()
    message.success(enable ? '已启用' : '已停用')
  } catch (error) {
    message.error(error?.message || '操作失败')
  } finally {
    statusUpdating[record.id] = false
  }
}

const pollIntervals = ref({})  // Store poll intervals by task ID
const pollInterval = ref(3000)   // default 3s, overridden by sys config
const pollMaxCount = ref(1200)   // default 1200, overridden by sys config

// Load poll config from system parameters
// 配置读取独立授权；无配置权限时保留本页默认轮询值，不发送必然被拒绝的请求。
if (checkPermission('sys:config:list')) {
getConfigByKey(CONFIG_KEYS.TASK_POLL_INTERVAL).then(res => {
  const v = parseInt(res.data.data?.value)
  if (!isNaN(v) && v > 0) pollInterval.value = v
}).catch(() => {})
getConfigByKey(CONFIG_KEYS.TASK_POLL_MAX_COUNT).then(res => {
  const v = parseInt(res.data.data?.value)
  if (!isNaN(v) && v > 0) pollMaxCount.value = v
}).catch(() => {})
}

const startPollingTaskStatus = (taskId, taskName, hideLoading) => {
  let pollCount = 0
  const maxPolls = pollMaxCount.value
  
  const pollFn = async () => {
    pollCount++
    
    if (pollCount > maxPolls) {
      clearInterval(pollIntervals.value[taskId])
      delete pollIntervals.value[taskId]
      hideLoading()
      message.warning(`任务「${taskName}」执行超时（>20分钟），请手动检查日志`)
      runningTaskId.value = null
      loadTasks()
      return
    }
    
    try {
      const sequence = taskSequence
      const res = await getTaskStatus(taskId)
      const taskData = res.data.data
      
      // Find and update the task in the table
      const task = tasks.value.find(t => t.id === taskId)
      if (task && sequence === taskSequence) {
        task.is_running = taskData.is_running
        task.is_pending = taskData.is_pending
        task.execution_status = taskData.execution_status
        task.last_status = taskData.last_status
        task.last_message = taskData.last_message
        task.last_run_time = taskData.last_run_time
      }
      
      // A persisted request may wait for a scheduler; old last_status is not its result.
      if (!taskData.is_running && !taskData.is_pending) {
        // Task completed
        clearInterval(pollIntervals.value[taskId])
        delete pollIntervals.value[taskId]
        hideLoading()
        
        if (taskData.execution_status === 'cancelled') {
          message.warning(`任务「${taskName}」已取消`)
        } else if (taskData.last_status === '成功') {
          message.success(`任务「${taskName}」执行成功`)
        } else if (taskData.last_status === '失败') {
          message.error(`任务「${taskName}」执行失败: ${taskData.last_message || '未知错误'}`)
        } else {
          message.warning(`任务「${taskName}」完成，状态: ${taskData.last_status}`)
        }
        
        runningTaskId.value = null
        loadTasks()  // Refresh task list to get final data
      }
    } catch (error) {
      console.error('轮询失败:', error)
      // Continue polling even if one poll fails
    }
  }
  
  // Poll interval from sys config
  pollIntervals.value[taskId] = setInterval(pollFn, pollInterval.value)
}

function stopAllTaskPolling() {
  Object.values(pollIntervals.value).forEach((timerId) => clearInterval(timerId))
  pollIntervals.value = {}
}

const runNow = (record) => {
  if (!checkPermission('system:scheduler:execute')) return
  const taskName = record.name
  if (!record.enabled) {
    message.error(`任务「${taskName}」已禁用，请先启用`)
    return
  }
  
  runningTaskId.value = record.id
  const hideLoading = message.loading(`任务「${taskName}」已提交，等待调度执行...`, 0)
  
  runTaskNow(record.id)
    .then((res) => {
      if (res.data.code === 200 && res.data.data.status === 'submitted') {
        record.is_pending = true
        startPollingTaskStatus(record.id, taskName, hideLoading)
      } else {
        hideLoading()
        message.error(`任务「${taskName}」提交失败: ${res.data.msg || '未知错误'}`)
        runningTaskId.value = null
        loadTasks()
      }
    })
    .catch((error) => {
      hideLoading()
      console.error(error)
      runningTaskId.value = null
      if (error.response?.data?.error) {
        message.error(`任务「${taskName}」提交失败: ${error.response.data.error}`)
      } else {
        message.error(`任务「${taskName}」提交失败: ${error.message || '未知错误'}`)
      }
    })
}

onMounted(() => {
  loadTasks()
})
onBeforeUnmount(stopAllTaskPolling)
// 本页被 keep-alive 缓存，切 tab 只会触发 onDeactivated，之前一直没有任何清理，
// 会导致离开页面后还在后台一直轮询任务状态。
useKeepAliveRefreshLifecycle(null, stopAllTaskPolling)
</script>

<style scoped>
.scheduler-page {
  padding: 16px;
  position: relative;
}
.tools {
  margin-bottom: 20px;
}
.right-actions {
  text-align: right;
}
.task-card {
  margin-top: 12px;
}
.unsupported-alert {
  margin-bottom: 12px;
}
.unsupported-tag {
  margin-left: 6px;
}
.mb-3 {
  margin-bottom: 16px;
}
.log-output {
  margin-top: 16px;
  padding: 12px;
  background-color: #f5f5f5;
  border-radius: 4px;
  border: 1px solid #ddd;
}
.log-title {
  font-weight: 500;
  margin-bottom: 8px;
  color: #333;
}
.log-content {
  margin: 0;
  padding: 12px;
  background-color: #1e1e1e;
  color: #d4d4d4;
  border-radius: 4px;
  overflow-x: auto;
  font-family: 'Courier New', monospace;
  font-size: 12px;
  line-height: 1.5;
  max-height: 400px;
}
.log-detail-actions {
  margin-bottom: 12px;
  text-align: right;
}
.text-muted {
  color: #999;
  font-style: italic;
}
.log-filter-toolbar {
  margin-bottom: 12px;
}
.log-filter-panel {
  margin-bottom: 12px;
}

.cron-help {
  margin-top: 6px;
  color: #888;
  font-size: 12px;
}
</style>
