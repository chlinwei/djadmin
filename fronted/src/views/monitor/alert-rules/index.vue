<template>
  <div class="alert-rules-page">
    <h2 class="page-title">告警规则</h2>
    <a-alert v-if="loadError" type="error" show-icon :message="loadError" />
    <div class="rule-layout">
      <div class="group-pane">
        <div class="pane-title">规则组</div>
        <div class="group-search">
          <a-input-search v-model:value="groupKeyword" size="small" aria-label="搜索规则组" placeholder="搜索规则组" allow-clear />
        </div>
        <a-menu class="group-menu" mode="inline" :selected-keys="[selectedGroupId]"
          @select="({ key }) => (selectedGroupId = key)">
          <a-menu-item v-for="item in groupMenuItems" :key="item.id">
            <span class="group-item">
              <span class="group-label" :title="item.name">{{ item.name }}</span>
              <a-badge :count="item.count" :number-style="{ backgroundColor: item.count ? '#1677ff' : '#bfbfbf' }" show-zero />
            </span>
          </a-menu-item>
        </a-menu>
        <div v-if="groupKeyword.trim() && !visibleGroups.length" class="group-empty">没有匹配的规则组，清空筛选回到全部</div>
        <a-space v-if="canCreate || selectedGroup" class="group-actions" wrap>
          <a-button v-if="canCreate" size="large" @click="openGroup()">
            <FontAwesomeIcon :icon="['fas', 'plus-circle']" /><span>&nbsp;新增规则组</span>
          </a-button>
          <template v-if="selectedGroup">
            <a-tooltip v-if="canUpdate" title="编辑" placement="top">
              <a-button type="primary" size="small" aria-label="编辑规则组" @click="openGroup(selectedGroup)"><FontAwesomeIcon :icon="['fas', 'pen-to-square']" /></a-button>
            </a-tooltip>
            <ViewRecordButton v-else aria-label="查看规则组" @click="openGroup(selectedGroup)" />
            <a-tooltip v-if="canDelete" title="删除" placement="top">
              <a-button class="delBtn" danger type="primary" size="small" aria-label="删除规则组" :disabled="selectedGroupCount > 0"
                @click="removeGroup(selectedGroup)"><FontAwesomeIcon :icon="['fas', 'trash-can']" /></a-button>
            </a-tooltip>
          </template>
        </a-space>
        <div v-if="canDelete && selectedGroupCount" class="group-empty">请先迁移或删除组内规则</div>
      </div>
      <div class="rule-pane">
        <div class="toolbar">
          <a-button v-if="canCreate" size="large" :disabled="!groups.length" @click="openRule()">
            <FontAwesomeIcon :icon="['fas', 'plus-circle']" /><span>&nbsp;新增规则</span>
          </a-button>
          <a-tooltip title="刷新" placement="top">
            <a-button size="large" :loading="loading" @click="load()">
              <FontAwesomeIcon :icon="['fas', 'rotate']" /><span>&nbsp;刷新</span>
            </a-button>
          </a-tooltip>
          <a-button v-if="canOperate" size="large" type="primary" :loading="busy === 'publish'" @click="confirmPublish">发布规则</a-button>
        </div>
        <div class="toolbar rule-filters">
          <a-tag v-if="selectedGroup">{{ selectedGroup.name }} · 每 {{ selectedGroup.interval_seconds }} 秒评估</a-tag>
          <a-input-search v-model:value="ruleKeyword" class="rule-search" aria-label="搜索规则" placeholder="搜索名称 / PromQL" allow-clear />
          <a-select v-model:value="ruleSeverity" aria-label="筛选级别" placeholder="全部级别" allow-clear
            :options="severityOptions" :getPopupContainer="getPopupContainer" style="width: 120px" />
          <a-select v-model:value="ruleEnabled" aria-label="筛选启停状态" placeholder="全部状态" allow-clear
            :options="ruleStateOptions" :getPopupContainer="getPopupContainer" style="width: 120px" />
        </div>
        <a-table size="small" row-key="id" :columns="visibleColumns" :data-source="visibleRules" :loading="loading"
          :pagination="pagination" @change="onTableChange"
          :scroll="{ x: selectedGroup ? 1100 : 1230 }"
          :locale="{ emptyText: groups.length ? '没有匹配的规则' : '请先新增规则组' }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'enabled'">
              <EnabledSwitch :checked="record.enabled" :read-only="!canUpdate"
                :endpoint="`monitor/alert-rules/${record.id}/enabled/`" permission="monitor:update"
                :aria-label="`${record.name}规则开关`" @changed="load()" />
            </template>
            <template v-else-if="column.key === 'publicationStatus'">
              <a-tag :color="publicationStatuses[record.publication_status]?.color">
                {{ publicationStatuses[record.publication_status]?.text || '未知' }}
              </a-tag>
            </template>
            <template v-else-if="column.key === 'action'">
              <a-space :size="6">
                <a-tooltip v-if="canUpdate" title="编辑" placement="top">
                  <a-button type="primary" size="small" aria-label="编辑" @click="openRule(record)"><FontAwesomeIcon :icon="['fas', 'pen-to-square']" /></a-button>
                </a-tooltip>
                <ViewRecordButton v-else @click="openRule(record)" />
                <a-tooltip v-if="canDelete" title="删除" placement="top">
                  <a-button class="delBtn" danger type="primary" size="small" aria-label="删除" @click="removeRule(record)"><FontAwesomeIcon :icon="['fas', 'trash-can']" /></a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
      </div>
    </div>

    <a-modal :open="groupEditorOpen" :title="groupEditorTitle" :footer="groupReadOnly ? null : undefined"
      :confirm-loading="busy === 'group'" @ok="saveGroup" @cancel="groupEditorOpen = false">
      <a-form layout="vertical" :disabled="groupReadOnly">
        <a-form-item label="规则组名称" required><a-input v-model:value="groupForm.name" /></a-form-item>
        <a-form-item label="评估间隔（秒）" required>
          <a-input-number v-model:value="groupForm.interval_seconds" :min="15" :max="3600" :precision="0" />
        </a-form-item>
        <a-form-item label="监控范围" required>
          <a-select v-model:value="groupForm.scope" :options="groupScopeOptions" :getPopupContainer="getPopupContainer" />
        </a-form-item>
        <a-form-item v-if="groupForm.scope === 'application'" label="应用" required
          extra="在该应用的逻辑服务表单中关联本规则组。">
          <a-select v-model:value="groupForm.application_id" show-search option-filter-prop="label"
            :options="groupApplicationOptions" :loading="loadingGroupApplications"
            :disabled="groupReadOnly || !canReadApplications || loadingGroupApplications || groupApplicationsFailed"
            :getPopupContainer="getPopupContainer" placeholder="请选择一个应用" />
          <a-alert v-if="groupApplicationsFailed" type="error" message="应用选项加载失败，请重新打开规则组后重试" show-icon />
          <a-alert v-else-if="!canReadApplications && !groupReadOnly" type="info" message="需要应用查看权限才能选择应用" show-icon />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal :open="editorOpen" :title="editorTitle" :width="840" :footer="readOnly ? null : undefined"
      :confirm-loading="busy === 'save'" @ok="save" @cancel="editorOpen = false">
      <a-form layout="vertical" :disabled="readOnly">
        <a-row :gutter="16">
          <a-col :xs="24" :sm="12">
            <a-form-item label="名称" required><a-input v-model:value="form.name" /></a-form-item>
          </a-col>
          <a-col :xs="24" :sm="12">
            <a-form-item label="规则组" required>
              <a-select v-model:value="form.group" :options="groupOptions" :getPopupContainer="getPopupContainer" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-form-item label="PromQL" required><a-textarea v-model:value="form.expression" :rows="4" /></a-form-item>
        <a-form-item v-if="!readOnly">
          <a-button :loading="validatingRule" :disabled="!form.name.trim() || !form.group.trim() || !form.expression.trim()" @click="validateRule">
            验证规则
          </a-button>
          <a-alert v-if="ruleValidation" :type="ruleValidation.type" :message="ruleValidation.text" show-icon />
        </a-form-item>
        <a-row :gutter="16">
          <a-col :xs="24" :sm="12">
            <a-form-item label="评估间隔（秒）"><a-input-number :value="formGroupInterval" disabled /></a-form-item>
          </a-col>
          <a-col :xs="24" :sm="12">
            <a-form-item label="持续时间 for（秒）"><a-input-number v-model:value="form.for_seconds" :min="0" :max="86400" /></a-form-item>
          </a-col>
          <a-col :xs="24" :sm="12">
            <a-form-item label="级别">
              <a-select v-model:value="form.severity" :options="severityOptions" :getPopupContainer="getPopupContainer" />
            </a-form-item>
          </a-col>
          <a-col :xs="24" :sm="12">
            <a-form-item label="状态"><EnabledSwitch v-model:checked="form.enabled" :disabled="readOnly" /></a-form-item>
          </a-col>
        </a-row>
        <a-form-item label="摘要（summary）"><a-input v-model:value="form.summary" /></a-form-item>
        <a-form-item label="描述（description）">
          <a-textarea v-model:value="form.description" :rows="3" />
          <template #extra>
            持续时间无需重复填写，摘要和描述可写 <code v-pre>已持续 {{ $for }}</code>，发布时会替换为规则设置的时长。
            <br />
            摘要和描述支持 <code v-pre>{{ $labels.instance }}</code>、<code v-pre>{{ $value }}</code> 或
            <code v-pre>{{ printf "%.2f" $value }}</code>（保留 0–9 位小数，双引号无需转义）。
          </template>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { checkPermission } from '@/directives/permission/permission'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { fetchAllPages } from '@/util/fetchAllPages'
