<template>
  <a-alert v-if="!canView" type="warning" show-icon message="没有 Linux 审计查看权限" />
  <a-card v-else title="Linux 审计规则" size="small">
    <div class="audit-rule-toolbar">
      <a-button v-if="canCreate" size="large" @click="openCreate">
        <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
        <span>&nbsp新增</span>
      </a-button>
      <a-button type="primary" ghost :loading="rules.state.loading" @click="loadRules">刷新</a-button>
      <a-button v-if="canInspect" @click="openHostTool('inspect')">检查主机审计</a-button>
    </div>
    <a-alert v-if="rules.state.error" type="error" show-icon message="加载规则失败" :description="rules.state.error" />
    <a-spin v-else :spinning="rules.state.loading">
      <div class="audit-layout">
        <aside class="audit-rule-pane" aria-label="规则列表">
          <h3>审计规则</h3>
          <a-menu mode="inline" :selected-keys="record ? [record.id] : []" @select="({ key }) => selectedId = key">
            <a-menu-item v-for="item in ruleRows" :key="item.id" :title="`${item.name} · ${item.path}`">
              {{ item.name }} <a-tag v-if="item.archived">已归档</a-tag>
            </a-menu-item>
          </a-menu>
          <a-empty v-if="!ruleRows.length && !rules.state.loading" description="暂无审计规则" />
          <a-pagination v-if="rules.state.result?.count > pageSize" simple size="small" :current="page"
            :page-size="pageSize" :total="rules.state.result.count" @change="changePage" />
        </aside>
        <section class="audit-host-pane" aria-label="所选规则">
          <template v-if="record">
            <h3>{{ record.name }}</h3>
            <div class="audit-rule-summary">{{ record.path }} · 权限 {{ record.permissions }} · 版本 {{ record.version }} · {{ record.archived ? '已归档' : '未归档' }}</div>
            <div class="audit-rule-summary">审计键：{{ record.key }}</div>
            <div class="audit-rule-summary">归档档位：{{ record.archive_tier || '未配置' }}</div>
            <a-space wrap size="small">
          <a-tooltip v-if="canEdit && !record.archived" title="编辑" placement="top">
            <a-button size="small" type="primary" aria-label="编辑" @click="openRule(record)">
              <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
            </a-button>
          </a-tooltip>
          <ViewRecordButton v-else @click="openRule(record)" />
          <a-tooltip v-if="canDelete && !record.archived" title="删除" placement="top">
            <a-button class="delBtn" size="small" danger type="primary" aria-label="删除"
              :loading="deletingId === record.id" @click="deleteRule(record)">
              <FontAwesomeIcon :icon="['fas', 'trash-can']" />
            </a-button>
          </a-tooltip>
            </a-space>
            <template v-if="canInspect">
              <h4>绑定主机（{{ record.assigned_hosts.length }}）</h4>
              <div v-if="canDeploy && !record.archived" class="audit-rule-toolbar">
                <a-button @click="openHostTool('deploy', record)">创建绑定</a-button>
              </div>
              <a-table :columns="hostColumns" :data-source="record.assigned_hosts" row-key="id" size="small"
                :scroll="{ x: 620 }" :pagination="false" :locale="{ emptyText: '此规则尚未绑定主机' }">
                <template #bodyCell="{ column, record: host }">
                  <a-space v-if="column.key === 'action'">
                    <a-tooltip v-if="canEvents && record.key" title="查看日志" placement="top">
                      <a-button size="small" @click="openHostTool('events', record, host)">查看日志</a-button>
                    </a-tooltip>
                    <a-tooltip v-if="canDeploy && !record.archived" title="运行" placement="top">
                      <a-button size="small" @click="changeBinding(record, host, false)">重新下发</a-button>
                    </a-tooltip>
                    <a-tooltip v-if="canDeploy && !record.archived" title="取消" placement="top">
                      <a-button size="small" @click="changeBinding(record, host, true)">解除绑定</a-button>
                    </a-tooltip>
                  </a-space>
                </template>
              </a-table>
            </template>
          </template>
          <a-empty v-else-if="!rules.state.loading" description="请选择审计规则" />
        </section>
      </div>
    </a-spin>
  </a-card>

  <a-modal v-if="canView" :open="ruleOpen" :title="ruleTitle" :footer="null" :closable="!saving"
    :mask-closable="false" :keyboard="!saving" centered :width="900" @cancel="closeRule">
    <a-spin :spinning="detail.state.loading">
      <a-alert v-if="detail.state.error" type="error" show-icon message="加载规则详情失败" :description="detail.state.error" />
      <template v-else-if="creating || detail.state.result">
        <a-form layout="vertical" @submit.prevent="saveRule">
          <a-alert v-if="saveError" type="error" show-icon :message="saveError" class="audit-toolbar" />
          <a-form-item label="规则名称" required>
            <a-input v-model:value="form.name" :disabled="!formEditable || saving" aria-label="规则名称" />
          </a-form-item>
          <a-form-item label="文件路径" required>
            <a-input v-model:value="form.path" :disabled="!formEditable || saving" aria-label="文件路径" placeholder="/etc/ssh/sshd_config" />
          </a-form-item>
          <a-form-item label="文件审计权限" required>
            <a-select v-model:value="form.permissions" :options="accessOptions" :disabled="!formEditable || saving" aria-label="文件审计权限"
              :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-form-item label="归档保留档位"
            extra="不选择则不启动规则归档。保存只提交配置，不代表采集已经生效。">
            <a-select v-model:value="form.archiveTier" aria-label="归档保留档位" allow-clear
              :options="tierOptions" :loading="tiers.state.loading" :disabled="!formEditable || !canArchive || saving"
              :virtual="false" placeholder="不归档" :getPopupContainer="getPopupContainer">
              <template #option="{ label }"><span class="audit-tier-option">{{ label }}</span></template>
            </a-select>
            <a-alert v-if="tiers.state.error" type="error" show-icon message="加载归档档位失败" :description="tiers.state.error" />
          </a-form-item>
          <template v-if="detail.state.result">
            <a-descriptions size="small" bordered :column="2" class="audit-toolbar">
              <a-descriptions-item label="审计键">{{ detail.state.result.key }}</a-descriptions-item>
              <a-descriptions-item label="版本">{{ detail.state.result.version }}</a-descriptions-item>
            </a-descriptions>
            <a-alert v-if="detail.state.result.archived" type="info" show-icon class="audit-toolbar"
              message="此规则已归档，仅供查看；原审计键仍可用于查询历史日志。" />
            <template v-if="canInspect">
              <h4>执行记录</h4>
              <a-table :columns="taskColumns" :scroll="{ x: 1010 }" :data-source="taskRows"
                :pagination="false" :locale="tableLocale" row-key="rowKey" size="small">
                <template #bodyCell="{ column, record }">
                  <a-tooltip v-if="column.key === 'action' && record.key" title="查看日志" placement="top">
                    <a-button size="small" @click="viewTaskEvents(record)">查看日志</a-button>
                  </a-tooltip>
                </template>
              </a-table>
            </template>
          </template>
          <a-space class="audit-footer">
            <a-button :disabled="saving" @click="closeRule">{{ formEditable ? '取消' : '关闭' }}</a-button>
            <a-button v-if="formEditable" type="primary" html-type="submit" :loading="saving">保存</a-button>
          </a-space>
        </a-form>
      </template>
    </a-spin>
  </a-modal>

  <HostAuditDialog v-if="hostTool" :key="hostTool.mode" :mode="hostTool.mode" :rule="hostTool.rule"
    :target-host="hostTool.host" @deployment-finished="loadRules" @close="hostTool = null" />
