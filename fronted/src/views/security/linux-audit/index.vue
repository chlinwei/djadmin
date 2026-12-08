<template>
  <a-alert v-if="!canView" type="warning" show-icon message="没有 Linux 审计查看权限" />
  <a-card v-else title="Linux 审计规则" size="small">
    <div class="audit-rule-toolbar">
      <a-button v-if="canCreate" size="large" @click="openCreate()">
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
            <a-menu-item v-for="item in ruleRows" :key="item.id" :title="auditRuleLabel(item)">
              {{ item.name }} <a-tag v-if="item.archived">已删除</a-tag>
            </a-menu-item>
          </a-menu>
          <a-empty v-if="!ruleRows.length && !rules.state.loading" description="暂无审计规则" />
          <a-pagination v-if="rules.state.result?.count > pageSize" simple size="small" :current="page"
            :page-size="pageSize" :total="rules.state.result.count" @change="changePage" />
        </aside>
        <section class="audit-host-pane" aria-label="所选规则">
          <template v-if="record">
            <header class="audit-rule-overview">
              <div class="audit-section-heading">
                <h3>{{ record.name }}</h3>
                <a-tag v-if="record.archived">已删除（保留历史）</a-tag>
                <a-space class="audit-rule-actions" wrap size="small">
                  <RouterLink v-if="canEvents && record.key && record.assigned_hosts.length"
                    :to="{ name: ruleAuditEventsRoute, params: { ruleId: record.id } }">全部主机日志</RouterLink>
                  <ViewRecordButton @click="openRule(record)" />
                  <a-button v-if="canUpdateArchive && !record.archived" size="small"
                    @click="openArchiveSettings(record)">归档设置</a-button>
                  <a-button v-if="canArchive && !record.archived && record.assigned_hosts.length" size="small"
                    :disabled="archiveSync.loading" @click="syncArchive(record)">同步归档配置</a-button>
                  <a-tooltip v-if="canDelete" title="删除" placement="top">
                    <a-button class="delBtn" size="small" danger type="primary" aria-label="删除"
                      :loading="deletingId === record.id" @click="deleteRule(record)">
                      <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                    </a-button>
                  </a-tooltip>
                </a-space>
              </div>
              <dl class="audit-rule-summary">
                <div><dt>类型</dt><dd>{{ ruleTypes[record.rule_type] }}</dd></div>
                <div><dt>目标</dt><dd>{{ auditRuleTarget(record) }}</dd></div>
                <div v-if="record.permissions || record.rule_config?.permissions"><dt>权限</dt><dd>{{ record.permissions || record.rule_config.permissions }}</dd></div>
                <div v-if="record.rule_config?.changes"><dt>变更</dt><dd>{{ ownershipChanges[record.rule_config.changes] }}</dd></div>
                <div><dt>版本</dt><dd>{{ record.version }}</dd></div>
                <div><dt>审计键</dt><dd><code>{{ record.key }}</code></dd></div>
                <div><dt>归档档位</dt><dd>{{ record.archive_tier || '未配置' }}</dd></div>
              </dl>
            </header>
            <template v-if="canInspect">
              <div class="audit-section-heading audit-binding-heading">
                <h4>绑定主机（{{ record.assigned_hosts.length }}）</h4>
                <a-space v-if="canDeploy && !record.archived" class="audit-rule-actions" wrap>
                  <a-button v-if="record.assigned_hosts.length" :disabled="!selectedBindingHosts.length || batchUnbind.loading"
                    :loading="batchUnbind.loading && batchUnbind.ruleId === record.id"
                    @click="changeBinding(record, selectedBindingHosts, true, true)">批量解除绑定</a-button>
                  <a-button @click="openHostTool('deploy', record)">创建绑定</a-button>
                </a-space>
              </div>
              <a-table :key="record.id" :columns="hostColumns" :data-source="record.assigned_hosts" row-key="id" size="small"
                :row-selection="hostRowSelection" :scroll="{ x: hostRowSelection ? 864 : 816 }"
                :pagination="bindingPagination" :locale="{ emptyText: '此规则尚未绑定主机' }">
                <template #bodyCell="{ column, record: host }">
                  <a-tag v-if="column.key === 'archive_sync_status'" :color="archiveSyncColors[host.archive_sync_status]">
                    {{ archiveSyncLabels[host.archive_sync_status] ?? '未同步' }}
                  </a-tag>
                  <a-space v-if="column.key === 'action'">
                    <a-tooltip v-if="canEvents && record.key" title="查看日志" placement="top">
                      <a-button size="small" @click="openHostEvents(record.id, host.id)">查看日志</a-button>
                    </a-tooltip>
                    <a-tooltip v-if="canDeploy && !record.archived" title="运行" placement="top">
                      <a-button size="small" :disabled="Boolean(bindingActions.get(bindingKey(record, host)))"
                        :loading="bindingActions.get(bindingKey(record, host)) === '重新下发'"
                        @click="changeBinding(record, [host], false)">重新下发</a-button>
                    </a-tooltip>
                    <a-tooltip v-if="canDeploy && !record.archived" title="取消" placement="top">
                      <a-button size="small" :disabled="Boolean(bindingActions.get(bindingKey(record, host)))"
                        :loading="bindingActions.get(bindingKey(record, host)) === '解除绑定'"
                        @click="changeBinding(record, [host], true)">
                        {{ bindingActions.get(bindingKey(record, host)) === '解除绑定' ? '解除绑定中' : '解除绑定' }}
                      </a-button>
                    </a-tooltip>
                  </a-space>
                </template>
              </a-table>
              <div v-if="canDeploy && batchUnbind.ruleId === record.id && !batchUnbind.loading" class="audit-toolbar">
                <a-alert show-icon :type="batchUnbind.failures.length ? (batchUnbind.succeeded ? 'warning' : 'error') : 'success'"
                  :message="`批量解除绑定：成功 ${batchUnbind.succeeded} 台，失败 ${batchUnbind.failures.length} 台`" />
                <ul v-if="batchUnbind.failures.length" class="audit-task-error">
                  <li v-for="failure in batchUnbind.failures" :key="failure.id">{{ failure.target }}：{{ failure.error }}</li>
                </ul>
              </div>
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
          <a-form-item label="规则类型" required :extra="creating ? '规则创建后，审计条件不可修改。' : undefined">
            <a-select v-model:value="form.type" :options="ruleTypeOptions" :disabled="!formEditable || saving"
              aria-label="规则类型" :getPopupContainer="getPopupContainer" @change="resetRuleFields" />
          </a-form-item>
          <a-form-item v-if="form.type === 'permission'" label="权限审计预设" required>
            <a-select v-model:value="form.preset" :options="permissionOptions" :disabled="!formEditable || saving"
              aria-label="权限审计预设" :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-form-item v-if="form.type === 'command'" label="命令审计预设" required>
            <a-select v-model:value="form.commandPreset" :options="commandOptions" :disabled="!formEditable || saving"
              aria-label="命令审计预设" :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <template v-if="form.type === 'syscall'">
            <a-form-item label="目标架构" required>
              <a-select v-model:value="form.architecture" :options="syscallArchitectureOptions" :disabled="!formEditable || saving"
                aria-label="目标架构" :getPopupContainer="getPopupContainer" />
            </a-form-item>
            <a-form-item label="系统调用" required extra="填写 1–8 个名称，用空格或逗号分隔；下发时在目标主机验证。">
              <a-input v-model:value="form.syscalls" :maxlength="520" :disabled="!formEditable || saving" aria-label="系统调用" placeholder="mount, umount2" />
            </a-form-item>
            <a-form-item label="登录 UID" extra="留空不限；4294967295 表示未设置登录身份。">
              <a-input v-model:value="form.syscallAuid" :maxlength="10" :disabled="!formEditable || saving" aria-label="登录 UID" />
            </a-form-item>
            <a-form-item label="可执行文件">
              <a-input v-model:value="form.syscallExe" :maxlength="512" :disabled="!formEditable || saving"
                aria-label="可执行文件" placeholder="留空不限，填写时用绝对路径" />
            </a-form-item>
            <a-form-item label="调用结果">
              <a-select v-model:value="form.syscallSuccess" :options="syscallSuccessOptions" :disabled="!formEditable || saving"
                aria-label="调用结果" placeholder="不限" allow-clear :getPopupContainer="getPopupContainer" />
            </a-form-item>
            <a-form-item label="内核返回码" extra="例如 -13 表示 EACCES。所有已填写的条件必须同时匹配。">
              <a-input v-model:value="form.syscallExit" :maxlength="11" :disabled="!formEditable || saving" aria-label="内核返回码" />
            </a-form-item>
            <a-alert type="info" show-icon class="audit-toolbar" message="高频 syscall 建议添加过滤条件。平台不返回系统调用参数或命令参数。" />
          </template>
          <a-form-item v-if="form.type === 'permission' && form.preset === 'account_config'" label="审计目标" required>
            <a-select v-model:value="form.targets" :options="accountOptions" mode="multiple" :disabled="!formEditable || saving"
              aria-label="审计目标" :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-form-item v-if="ownershipRule" label="目标类型" required>
            <a-select v-model:value="form.ownershipTarget" :options="ownershipTargets" :disabled="!formEditable || saving"
              aria-label="目标类型" :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-form-item v-if="hasWatchPath || ownershipRule" :label="pathLabel" required>
            <a-input v-model:value="form.path" :disabled="!formEditable || saving" :aria-label="pathLabel"
              :placeholder="ownershipFile ? '/tmp/a.txt' : form.type === 'file' ? '/etc/ssh/sshd_config' : '/srv/app'" />
          </a-form-item>
          <a-alert v-if="ownershipRule" type="info" show-icon class="audit-toolbar"
            :message="ownershipFile ? '单文件只审计该文件的所选权限变更' : '目录树审计该目录下的所选权限变更'"
            :description="ownershipFile
              ? '目标主机上的文件必须已存在。支持 /tmp 下的普通文件，规则只在运行态生效。'
              : '目标目录及各级父目录须归 root 所有，且组和其他用户不可写。/tmp 及其子目录不能用作目录树目标。'" />
          <a-form-item v-if="hasWatchPath" :label="accessLabel" required>
            <a-select v-model:value="form.permissions" :options="accessOptions" :disabled="!formEditable || saving" :aria-label="accessLabel"
              :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-alert v-if="hasWatchPath && ['r', 'x'].includes(form.permissions)" type="info" show-icon class="audit-toolbar"
            :message="form.permissions === 'r' ? '读取请求不证明文件内容已读取；繁忙目录可能产生大量日志。' : '执行审计只记录原生 64 位执行事件的路径、身份和结果，不提供命令参数。'" />
          <a-form-item v-if="ownershipRule" label="审计变更" required>
            <a-select v-model:value="form.changes" :options="ownershipOptions" :disabled="!formEditable || saving"
              aria-label="审计变更" :getPopupContainer="getPopupContainer" />
          </a-form-item>
          <a-alert v-if="form.type === 'command'" type="info" show-icon class="audit-toolbar"
            message="平台只展示和归档结构化事件，不提供命令参数或原文。无登录身份并不等于已确认服务身份。" />
          <a-alert v-if="form.type !== 'file'" type="info" show-icon class="audit-toolbar"
            message="此类型仅在运行态生效，主机重启或审计规则重载后需重新下发。" />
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
              message="此规则已删除，仅供查看；原审计键仍可用于查询历史日志。" />
            <template v-if="canInspect">
              <h4>执行记录</h4>
              <a-table :columns="taskColumns" :scroll="{ x: 1010 }" :data-source="taskRows"
                :pagination="false" :locale="tableLocale" row-key="rowKey" size="small">
                <template #bodyCell="{ column, record }">
                  <span v-if="column.key === 'task_error'" class="audit-task-error">{{ record.error || '—' }}</span>
                </template>
              </a-table>
            </template>
          </template>
          <a-space class="audit-footer">
            <a-button :disabled="saving" @click="closeRule">{{ formEditable ? '取消' : '关闭' }}</a-button>
            <a-button v-if="!creating && canCreate" @click="openCreate(detail.state.result)">复制为新规则</a-button>
            <a-button v-if="formEditable" type="primary" html-type="submit" :loading="saving">保存</a-button>
          </a-space>
        </a-form>
      </template>
    </a-spin>
  </a-modal>

  <a-modal v-if="archiveSettings.rule" :open="true" :title="`归档设置 · ${archiveSettings.rule.name}`"
    :footer="null" :closable="!archiveSettings.saving" :mask-closable="false" :keyboard="!archiveSettings.saving"
    centered @cancel="closeArchiveSettings">
    <a-form layout="vertical" @submit.prevent="saveArchiveSettings">
      <a-alert v-if="archiveSettings.error" type="error" show-icon :message="archiveSettings.error" class="audit-toolbar" />
      <a-form-item label="归档保留档位" extra="清空档位将停用后续归档，不删除已归档的日志。">
        <a-select v-model:value="archiveSettings.tier" aria-label="归档保留档位" allow-clear
          :options="tierOptions" :loading="tiers.state.loading" :disabled="!canUpdateArchive || archiveSettings.saving"
          :virtual="false" placeholder="不归档" :getPopupContainer="getPopupContainer">
          <template #option="{ label }"><span class="audit-tier-option">{{ label }}</span></template>
        </a-select>
        <a-alert v-if="tiers.state.error" type="error" show-icon message="加载归档档位失败" :description="tiers.state.error" />
      </a-form-item>
      <a-space class="audit-footer">
        <a-button :disabled="archiveSettings.saving" @click="closeArchiveSettings">取消</a-button>
        <a-button type="primary" html-type="submit" :loading="archiveSettings.saving"
          :disabled="!canUpdateArchive || (archiveSettings.tier || '') === (archiveSettings.rule.archive_tier || '')">保存</a-button>
      </a-space>
    </a-form>
  </a-modal>

  <a-modal :open="archiveSync.open" :title="`同步归档配置 · ${archiveSync.name}`" :footer="null" centered
    @cancel="archiveSync.open = false">
    <a-spin :spinning="archiveSync.loading">
      <a-alert v-if="archiveSync.error" type="error" show-icon :message="archiveSync.error" />
      <p v-else-if="archiveSync.loading">正在同步各主机的归档配置…</p>
      <a-empty v-else-if="!archiveSync.results.length" description="此规则当前没有绑定主机" />
      <ul v-else>
        <li v-for="host in archiveSync.results" :key="host.host_id">
          <strong>{{ host.name || `#${host.host_id}` }}</strong>：
          {{ archiveSyncLabels[host.status] }} · {{ host.detail }}
        </li>
      </ul>
      <FilebeatMainConfigLink v-if="archiveSync.results.some(({ status }) => status === 'failed')" />
    </a-spin>
  </a-modal>

  <HostAuditDialog v-if="hostTool" :key="hostTool.mode" :mode="hostTool.mode" :rule="hostTool.rule"
    @deployment-finished="loadRules" @close="hostTool = null" />
