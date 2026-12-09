<template>
  <div class="session-tools">
    <a-input-search :value="search" allow-clear placeholder="主机名 / IP" aria-label="主机名或 IP"
      @update:value="updateSearch" @search="submitNow" />
    <a-select v-model:value="environment" :options="environments" :getPopupContainer="getPopupContainer"
      placeholder="全部环境" aria-label="环境" allow-clear @change="submitNow" />
    <a-select v-model:value="group" :options="groups" :getPopupContainer="getPopupContainer"
      placeholder="全部分组" aria-label="分组" allow-clear @change="submitNow" />
    <a-button :loading="collecting" :disabled="loading || collecting || !hosts.length" @click="collect">采集当前页</a-button>
    <a-checkbox v-model:checked="onlyWithSessions">仅看本页有会话</a-checkbox>
  </div>
  <p>显示采集时系统记录的终端会话，可能包含本地登录，不包含未登记的 SSH 连接。</p>
  <a-alert v-if="optionError" type="warning" show-icon message="筛选选项加载失败" :description="optionError" />
  <a-alert v-if="error" type="error" show-icon :message="error" />
  <a-table :columns="columns" :data-source="visibleHosts" :loading="loading" row-key="id" size="small"
    :scroll="{ x: 925 }" :pagination="pagination" :locale="tableLocale"
    :row-expandable="host => Boolean(snapshots[host.id]?.sessions?.length)" @change="changePage">
    <template #expandedRowRender="{ record }">
      <a-table :columns="sessionColumns" :data-source="snapshots[record.id]?.sessions || []" size="small"
        :row-key="session => `${session.user}:${session.tty}`" :pagination="false" :scroll="{ x: 850 }">
        <template #bodyCell="{ column, record: session }">
          <a v-if="column.key === 'what' && session.what" href="#" @click.prevent="command = session.what">{{ session.what }}</a>
        </template>
      </a-table>
    </template>
  </a-table>
  <a-modal v-if="canSeeCommand && command" :open="true" title="当前命令（WHAT）" centered :footer="null" @cancel="command = ''">
    <pre class="session-command">{{ command }}</pre>
  </a-modal>
</template>

<script setup>
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, reactive, ref, shallowRef } from 'vue'
import { getHostList, getHostStatistics } from '@/api/assets/host/index.js'
import { getCurrentLinuxLoginSessions } from '@/api/linuxLogin'
import { checkPermission } from '@/directives/permission/permission'
import { useListFilter } from '@/util/listFilter'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { formatTimeWithTimezone } from '@/util/timezone'

const props = defineProps({ timezone: { type: String, required: true } })
const canSeeCommand = computed(() => checkPermission('security:linux-login:session-command'))
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const search = ref('')
const environment = ref()
const group = ref()
const environments = shallowRef([])
const groups = shallowRef([])
const onlyWithSessions = ref(false)
const pagination = reactive(createPagination())
const hosts = shallowRef([])
const snapshots = shallowRef({})
const loading = ref(false)
const collecting = ref(false)
const stale = ref(false)
const error = ref('')
const optionError = ref('')
const command = ref('')
let staleTimer
let version = 0
let needsReload = false
const visibleHosts = computed(() => onlyWithSessions.value
  ? hosts.value.filter(({ id }) => snapshots.value[id]?.sessions?.length) : hosts.value)
const statusLabels = { collected: '已采集', offline: 'Agent 离线', timeout: '采集超时', unavailable: '主机不存在', failed: '采集失败' }
const formatTime = (value) => value ? formatTimeWithTimezone(value, props.timezone) : '—'
const display = ({ text }) => text || '—'
const sessionCount = (host) => snapshots.value[host.id]?.sessions?.length
function compareObservedNumbers(a, b, order) {
  const hasA = Number.isFinite(a)
  const hasB = Number.isFinite(b)
  if (hasA && hasB) return a - b
  // Ant Design reverses the comparator for descending order; unknown values stay last either way.
  return (Number(hasB) - Number(hasA)) * (order === 'descend' ? -1 : 1)
}
const columns = [
  { title: '主机', dataIndex: 'instance_name', width: 170, customRender: ({ text, record }) => text || `#${record.id}` },
  { title: 'IP 地址', dataIndex: 'ip', width: 145, customRender: display },
  { title: '当前用户', key: 'users', width: 180, customRender: ({ record }) => {
    const sessions = snapshots.value[record.id]?.sessions || []
    return [...new Set(sessions.map(({ user }) => user))].join('、') || '—'
  } },
  { title: '会话数（本页）', key: 'count', width: 130, customRender: ({ record }) => sessionCount(record) ?? '—',
    defaultSortOrder: 'descend', sorter: (a, b, order) => compareObservedNumbers(sessionCount(a), sessionCount(b), order) },
  { title: '采集时间', key: 'time', width: 170, customRender: ({ record }) => formatTime(snapshots.value[record.id]?.collected_at) },
  { title: '采集状态', key: 'status', width: 110, customRender: ({ record }) => {
    const status = snapshots.value[record.id]?.status
    if (status === 'collected' && stale.value) return '快照已过期'
    return statusLabels[status] || (collecting.value ? '采集中' : record.agent_online ? '未采集' : 'Agent 离线')
  } },
]
const sessionColumns = computed(() => [
  { title: '账号', dataIndex: 'user', width: 110, sorter: (a, b) => a.user.localeCompare(b.user) },
  { title: '终端', dataIndex: 'tty', width: 110 },
  { title: '来源', dataIndex: 'source', width: 160, customRender: display },
  { title: '登录时间', dataIndex: 'login_at', width: 170, customRender: ({ text }) => formatTime(text),
    sorter: (a, b, order) => compareObservedNumbers(Date.parse(a.login_at), Date.parse(b.login_at), order) },
  { title: '空闲时长', dataIndex: 'idle', width: 100, customRender: display },
  ...(canSeeCommand.value ? [{ title: '当前命令（WHAT）', dataIndex: 'what', key: 'what', width: 200,
    ellipsis: { showTitle: false }, customRender: display }] : []),
])