</template>

<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import store from '@/store'
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { checkPermission } from '@/directives/permission/permission'
import { tableLocale } from '@/util/tableStyle'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { formatTimeWithTimezone } from '@/util/timezone'
import { applyAuditRule, batchDeleteAuditRules, createAuditRule, getAuditRule, listAuditArchiveTiers, listAuditRules, revokeAuditRule, updateAuditRule } from '@/api/linuxAudit'
import HostAuditDialog from './HostAuditDialog.vue'
import { accessOptions, auditError, auditRulePayload, useAuditRead } from './auditState'

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const canView = computed(() => checkPermission('security:linux-audit:view'))
const canAction = (action) => computed(() => canView.value && checkPermission(`security:linux-audit:${action}`))
const canCreate = canAction('create')
const canEdit = canAction('update')
const canDelete = canAction('delete')
const canInspect = computed(() => canView.value && checkPermission('assets:hosts:view'))
const canDeploy = computed(() => canInspect.value && checkPermission('security:linux-audit:deploy'))
const canEvents = computed(() => canInspect.value && checkPermission('security:linux-audit:events'))
const canArchive = computed(() => canInspect.value && checkPermission('security:linux-audit:archive'))

const hostColumns = computed(() => [
  { title: '主机名称', dataIndex: 'name', customRender: ({ record }) => record.name || `#${record.id}` },
  { title: 'IP 地址', dataIndex: 'ip', customRender: ({ text }) => text || '—' },
  ...(canEvents.value && record.value?.key || canDeploy.value && !record.value?.archived
    ? [{ title: '操作', key: 'action', fixed: 'right', width: 256 }] : []),
])
const formatTaskTime = ({ text }) => text ? formatTimeWithTimezone(text, store.state.user?.timezone || 'Asia/Shanghai') : '-'
const taskStatusLabels = { running: '运行中', applied: '已应用', applied_runtime: '已应用（仅运行态）', revoked: '已撤销', failed: '失败', unknown: '未知' }
const taskColumns = computed(() => [
  { title: '主机', dataIndex: 'host_name', width: 100, ellipsis: true, customRender: ({ record }) => record.host_name || `#${record.host_id}` },
  { title: '审计键', dataIndex: 'key', width: 105, ellipsis: true },
  { title: '动作', dataIndex: 'action', width: 68, customRender: ({ text }) => ({ apply: '应用', revoke: '撤销' })[text] || text },
  { title: '状态', dataIndex: 'status', width: 150, customRender: ({ text }) => taskStatusLabels[text] || text },
  { title: '错误', dataIndex: 'error', width: 130, ellipsis: true },
  { title: '开始时间', dataIndex: 'started_at', width: 166, customRender: formatTaskTime },
  { title: '结束时间', dataIndex: 'finished_at', width: 166, customRender: formatTaskTime },
  ...(canEvents.value ? [{ title: '操作', key: 'action', fixed: 'right', width: 96 }] : []),
])

