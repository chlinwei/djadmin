<template>
  <component v-if="allowed" :is="mode === 'events' ? 'a-card' : 'a-modal'" :title="combined ? '主机跨规则归档' : titles[mode]"
    v-bind="containerProps">
    <a-descriptions v-if="rule" size="small" :column="1">
      <a-descriptions-item label="规则">{{ auditRuleLabel(rule) }}</a-descriptions-item>
      <a-descriptions-item label="审计键"><code>{{ rule.key }}</code></a-descriptions-item>
    </a-descriptions>
    <a-descriptions v-if="targetLabel" size="small" :column="1">
      <a-descriptions-item label="主机">{{ targetLabel }}</a-descriptions-item>
    </a-descriptions>
    <a-alert v-if="hosts.state.error" type="error" show-icon message="加载主机失败" :description="hosts.state.error" class="audit-result" />
    <a-form layout="inline" class="audit-query" @submit.prevent="submitRead()">
      <a-form-item v-if="allHosts" label="主机">
        <a-select :value="selectedRuleHost" aria-label="主机" placeholder="全部主机" allow-clear show-search
          option-filter-prop="label" :options="ruleHostOptions" :getPopupContainer="getPopupContainer"
          placement="bottomLeft" :list-height="128" :dropdown-match-select-width="320" class="audit-rule-host"
          @change="$emit('change-rule-host', $event)" />
      </a-form-item>
      <a-form-item v-if="mode === 'inspect'" label="主机" required>
        <a-select v-model:value="hostId" aria-label="主机" placeholder="请选择主机" style="min-width: 220px" show-search
          option-filter-prop="label" :options="hostOptions" :loading="hosts.state.loading"
          :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="mode === 'events' && !combined" label="来源">
        <a-select v-model:value="eventSource" aria-label="来源" :options="availableSources" :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="combined" label="审计键" required extra="填写该主机已归档的 1–8 个规则版本键，用空格或逗号分隔。">
        <a-input v-model:value="combinedKeys" aria-label="跨规则归档审计键" :maxlength="250" style="min-width: 290px" />
      </a-form-item>
      <a-form-item v-if="mode === 'events'" label="时间范围">
        <a-range-picker v-model:value="eventRange" aria-label="时间范围" :show-time="rangeShowTime"
          :presets="rangePresets" :format="auditRangeFormat" :placeholder="['开始时间', '结束时间']"
          :getPopupContainer="getPopupContainer" @openChange="refreshRangePresets" />
      </a-form-item>
      <a-form-item v-if="hosts.state.error">
        <a-button @click="loadHosts">重试加载主机</a-button>
      </a-form-item>
      <a-form-item v-if="mode !== 'deploy'">
        <a-button type="primary" html-type="submit" :disabled="mode === 'inspect' && !selectedHost" :loading="read.state.loading">
          {{ mode === 'events' ? '查询' : '检查' }}
        </a-button>
      </a-form-item>
    </a-form>

    <section v-if="mode === 'deploy' && !outcomes.length" class="audit-result" aria-label="候选主机">
      <div class="audit-host-picker-toolbar">
        <a-input v-model:value="hostSearch" aria-label="搜索候选主机" placeholder="按主机名或 IP 搜索" allow-clear :disabled="deploying" />
        <span aria-live="polite">已选 {{ targets.length }} 台主机</span>
      </div>
      <a-table :columns="hostColumns" :data-source="filteredHosts" row-key="value" size="small"
        :loading="hosts.state.loading" :row-selection="hostSelection" :pagination="hostPagination"
        :scroll="{ x: 680, y: 320 }" :locale="{ emptyText: hostSearch.trim() ? '没有匹配的候选主机' : '没有可绑定的主机' }">
        <template #bodyCell="{ column, record }">
          <a-tag v-if="column.key === 'clock' && record.clockLabel" :color="record.clock?.status === 'critical' ? 'error' : record.clock ? 'warning' : 'default'">
            {{ record.clockLabel }}
          </a-tag>
        </template>
      </a-table>
    </section>

    <a-alert v-if="clockWarnings.length && !outcomes.length" type="warning" show-icon class="audit-result"
      message="所选主机时钟偏差可能导致下发失败"
      :description="`${clockWarnings.join('；')}。请检查主机及 API 节点的 NTP 同步。`" />

    <h4 v-if="mode === 'events'" class="audit-result">审计日志 · {{ sourceLabel }} · {{ userTimezone }}</h4>
    <a-alert v-if="read.state.error" type="error" show-icon class="audit-result"
      :message="mode === 'events' ? '查询审计日志失败' : '检查主机审计失败'" :description="read.state.error" />
    <p v-else-if="mode === 'events' && read.state.loading" role="status">正在加载审计日志…</p>
    <section v-else-if="mode === 'events' && read.state.result" class="audit-result">
      <p>{{ formatTime(read.state.result.from) }} 至 {{ formatTime(read.state.result.to) }}</p>
      <template v-if="allHosts">
        <p>本次范围：{{ read.state.result.streams.length }} 台绑定主机</p>
        <a-alert v-if="read.state.result.failures.length" show-icon class="audit-result"
          :type="read.state.result.failures.length === read.state.result.streams.length ? 'error' : 'warning'"
          :message="`${read.state.result.failures.length} 台主机的日志未完整返回`"
          :description="read.state.result.failures.map(({ host, error }) => `${hostLabel(host)}：${error}`).join('；')" />
        <a-alert v-if="read.state.result.truncatedHosts.length" type="warning" show-icon class="audit-result"
          message="部分主机的本机日志超出查询上限"
          :description="`仅显示部分结果。请缩短时间范围。主机：${read.state.result.truncatedHosts.map(({ host }) => hostLabel(host)).join('、')}`" />
      </template>
      <a-alert v-if="read.state.result.truncated" type="warning" show-icon class="audit-result"
        message="本机审计日志超出查询上限"
        :description="read.state.result.events.length || read.state.result.output?.trim()
          ? '仅显示部分结果。请缩短时间范围后重新查询。'
          : '本次保留的部分没有可显示的事件。请缩短时间范围后重新查询。'" />
      <a-table v-if="read.state.result.events.length" :columns="eventColumns" :data-source="read.state.result.events"
        :row-key="eventRowKey" size="small" :scroll="{ x: combined || allHosts ? 1580 : 1250 }"
        :pagination="allHosts && eventSource === 'local' ? { pageSize: 50, showSizeChanger: false } : false">
        <template #bodyCell="{ column, record: event }">
          <a-tooltip v-if="column.key === 'action'" title="查看" placement="top">
            <a-button size="small" @click="loadEventRaw(event)">原文</a-button>
          </a-tooltip>
        </template>
      </a-table>
      <template v-if="allHosts">
        <a-empty v-if="!read.state.result.streams.length" description="此规则当前没有绑定主机" />
        <a-empty v-else-if="!read.state.result.events.length && !read.state.result.failures.length && !read.state.result.truncatedHosts.length"
          description="没有匹配的审计日志" />
        <a-space v-if="read.state.result.continued || read.state.result.hasNext" class="audit-result">
          <a-button v-if="read.state.result.continued" @click="loadRuleEventPage(false)">返回首页</a-button>
          <a-button v-if="read.state.result.hasNext" @click="loadRuleEventPage(true)">下一页</a-button>
        </a-space>
      </template>
      <template v-else-if="eventSource !== 'local'">
        <a-empty v-if="!read.state.result.events.length" description="没有匹配的归档审计日志" />
        <a-space v-if="read.state.result.cursor || read.state.result.nextCursor" class="audit-result">
          <a-button v-if="read.state.result.cursor" @click="loadEventPage(false)">返回首页</a-button>
          <a-button v-if="read.state.result.nextCursor" @click="loadEventPage(true)">下一页</a-button>
        </a-space>
      </template>
      <template v-else>
        <details v-if="read.state.result.events.length && read.state.result.output?.trim()" class="audit-result">
          <summary>查看本次查询的原文</summary>
          <pre class="audit-output">{{ read.state.result.output }}</pre>
        </details>
        <pre v-else-if="read.state.result.output?.trim()" class="audit-output">{{ read.state.result.output }}</pre>
        <a-empty v-else-if="!read.state.result.events.length && !read.state.result.truncated" description="没有匹配的本机审计日志" />
      </template>
      <details v-if="allHosts && read.state.result.output?.trim()" class="audit-result">
        <summary>查看本次查询的原文</summary>
        <pre class="audit-output">{{ read.state.result.output }}</pre>
      </details>
      <section v-if="rawEventId" class="audit-result">
        <a-space><strong>事件 {{ rawEventId }} 原文</strong><a-button size="small" @click="resetRaw">关闭原文</a-button></a-space>
        <a-alert v-if="rawRead.state.error" show-icon type="error" :message="rawRead.state.error" />
        <p v-else-if="rawRead.state.loading" role="status">正在加载原文…</p>
        <pre v-else-if="rawRead.state.result" class="audit-output">{{ rawRead.state.result }}</pre>
      </section>
    </section>
    <p v-else-if="mode === 'events'">{{ combined ? '填写已归档的审计键后点击查询。' : '查询条件已更改，点击查询以更新日志。' }}</p>
    <section v-else-if="mode === 'inspect' && read.state.result" class="audit-result">
      <p>审计状态：{{ enabledLabels[read.state.result.enabled] }}</p>
      <pre v-if="read.state.result.rules.length" class="audit-output">{{ read.state.result.rules.join('\n') }}</pre>
      <a-empty v-else description="主机没有审计规则" />
    </section>
    <a-alert v-for="result in outcomes" :key="result.id" :type="result.type" show-icon class="audit-result" :message="result.message" />
    <div v-if="mode === 'deploy'" class="audit-result audit-host-picker-actions">
      <a-button v-if="!deploying && outcomes.length" @click="close">完成</a-button>
      <a-button v-else type="primary" :disabled="!targets.length || deploying" :loading="deploying" @click="confirmDeployment">确认绑定</a-button>
    </div>
  </component>