</template>

<script setup>
import { computed, h, onMounted, reactive, ref, watch } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import store from '@/store'
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { checkPermission } from '@/directives/permission/permission'
import FilebeatMainConfigLink from '@/components/FilebeatMainConfigLink.vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { formatTimeWithTimezone } from '@/util/timezone'
import { applyAuditRule, batchDeleteAuditRules, createAuditRule, getAuditRule, listAuditArchiveTiers, listAuditRules, revokeAuditRule, syncAuditArchive, updateAuditArchiveTier } from '@/api/linuxAudit'
import HostAuditDialog from './HostAuditDialog.vue'
import { canViewHostAuditEvents, ruleAuditEventsRoute } from './eventRoute'
import { accessOptions, accountTargets, auditError, auditOptions, auditRuleForm, auditRuleLabel, auditRulePayload,
  auditRuleTarget, commandPresets, ownershipChanges, permissionPresets, ruleTypes, syscallArchitectures, useAuditRead } from './auditState'

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const router = useRouter()
const canView = computed(() => checkPermission('security:linux-audit:view'))
const canAction = (action) => computed(() => canView.value && checkPermission(`security:linux-audit:${action}`))
const canCreate = canAction('create')
const canInspect = computed(() => canView.value && checkPermission('assets:hosts:view'))
const canDeploy = computed(() => canInspect.value && checkPermission('security:linux-audit:deploy'))
const canEvents = computed(canViewHostAuditEvents)
const canArchive = computed(() => canInspect.value && checkPermission('security:linux-audit:archive'))
const canUpdateArchive = computed(() => canArchive.value && checkPermission('security:linux-audit:update'))
const canDelete = computed(() => canArchive.value && checkPermission('security:linux-audit:delete'))

