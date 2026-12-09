<template>
<section>
  <a-alert v-if="!canView" type="warning" show-icon message="没有 SSH 登录审计查看权限" />
  <a-card v-else title="SSH 登录审计" size="small">
    <div v-if="activeTab !== 'sessions'" class="login-audit-filters">
      <a-select v-model:value="hostId" aria-label="主机" placeholder="全部主机" allow-clear show-search
        option-filter-prop="label" :options="hosts" :loading="hostLoading" :getPopupContainer="getPopupContainer"
        placement="bottomLeft" :list-height="128" :dropdown-match-select-width="320"
        class="login-audit-host" @change="submitNow" />
      <a-input-search :value="account" class="login-audit-search" aria-label="账号" placeholder="账号" allow-clear
        @update:value="updateAccount" @search="submitNow" />
      <a-input-search :value="sourceIP" class="login-audit-search" aria-label="来源 IP" placeholder="来源 IP" allow-clear
        @update:value="updateSourceIP" @search="submitNow" />
      <a-select v-if="activeTab === 'events'" v-model:value="outcome" aria-label="认证结果" placeholder="全部结果" allow-clear
        :options="outcomes" :getPopupContainer="getPopupContainer" @change="submitNow" />
      <a-range-picker v-model:value="dates" aria-label="查询时间范围"
        :show-time="rangeShowTime" :presets="rangePresets" format="YYYY-MM-DD HH:mm:ss" :placeholder="['开始时间', '结束时间']"
        :getPopupContainer="getPopupContainer" @openChange="refreshRangePresets" @change="submitNow" />
      <a-button type="primary" ghost :loading="loading" @click="refresh">
        <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" />
        <span>&nbsp;刷新</span>
      </a-button>
    </div>
    <a-alert v-if="activeTab !== 'sessions' && hostError" class="login-audit-toolbar" type="warning" show-icon
      message="主机选项加载失败" :description="hostError">
      <template #action><a-button size="small" @click="loadHosts">重试</a-button></template>
    </a-alert>
    <a-tabs :active-key="activeTab" @change="changeTab">
      <a-tab-pane key="events" tab="登录明细">
        <a-spin v-if="activeTab === 'events'" :spinning="loading">
          <a-alert v-if="error" type="error" show-icon message="SSH 登录审计暂不可用" :description="error">
            <template #action><a-button size="small" @click="retryPage">重试</a-button></template>
          </a-alert>
          <a-alert v-else-if="rangeError" type="warning" show-icon :message="rangeError" />
          <a-empty v-else-if="!query" description="请选择查询日期范围" />
          <a-empty v-else-if="result && !result.configured" description="当前范围内的主机未配置 SSH 登录审计" />
          <template v-else>
            <a-alert v-if="result?.matchedCount > pagination.total" class="login-audit-toolbar" type="info" show-icon
              :message="`共 ${result.matchedCount} 条记录，仅可翻阅前 ${pagination.total} 条；请缩小查询范围查看其余记录。`" />
            <a-table :columns="columns" :data-source="result?.results || []" row-key="rowKey" size="small"
              :scroll="{ x: 1130 }" :pagination="pagination" @change="changePage"
              :locale="{ ...tableLocale, emptyText: loading ? '正在查询…' : '未找到匹配的 SSH 登录记录' }">
              <template #bodyCell="{ column, record }">
                <a-tooltip v-if="column.key === 'action'" title="详细日志" placement="top">
                  <a-button size="small" @click="activeEvent = record">详细日志</a-button>
                </a-tooltip>
              </template>
            </a-table>
          </template>
        </a-spin>
      </a-tab-pane>
      <a-tab-pane key="statistics" tab="登录统计">
        <a-spin v-if="activeTab === 'statistics'" :spinning="loading">
          <a-alert v-if="error" type="error" show-icon message="SSH 登录统计暂不可用" :description="error">
            <template #action><a-button size="small" @click="submitNow">重试</a-button></template>
          </a-alert>
          <a-alert v-else-if="rangeError" type="warning" show-icon :message="rangeError" />
          <a-empty v-else-if="!query" description="请选择查询日期范围" />
          <a-empty v-else-if="statistics && !statistics.configured" description="当前范围内的主机未配置 SSH 登录审计" />
          <LoginStatistics v-else-if="statistics" :data="statistics" :scope="statisticsScope" :timezone="timezone" @details="openDetails" />
          <a-empty v-else description="正在查询统计…" />
        </a-spin>
      </a-tab-pane>
      <a-tab-pane key="sessions" tab="当前会话">
        <CurrentLoginSessions v-if="activeTab === 'sessions'" :timezone="timezone" />
      </a-tab-pane>
    </a-tabs>
  </a-card>

  <a-modal v-if="canView && activeEvent" :open="true" centered title="SSH 登录详细日志" :footer="null" @cancel="activeEvent = null">
    <a-descriptions size="small" :column="1">
      <a-descriptions-item v-for="column in detailColumns" :key="column.dataIndex" :label="column.title">
        {{ column.customRender({ text: activeEvent[column.dataIndex], record: activeEvent }) }}
      </a-descriptions-item>
    </a-descriptions>
    <h4>原始日志</h4>
    <pre class="login-audit-original">{{ activeEvent.original || '—' }}</pre>
  </a-modal>
