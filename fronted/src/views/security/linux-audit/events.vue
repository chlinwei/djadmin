<template>
  <section>
    <p><RouterLink :to="{ name: 'Linux 审计' }">返回 Linux 审计</RouterLink></p>
    <a-alert v-if="!allowed" type="warning" show-icon message="没有主机审计日志查看权限" />
    <a-alert v-else-if="context.state.error" type="error" show-icon message="无法打开主机审计日志"
      :description="context.state.error" />
    <p v-else-if="context.state.loading" role="status">正在加载规则和主机…</p>
    <HostAuditDialog v-else-if="context.state.result" mode="events"
      :rule="context.state.result.rule" :target-host="context.state.result.host" />
  </section>
</template>

<script setup>
import { computed, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { getHostById } from '@/api/assets/host'
import { auditResponseData, getAuditRule } from '@/api/linuxAudit'
import HostAuditDialog from './HostAuditDialog.vue'
import { isAuditKey, useAuditRead } from './auditState'
import { canViewHostAuditEvents } from './eventRoute'

const props = defineProps({
  ruleId: { type: String, required: true },
  hostId: { type: String, required: true },
  auditKey: { type: String, required: true },
})
const allowed = computed(canViewHostAuditEvents)
const context = useAuditRead()

watch([() => props.ruleId, () => props.hostId, () => props.auditKey, allowed], () => {
  context.reset()
  if (!allowed.value) return
  const { auditKey } = props
  const ruleId = Number(props.ruleId)
  const hostId = Number(props.hostId)
  return context.run(async () => {
    if (!/^[1-9]\d*$/.test(props.ruleId) || !Number.isSafeInteger(ruleId) ||
      !/^[1-9]\d*$/.test(props.hostId) || !Number.isSafeInteger(hostId) || !isAuditKey(auditKey)) {
      throw new Error('日志链接中的规则、主机或审计键无效')
    }
    const [rule, host] = await Promise.all([getAuditRule(ruleId), auditResponseData(getHostById(hostId))])
    if (rule?.id !== ruleId || host?.id !== hostId) {
      throw new Error('规则或主机详情无效')
    }
    const current = auditKey === rule.key
    // Historical links carry the deployed key rather than silently switching to the current rule version.
    if (!current && !rule.version_keys?.includes(auditKey)) {
      throw new Error('此审计键不属于该规则')
    }
    return {
      rule: current ? rule : { ...rule, key: auditKey, path: undefined, rule_config: undefined },
      host: { id: hostId, name: host.instance_name || host.system?.hostname, ip: host.ip },
    }
  }, '无法加载规则或主机')
}, { immediate: true })
</script>