</template>

<script setup>
import { computed, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { Modal } from 'ant-design-vue'
import store from '@/store'
import { getHostList } from '@/api/assets/host'
import { applyAuditRule, auditResponseData, inspectAuditHost, queryAuditArchiveEvents, queryAuditEvents } from '@/api/linuxAudit'
import { checkPermission } from '@/directives/permission/permission'
import { fetchAllPages } from '@/util/fetchAllPages'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { agentClockLabel, isAgentClockAbnormal } from '@/util/agentClock'
import { formatTimeWithTimezone } from '@/util/timezone'
import { createPagination } from '@/util/tableStyle'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime } from '@/util/timezoneRange'
import { auditArchiveMaxRangeMs, auditError, auditEventParams, auditMaxRangeMs, auditRangeFormat, auditRuleLabel, isAuditKey,
  ownershipChanges, permissionPresets, ruleTypes, useAuditRead } from './auditState'
import { canViewHostAuditEvents } from './eventRoute'
import { queryRuleEvents } from './ruleEvents'

const props = defineProps({ mode: { type: String, required: true }, rule: Object, targetHost: Object, combined: Boolean,
  allHosts: Boolean, selectedRuleHost: Number })
const emit = defineEmits(['close', 'deployment-finished', 'change-rule-host'])
const titles = { inspect: '检查主机审计', deploy: '创建主机绑定', events: props.allHosts ? '规则审计日志' : '主机审计日志' }
const containerProps = computed(() => props.mode === 'events' ? { size: 'small' } : {
  open: true, footer: null, width: props.mode === 'deploy' ? 880 : 760, closable: !deploying.value, keyboard: !deploying.value,
  maskClosable: false, centered: true, onCancel: close,
})
const sources = [
  { value: 'local', label: '本机' }, { value: 'archive', label: '归档' },
]
const enabledLabels = { 0: '未启用', 1: '已启用', 2: '已启用（锁定）' }
function hostLabel(host) {
  const name = host.name || `#${host.id}`
  return host.ip ? `${name}（${host.ip}）` : name
}
const targetLabel = computed(() => props.targetHost ? hostLabel(props.targetHost) : '')
const ruleHostOptions = computed(() => (props.rule?.assigned_hosts ?? []).map(host => ({ value: host.id, label: hostLabel(host) })))
const allowed = computed(() => {
  if (props.mode === 'events') return Boolean((props.combined || props.rule?.key) &&
    (props.allHosts || props.targetHost?.id)) && canViewHostAuditEvents()
  if (!checkPermission('security:linux-audit:view') || !checkPermission('assets:hosts:view')) return false
  if (props.mode === 'inspect') return true
  return props.mode === 'deploy' && Boolean(props.rule && !props.rule.archived) && checkPermission('security:linux-audit:deploy')
})
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')
const formatTime = (value, format) => formatTimeWithTimezone(value, userTimezone.value, format)
const hosts = useAuditRead()
const read = useAuditRead()
let ruleQuery
const rawRead = useAuditRead()
const rawEventId = ref('')
const hasArchiveTier = computed(() => Boolean(props.rule?.archive_tier))
const availableSources = computed(() => sources.filter(({ value }) => value !== 'archive' || hasArchiveTier.value))
const eventSource = ref(props.combined || hasArchiveTier.value ? 'archive' : 'local')
const sourceLabel = computed(() => props.combined ? '跨规则归档' : sources.find(source => source.value === eventSource.value).label)
const commandRule = computed(() => props.rule?.rule_type === 'command')
const syscallRule = computed(() => props.rule?.rule_type === 'syscall')
const combinedKeys = ref('')
const hostId = ref()
const selectedHostIds = ref([])
const hostSearch = ref('')
const hostPage = ref(1)
const hostPageSize = ref(10)
const eventRange = shallowRef(null)
const rangeShowTime = computed(() => buildUserTimezoneShowTime(userTimezone.value))
const rangePresets = shallowRef([])
const presetEndpoints = new WeakSet()
function refreshRangePresets(open) {
  if (!open) return
  const maxRange = eventSource.value === 'archive' ? auditArchiveMaxRangeMs : auditMaxRangeMs
  rangePresets.value = buildUserTimezoneRangePresets(userTimezone.value)
    .filter(({ value: [start, end] }) => end.diff(start) <= maxRange)
    .map(({ label, value }) => ({ label, value: value.map((endpoint) => endpoint.tz(userTimezone.value)) }))
  for (const { value } of rangePresets.value) {
    for (const endpoint of value) presetEndpoints.add(endpoint)
  }
}
const operationLabels = {
  open: '打开文件', openat: '打开文件', openat2: '打开文件', open_write: '以可写方式打开',
  chmod: '设置权限', fchmod: '设置权限', fchmodat: '设置权限', fchmodat2: '设置权限',
  setxattr: '设置扩展属性', lsetxattr: '设置扩展属性', fsetxattr: '设置扩展属性', removexattr: '移除扩展属性',
  unlink: '删除文件链接', unlinkat: '删除文件链接', rename: '重命名', renameat: '重命名', renameat2: '重命名',
}
const directoryActions = { create: '创建', delete: '删除', rename: '重命名', write_request: '写入请求', attribute_change: '属性变更' }
const pathRoles = { source: '源', destination: '目标' }
const eventRowKey = (event) => `${event.host_id || ''}/${event.key || ''}/${event.node || ''}/${event.id}`
const display = ({ text }) => text || '—'
const renderOperation = ({ text, record }) => {
  const { directory, permission, syscall } = record
  if (syscall) return syscall
  if (directoryActions[directory?.action]) return directoryActions[directory.action]
  if (permission) {
    const change = ownershipChanges[permission.change]
    return change ? `${change} · ${text}` : [permissionPresets[permission.preset], operationLabels[text] || text].filter(Boolean).join(' · ')
  }
  return Object.hasOwn(operationLabels, text) ? operationLabels[text] : text || '未解析'
}
const renderPaths = ({ text, record }) => {
  if (!record.directory) return text?.length ? text.join('；') : '未记录路径'
  const { path_records: paths, incomplete } = record.directory
  const labels = paths.map(({ path, role, name_type }) =>
    [pathRoles[role] || name_type, path || '未记录名称'].filter(Boolean).join('：'))
  if (incomplete) labels.push('路径记录不完整')
  return labels.join('；') || '未记录路径'
}
const eventColumns = computed(() => [
  { title: '时间', dataIndex: 'time', width: 185, customRender: ({ text }) => formatTime(text, 'YYYY-MM-DD HH:mm:ss.SSS') },
  ...(props.allHosts ? [{ title: '来源主机', dataIndex: 'host_name', width: 240,
    customRender: ({ record }) => hostLabel({ id: record.host_id, name: record.host_name, ip: record.host_ip }) }] : []),
  ...(props.combined ? [{ title: '规则类型 / 审计键', dataIndex: 'key', width: 245,
    customRender: ({ text, record }) => `${ruleTypes[record.rule_type]} · ${text}` }] : []),
  { title: '登录身份', dataIndex: 'user', width: 100, customRender: ({ text, record }) =>
    record.auid === 4294967295 ? '无登录身份' : text || (record.auid != null ? `UID ${record.auid}` : '未记录') },
  {
    title: '执行身份（EUID）', dataIndex: 'euid', width: 130,
    customRender: ({ text }) => text != null ? `UID ${text}` : '未记录',
  },
  { title: '进程（PID）', dataIndex: 'process', width: 165, customRender: ({ text, record }) =>
    record.pid ? (text ? `${text}（PID ${record.pid}）` : `PID ${record.pid}`) : text || '—' },
  { title: '可执行文件', dataIndex: 'exe', width: 220, customRender: display, customCell: () => ({ style: { overflowWrap: 'anywhere' } }) },
  { title: commandRule.value ? '系统调用' : '动作', dataIndex: 'operation', width: 165, customRender: renderOperation },
  ...(!commandRule.value ? [{ title: '路径', dataIndex: 'paths', customRender: renderPaths }] : []),
  { title: '结果', dataIndex: 'success', width: 80, customRender: ({ text }) => text === true ? '成功' : text === false ? '失败' : '未记录' },
  ...(syscallRule.value || props.combined
    ? [{ title: '内核返回码', dataIndex: 'exit', width: 100, customRender: ({ text }) => text ?? '—' }] : []),
  ...(eventSource.value === 'archive' && !props.combined && !commandRule.value
    ? [{ title: '操作', key: 'action', fixed: 'right', width: 80 }] : []),
])
const selectedHost = computed(() => hosts.state.result?.find((option) => option.value === hostId.value))
const hostOptions = computed(() => {
  const options = hosts.state.result ?? []
  if (props.mode !== 'deploy') return options
  const assigned = new Set(props.rule.assigned_hosts.map(host => host.id))
  return options.filter(option => !assigned.has(option.value))
})
const hostColumns = [
  { title: '主机名称', dataIndex: 'name', width: 200 },
  { title: 'IP 地址', dataIndex: 'ip', width: 145, customRender: display },
  { title: '环境', dataIndex: 'environment', width: 105, customRender: display },
  { title: '分组', dataIndex: 'group', width: 105, customRender: display },
  { title: 'Agent 时钟', key: 'clock', dataIndex: 'clockLabel', width: 125, customRender: display },
]
const filteredHosts = computed(() => {
  const keyword = hostSearch.value.trim().toLowerCase()
  return keyword ? hostOptions.value.filter(({ label }) => label.toLowerCase().includes(keyword)) : hostOptions.value
})
const hostPagination = computed(() => createPagination(filteredHosts.value.length, hostPageSize.value, {
  current: hostPage.value,
  onChange(page, pageSize) {
    hostPage.value = pageSize === hostPageSize.value ? page : 1
    hostPageSize.value = pageSize
  },
}))
watch(hostSearch, () => { hostPage.value = 1 })
const hostSelection = computed(() => ({
  selectedRowKeys: selectedHostIds.value,
  preserveSelectedRowKeys: true,
  getCheckboxProps: () => ({ disabled: deploying.value }),
  onChange: (keys) => {
    if (!deploying.value) selectedHostIds.value = keys
  },
}))
const targets = computed(() => {
  if (props.mode !== 'deploy') return []
  const ids = new Set(selectedHostIds.value)
  return hostOptions.value.filter(option => ids.has(option.value))
})
const clockWarnings = computed(() => targets.value
  .filter(option => isAgentClockAbnormal(option.clock))
  .map(option => `${option.label}：${option.clockLabel}`))
