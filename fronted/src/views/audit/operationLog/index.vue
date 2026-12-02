<template>
  <div class="audit-page">
    <a-row class="tools" :gutter="16">
      <a-col :span="8">
        <a-input-search
          :value="filters.keyword"
          class="tool-item"
          placeholder="用户名 / 路径 / IP / 说明"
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
          v-model:value="filters.method"
          class="tool-item"
          :getPopupContainer="getPopupContainer"
          placeholder="请求方法"
          allow-clear
          size="large"
          :options="methodOptions"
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

    <a-card size="small" class="audit-card" title="操作日志">
      <a-table
        :columns="columns"
        :data-source="logs"
        :loading="loading"
        :pagination="pagination"
        size="small"
        :locale="tableLocale"
        rowKey="id"
        :scroll="{ x: 1300 }"
        @change="handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status_code'">
            <a-tag v-if="Number(record.status_code) < 400" color="success">{{ record.status_code }}</a-tag>
            <a-tag v-else color="error">{{ record.status_code }}</a-tag>
          </template>
          <template v-else-if="column.key === 'created_at'">
            {{ formatDateTime(record.created_at) }}
          </template>
          <template v-else-if="column.key === 'duration_ms'">
            {{ record.duration_ms ?? '-' }}
          </template>
          <template v-else-if="column.key === 'action'">
            <a-tooltip title="查看详情" placement="top">
              <a-button size="small" type="link" class="detail-action" @click="openDetail(record)">
                <FontAwesomeIcon :icon="['fas', 'eye']" />
                <span>详情</span>
              </a-button>
            </a-tooltip>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal
      v-model:open="detailModalVisible"
      :title="`操作日志详情 - ${activeLog?.path || '-'}`"
      :footer="null"
      :width="1000"
      destroyOnClose
    >
      <a-descriptions bordered :column="1" size="small">
        <a-descriptions-item label="用户名">{{ activeLog?.username || '-' }}</a-descriptions-item>
        <a-descriptions-item label="方法">{{ activeLog?.method || '-' }}</a-descriptions-item>
        <a-descriptions-item label="路径">{{ activeLog?.path || '-' }}</a-descriptions-item>
        <a-descriptions-item label="路由">{{ activeLog?.route_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="状态码">{{ activeLog?.status_code ?? '-' }}</a-descriptions-item>
        <a-descriptions-item label="耗时(ms)">{{ activeLog?.duration_ms ?? '-' }}</a-descriptions-item>
      </a-descriptions>

      <a-row :gutter="16" style="margin-top: 16px">
        <a-col :span="12">
          <a-card size="small" title="请求参数" :bordered="false">
            <template #extra>
              <a-button size="small" @click="copyDetailText(activeLog?.request_data)">复制</a-button>
            </template>
            <pre class="detail-content">{{ formatJsonText(activeLog?.request_data) }}</pre>
          </a-card>
        </a-col>
        <a-col :span="12">
          <a-card size="small" title="返回结果" :bordered="false">
            <template #extra>
              <a-button size="small" @click="copyDetailText(activeLog?.response_data)">复制</a-button>
            </template>
            <pre class="detail-content">{{ formatJsonText(activeLog?.response_data) }}</pre>
          </a-card>
        </a-col>
      </a-row>
    </a-modal>
  </div>
</template>

<script setup>
defineOptions({
  name: 'operationAudit'
})

import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { getAuditOperationLogs } from '@/api/sys/audit.js'
import { formatTimeWithTimezone } from '@/util/timezone'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime, toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import store from '@/store'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { useListFilter } from '@/util/listFilter'
import { copyTextWithFallback } from '@/util/clipboard'

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')

const loading = ref(false)
const logs = ref([])
const detailModalVisible = ref(false)
const activeLog = ref(null)

const filters = reactive({
  keyword: '',
  timeRange: [],
  method: undefined,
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

const methodOptions = [
  { label: 'POST', value: 'POST' },
  { label: 'PUT', value: 'PUT' },
  { label: 'PATCH', value: 'PATCH' },
  { label: 'DELETE', value: 'DELETE' },
]

const allowedMethods = new Set(methodOptions.map((item) => item.value))

const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
  { title: '用户名', dataIndex: 'username', key: 'username', width: 140 },
  { title: '方法', dataIndex: 'method', key: 'method', width: 90 },
  { title: '路径', dataIndex: 'path', key: 'path', width: 260, ellipsis: true },
  { title: '路由', dataIndex: 'route_name', key: 'route_name', width: 220, ellipsis: true },
  { title: '状态码', dataIndex: 'status_code', key: 'status_code', width: 110 },
  { title: '耗时(ms)', dataIndex: 'duration_ms', key: 'duration_ms', width: 100 },
  { title: '客户端IP', dataIndex: 'client_ip', key: 'client_ip', width: 140 },
  { title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 180 },
  { title: '说明', dataIndex: 'message', key: 'message', ellipsis: true },
  { title: '操作', key: 'action', width: 110, fixed: 'right' },
]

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

function formatDateTime(value) {
  if (!value) {
    return '-'
  }
  try {
    return formatTimeWithTimezone(normalizeUtcTime(value), store.state.user?.timezone || 'Asia/Shanghai', 'YYYY-MM-DD HH:mm:ss')
  } catch (error) {
    return value
  }
}

function formatJsonText(value) {
  if (!value) {
    return '暂无内容'
  }
  try {
    const parsed = typeof value === 'string' ? JSON.parse(value) : value
    return JSON.stringify(parsed, null, 2)
  } catch (error) {
    return String(value)
  }
}

async function copyDetailText(value) {
  if (!value) {
    message.warning('没有可复制的内容')
    return
  }
  const copied = await copyTextWithFallback(formatJsonText(value))
  if (copied) message.success('已复制')
  else message.error('复制失败，请检查浏览器权限')
}

function openDetail(record) {
  activeLog.value = record
  detailModalVisible.value = true
}

function buildQueryParams() {
  const [startTime, endTime] = filters.timeRange || []
  return {
    pageNumber: pagination.current,
    pageSize: pagination.pageSize,
    keyword: filters.keyword || undefined,
    method: allowedMethods.has(filters.method) ? filters.method : undefined,
    created_at_from: toUtcQueryISOStringByUserTimezone(startTime, userTimezone.value),
    created_at_to: toUtcQueryISOStringByUserTimezone(endTime, userTimezone.value),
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
    const res = await getAuditOperationLogs(buildQueryParams())
    if (request !== listRequest) return
    const payload = res.data?.data || {}
    logs.value = payload.results || []
    pagination.total = payload.count || 0
    pagination.current = payload.pageNumber || pagination.current
    pagination.pageSize = payload.pageSize || pagination.pageSize
  } catch (error) {
    if (request === listRequest) message.error(error?.message || '加载操作日志失败')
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

.detail-content {
  max-height: 360px;
  overflow: auto;
  margin: 0;
  padding: 12px;
  background: #fafafa;
  border: 1px solid #f0f0f0;
  border-radius: 6px;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>