const hostColumns = computed(() => [
  { title: '主机名称', dataIndex: 'name', customRender: ({ record }) => record.name || `#${record.id}` },
  { title: 'IP 地址', dataIndex: 'ip', customRender: ({ text }) => text || '—' },
  { title: '归档同步状态', key: 'archive_sync_status', width: 144 },
  ...(canEvents.value && record.value?.key || canDeploy.value && !record.value?.archived
    ? [{ title: '操作', key: 'action', fixed: 'right', width: 292 }] : []),
])
const formatTaskTime = ({ text }) => text ? formatTimeWithTimezone(text, store.state.user?.timezone || 'Asia/Shanghai') : '-'
const taskStatusLabels = { running: '运行中', applied: '已应用', applied_runtime: '已应用（仅运行态）', revoked: '已撤销', failed: '失败', unknown: '未知' }
const archiveSyncLabels = { configured: '已配置', disabled: '未启用', inactive: '未生效', offline: 'Agent 离线', busy: '待重试', failed: '未确认' }
const archiveSyncColors = { configured: 'green', inactive: 'orange', busy: 'orange', failed: 'red' }
const taskColumns = [
  { title: '主机', dataIndex: 'host_name', width: 100, ellipsis: true, customRender: ({ record }) => record.host_name || `#${record.host_id}` },
  { title: '审计键', dataIndex: 'key', width: 105, ellipsis: true },
  { title: '动作', dataIndex: 'action', width: 68, customRender: ({ text }) => ({ apply: '应用', revoke: '撤销' })[text] || text },
  { title: '状态', dataIndex: 'status', width: 150, customRender: ({ text }) => taskStatusLabels[text] || text },
  { title: '错误', key: 'task_error', dataIndex: 'error', width: 250 },
  { title: '开始时间', dataIndex: 'started_at', width: 166, customRender: formatTaskTime },
  { title: '结束时间', dataIndex: 'finished_at', width: 166, customRender: formatTaskTime },
]

