<template>
  <a-modal v-if="allowed" :open="true" :title="titles[mode]" :footer="null" :width="mode === 'events' ? 960 : 760"
    :closable="!deploying" :keyboard="!deploying" :mask-closable="false" centered @cancel="close">
    <a-descriptions v-if="rule" size="small" :column="1">
      <a-descriptions-item label="规则">{{ rule.name }}<template v-if="rule.path">（{{ rule.path }}）</template></a-descriptions-item>
      <a-descriptions-item v-if="mode !== 'events'" label="审计键">{{ rule.key }}</a-descriptions-item>
    </a-descriptions>
    <a-descriptions v-if="targetLabel" size="small" :column="1">
      <a-descriptions-item label="主机">{{ targetLabel }}</a-descriptions-item>
    </a-descriptions>
    <a-alert v-if="hosts.state.error" type="error" show-icon message="加载主机失败" :description="hosts.state.error" class="audit-result" />
    <a-form layout="inline" class="audit-query" @submit.prevent="submitRead">
      <a-form-item v-if="mode === 'inspect' || mode === 'deploy'" label="主机" required>
        <a-select v-model:value="hostId" aria-label="主机" placeholder="请选择主机" style="min-width: 220px" show-search
          :mode="mode === 'deploy' ? 'multiple' : undefined"
          option-filter-prop="label" :options="hostOptions" :loading="hosts.state.loading"
          :disabled="deploying || outcomes.length > 0" :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="mode === 'events'" label="来源">
        <a-select v-model:value="eventSource" aria-label="来源" :options="sources" :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="mode === 'events'" label="时间范围">
        <a-select v-model:value="minutes" aria-label="时间范围" :options="eventWindows" :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="mode === 'events'" label="截止时间">
        <a-date-picker v-model:value="anchor" aria-label="截止时间" show-time :show-now="false" :format="auditAnchorFormat"
          placeholder="当前时间（默认）" :getPopupContainer="getPopupContainer" />
      </a-form-item>
      <a-form-item v-if="hosts.state.error">
        <a-button @click="loadHosts">重试加载主机</a-button>
      </a-form-item>
      <a-form-item v-if="mode !== 'deploy'">
        <a-button type="primary" html-type="submit" :disabled="mode === 'inspect' && !selectedHost" :loading="read.state.loading">
          {{ mode === 'events' ? '查询' : '检查' }}
        </a-button>
      </a-form-item>
      <a-form-item v-else>
        <a-button v-if="!deploying && outcomes.length" @click="close">完成</a-button>
        <a-button v-else type="primary" :disabled="!targets.length || deploying" :loading="deploying" @click="confirmDeployment">确认绑定</a-button>
      </a-form-item>
    </a-form>

    <h4 v-if="mode === 'events'" class="audit-result">审计日志 · {{ userTimezone }}</h4>
    <a-alert v-if="read.state.error" type="error" show-icon class="audit-result"
      :message="mode === 'events' ? '查询审计日志失败' : '检查主机审计失败'" :description="read.state.error" />
    <p v-else-if="mode === 'events' && read.state.loading" role="status">正在加载审计日志…</p>
    <section v-else-if="mode === 'events' && read.state.result" class="audit-result">
      <p>{{ formatTime(read.state.result.from) }} 至 {{ formatTime(read.state.result.to) }}</p>
      <pre v-if="read.state.result.output.trim()" class="audit-output">{{ read.state.result.output }}</pre>
      <a-empty v-else description="没有匹配的审计日志" />
    </section>
    <p v-else-if="mode === 'events'">时间条件已更改，点击查询以更新日志。</p>
    <section v-else-if="mode === 'inspect' && read.state.result" class="audit-result">
      <p>审计状态：{{ enabledLabels[read.state.result.enabled] }}</p>
      <pre v-if="read.state.result.rules.length" class="audit-output">{{ read.state.result.rules.join('\n') }}</pre>
      <a-empty v-else description="主机没有审计规则" />
    </section>
    <p v-if="mode === 'deploy'" class="audit-result">可选择一台或多台尚未绑定的主机，确认后逐台下发规则。</p>
    <a-alert v-for="result in outcomes" :key="result.id" :type="result.type" show-icon class="audit-result" :message="result.message" />
  </a-modal>
</template>