const deploying = ref(false)
const outcomes = ref([])

function resetResult() {
  ruleQuery?.abort()
  read.reset()
  resetRaw()
  outcomes.value = []
}
onBeforeUnmount(() => ruleQuery?.abort())
onDeactivated(() => {
  if (props.allHosts && read.state.loading) resetResult()
})

watch([hostId, eventRange, userTimezone, eventSource, combinedKeys, () => props.selectedRuleHost], resetResult, { flush: 'sync' })
watch(hasArchiveTier, (configured) => {
  if (!props.combined && !configured && eventSource.value === 'archive') eventSource.value = 'local'
})

function loadHosts() {
  if (!allowed.value) return
  hostId.value = undefined
  selectedHostIds.value = []
  resetResult()
  return hosts.run(async () => {
    const records = await fetchAllPages(async (params) => {
      const response = await getHostList(params)
      const data = await auditResponseData(response)
      if (!Array.isArray(data?.results) || !Number.isInteger(data.totalPages)) throw new Error('主机列表数据无效')
      return response
    })
    return records.map((host) => {
      const name = host.instance_name || host.system?.hostname || `#${host.id}`
      const clock = host.agent_clock
      return {
        value: host.id, label: host.ip && host.ip !== name ? `${name} (${host.ip})` : name,
        name, ip: host.ip, environment: host.environment_name, group: host.group_name,
        clock, clockLabel: props.mode === 'deploy' && host.agent_online ? agentClockLabel(clock) : '',
      }
    })
  }, '无法加载主机')
}