const rules = useAuditRead()
const detail = useAuditRead()
const tiers = useAuditRead()
const taskRows = computed(() => (detail.state.result?.tasks ?? []).map((task, rowKey) => ({ ...task, rowKey })))
const page = ref(1)
const pageSize = ref(10)
const selectedId = ref(null)
const ruleRows = computed(() => rules.state.result?.results ?? [])
const record = computed(() => ruleRows.value.find(row => row.id === selectedId.value) ?? ruleRows.value[0])
const bindingPagination = createPagination(0, 10, { current: undefined })
watch(() => record.value?.id, id => { if (id != null) selectedId.value = id })
const deletingId = ref(null)
const ruleOpen = ref(false)
const creating = ref(false)
const form = reactive(auditRuleForm())
const ruleTypeOptions = auditOptions(ruleTypes)
const permissionOptions = auditOptions(permissionPresets)
const commandOptions = auditOptions(commandPresets)
const syscallArchitectureOptions = auditOptions(syscallArchitectures)
const syscallSuccessOptions = auditOptions({ yes: '成功', no: '失败' })
const ownershipOptions = auditOptions(ownershipChanges)
const ownershipTargets = auditOptions({ file: '单文件', directory: '目录树' })
const accountOptions = accountTargets.map(target => ({ value: target, label: target }))
const hasWatchPath = computed(() => ['file', 'directory'].includes(form.type))
const ownershipRule = computed(() => form.type === 'permission' && form.preset === 'file_ownership')
const ownershipFile = computed(() => ownershipRule.value && form.ownershipTarget === 'file')
const pathLabel = computed(() => form.type === 'file' || ownershipFile.value ? '文件路径' : '目录路径')
const accessLabel = computed(() => form.type === 'file' ? '文件审计权限' : '目录审计权限')
const saving = ref(false)
const saveError = ref('')
const hostTool = ref(null)
const bindingActions = reactive(new Map())
const bindingKey = (rule, host) => `${rule.id}:${host.id}`
const bindingTarget = (host) => host.ip ? `${host.name || `#${host.id}`}（${host.ip}）` : host.name || `#${host.id}`
const selectedBindingIds = ref([])
const batchUnbind = reactive({ ruleId: null, loading: false, succeeded: 0, failures: [] })
watch(selectedId, () => { selectedBindingIds.value = [] }, { flush: 'sync' })
const selectedBindingHosts = computed(() => (record.value?.assigned_hosts ?? []).filter(host =>
  selectedBindingIds.value.includes(host.id) && !bindingActions.has(bindingKey(record.value, host))))