</section>
</template>

<script setup>
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import dayjs from 'dayjs'
import utc from 'dayjs/plugin/utc'
import tz from 'dayjs/plugin/timezone'
import store from '@/store'
import { getLinuxLoginStatistics, listLinuxLoginEvents, listLinuxLoginHistoryHosts } from '@/api/linuxLogin'
import { useListFilter } from '@/util/listFilter'
import { canViewLinuxLogin, linuxLoginPath } from '@/util/linuxLoginPermissions'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { formatTimeWithTimezone } from '@/util/timezone'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime } from '@/util/timezoneRange'
import LoginStatistics from './LoginStatistics.vue'
import CurrentLoginSessions from './CurrentLoginSessions.vue'

dayjs.extend(utc)
dayjs.extend(tz)

const route = useRoute()
const router = useRouter()
const tabs = new Set(['events', 'statistics', 'sessions'])
const offPage = Symbol('off SSH audit route')
// The URL owns the active tab so reloads and browser history work with cached views.
const routeTab = computed(() => route.path !== linuxLoginPath ? offPage
  : tabs.has(route.query.tab) ? route.query.tab : 'events')
const activeTab = computed(() => routeTab.value === offPage ? 'events' : routeTab.value)
const canView = computed(canViewLinuxLogin)
const timezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')
const rangeShowTime = computed(() => buildUserTimezoneShowTime(timezone.value))
const defaultRangeMs = 24 * 3_600_000
const maxRangeMs = 366 * defaultRangeMs
const presetEndpoints = new WeakSet()
function availablePresets() {
  const presets = buildUserTimezoneRangePresets(timezone.value)
    .filter(({ value: [start, end] }) => end.diff(start) <= maxRangeMs)
    .map(({ label, value }) => ({ label, value: value.map((endpoint) => endpoint.tz(timezone.value)) }))
  for (const { value } of presets) {
    for (const endpoint of value) presetEndpoints.add(endpoint)
  }
  return presets
}
const rangePresets = shallowRef(availablePresets())
const dates = shallowRef(rangePresets.value.find(({ value: [start, end] }) => end.diff(start) === defaultRangeMs).value)
const refreshRangePresets = (open) => {
  if (open) rangePresets.value = availablePresets()
}
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const hostId = ref()
const account = ref('')
const sourceIP = ref('')
const outcome = ref()
const outcomes = [{ value: 'success', label: '认证成功' }, { value: 'failure', label: '认证失败' }]
const hosts = shallowRef([])
const hostError = ref('')
const hostLoading = ref(false)
const activeEvent = shallowRef(null)
const statistics = shallowRef(null)
const result = shallowRef(null)
const error = ref('')
const rangeError = ref('')
const loading = ref(false)
const query = shallowRef(null)
const statisticsScope = computed(() => {
  const filters = query.value
  if (!filters?.host_id || !filters.account) return null
  const host = hosts.value.find(({ value }) => value === filters.host_id)
  return { ...filters, host: host?.label || `#${filters.host_id}` }
})
const pagination = reactive(createPagination(0, 50))
let requestedPage = 1
let requestVersion = 0