function submitRead(page) {
  const target = props.mode === 'events' ? props.targetHost?.id : selectedHost.value?.value
  if (!allowed.value || (!target && !props.allHosts) || !['events', 'inspect'].includes(props.mode)) return
  resetRaw()
  if (props.allHosts) {
    ruleQuery?.abort()
    ruleQuery = new AbortController()
  }
  const signal = ruleQuery?.signal
  return read.run(async () => {
    if (props.mode === 'events') {
      const params = page?.params ?? auditEventParams(queryScope(), eventSource.value === 'local' ? 15 : 60, {
        range: eventRange.value, timezone: userTimezone.value, presetEndpoints, archive: eventSource.value === 'archive',
      })
      if (props.allHosts) return queryRuleEvents(props.rule.id, params, eventSource.value === 'archive', page?.previous, signal, props.selectedRuleHost)
      if (eventSource.value !== 'local') {
        const cursor = page?.cursor
        const data = await queryAuditArchiveEvents(target, cursor ? { ...params, cursor } : params)
        if (!Array.isArray(data?.events) || typeof data.next_cursor !== 'string') throw new Error('归档审计列表数据无效')
        return { params, from: params.from, to: params.to, events: params.keys ? data.events.map(combinedEvent) : data.events,
          nextCursor: data.next_cursor, cursor }
      }
      const data = await queryAuditEvents(target, params)
      if (!Array.isArray(data?.events) || (!commandRule.value && typeof data.output !== 'string') ||
        (Object.hasOwn(data, 'truncated') && typeof data.truncated !== 'boolean')) {
        throw new Error('本机审计事件列表数据无效')
      }
      return { ...params, events: data.events, output: commandRule.value ? undefined : data.output, truncated: data.truncated }
    }
    const data = await inspectAuditHost(target)
    if (![0, 1, 2].includes(data?.enabled) || !Array.isArray(data.rules) || !data.rules.every((item) => typeof item === 'string')) {
      throw new Error('主机审计数据无效')
    }
    return data
  }, '无法获取主机审计数据')
}