<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { Modal } from 'ant-design-vue'
import store from '@/store'
import { getHostList } from '@/api/assets/host'
import { applyAuditRule, auditResponseData, inspectAuditHost, queryAuditArchiveEvents, queryAuditEvents } from '@/api/linuxAudit'
import { checkPermission } from '@/directives/permission/permission'
import { fetchAllPages } from '@/util/fetchAllPages'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { formatTimeWithTimezone } from '@/util/timezone'
import { auditAnchorFormat, auditError, auditEventParams, eventWindows, useAuditRead } from './auditState'

const props = defineProps({ mode: { type: String, required: true }, rule: Object, targetHost: Object })
const emit = defineEmits(['close', 'deployment-finished'])
const titles = { inspect: '检查主机审计', deploy: '创建主机绑定', events: '主机审计日志' }
const sources = [{ value: 'local', label: '本机' }, { value: 'archive', label: '归档' }]
const enabledLabels = { 0: '未启用', 1: '已启用', 2: '已启用（锁定）' }
const targetLabel = computed(() => {
  const host = props.targetHost
  if (!host) return ''
  const name = host.name || `#${host.id}`
  return host.ip ? `${name}（${host.ip}）` : name
})
const allowed = computed(() => {
  if (!checkPermission('security:linux-audit:view') || !checkPermission('assets:hosts:view')) return false
  if (props.mode === 'inspect') return true
  if (props.mode === 'events') return Boolean(props.rule?.key && props.targetHost?.id) && checkPermission('security:linux-audit:events')
  return props.mode === 'deploy' && Boolean(props.rule && !props.rule.archived) && checkPermission('security:linux-audit:deploy')
})
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')
const formatTime = (value) => formatTimeWithTimezone(value, userTimezone.value)
const hosts = useAuditRead()
const read = useAuditRead()
const eventSource = ref('local')
const hostId = ref(props.mode === 'deploy' ? [] : undefined)
const minutes = ref(15)
const anchor = ref(null)
const selectedHost = computed(() => hosts.state.result?.find((option) => option.value === hostId.value))
const hostOptions = computed(() => {
  const options = hosts.state.result ?? []
  if (props.mode !== 'deploy') return options
  const assigned = new Set(props.rule.assigned_hosts.map(host => host.id))
  return options.filter(option => !assigned.has(option.value))
})
const targets = computed(() => props.mode === 'deploy' ? hostOptions.value.filter(option => hostId.value.includes(option.value)) : [])
const deploying = ref(false)
const outcomes = ref([])

function resetResult() {
  read.reset()
  outcomes.value = []
}

watch([hostId, minutes, anchor, userTimezone, eventSource], resetResult, { flush: 'sync' })

function loadHosts() {
  if (!allowed.value) return
  hostId.value = props.mode === 'deploy' ? [] : undefined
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
      return { value: host.id, label: host.ip && host.ip !== name ? `${name} (${host.ip})` : name }
    })
  }, '无法加载主机')
}

function submitRead() {
  const target = props.mode === 'events' ? props.targetHost?.id : selectedHost.value?.value
  if (!allowed.value || !target || !['events', 'inspect'].includes(props.mode)) return
  return read.run(async () => {
    if (props.mode === 'events') {
      const params = auditEventParams(props.rule.key, minutes.value, { anchor: anchor.value, timezone: userTimezone.value })
      const query = eventSource.value === 'archive' ? queryAuditArchiveEvents : queryAuditEvents
      const data = await query(target, params)
      if (typeof data?.output !== 'string') throw new Error('审计日志数据无效')
      return { ...params, output: data.output }
    }
    const data = await inspectAuditHost(target)
    if (![0, 1, 2].includes(data?.enabled) || !Array.isArray(data.rules) || !data.rules.every((item) => typeof item === 'string')) {
      throw new Error('主机审计数据无效')
    }
    return data
  }, '无法获取主机审计数据')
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
    content: `规则：${rule.name}（${rule.path}）；主机：${selected.map(host => host.label).join('、')}`,
    onCancel: () => { deploying.value = false },
    async onOk() {
      for (const { value: id, label } of selected) {
        try {
          if (!allowed.value) throw new Error('没有绑定权限')
          const result = await applyAuditRule(rule.id, id, rule.version)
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
  emit('close')
}

onMounted(() => {
  if (!allowed.value) return
  if (props.mode === 'events') return submitRead()
  loadHosts()
})
</script>

<style scoped>
.audit-query {
  row-gap: 8px;
}
.audit-result {
  margin-top: 16px;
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