import { createPagination } from '@/util/tableStyle'
import { getApplicationList } from '@/api/assets/application'
import {
  deleteManagedAlertGroups, deleteManagedAlertRules, getManagedAlertRules, publishManagedAlertRules,
  saveManagedAlertGroup, saveManagedAlertRule, validateManagedAlertRule,
} from '@/api/monitor'

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const canCreate = computed(() => checkPermission('monitor:create'))
const canUpdate = computed(() => checkPermission('monitor:update'))
const canDelete = computed(() => checkPermission('monitor:delete'))
const canOperate = computed(() => canUpdate.value && checkPermission('monitor:execute'))
const severityOptions = ['info', 'warning', 'critical'].map((value) => ({ value, label: value }))
const ruleStateOptions = [{ value: 'enabled', label: '启用' }, { value: 'disabled', label: '停用' }]
const publicationStatuses = {
  unpublished: { text: '未发布', color: 'default' },
  published: { text: '已发布', color: 'green' },
  modified: { text: '有未发布修改', color: 'orange' },
}
const columns = [
  { title: '名称', dataIndex: 'name', width: 180 },
  { title: '规则组', dataIndex: 'group', width: 130 },
  { title: '表达式', dataIndex: 'expression', width: 330, ellipsis: true },
  { title: '级别', dataIndex: 'severity', width: 110 },
  { title: '持续（秒）', dataIndex: 'for_seconds', width: 110 },
  { title: '规则开关', key: 'enabled', width: 100 },
  { title: '发布状态', key: 'publicationStatus', width: 130 },
  { title: '操作', key: 'action', fixed: 'right', width: 140 },
]
const defaults = { id: '', name: '', group: '', expression: '', for_seconds: 300, severity: 'warning', summary: '', description: '', enabled: true }
const form = reactive({ ...defaults })
const editorOpen = ref(false)
const validatingRule = ref(false)
const ruleValidation = ref(null)
let validationSequence = 0
const readOnly = computed(() => form.id ? !canUpdate.value : !canCreate.value)
const editorTitle = computed(() => form.id ? (readOnly.value ? '查看规则' : '编辑规则') : '新增规则')
const rules = ref([])
const groups = ref([])
const allGroupsId = 'all'
const selectedGroupId = ref(allGroupsId)
const selectedGroup = computed(() => groups.value.find(({ id }) => id === selectedGroupId.value))
const visibleColumns = computed(() => selectedGroup.value ? columns.filter(({ dataIndex }) => dataIndex !== 'group') : columns)
const groupOptions = computed(() => groups.value.map(({ name }) => ({ label: name, value: name })))
const formGroupInterval = computed(() => groups.value.find(({ name }) => name === form.group)?.interval_seconds)
watch([() => ({ ...form }), editorOpen, formGroupInterval], () => {
  validationSequence++
  validatingRule.value = false
  ruleValidation.value = null
})
const groupKeyword = ref('')
const ruleKeyword = ref('')
const ruleSeverity = ref()
const ruleEnabled = ref()
const groupCount = (name) => rules.value.filter((rule) => rule.group === name).length
const selectedGroupCount = computed(() => selectedGroup.value ? groupCount(selectedGroup.value.name) : 0)
const visibleGroups = computed(() => groups.value.filter(({ name }) => name.toLowerCase().includes(groupKeyword.value.trim().toLowerCase())))
const groupMenuItems = computed(() => [
  { id: allGroupsId, name: '全部组', count: rules.value.length },
  ...visibleGroups.value.map(({ id, name }) => ({ id, name, count: groupCount(name) })),
])
const visibleRules = computed(() => {
  const search = ruleKeyword.value.trim().toLowerCase()
  return rules.value.filter((rule) => (!selectedGroup.value || rule.group === selectedGroup.value.name)
    && (!search || rule.name.toLowerCase().includes(search) || rule.expression.toLowerCase().includes(search))
    && (!ruleSeverity.value || rule.severity === ruleSeverity.value)
    && (!ruleEnabled.value || rule.enabled === (ruleEnabled.value === 'enabled')))
})
const pagination = reactive(createPagination())
watch([selectedGroupId, ruleKeyword, ruleSeverity, ruleEnabled], () => {
  pagination.current = 1
})
watch(() => visibleRules.value.length, (total) => {
  pagination.total = total
  pagination.current = Math.min(pagination.current, Math.max(1, Math.ceil(total / pagination.pageSize)))
})
function onTableChange({ current, pageSize }) {
  pagination.current = current
  pagination.pageSize = pageSize
}
const groupEditorOpen = ref(false)
const groupDefaults = { id: '', name: '', interval_seconds: 60, scope: 'host', application_id: null }
const groupForm = reactive({ ...groupDefaults })
const groupReadOnly = computed(() => groupForm.id ? !canUpdate.value : !canCreate.value)
const groupEditorTitle = computed(() => groupForm.id ? (groupReadOnly.value ? '查看规则组' : '编辑规则组') : '新增规则组')
const groupScopeOptions = [{ value: 'host', label: '主机通用' }, { value: 'application', label: '应用级' }]
const canReadApplications = computed(() => checkPermission('assets:applications:view'))
const groupApplications = ref([])
const loadingGroupApplications = ref(false)
const groupApplicationsFailed = ref(false)
const groupApplicationOptions = computed(() => {
  const id = groupForm.application_id
  const options = groupApplications.value
  return id && !options.some(({ value }) => value === id)
    ? [...options, { value: id, label: `应用 #${id}` }]
    : options
})
const loadError = ref('')
const loading = ref(false)
const busy = ref('')
let loadSequence = 0
const errorText = (error) => error?.response?.data?.msg || error?.message || '操作失败'
const data = (response) => response.data.data