function queryScope() {
  if (!props.combined) return { key: props.rule.key }
  const keys = combinedKeys.value.split(/[\s,，]+/).filter(Boolean)
  if (keys.length < 1 || keys.length > 8 || new Set(keys).size !== keys.length || keys.some(key => !isAuditKey(key))) {
    throw new Error('请输入 1–8 个不同且有效的审计键')
  }
  return { keys }
}

function combinedEvent({ key, rule_type, summary, command }) {
  const isCommand = rule_type === 'command'
  const event = isCommand ? command : summary
  if (!isAuditKey(key) || !Object.hasOwn(ruleTypes, rule_type) || typeof event?.id !== 'string' ||
      typeof event.time !== 'string' || (isCommand ? summary != null : command != null)) {
    throw new Error('跨规则归档事件数据无效')
  }
  return { ...event, key, rule_type }
}

function loadEventPage(next) {
  const { params, nextCursor } = read.state.result
  return submitRead({ params, cursor: next ? nextCursor : undefined })
}

function loadRuleEventPage(next) {
  const previous = read.state.result
  return submitRead({ params: previous.params, previous: next ? previous : undefined })
}

function resetRaw() {
  rawRead.reset()
  rawEventId.value = ''
}

function loadEventRaw(event) {
  if (!allowed.value || props.combined || eventSource.value !== 'archive' || commandRule.value || !read.state.result) return
  const { params } = read.state.result
  const target = props.allHosts ? event.host_id : props.targetHost.id
  rawEventId.value = event.id
  return rawRead.run(async () => {
    const data = await queryAuditArchiveEvents(target, { ...params, event: event.id })
    if (typeof data?.output !== 'string' || !data.output) throw new Error('归档审计原文数据无效')
    return data.output
  }, '查询归档原文失败')
}