const rules = useAuditRead()
const detail = useAuditRead()
const tiers = useAuditRead()
const taskRows = computed(() => (detail.state.result?.tasks ?? []).map((task, rowKey) => ({ ...task, rowKey })))
const page = ref(1)
const pageSize = ref(10)
const selectedId = ref(null)
const ruleRows = computed(() => rules.state.result?.results ?? [])
const record = computed(() => ruleRows.value.find(row => row.id === selectedId.value) ?? ruleRows.value[0])
watch(() => record.value?.id, id => { if (id != null) selectedId.value = id })
const deletingId = ref(null)
const ruleOpen = ref(false)
const creating = ref(false)
const form = reactive({ name: '', path: '', permissions: 'wa', archiveTier: undefined })
const saving = ref(false)
const saveError = ref('')
const hostTool = ref(null)
const formEditable = computed(() => creating.value
  ? canCreate.value
  : Boolean(canEdit.value && detail.state.result && !detail.state.result.archived))
const ruleTitle = computed(() => creating.value ? '新增审计规则' : formEditable.value ? '编辑审计规则' : '查看审计规则')
const tierOptions = computed(() => {
  const options = tiers.state.result ?? []
  const code = detail.state.result?.archive_tier
  return code && !options.some(option => option.value === code)
    ? [...options, { value: code, label: code, disabled: true }]
    : options
})

watch([ruleOpen, formEditable, canArchive], ([open, editable, allowed]) => {
  tiers.reset()
  if (!open || !editable || !allowed) return
  tiers.run(async () => {
    const data = await listAuditArchiveTiers()
    if (!Array.isArray(data) || data.some(option => typeof option?.code !== 'string' || !option.code || typeof option.label !== 'string')) {
      throw new Error('归档档位数据无效')
    }
    return data.map(({ code, label }) => ({ value: code, label }))
  }, '无法加载归档档位')
})

function loadRules() {
  if (!canView.value) return
  return rules.run(async () => {
    const data = await listAuditRules({ page: page.value, page_size: pageSize.value })
    if (!Array.isArray(data?.results) || !Number.isInteger(data.count)) throw new Error('规则列表数据无效')
    if (canInspect.value && data.results.some(row => !Array.isArray(row.assigned_hosts))) throw new Error('规则绑定主机数据无效')
    return data
  }, '无法加载规则')
}

function changePage(next) {
  page.value = next
  return loadRules()
}

function openCreate() {
  if (!canCreate.value) return
  detail.reset()
  Object.assign(form, { name: '', path: '', permissions: 'wa', archiveTier: undefined })
  creating.value = true
  saveError.value = ''
  ruleOpen.value = true
}

function openRule(record) {
  if (!canView.value) return
  creating.value = false
  saveError.value = ''
  ruleOpen.value = true
  return detail.run(async () => {
    const data = await getAuditRule(record.id)
    if (data?.id !== record.id || !Array.isArray(data.tasks)) throw new Error('规则详情数据无效')
    return data
  }, '无法加载规则详情')
}