async function load(preferredGroupId = selectedGroupId.value) {
  const sequence = ++loadSequence
  loading.value = true
  loadError.value = ''
  try {
    const result = await getManagedAlertRules()
    if (sequence === loadSequence) {
      const { results, groups: draftGroups } = data(result)
      groups.value = [...draftGroups].sort((a, b) => a.name.localeCompare(b.name))
      rules.value = results
      selectedGroupId.value = groups.value.some(({ id }) => id === preferredGroupId) ? preferredGroupId : allGroupsId
    }
  } catch (error) {
    if (sequence === loadSequence) loadError.value = errorText(error)
  } finally {
    if (sequence === loadSequence) loading.value = false
  }
}

function openRule(rule) {
  Object.assign(form, defaults, { group: selectedGroup.value?.name || '' })
  if (rule) {
    for (const key of Object.keys(defaults)) form[key] = rule[key] ?? defaults[key]
  }
  editorOpen.value = true
}

async function validateRule() {
  if (readOnly.value || !form.name.trim() || !form.group.trim() || !form.expression.trim() || validatingRule.value) return
  const sequence = ++validationSequence
  validatingRule.value = true
  ruleValidation.value = null
  try {
    const result = await validateManagedAlertRule({ ...form })
    if (sequence !== validationSequence) return
    if (result.data?.code !== 200) throw new Error('未收到规则校验结果')
    ruleValidation.value = { type: 'success', text: 'vmalert 规则校验通过（未执行实时查询）' }
  } catch (error) {
    if (sequence === validationSequence) ruleValidation.value = { type: 'error', text: errorText(error) }
  } finally {
    if (sequence === validationSequence) validatingRule.value = false
  }
}

