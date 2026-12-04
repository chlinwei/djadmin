<template>
  <section>
    <nav class="audit-navigation">
      <RouterLink :to="{ name: 'Linux 审计' }">返回 Linux 审计</RouterLink>
      <RouterLink v-if="allowed && !combined && context.state.result && (!allHosts || selectedRuleHost)"
        :to="{ name: hostAuditArchiveRoute, params: { hostId: allHosts ? selectedRuleHost : hostId } }">查询本机跨规则归档</RouterLink>
    </nav>
    <a-alert v-if="!allowed" type="warning" show-icon message="没有主机审计日志查看权限" />
    <a-alert v-else-if="context.state.error" type="error" show-icon message="无法打开主机审计日志"
      :description="context.state.error" />
    <p v-else-if="context.state.loading" role="status">{{ combined ? '正在加载主机…' : '正在加载规则和主机…' }}</p>
    <HostAuditDialog v-else-if="context.state.result" mode="events" :key="context.state.result.rule?.id"
      :all-hosts="allHosts" :combined="combined" :rule="context.state.result.rule" :target-host="context.state.result.host"
      :selected-rule-host="selectedRuleHost" @change-rule-host="changeRuleHost" />
  </section>
</template>

<script setup>
import { computed, watch } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { getHostById } from '@/api/assets/host'
import { auditResponseData, getAuditRule } from '@/api/linuxAudit'
import HostAuditDialog from './HostAuditDialog.vue'
import { isAuditKey, useAuditRead } from './auditState'
import { canViewHostAuditEvents, hostAuditArchiveRoute, ruleAuditEventsRoute } from './eventRoute'

const props = defineProps({
  ruleId: String,
  hostId: String,
  auditKey: String,
  combined: Boolean,
  allHosts: Boolean,
})
const allowed = computed(canViewHostAuditEvents)
const context = useAuditRead()
const router = useRouter()
const selectedRuleHost = computed(() => props.allHosts && /^[1-9]\d*$/.test(props.hostId) &&
  Number.isSafeInteger(Number(props.hostId)) ? Number(props.hostId) : undefined)

function changeRuleHost(hostId) {
  return router.replace({ name: ruleAuditEventsRoute, params: { ruleId: props.ruleId },
    query: hostId === undefined ? {} : { host_id: String(hostId) } })
}

watch([() => props.ruleId, () => props.allHosts ? undefined : props.hostId, () => props.auditKey, () => props.combined, () => props.allHosts, allowed], () => {
  context.reset()
  if (!allowed.value) return
  const { auditKey, combined, allHosts } = props
  const ruleId = Number(props.ruleId)
  const hostId = Number(props.hostId)
  return context.run(async () => {
    if (allHosts) {
      if (!/^[1-9]\d*$/.test(props.ruleId) || !Number.isSafeInteger(ruleId)) throw new Error('日志链接中的规则无效')
      const rule = await getAuditRule(ruleId, { include: 'assigned_hosts' })
      if (rule?.id !== ruleId || !isAuditKey(rule.key) || !Array.isArray(rule.assigned_hosts)) {
        throw new Error('无法核验规则或当前绑定主机')
      }
      return { rule }
    }
    if (!/^[1-9]\d*$/.test(props.hostId) || !Number.isSafeInteger(hostId) ||
      (!combined && (!/^[1-9]\d*$/.test(props.ruleId) || !Number.isSafeInteger(ruleId) || !isAuditKey(auditKey)))) {
      throw new Error('日志链接中的规则、主机或审计键无效')
    }
    const [host, rule] = await Promise.all([auditResponseData(getHostById(hostId)), combined ? null : getAuditRule(ruleId)])
    if (host?.id !== hostId || (!combined && rule?.id !== ruleId)) {
      throw new Error('规则或主机详情无效')
    }
    const target = { id: hostId, name: host.instance_name || host.system?.hostname, ip: host.ip }
    if (combined) return { host: target }
    const current = auditKey === rule.key
    // Historical links carry the deployed key rather than silently switching to the current rule version.
    if (!current && !rule.version_keys?.includes(auditKey)) {
      throw new Error('此审计键不属于该规则')
    }
    return {
      rule: current ? rule : { ...rule, key: auditKey, path: undefined, rule_config: undefined },
      host: target,
    }
  }, '无法加载规则或主机')
}, { immediate: true })
</script>

<style scoped>
.audit-navigation {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 12px;
}
</style>