function clearSnapshot() {
  version++
  clearTimeout(staleTimer)
  snapshots.value = {}
  stale.value = false
  collecting.value = false
  command.value = ''
}

async function loadHosts(number = 1) {
  clearSnapshot()
  const request = version
  error.value = ''
  loading.value = true
  hosts.value = []
  pagination.current = number
  try {
    const { data } = await getHostList({ page: number, size: pagination.pageSize, search: search.value.trim(),
      ...(environment.value ? { environment: environment.value } : {}),
      ...(group.value ? { group_id: group.value } : {}) })
    if (request !== version) return
    if (data?.code !== 200 || !Array.isArray(data.data?.results) || !Number.isSafeInteger(data.data.count)) {
      throw new Error(data?.code === 200 ? '主机列表数据无效' : data?.msg)
    }
    hosts.value = data.data.results
    pagination.total = data.data.count
  } catch (e) {
    if (request === version) error.value = e.message || '主机列表加载失败'
    return
  } finally {
    if (request === version) loading.value = false
  }
  if (request === version) return collect()
}
function changePage({ current, pageSize }, _filters, _sorter, extra) {
  if (extra?.action === 'sort') return
  const sizeChanged = pageSize !== pagination.pageSize
  pagination.pageSize = pageSize
  return loadHosts(sizeChanged ? 1 : current)
}
const { schedule, submitNow } = useListFilter(() => loadHosts(1))
function updateSearch(value) {
  search.value = value
  schedule(value)
}
async function collect() {
  const ids = hosts.value.map(({ id }) => id)
  if (!ids.length || loading.value || collecting.value) return
  clearSnapshot()
  const request = version
  collecting.value = true
  error.value = ''
  try {
    // The shared page size can exceed the collection endpoint's 10-host limit.
    const batchSize = 10
    for (let offset = 0; offset < ids.length; offset += batchSize) {
      const batch = ids.slice(offset, offset + batchSize)
      const data = await getCurrentLinuxLoginSessions(batch)
      if (request !== version) return
      if (!Array.isArray(data) || data.length !== batch.length || data.some((row, index) =>
        row?.host_id !== batch[index] || !Object.hasOwn(statusLabels, row.status)
        || (row.status === 'collected' && (!Array.isArray(row.sessions) || !row.collected_at)))) throw new Error('采集结果数据无效')
      snapshots.value = { ...snapshots.value, ...Object.fromEntries(data.map((result) => [result.host_id, result])) }
      if (offset === 0) staleTimer = setTimeout(() => { stale.value = true }, 60_000)
    }
  } catch (e) {
    if (request === version) error.value = e.message || '当前页采集失败'
  } finally {
    if (request === version) collecting.value = false
  }
}

async function loadOptions() {
  try {
    const { data } = await getHostStatistics()
    if (data?.code !== 200 || !Array.isArray(data.data?.environments) || !Array.isArray(data.data?.groups)) {
      throw new Error(data?.code === 200 ? '筛选选项数据无效' : data?.msg)
    }
    const toOptions = (items) => items.map(({ id, name }) => ({ value: id, label: name }))
    environments.value = toOptions(data.data.environments)
    groups.value = toOptions(data.data.groups)
  } catch (e) {
    optionError.value = e.message || '请重新打开当前会话页签'
  }
}
onMounted(() => { loadHosts(); loadOptions() })
onDeactivated(() => {
  // Invalidate both list and collection responses so a hidden page cannot start collecting or retain command text.
  needsReload = true
  loading.value = false
  clearSnapshot()
})
onActivated(() => {
  if (!needsReload) return
  needsReload = false
  // A pending search may already have reloaded page one through useListFilter.
  if (!loading.value) return loadHosts(pagination.current)
})
onBeforeUnmount(clearSnapshot)
</script>

<style scoped>
.session-tools { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 12px; }
.session-tools :deep(.ant-input-search) { width: 220px; }
.session-tools :deep(.ant-select) { min-width: 140px; }
.session-command { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 360px; overflow: auto; }
</style>
