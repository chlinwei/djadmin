<template>
  <a-modal :open="true" centered :title="`批量${action} SSH 登录审计`" :footer="null"
    :closable="!running" :keyboard="!running" :mask-closable="false" @cancel="emit('close')">
    <a-form v-if="!results.length" layout="vertical" @submit.prevent="applyBatch">
      <a-form-item :label="`已选择 ${hosts.length} 台主机`" :extra="disable
        ? '关闭后停止采集，已归档的历史日志仍可查询。'
        : 'Filebeat 官方模块读取 /var/log/auth.log 和 /var/log/secure，首次启用可能采集现有日志。已确认启用官方模块的主机将跳过。'">
        <ul class="batch-host-results">
          <li v-for="host in hosts" :key="host.value">{{ host.label }}</li>
        </ul>
        <FilebeatMainConfigLink v-if="results.some(({ status }) => status === '未确认' || status === '失败')" />
      </a-form-item>
      <a-form-item v-if="!disable" label="保留档位" required>
        <a-select v-model:value="tier" :options="tiers" :loading="loading" :disabled="loading || !tiers.length"
          :getPopupContainer="getPopupContainer" aria-label="批量保留档位" placeholder="请选择保留档位" />
        <a-alert v-if="tierError" type="error" show-icon message="无法加载保留档位" :description="tierError">
          <template #action><a-button size="small" @click="loadTiers">重试</a-button></template>
        </a-alert>
        <a-alert v-else-if="!loading && !tiers.length" type="warning" show-icon message="没有可用的保留档位" />
      </a-form-item>
      <a-space>
        <a-button @click="emit('close')">取消</a-button>
        <a-button type="primary" html-type="submit" :disabled="!valid">{{ action }} {{ hosts.length }} 台主机</a-button>
      </a-space>
    </a-form>
    <a-space v-else direction="vertical" class="batch-results">
      <a-progress :percent="Math.floor(processed * 100 / results.length)" :show-info="false" />
      <div role="status">已处理 {{ processed }}/{{ results.length }} 台：{{ summary }}</div>
      <ul class="batch-host-results">
        <li v-for="row in results" :key="row.value">{{ row.label }}：{{ row.status }}{{ row.detail ? `（${row.detail}）` : '' }}</li>
      </ul>
      <a-button v-if="running" :disabled="stopping" @click="stopping = true">
        {{ stopping ? '等待当前主机操作结束' : '停止下发剩余主机' }}
      </a-button>
      <a-button v-else @click="emit('close')">关闭</a-button>
    </a-space>
  </a-modal>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import FilebeatMainConfigLink from '@/components/FilebeatMainConfigLink.vue'
import { enableLinuxLoginIfNotEnabled, getLinuxLoginSettings, updateLinuxLoginSettings } from '@/api/linuxLogin'
import { canConfigureLinuxLogin } from '@/util/linuxLoginPermissions'
import { resolvePopupContainerByContext } from '@/util/popupContainer'

const props = defineProps({ hosts: { type: Array, required: true }, disable: Boolean })
const emit = defineEmits(['close'])
const action = computed(() => props.disable ? '关闭' : '开启')
const appliedStatus = computed(() => `已${action.value}`)
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const tier = ref()
const tiers = ref([])
const loading = ref(false)
const tierError = ref('')
let unmounted = false
const running = ref(false)
const stopping = ref(false)
const results = ref([])
const processed = computed(() => results.value.filter(({ status }) => !['等待下发', '正在下发', '未下发'].includes(status)).length)
const summary = computed(() => [appliedStatus.value, ...(!props.disable ? ['已跳过'] : []), '未确认', '失败', '未下发']
  .map((status) => `${status} ${results.value.filter((row) => row.status === status).length}`).join('，'))
const valid = computed(() => props.hosts.length > 0 && (props.disable ||
  (!loading.value && tiers.value.some(({ value }) => value === tier.value))))

async function loadTiers() {
  if (loading.value || !props.hosts.length) return
  tier.value = undefined
  tiers.value = []
  tierError.value = ''
  loading.value = true
  try {
    const data = await getLinuxLoginSettings(props.hosts[0].value)
    if (!unmounted) tiers.value = data.tiers.map(({ id, code, name }) => ({ value: id, label: name || code }))
  } catch (e) {
    if (!unmounted) tierError.value = e.message || '请稍后重试'
  } finally {
    loading.value = false
  }
}

async function applyBatch() {
  if (!canConfigureLinuxLogin() || !valid.value || running.value || results.value.length) return
  const disable = props.disable
  results.value = props.hosts.map((host) => ({ ...host, status: '等待下发', detail: '' }))
  running.value = true
  // The backend provisions shared storage under a lock; queue requests instead of racing their timeouts.
  for (const row of results.value) {
    if (stopping.value || !canConfigureLinuxLogin()) {
      row.status = '未下发'
      continue
    }
    row.status = '正在下发'
    try {
      const data = disable
        ? await updateLinuxLoginSettings(row.value, { enabled: false, tier_id: 0 })
        : await enableLinuxLoginIfNotEnabled(row.value, { tier_id: tier.value })
      row.status = data.skipped ? '已跳过' : data.enabled === !disable && data.applied === true ? appliedStatus.value : '未确认'
    } catch (e) {
      row.status = e.code === 504 ? '未确认' : '失败'
      row.detail = e.message || '请稍后重试'
    }
  }
  running.value = false
}

onMounted(() => {
  if (!props.disable) loadTiers()
})
onBeforeUnmount(() => {
  unmounted = true
  stopping.value = true
})
</script>

<style scoped>
.batch-results { width: 100%; }
.batch-host-results { max-height: 260px; overflow: auto; margin: 0; padding-inline-start: 22px; }
</style>