const hostRowSelection = computed(() => {
  const rule = record.value
  if (!canDeploy.value || !rule?.assigned_hosts.length || rule.archived) return undefined
  return {
    selectedRowKeys: rule.assigned_hosts.filter(host => selectedBindingIds.value.includes(host.id)).map(host => host.id),
    getCheckboxProps: (host) => ({ disabled: batchUnbind.loading || bindingActions.has(bindingKey(rule, host)) }),
    onChange: (ids) => { selectedBindingIds.value = ids },
  }
})
const archiveSync = reactive({ open: false, name: '', loading: false, error: '', results: [] })
const archiveSettings = reactive({ rule: null, tier: undefined, saving: false, error: '' })
const formEditable = computed(() => creating.value && canCreate.value)
const ruleTitle = computed(() => creating.value ? '新增审计规则' : '查看审计规则')
const tierOptions = computed(() => {
  const options = tiers.state.result ?? []
  const code = (archiveSettings.rule ?? detail.state.result)?.archive_tier
  return code && !options.some(option => option.value === code)
    ? [...options, { value: code, label: code, disabled: true }]
    : options
})

watch(() => (ruleOpen.value && formEditable.value && canArchive.value) ||
  (Boolean(archiveSettings.rule) && canUpdateArchive.value), (enabled) => {
  tiers.reset()
  if (!enabled) return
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

function openCreate(source) {
  if (!canCreate.value) return
  detail.reset()
  Object.assign(form, auditRuleForm(source), { name: '', archiveTier: undefined })
  creating.value = true
  saveError.value = ''
  ruleOpen.value = true
}

function resetRuleFields() {
  const { type, name, archiveTier } = form
  Object.assign(form, auditRuleForm(), { type, name, archiveTier })
  saveError.value = ''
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
  if (record) Object.assign(form, auditRuleForm(record))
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
    if (canArchive.value && form.archiveTier) payload.archive_tier = form.archiveTier
    await createAuditRule(payload)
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

function openArchiveSettings(record) {
  if (!canUpdateArchive.value || record.archived) return
  Object.assign(archiveSettings, { rule: record, tier: record.archive_tier || undefined, error: '' })
}

function closeArchiveSettings() {
  if (!archiveSettings.saving) archiveSettings.rule = null
}

async function saveArchiveSettings() {
  const { rule, tier } = archiveSettings
  const value = tier || ''
  if (!canUpdateArchive.value || !rule || archiveSettings.saving || value === (rule.archive_tier || '')) return
  archiveSettings.saving = true
  archiveSettings.error = ''
  try {
    await updateAuditArchiveTier(rule.id, value)
    message.success('归档设置已保存')
    archiveSettings.rule = null
    await loadRules()
  } catch (error) {
    archiveSettings.error = auditError(error, '保存归档设置失败')
  } finally {
    archiveSettings.saving = false
  }
}

function deleteRule(record) {
  if (!canDelete.value || deletingId.value != null) return
  return openDeleteConfirm({
    title: '永久删除审计规则',
    okText: '确认永久删除',
    summary: '删除前须在目标主机完成撤销。删除将清理该规则的全部版本、审计键、执行记录和归档日志，不可恢复；不会清理主机上的原始 auditd 日志。',
    items: [`#${record.id} ${auditRuleLabel(record)}`],
    onConfirm: async () => {
      if (!canDelete.value || deletingId.value != null) return
      deletingId.value = record.id
      try {
        const result = await batchDeleteAuditRules([record.id])
        if (result?.count !== 1 || !Array.isArray(result.results) || !result.results.some(item => item?.id === record.id && item.ok === true)) {
          throw new Error('未确认删除结果，请刷新列表后重试')
        }
        message.success('规则已永久删除')
      } catch (error) {
        if (!error?.isAxiosError) message.error(auditError(error, '永久删除失败'))
        throw error
      } finally {
        deletingId.value = null
        const requestedPage = page.value
        await loadRules()
        if (page.value === requestedPage && rules.state.result) {
          const lastPage = Math.max(1, Math.ceil(rules.state.result.count / pageSize.value))
          if (requestedPage > lastPage) await changePage(lastPage)
        }
      }
    },
  })
}

function openHostTool(mode, record) {
  if (mode === 'inspect' && canInspect.value ||
      mode === 'deploy' && canDeploy.value && record && !record.archived) {
    hostTool.value = { mode, rule: record }
  }
}

function openHostEvents(ruleId, hostId) {
  if (!canEvents.value) return
  return router.push({ name: ruleAuditEventsRoute, params: { ruleId }, query: { host_id: String(hostId) } })
}

async function syncArchive(rule) {
  if (!canArchive.value || rule.archived || archiveSync.loading) return
  Object.assign(archiveSync, { open: true, name: rule.name, loading: true, error: '', results: [] })
  try {
    const data = await syncAuditArchive(rule.id)
    if (!Array.isArray(data?.results) || data.results.some(host => !host ||
      !Object.hasOwn(archiveSyncLabels, host.status) || typeof host.detail !== 'string')) {
      throw new Error('归档同步结果无效')
    }
    archiveSync.results = data.results
    await loadRules()
  } catch (error) {
    archiveSync.error = auditError(error, '同步归档配置失败')
  } finally {
    archiveSync.loading = false
  }
}

function changeBinding(rule, hosts, revoke, batch = false) {
  const keys = hosts.map(host => bindingKey(rule, host))
  const canStart = () => canDeploy.value && !rule.archived && hosts.length > 0 &&
    !(batch && batchUnbind.loading) && !keys.some(key => bindingActions.has(key))
  if (!canStart()) return
  const action = revoke ? '解除绑定' : '重新下发'
  const title = batch ? `批量${action}` : action
  const warning = '解除绑定会清理该规则在所选主机的本地归档副本，尚未入库的归档日志可能丢失。'
  const confirm = Modal.confirm({
    centered: true, title: `确认${title}`,
    content: batch ? h('div', [
      h('p', `规则：${auditRuleLabel(rule)}；主机（${hosts.length} 台）：`),
      h('ul', hosts.map(host => h('li', { key: host.id }, bindingTarget(host)))),
      h('p', warning),
    ]) : `规则：${auditRuleLabel(rule)}；主机：${bindingTarget(hosts[0])}${revoke ? `。${warning}` : ''}`,
    async onOk() {
      if (!canStart()) return
      keys.forEach(key => bindingActions.set(key, action))
      if (batch) Object.assign(batchUnbind, { ruleId: rule.id, loading: true, succeeded: 0, failures: [] })
      confirm.update({ title: `${title}中`, cancelButtonProps: { disabled: true }, keyboard: false })
      try {
        const run = revoke ? revokeAuditRule : applyAuditRule
        const failures = []
        // Reuse the per-host verified revoke, continuing only after each host's result.
        for (const host of hosts) {
          const target = bindingTarget(host)
          try {
            if (!canDeploy.value) throw new Error('没有操作权限')
            const result = await run(rule.id, host.id, rule.version, rule.rule_type)
            if (!(revoke ? ['revoked'] : ['applied', 'applied_runtime']).includes(result?.status)) throw new Error('未确认主机状态，请核对执行记录')
            if (!batch) message.success(`${target}：${action}成功${result.status === 'applied_runtime' ? '（仅运行态）' : ''}`)
          } catch (error) {
            const detail = auditError(error, '请检查执行记录')
            if (batch) failures.push({ id: host.id, target, error: detail })
            else message.error(`${target}：${action}未完成。${detail}`)
          }
        }
        if (batch) {
          Object.assign(batchUnbind, { succeeded: hosts.length - failures.length, failures })
          if (selectedId.value === rule.id) selectedBindingIds.value = failures.map(({ id }) => id)
        }
      } finally {
        try {
          await loadRules()
        } finally {
          keys.forEach(key => bindingActions.delete(key))
          if (batch) batchUnbind.loading = false
        }
      }
    },
  })
}

onMounted(loadRules)
</script>

<style scoped>
.audit-task-error {
  overflow-wrap: anywhere;
}

.audit-tier-option {
  white-space: normal;
  overflow-wrap: anywhere;
}

.audit-layout {
  display: grid;
  grid-template-columns: 220px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}
.audit-rule-pane, .audit-host-pane {
  min-width: 0;
  border: 1px solid #f0f0f0;
  border-radius: 8px;
  padding: 16px;
}
.audit-rule-pane h3 { margin: 0 0 8px; }
.audit-rule-overview {
  background: #fafafa;
  border-radius: 6px;
  padding: 10px 12px;
}
.audit-section-heading {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.audit-section-heading h3,
.audit-section-heading h4 { margin: 0; overflow-wrap: anywhere; }
.audit-rule-actions { margin-inline-start: auto; }
.audit-rule-summary {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  margin: 8px 0 0;
  overflow-wrap: anywhere;
}
.audit-rule-summary > div {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.audit-rule-summary dt { color: #595959; white-space: nowrap; }
.audit-rule-summary dd { min-width: 0; margin: 0; }
.audit-binding-heading { margin: 12px 0 8px; }
.audit-rule-pane :deep(.ant-menu) { border-inline-end: none; }
.audit-rule-pane :deep(.ant-pagination) { margin-top: 12px; }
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