const display = ({ text }) => text || '—'
const detailColumns = [
  { title: '时间', dataIndex: 'time', width: 190, customRender: ({ text }) => text ? formatTimeWithTimezone(text, timezone.value) : '—' },
  { title: '主机', dataIndex: 'host_name', width: 170, customRender: ({ text, record }) => text || `#${record.host_id}` },
  { title: '账号', dataIndex: 'account', width: 120, customRender: display },
  { title: '来源 IP', dataIndex: 'source_ip', width: 170, customRender: display },
  { title: '结果', dataIndex: 'outcome', width: 90, customRender: ({ text }) => outcomes.find(({ value }) => value === text)?.label || '—' },
  { title: '认证方式', dataIndex: 'method', width: 120, customRender: display },
  { title: 'PID', dataIndex: 'pid', width: 80, customRender: display },
  { title: '来源端口', dataIndex: 'source_port', width: 90, customRender: display },
]
const columns = [...detailColumns, { title: '操作', key: 'action', fixed: 'right', width: 100 }]

async function loadHosts() {
  if (!canView.value || hostLoading.value) return
  hostLoading.value = true
  hostError.value = ''
  try {
    const records = await listLinuxLoginHistoryHosts()
    if (!Array.isArray(records)) throw new Error('主机列表数据无效')
    if (canView.value) hosts.value = records.map(({ host_id: id, host_name: hostName, host_ip: ip }) => {
      const name = hostName || `#${id}`
      return { value: id, label: ip && ip !== name ? `${name} (${ip})` : name }
    })
  } catch (e) {
    if (canView.value) {
      hosts.value = []
      hostError.value = e.message || '请稍后重试'
    }
  } finally {
    hostLoading.value = false
  }
}

function rangeEndpointISO(endpoint) {
  // Presets are elapsed-time ranges; manual calendar values are wall times in the user's zone.
  return presetEndpoints.has(endpoint)
    ? endpoint.toISOString()
    : dayjs.tz(endpoint.format('YYYY-MM-DD HH:mm:ss'), timezone.value).toISOString()
}

function filterQuery() {
  if (!dates.value?.[0] || !dates.value?.[1]) return null
  const [from, to] = dates.value.map(rangeEndpointISO)
  const elapsed = Date.parse(to) - Date.parse(from)
  if (elapsed <= 0 || elapsed > maxRangeMs) {
    rangeError.value = '开始时间须早于结束时间，且查询范围不得超过 366 天。'
    return null
  }
  const filters = { from, to }
  if (hostId.value) filters.host_id = hostId.value
  if (account.value.trim()) filters.account = account.value.trim()
  if (sourceIP.value.trim()) filters.source_ip = sourceIP.value.trim()
  if (activeTab.value === 'events' && outcome.value) filters.outcome = outcome.value
  return filters
}