async function perform(action, request, onSuccess) {
  if (busy.value) return
  busy.value = action
  try {
    onSuccess(data(await request()))
  } catch (error) {
    message.error(errorText(error))
  } finally {
    busy.value = ''
  }
}

function save() {
  if (readOnly.value) return
  return perform('save', () => saveManagedAlertRule({ ...form }), (rule) => {
    editorOpen.value = false
    load(selectedGroup.value ? groups.value.find(({ name }) => name === rule.group)?.id : allGroupsId)
  })
}

function openGroup(group) {
  for (const key of Object.keys(groupDefaults)) groupForm[key] = group?.[key] ?? groupDefaults[key]
  groupEditorOpen.value = true
}

watch(() => groupForm.scope, (scope) => {
  if (scope === 'host') groupForm.application_id = null
})

watch(() => groupEditorOpen.value && groupForm.scope === 'application' && canReadApplications.value, async (active, _, onCleanup) => {
  groupApplications.value = []
  groupApplicationsFailed.value = false
  loadingGroupApplications.value = active
  if (!active) return
  let stale = false
  onCleanup(() => { stale = true })
  try {
    const records = await fetchAllPages((params) => getApplicationList(params, { suppressBusinessErrorMessage: true }))
    if (!stale) groupApplications.value = records.map(({ id, name }) => ({ value: id, label: name }))
  } catch {
    if (!stale) groupApplicationsFailed.value = true
  } finally {
    if (!stale) loadingGroupApplications.value = false
  }
})

