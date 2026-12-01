<template>
  <div class="monitor-explore-page">
    <a-card title="Explore" size="small">
      <template #extra>
        <a-space>
          <a-tooltip title="执行查询">
            <a-button type="primary" :loading="loading" @click="runQuery">执行</a-button>
          </a-tooltip>
        </a-space>
      </template>

      <a-space direction="vertical" style="width: 100%" :size="12">
        <PromQLEditor v-model="queryText" :completion-remote-url="completionRemoteUrl" @run="runQuery" />

        <a-space wrap>
          <a-radio-group v-model:value="queryMode" button-style="solid">
            <a-radio-button value="instant">表格</a-radio-button>
            <a-radio-button value="range">图形</a-radio-button>
          </a-radio-group>

          <a-input
            v-if="queryMode === 'range'"
            v-model:value="queryStep"
            style="width: 120px"
            placeholder="step，例如 30s"
          />

          <a-range-picker
            v-if="queryMode === 'range'"
            v-model:value="queryRange"
            :show-time="rangeShowTime"
            :presets="rangePresets"
            :placeholder="['开始时间', '结束时间']"
            :getPopupContainer="getPopupContainer"
            @openChange="onRangeOpenChange"
          />
        </a-space>

        <a-alert v-if="errorMessage" type="error" show-icon :message="errorMessage" />

        <!-- 图形模式：只显示图表，全宽 -->
        <div v-if="queryMode === 'range'">
          <PrometheusChart
            :result-data="rangeQueryResult"
            :time-window="plottedTimeWindow"
            :loading="loading"
            :height="500"
            @select-range="selectTimeWindow"
          />
        </div>

        <!-- Instant 查询模式：只显示表格 -->
        <div v-else>
          <a-table
            rowKey="rowKey"
            :columns="tableColumns"
            :data-source="tableRows"
            :loading="loading"
            size="small"
            :scroll="{ x: 1200 }"
            :pagination="pagination"
            :locale="tableLocale"
            @change="handleTableChange"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'metric'">
                <a-typography-text :content="record.metric" ellipsis style="max-width: 620px" />
              </template>
              <template v-else-if="column.key === 'value'">
                {{ record.value || '-' }}
              </template>
              <template v-else-if="column.key === 'time'">
                {{ formatTime(record.time) }}
              </template>
            </template>
          </a-table>
        </div>

      </a-space>
    </a-card>
  </div>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { createPagination, tableLocale } from '@/util/tableStyle'
import dayjs from 'dayjs'
import store from '@/store'
import { getServerUrl } from '@/util/request'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { formatTimeWithTimezone } from '@/util/timezone'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime, toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'
import { getAlertHistory, queryPrometheusInstant, queryPrometheusRange } from '@/api/monitor'
import PromQLEditor from './components/PromQLEditor.vue'
import PrometheusChart from './components/PrometheusChart.vue'

defineOptions({
  name: 'MonitorExplorePage',
})

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')
const route = useRoute()

const queryText = ref('')
const queryMode = ref('instant')
let applyingAlertQuery = false

// 切换表格/图形时自动重新执行查询
watch(queryMode, () => {
  if (!applyingAlertQuery && queryText.value) runQuery()
}, { flush: 'sync' })
const queryStep = ref('30s')
const queryRange = ref([dayjs().subtract(1, 'hour'), dayjs()])
const rangePresets = ref([])
const rangeShowTime = buildUserTimezoneShowTime(userTimezone.value)

const loading = ref(false)
const errorMessage = ref('')
const resultType = ref('')
const rawResult = ref([])
const plottedTimeWindow = ref(null)
let queryVersion = 0

// codemirror-promql 会请求 <remoteUrl>/api/v1/*，这里走后端同域代理避免跨域/鉴权问题。
const completionRemoteUrl = computed(() => `${getServerUrl()}/monitor/targets/prometheus/proxy`)

// Range 查询用结果，直接传给图表组件
const rangeQueryResult = computed(() => {
  if (resultType.value === 'matrix') {
    return { result: rawResult.value }
  }
  return { result: [] }
})

function onRangeOpenChange(open) {
  if (!open) {
    return
  }
  rangePresets.value = buildUserTimezoneRangePresets(userTimezone.value)
}

function parseApiData(res) {
  const payload = res?.data || res
  if (payload && typeof payload === 'object' && payload.data !== undefined) {
    return payload.data
  }
  return payload || {}
}

function formatTime(value) {
  if (!value) return '-'
  return formatTimeWithTimezone(value, userTimezone.value)
}

function formatMetric(metric) {
  if (!metric || typeof metric !== 'object') {
    return '-'
  }
  const keys = Object.keys(metric)
  if (!keys.length) {
    return '{}'
  }
  return keys
    .sort((a, b) => a.localeCompare(b))
    .map((key) => `${key}=${metric[key]}`)
    .join(', ')
}

function buildRangeQueryParams() {
  const [startTime, endTime] = Array.isArray(queryRange.value) ? queryRange.value : []
  return {
    query: queryText.value,
    start: toUtcQueryISOStringByUserTimezone(startTime, userTimezone.value),
    end: toUtcQueryISOStringByUserTimezone(endTime, userTimezone.value),
    step: queryStep.value || '30s',
  }
}