async function loadPage(number) {
  if (!canView.value || !query.value) return
  const version = ++requestVersion
  const size = pagination.pageSize
  requestedPage = number
  error.value = ''
  activeEvent.value = null
  loading.value = true
  try {
    const data = await listLinuxLoginEvents({ ...query.value, pageNumber: number, pageSize: size })
    if (version === requestVersion && canView.value) {
      if (!Array.isArray(data.results) || !Number.isSafeInteger(data.count) || data.count < 0 ||
        !Number.isSafeInteger(data.matchedCount) || data.matchedCount < data.count ||
        data.pageNumber !== number || data.pageSize !== size || typeof data.configured !== 'boolean') {
        throw new Error('登录审计分页数据格式无效')
      }
      const last = Math.max(1, Math.ceil(data.count / size))
      if (number > last) return loadPage(last)
      // Old rows may still be rendered while Ant Design processes new props.
      result.value = { ...data, results: data.results.map((event, offset) => ({ ...event, rowKey: `${version}:${offset}` })) }
      pagination.current = number
      pagination.total = data.count
      pagination.showTotal = data.matchedCount > data.count ? undefined : showTotal
    }
  } catch (e) {
    if (version === requestVersion && canView.value) error.value = e.message || '请稍后重试'
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

const showTotal = pagination.showTotal
const retryPage = () => loadPage(requestedPage)

async function loadStatistics() {
  if (!canView.value || !query.value) return
  const version = ++requestVersion
  loading.value = true
  try {
    const data = await getLinuxLoginStatistics(query.value)
    if (version !== requestVersion || !canView.value) return
    if (typeof data?.configured !== 'boolean' || ![data.success, data.failure].every((count) => Number.isSafeInteger(count) && count >= 0) ||
      !Array.isArray(data.trend) || !Array.isArray(data.source_ips) || !Array.isArray(data.hosts)) {
      throw new Error('登录统计数据格式无效')
    }
    statistics.value = data
  } catch (e) {
    if (version === requestVersion && canView.value) error.value = e.message || '请稍后重试'
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

function changePage({ current, pageSize }) {
  if (activeTab.value !== 'events') return
  const sizeChanged = pageSize !== pagination.pageSize
  pagination.pageSize = pageSize
  return loadPage(sizeChanged ? 1 : current)
}

function resetAndQuery() {
  requestVersion++
  pagination.current = 1
  pagination.total = 0
  pagination.showTotal = showTotal
  result.value = null
  statistics.value = null
  error.value = ''
  rangeError.value = ''
  activeEvent.value = null
  loading.value = false
  query.value = canView.value && activeTab.value !== 'sessions' ? filterQuery() : null
  return activeTab.value === 'statistics' ? loadStatistics() : loadPage(1)
}
const { schedule, submitNow } = useListFilter(resetAndQuery)

function changeTab(tab) {
  return router.push({ query: { ...route.query, tab }, hash: route.hash })
    .catch(() => message.error('切换 SSH 登录审计页签失败'))
}

function openDetails({ result: selectedOutcome, host, ip, from, to }) {
  const filters = query.value
  if (!filters) return
  outcome.value = selectedOutcome
  hostId.value = host ? Number(host) : filters.host_id
  account.value = filters.account || ''
  sourceIP.value = ip || filters.source_ip || ''
  const range = [dayjs(from ?? filters.from).tz(timezone.value), dayjs(to ?? filters.to).tz(timezone.value)]
  for (const endpoint of range) presetEndpoints.add(endpoint)
  dates.value = range
  changeTab('events')
}

function refresh() {
  loadHosts()
  submitNow()
}

function updateAccount(value) {
  account.value = value
  schedule(value)
}

function updateSourceIP(value) {
  sourceIP.value = value
  schedule(value)
}

const routeHost = computed(() => route.path === linuxLoginPath ? route.query.host_id : offPage)
watch([routeTab, routeHost, canView], ([tab, value, allowed], [previousTab, previousHost, wasAllowed]) => {
  if (tab === offPage) {
    activeEvent.value = null
    return
  }
  if (value !== previousHost || !previousTab) {
    const id = typeof value === 'string' && /^[1-9]\d*$/.test(value) ? Number(value) : undefined
    hostId.value = Number.isSafeInteger(id) ? id : undefined
  }
  if (allowed && tab !== 'sessions' &&
    (!wasAllowed || value !== previousHost || previousTab === 'sessions' || previousTab === offPage)) loadHosts()
  if (!allowed) hosts.value = []
  submitNow()
}, { immediate: true })
</script>

<style scoped>
.login-audit-filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 16px;
}
.login-audit-toolbar { margin-bottom: 12px; }
.login-audit-host { min-width: 180px; }
.login-audit-search { width: 230px; max-width: 100%; }
.login-audit-original { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