function saveGroup() {
  if (groupReadOnly.value) return
  const applicationId = groupForm.scope === 'application' ? groupForm.application_id : null
  if (groupForm.scope === 'application' && !applicationId) {
    message.error('应用级规则组须选择一个应用')
    return
  }
  return perform('group', () => saveManagedAlertGroup({ ...groupForm, application_id: applicationId }), ({ id }) => {
    groupEditorOpen.value = false
    groupKeyword.value = ''
    load(id)
  })
}

function removeGroup(group) {
  if (!canDelete.value || groupCount(group.name)) return
  openDeleteConfirm({
    title: '删除规则组',
    items: [group.name],
    summary: '只能删除没有草稿规则的组；已发布配置不受影响。',
    onConfirm: async () => {
      const result = await deleteManagedAlertGroups([group.id])
      await load()
      return result
    },
  })
}

function removeRule(rule) {
  if (!canDelete.value) return
  openDeleteConfirm({
    title: '删除规则草稿',
    items: [rule.name],
    summary: '已运行的规则要在重新发布后才会移除。',
    onConfirm: async () => {
      const result = await deleteManagedAlertRules([rule.id])
      await load()
      return result
    },
  })
}

function confirmPublish() {
  if (!canOperate.value || busy.value) return
  Modal.confirm({
    centered: true,
    title: '发布当前草稿供 vmalert 加载？',
    okText: '确认发布',
    cancelText: '取消',
    onOk: () => canOperate.value && perform('publish', publishManagedAlertRules, () => {
      message.success('规则已发布，等待评估器加载')
      load()
    }),
  })
}

onMounted(() => load())
</script>

<style scoped>
.alert-rules-page {
  padding: 16px;
}
.page-title {
  margin: 0 0 16px;
  font-size: 20px;
}
.alert-rules-page > .ant-alert {
  margin-bottom: 12px;
}
.rule-layout {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}
.group-pane {
  flex: 0 0 240px;
  width: 240px;
  background: #fff;
  border: 1px solid #f0f0f0;
  border-radius: 8px;
  overflow: hidden;
}
.pane-title {
  padding: 10px 16px;
  font-weight: 600;
  border-bottom: 1px solid #f0f0f0;
}
.group-search {
  padding: 8px 8px 0;
}
.group-menu {
  border-inline-end: none;
  max-height: calc(100vh - 340px);
  overflow: auto;
}
.group-empty {
  padding: 12px 16px;
  color: #8c8c8c;
  font-size: 12px;
  line-height: 18px;
}
.group-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.group-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.group-actions {
  padding: 8px;
}
.rule-pane {
  flex: 1;
  min-width: 0;
}
.toolbar {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.toolbar .ant-btn {
  display: inline-flex;
  align-items: center;
}
.rule-filters {
  align-items: center;
}
.rule-search {
  width: 230px;
  max-width: 100%;
}

@media (max-width: 720px) {
  .rule-layout {
    flex-direction: column;
  }
  .group-pane,
  .rule-pane {
    flex: auto;
    width: 100%;
  }
}
</style>