const tableColumns = computed(() => {
  if (resultType.value === 'matrix') {
    return [
      { title: '指标', key: 'metric', width: 620 },
      { title: '点数', dataIndex: 'points', key: 'points', width: 100 },
      { title: '最新值', dataIndex: 'value', key: 'value', width: 140 },
      { title: '最新时间', dataIndex: 'time', key: 'time', width: 220 },
    ]
  }
  return [
    { title: '指标', key: 'metric', width: 620 },
    { title: '值', dataIndex: 'value', key: 'value', width: 140 },
    { title: '时间', dataIndex: 'time', key: 'time', width: 220 },
  ]
})

const tableRows = computed(() => {
  const result = Array.isArray(rawResult.value) ? rawResult.value : []
  if (resultType.value === 'matrix') {
    return result.map((item, index) => {
      const values = Array.isArray(item?.values) ? item.values : []
      const lastPair = values.length ? values[values.length - 1] : []
      const ts = Array.isArray(lastPair) ? Number(lastPair[0] || 0) * 1000 : 0
      return {
        rowKey: `matrix-${index}`,
        metric: formatMetric(item?.metric),
        points: values.length,
        value: Array.isArray(lastPair) ? String(lastPair[1] || '') : '',
        time: ts ? new Date(ts).toISOString() : '',
      }
    })
  }

  return result.map((item, index) => {
    const pair = Array.isArray(item?.value) ? item.value : []
    const ts = Array.isArray(pair) ? Number(pair[0] || 0) * 1000 : 0
    return {
      rowKey: `vector-${index}`,
      metric: formatMetric(item?.metric),
      value: Array.isArray(pair) ? String(pair[1] || '') : '',
      time: ts ? new Date(ts).toISOString() : '',
    }
  })
})

const currentPage = ref(1)
const pageSize = ref(10)
const pagination = computed(() => createPagination(tableRows.value.length, pageSize.value, {
  current: currentPage.value,
}))

function handleTableChange(pager) {
  currentPage.value = pager.current
  pageSize.value = pager.pageSize
}

function runQuery() {
  return executeQuery()
}

function selectTimeWindow([start, end]) {
  queryRange.value = [dayjs(start).tz(userTimezone.value), dayjs(end).tz(userTimezone.value)]
  // The axis emits absolute times; don't reinterpret them as picker wall time at DST transitions.
  return executeQuery({
    start: new Date(start).toISOString(),
    end: new Date(end).toISOString(),
  })
}

async function executeQuery(absoluteRange) {
  const expression = String(queryText.value || '').trim()
  if (!expression) {
    errorMessage.value = '请输入 PromQL 表达式'
    return
  }

  const version = ++queryVersion
  loading.value = true
  errorMessage.value = ''
  currentPage.value = 1
  try {
    const rangeParams = queryMode.value === 'range' ? { ...buildRangeQueryParams(), ...absoluteRange } : null
    const response = rangeParams
      ? await queryPrometheusRange(rangeParams)
      : await queryPrometheusInstant({ query: expression })

    if (version !== queryVersion) return
    const data = parseApiData(response)

    resultType.value = String(data.result_type || '')
    rawResult.value = Array.isArray(data.result) ? data.result : []
    plottedTimeWindow.value = rangeParams?.start && rangeParams?.end
      ? [Date.parse(rangeParams.start), Date.parse(rangeParams.end)]
      : null
  } catch (error) {
    if (version !== queryVersion) return
    errorMessage.value = error?.response?.data?.msg || error?.message || '执行查询失败'
    resultType.value = ''
    rawResult.value = []
    plottedTimeWindow.value = null
  } finally {
    if (version === queryVersion) loading.value = false
  }
}

watch(() => route.path === '/monitor/alerting/explore' ? route.query.alert_id : undefined, async (id, _, onCleanup) => {
  if (id === undefined) return
  let active = true
  // Invalidate both the history request and its graph query when the alert link changes.
  onCleanup(() => {
    active = false
    ++queryVersion
    loading.value = false
  })
  ++queryVersion
  queryText.value = ''
  resultType.value = ''
  rawResult.value = []
  plottedTimeWindow.value = null
  errorMessage.value = ''
  if (typeof id !== 'string' || !/^[1-9]\d{0,18}$/.test(id) || BigInt(id) > 9223372036854775807n) {
    loading.value = false
    errorMessage.value = '无效的告警历史 ID'
    return
  }
  loading.value = true
  try {
    const alert = parseApiData(await getAlertHistory(id))
    if (!active) return
    const expression = alert.rule_snapshot?.query?.trim()
    const startedAt = alert.started_at ? dayjs(alert.started_at) : null
    if (!expression || !startedAt?.isValid()) {
      throw new Error('告警缺少规则表达式或触发时间，无法打开图形')
    }
    // The history timestamp is absolute; put the same instant into the picker's user-timezone display.
    const start = startedAt.subtract(30, 'minute').tz(userTimezone.value)
    const end = startedAt.add(30, 'minute').tz(userTimezone.value)
    queryRange.value = [start, end]
    queryText.value = expression
    applyingAlertQuery = true
    queryMode.value = 'range'
    applyingAlertQuery = false
    await runQuery()
  } catch (error) {
    if (active) {
      errorMessage.value = error?.response?.data?.msg || error?.message || '无法加载来源告警'
      loading.value = false
    }
  }
}, { immediate: true })
</script>

<style scoped>
.monitor-explore-page {
  padding: 8px;
}
</style>
