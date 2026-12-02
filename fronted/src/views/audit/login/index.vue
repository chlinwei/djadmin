<template>
  <div class="audit-page">
    <a-row class="tools" :gutter="16">
      <a-col :span="8">
        <a-input-search
          :value="filters.keyword"
          class="tool-item"
          placeholder="用户名 / 客户端IP / 提示信息"
          allow-clear
          enter-button
          size="large"
          @update:value="filters.keyword = $event; schedule($event)"
          @search="submitNow"
        />
      </a-col>
      <a-col :span="8">
        <a-range-picker
          v-model:value="filters.timeRange"
          class="tool-item"
          :show-time="timeRangeShowTime"
          :presets="timeRangePresets"
          size="large"
          format="YYYY-MM-DD HH:mm:ss"
          :placeholder="['开始时间', '结束时间']"
          :getPopupContainer="getPopupContainer"
          @openChange="onTimeRangeOpenChange"
          @change="submitNow"
        />
      </a-col>
      <a-col :span="4">
        <a-select
          v-model:value="filters.status"
          class="tool-item"
          :getPopupContainer="getPopupContainer"
          placeholder="登录状态"
          allow-clear
          size="large"
          :options="statusOptions"
          @change="submitNow"
        />
      </a-col>
      <a-col :span="4" class="right-actions">
        <a-button size="large" type="primary" ghost class="refresh-btn" @click="submitNow" :disabled="loading">
          <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" :spin="loading" />
          <span>&nbsp;刷新</span>
        </a-button>
      </a-col>
    </a-row>

    <a-card size="small" class="audit-card" title="登录日志">
      <a-table
        :columns="columns"
        :data-source="logs"
        :loading="loading"
        :pagination="pagination"
        size="small"
        :locale="tableLocale"
        rowKey="id"
        :scroll="{ x: 1100 }"
        @change="handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status'">
            <a-tag v-if="record.status === 'success'" color="success">成功</a-tag>
            <a-tag v-else color="error">失败</a-tag>
          </template>
          <template v-else-if="column.key === 'login_time'">
            {{ formatDateTime(record.login_time) }}
          </template>
        </template>
      </a-table>
    </a-card>
  </div>
</template>

<script setup>
defineOptions({
  name: 'loginAudit'
})

import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { getAuditLoginLogs } from '@/api/sys/audit.js'
import { formatTimeWithTimezone } from '@/util/timezone'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime, toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import store from '@/store'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { useListFilter } from '@/util/listFilter'

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')

const loading = ref(false)
const logs = ref([])
const filters = reactive({
  keyword: '',
  timeRange: [],
  status: undefined,
})

const timeRangePresets = ref([])
const timeRangeShowTime = buildUserTimezoneShowTime(userTimezone.value)

function refreshTimeRangePresets() {
  timeRangePresets.value = buildUserTimezoneRangePresets(userTimezone.value)
}

function onTimeRangeOpenChange(open) {
  if (open) {
    refreshTimeRangePresets()
  }
}

const pagination = reactive(createPagination())

const statusOptions = [
  { label: '成功', value: 'success' },
  { label: '失败', value: 'failed' },
]

const columns = [
  { title: '用户名', dataIndex: 'username', key: 'username', width: 180 },
  { title: '状态', dataIndex: 'status', key: 'status', width: 100 },
  { title: '登录时间', dataIndex: 'login_time', key: 'login_time', width: 200 },
  { title: '客户端IP', dataIndex: 'client_ip', key: 'client_ip', width: 180 },
  { title: 'User-Agent', dataIndex: 'user_agent', key: 'user_agent', ellipsis: true },
  { title: '说明', dataIndex: 'message', key: 'message', width: 220 },
]

function formatDateTime(value) {
  if (!value) {
    return '-'
  }
  const date = new Date(normalizeUtcTime(value))
  if (Number.isNaN(date.getTime())) {
    return '-'
  }
  return formatTimeWithTimezone(normalizeUtcTime(value), store.state.user?.timezone || 'Asia/Shanghai', 'YYYY-MM-DD HH:mm:ss')
}

function normalizeUtcTime(value) {
  if (!value || typeof value !== 'string') {
    return value
  }
  const text = value.trim()
  if (!text) {
    return value
  }
  if (/[zZ]$|[+-]\d{2}:\d{2}$/.test(text)) {
    return text
  }
  return `${text.replace(' ', 'T')}Z`
}



function buildQueryParams() {
  const [startTime, endTime] = filters.timeRange || []
  return {
    pageNumber: pagination.current,
    pageSize: pagination.pageSize,
    keyword: filters.keyword || undefined,
    login_time_from: toUtcQueryISOStringByUserTimezone(startTime, userTimezone.value),
    login_time_to: toUtcQueryISOStringByUserTimezone(endTime, userTimezone.value),
    status: filters.status || undefined,
  }
}

const { schedule, submitNow } = useListFilter(() => {
  pagination.current = 1
  return loadLogs()
})
let listRequest = 0
async function loadLogs() {
  const request = ++listRequest
  loading.value = true
  try {
    const res = await getAuditLoginLogs(buildQueryParams())
    if (request !== listRequest) return
    const payload = res.data?.data || {}
    logs.value = payload.results || []
    pagination.total = payload.count || 0
    pagination.current = payload.pageNumber || pagination.current
    pagination.pageSize = payload.pageSize || pagination.pageSize
  } catch (error) {
    if (request === listRequest) message.error(error?.message || '加载登录日志失败')
  } finally {
    if (request === listRequest) loading.value = false
  }
}

function handleTableChange(pager) {
  pagination.current = pager.current
  pagination.pageSize = pager.pageSize
  loadLogs()
}

onMounted(() => {
  refreshTimeRangePresets()
  loadLogs()
})
</script>

<style scoped>
.audit-page {
  margin-top: 12px;
}

.tools {
  margin-bottom: 12px;
}

.tool-item {
  width: 100%;
}

.right-actions {
  display: flex;
  justify-content: flex-end;
}

.audit-card {
  min-height: 520px;
}
</style>