function confirmDeployment() {
  if (!allowed.value || !targets.value.length || deploying.value) return
  const selected = targets.value.slice()
  const rule = props.rule
  deploying.value = true
  resetResult()
  Modal.confirm({
    centered: true,
    title: `确认绑定 ${selected.length} 台主机`,
    content: `规则：${auditRuleLabel(rule)}；主机：${selected.map(host => host.label).join('、')}`,
    onCancel: () => { deploying.value = false },
    async onOk() {
      for (const { value: id, label } of selected) {
        try {
          if (!allowed.value) throw new Error('没有绑定权限')
          const result = await applyAuditRule(rule.id, id, rule.version, rule.rule_type)
          if (!['applied', 'applied_runtime'].includes(result?.status)) throw new Error('未确认主机状态，请核对执行记录')
          const notice = result.status === 'applied' ? '已应用（持久化）' : '已应用（仅运行态），重启或审计规则重载后需重新下发'
          outcomes.value.push({ id, type: 'success', message: `${label}：${notice}` })
        } catch (error) {
          outcomes.value.push({ id, type: 'error', message: `${label}：绑定未完成。${auditError(error, '请检查执行记录')}` })
        }
      }
      deploying.value = false
      // 不确定的回执也可能保留绑定，重新读取后端的真实归属。
      emit('deployment-finished')
    },
  })
}

function close() {
  if (deploying.value) return
  hosts.reset()
  read.reset()
  resetRaw()
  emit('close')
}

onMounted(() => {
  if (!allowed.value) return
  if (props.mode === 'events') {
    if (!props.combined && (!props.allHosts || props.selectedRuleHost !== undefined)) return submitRead()
    return
  }
  loadHosts()
})
</script>

<style scoped>
.audit-query {
  row-gap: 8px;
}
.audit-rule-host {
  min-width: 180px;
}
.audit-result {
  margin-top: 16px;
}
.audit-host-picker-toolbar, .audit-host-picker-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 16px;
}
.audit-host-picker-toolbar {
  margin-bottom: 12px;
}
.audit-host-picker-toolbar :deep(.ant-input-affix-wrapper) {
  width: min(100%, 280px);
}
.audit-host-picker-actions {
  justify-content: flex-end;
}
.audit-output {
  max-height: 360px;
  overflow: auto;
  padding: 8px;
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