watch(() => detail.state.result, (record) => {
  if (record) {
    const { name, path, permissions, archive_tier } = record
    Object.assign(form, { name, path, permissions, archiveTier: archive_tier || undefined })
  }
}, { flush: 'sync' })

function closeRule() {
  if (saving.value) return
  ruleOpen.value = false
  detail.reset()
}

async function saveRule() {
  if (!ruleOpen.value || !formEditable.value || saving.value) return
  saveError.value = ''
  saving.value = true
  try {
    const payload = auditRulePayload(form)
    const archiveTier = form.archiveTier || ''
    if (canArchive.value && archiveTier !== (detail.state.result?.archive_tier || '')) payload.archive_tier = archiveTier
    if (creating.value) await createAuditRule(payload)
    else {
      const { id, version } = detail.state.result
      await updateAuditRule(id, { ...payload, version })
    }
    message.success('保存成功')
    saving.value = false
    closeRule()
    await loadRules()
  } catch (error) {
    saveError.value = auditError(error, '保存规则失败')
  } finally {
    saving.value = false
  }
}

function deleteRule(record) {
  if (!canDelete.value || record.archived || deletingId.value != null) return
  return openDeleteConfirm({
    summary: '删除前须在目标主机完成撤销。删除后规则将归档，原审计键仍可用于历史日志查询。',
    items: [`${record.name}（${record.path}）`],
    onConfirm: async () => {
      if (!canDelete.value || deletingId.value != null) return
      deletingId.value = record.id
      try {
        await batchDeleteAuditRules([record.id])
        message.success('规则已归档')
      } finally {
        deletingId.value = null
        await loadRules()
      }
    },
  })
}

function openHostTool(mode, record, host) {
  if (mode === 'inspect' && canInspect.value ||
      mode === 'events' && canEvents.value && record?.key ||
      mode === 'deploy' && canDeploy.value && record && !record.archived) {
    hostTool.value = { mode, rule: record, host }
  }
}

function changeBinding(rule, host, revoke) {
  if (!canDeploy.value || rule.archived) return
  const action = revoke ? '解除绑定' : '重新下发'
  const target = host.ip ? `${host.name}（${host.ip}）` : host.name
  Modal.confirm({
    centered: true, title: `确认${action}`, content: `规则：${rule.name}（${rule.path}）；主机：${target}`,
    async onOk() {
      try {
        if (!canDeploy.value) throw new Error('没有操作权限')
        const run = revoke ? revokeAuditRule : applyAuditRule
        const result = await run(rule.id, host.id, rule.version)
        if (!(revoke ? ['revoked'] : ['applied', 'applied_runtime']).includes(result?.status)) throw new Error('未确认主机状态，请核对执行记录')
        message.success(`${target}：${action}成功${result.status === 'applied_runtime' ? '（仅运行态）' : ''}`)
      } catch (error) {
        message.error(`${target}：${action}未完成。${auditError(error, '请检查执行记录')}`)
      } finally {
        await loadRules()
      }
    },
  })
}

function viewTaskEvents(task) {
  const record = detail.state.result
  // 旧版本的执行记录必须使用执行时的键，不能用规则当前版本的键。
  if (record && task.key) openHostTool('events', { name: record.name, key: task.key }, { id: task.host_id, name: task.host_name })
}

onMounted(loadRules)
</script>

<style scoped>
.audit-tier-option {
  white-space: normal;
  overflow-wrap: anywhere;
}

.audit-layout {
  display: grid;
  grid-template-columns: 260px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}
.audit-rule-pane, .audit-host-pane {
  min-width: 0;
  border: 1px solid #f0f0f0;
  border-radius: 8px;
  padding: 16px;
}
.audit-layout h3 { margin: 0 0 12px; }
.audit-rule-summary { margin-bottom: 12px; overflow-wrap: anywhere; }
.audit-rule-pane :deep(.ant-menu) { border-inline-end: none; }
.audit-rule-pane :deep(.ant-pagination), .audit-host-pane h4 { margin-top: 16px; }
@media (max-width: 760px) {
  .audit-layout { grid-template-columns: minmax(0, 1fr); }
}
.audit-rule-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 16px;
}
.audit-toolbar {
  margin-bottom: 12px;
}
.audit-footer {
  display: flex;
  justify-content: flex-end;
  margin-top: 16px;
}
</style>
