<template>
  <div class="log-collectors-page">
    <div class="page-head">
      <div>
        <h3>日志采集</h3>
        <p class="page-head__hint">
          纳管主机上的 Filebeat：安装/卸载、启停，并展示「配置状态」（主机上的配置是否为当前期望的那份）。
          采集配置的内容来自逻辑服务的日志设置与日志定义，Filebeat 安装包在「智能监控 → 软件仓库」维护。
          本页下发 Filebeat 主配置；服务采集片段在「日志中心」下发。
        </p>
      </div>
    </div>

    <HostTargetPanel
      v-model:keyword="table.keyword.value"
      v-model:group-keyword="table.groupKeyword.value"
      v-model:group-expanded-keys="table.groupExpandedKeys.value"
      :rows="table.hosts.value"
      :columns="COLUMNS"
      :loading="table.loading.value"
      :scroll-x="scrollX"
      :pagination="table.pagination"
      :row-selection="table.rowSelection.value"
      :selected-count="table.selectedHostIds.value.length"
      :group-tree-data="table.groupTreeData.value"
      :selected-group-keys="table.selectedGroupKeys.value"
      @reload="table.reload()"
      @group-select="table.handleGroupSelect"
      @table-change="table.handleTableChange"
    >
      <template #filters>
        <a-radio-group v-model:value="managedFilter" size="small" @change="table.reload()">
          <a-radio-button value="">全部 Filebeat</a-radio-button>
          <a-radio-button value="true">已安装</a-radio-button>
          <a-radio-button value="false">未安装</a-radio-button>
        </a-radio-group>
        <a-select
          v-model:value="configStateFilter"
          size="small"
          style="width: 150px"
          placeholder="全部配置状态"
          allow-clear
          :options="configStateFilterOptions"
          :getPopupContainer="getPopupContainer"
          @change="table.reload()"
        />
        <a-tooltip v-if="configStateError" :title="configStateError" placement="top">
          <a-typography-text type="warning">
            <FontAwesomeIcon :icon="['fas', 'triangle-exclamation']" />
            &nbsp;配置状态无法计算
          </a-typography-text>
        </a-tooltip>
      </template>

      <template #batch-actions>
        <a-tooltip title="下发选中主机的 Filebeat 主配置" placement="top">
          <a-button v-if="canExecute" size="small" :disabled="!selectedManagedIds.length"
            :loading="batchLoading === 'batch-apply_main'" @click="openBatchMainConfirm">
            批量下发主配置
          </a-button>
        </a-tooltip>
        <a-tooltip title="为选中的未纳管主机批量安装 Filebeat" placement="top">
          <a-button
            type="primary"
            size="small"
            :disabled="!selectedUnmanaged.length"
            :loading="batchLoading === 'create'"
            @click="handleBatchCreate"
            v-if="canCreate"
          >
            <FontAwesomeIcon :icon="['fas', 'plus-circle']" />
            &nbsp;装（{{ selectedUnmanaged.length }}）
          </a-button>
        </a-tooltip>
        <a-tooltip title="运行" placement="top">
          <a-button
            type="primary"
            ghost
            size="small"
            :disabled="!selectedManagedIds.length"
            :loading="batchLoading === 'start'"
            @click="handleBatch('start')"
            v-if="canExecute"
          >
            <FontAwesomeIcon :icon="['fas', 'play']" />
            &nbsp;启动
          </a-button>
        </a-tooltip>
        <a-tooltip title="批量停止 Filebeat" placement="top">
          <a-button
            danger
            ghost
            size="small"
            :disabled="!selectedManagedIds.length"
            :loading="batchLoading === 'stop'"
            @click="handleBatch('stop')"
            v-if="canExecute"
          >
            <FontAwesomeIcon :icon="['fas', 'stop']" />
            &nbsp;停止
          </a-button>
        </a-tooltip>
        <a-tooltip :title="selectedManagedIds.length ? `为选中的 ${selectedManagedIds.length} 台重新安装 Filebeat` : '请先选择已纳管的主机'" placement="top">
          <a-button
            size="small"
            :disabled="!selectedManagedIds.length"
            :loading="batchLoading === 'batch-install'"
            @click="handleBatchInstall"
            v-if="canExecute"
          >
            <FontAwesomeIcon :icon="['fas', 'rotate-right']" />
            &nbsp;批量重新安装
          </a-button>
        </a-tooltip>
        <a-tooltip title="删除" placement="top">
          <a-button
            class="delBtn"
            danger
            type="primary"
            size="small"
            :disabled="!selectedManagedIds.length"
            :loading="batchLoading === 'delete'"
            @click="openBatchDeleteConfirm"
            v-if="canDelete"
          >
            <FontAwesomeIcon :icon="['fas', 'trash-can']" />
            &nbsp;删除
          </a-button>
        </a-tooltip>
      </template>

      <template #cell="{ column, record }">
        <template v-if="column.key === 'filebeat_status'">
          <a-tooltip v-if="filebeatStatusTooltip(record.filebeat)" :title="filebeatStatusTooltip(record.filebeat)" placement="top">
            <a-tag :color="filebeatStatusColor(record.filebeat)">
              {{ filebeatStatusText(record.filebeat) }}
            </a-tag>
          </a-tooltip>
          <a-tag v-else :color="filebeatStatusColor(record.filebeat)">
            {{ filebeatStatusText(record.filebeat) }}
          </a-tag>
        </template>
        <template v-else-if="column.key === 'filebeat_config_state'">
          <a-tooltip v-if="configStateTooltip(record.filebeat)" :title="configStateTooltip(record.filebeat)" placement="top">
            <a-tag :color="configStateColor(record.filebeat)">
              {{ configStateText(record.filebeat) }}
            </a-tag>
          </a-tooltip>
          <a-tag v-else :color="configStateColor(record.filebeat)">
            {{ configStateText(record.filebeat) }}
          </a-tag>
          <a-button v-if="canView && record.filebeat.managed && record.filebeat.id"
            type="link" size="small" @click="openBusinessDiff(record)">查看业务差异</a-button>
        </template>
        <template v-else-if="column.key === 'filebeat_main_config'">
          <template v-if="record.filebeat.managed && record.filebeat.agent_installed">
            <a-tag :color="mainStateColors[mainStateById[record.filebeat.id]]">
              {{ mainStateLabels[mainStateById[record.filebeat.id]] || '未检查' }}
            </a-tag>
            <a-button type="link" size="small" :disabled="mainStateById[record.filebeat.id] === 'checking'"
              @click="openMainDiff(record)">查看主配置差异</a-button>
          </template>
          <span v-else>-</span>
        </template>
        <template v-else-if="column.key === 'last_applied_time'">
          {{ record.filebeat.managed ? formatTimelineTime(record.filebeat.last_applied_time) : '-' }}
        </template>
        <template v-else-if="column.key === 'last_error'">
          <a-tooltip v-if="record.filebeat.last_error" :title="record.filebeat.last_error" placement="top">
            <a-typography-text type="danger" :content="record.filebeat.last_error" ellipsis />
          </a-tooltip>
          <span v-else>-</span>
        </template>
        <template v-else-if="column.key === 'action'">
          <a-space :size="6">
            <a-tooltip
              v-if="!record.filebeat.managed"
              :title="record.host_agent_online ? '纳管并安装 Filebeat' : 'dj-agent 离线，操作不可用'"
              placement="top"
            >
              <a-button
                type="primary"
                ghost
                size="small"
                :disabled="!record.host_agent_online"
                :loading="createLoading[record.host_id]"
                @click="handleCreateOne(record.filebeat)"
                v-if="canCreate"
              >
                <FontAwesomeIcon :icon="['fas', 'plus-circle']" />
                &nbsp;Filebeat
              </a-button>
            </a-tooltip>
            <a-dropdown v-else trigger="click" :getPopupContainer="getPopupContainer">
              <a-button type="primary" ghost size="small" title="Filebeat 操作">
                Filebeat&nbsp;<FontAwesomeIcon :icon="['fas', 'angle-down']" />
              </a-button>
              <template #overlay>
                <div class="row-action-menu">
                  <a-tooltip :title="record.host_agent_online ? '重新安装' : 'dj-agent 离线，操作不可用'" placement="left">
                    <a-button
                      block
                      type="primary"
                      ghost
                      size="small"
                      :disabled="!record.host_agent_online"
                      :loading="retryLoading[record.filebeat.id]"
                      @click="openRetryConfirm(record.filebeat)"
                      v-if="canExecute"
                    >
                      <FontAwesomeIcon :icon="['fas', 'rotate']" />
                      &nbsp;重新安装
                    </a-button>
                  </a-tooltip>
                  <a-tooltip title="查看日志" placement="left">
                    <a-button
                      block
                      type="primary"
                      ghost
                      size="small"
                      :disabled="retryLoading[record.filebeat.id]"
                      @click="openJobLog(record.filebeat)"
                    >
                      <FontAwesomeIcon :icon="['fas', 'file-lines']" />
                      &nbsp;查看日志
                    </a-button>
                  </a-tooltip>
                  <a-tooltip title="运行" placement="left">
                    <a-button
                      block
                      type="primary"
                      ghost
                      size="small"
                      :disabled="!record.host_agent_online || !record.filebeat.agent_installed"
                      :loading="startLoading[record.filebeat.id]"
                      @click="handleStartService(record.filebeat)"
                      v-if="canExecute"
                    >
                      <FontAwesomeIcon :icon="['fas', 'play']" />
                      &nbsp;运行
                    </a-button>
                  </a-tooltip>
                  <a-tooltip :title="record.filebeat.agent_installed ? '停止服务' : 'Filebeat 尚未安装，无法停止'" placement="left">
                    <a-button
                      block
                      danger
                      ghost
                      size="small"
                      :disabled="!record.host_agent_online || !record.filebeat.agent_installed"
                      :loading="stopLoading[record.filebeat.id]"
                      @click="handleStopService(record.filebeat)"
                      v-if="canExecute"
                    >
                      <FontAwesomeIcon :icon="['fas', 'stop']" />
                      &nbsp;停止
                    </a-button>
                  </a-tooltip>
                  <a-tooltip :title="record.host_agent_online ? '查看状态图' : 'dj-agent 离线，操作不可用'" placement="left">
                    <a-button
                      block
                      type="primary"
                      ghost
                      size="small"
                      :disabled="!record.host_agent_online"
                      :loading="statusLoading[record.filebeat.id]"
                      @click="handleCheckStatus(record.filebeat)"
                    >
                      <FontAwesomeIcon :icon="['fas', 'rotate']" />
                      &nbsp;查看状态图
                    </a-button>
                  </a-tooltip>
                  <a-tooltip :title="canCancelTarget(record.filebeat) ? '取消' : '当前任务已结束，无需取消'" placement="left">
                    <a-button
                      block
                      danger
                      ghost
                      size="small"
                      :disabled="!canCancelTarget(record.filebeat)"
                      :loading="cancelLoading[record.filebeat.id]"
                      @click="handleCancelTarget(record.filebeat)"
                      v-if="canExecute"
                    >
                      <FontAwesomeIcon :icon="['fas', 'ban']" />
                      &nbsp;取消
                    </a-button>
                  </a-tooltip>
                  <a-tooltip title="删除" placement="left">
                    <a-button
                      block
                      class="delBtn"
                      danger
                      type="primary"
                      size="small"
                      :disabled="record.filebeat.install_status === 'pending' || (!record.host_agent_online && record.filebeat.agent_installed)"
                      :loading="deleteLoading[record.filebeat.id]"
                      @click="openDeleteConfirmFor(record.filebeat)"
                      v-if="canDelete"
                    >
                      <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                      &nbsp;删除
                    </a-button>
                  </a-tooltip>
                </div>
              </template>
            </a-dropdown>
          </a-space>
        </template>
      </template>
    </HostTargetPanel>

    <LogConfigDiffDialog
      v-model:open="businessDiffOpen"
      :host-label="businessTarget?.label"
      :host-check-state="businessDiffState"
      :loading="businessDiffLoading"
      :error="businessDiffError"
      :diff="businessDiff"
      @reload="loadBusinessDiff"
    />

    <a-modal v-model:open="mainDiffOpen" :title="`Filebeat 主配置：${mainTarget?.label || ''}`"
      centered :footer="null" :closable="!mainApplying" :mask-closable="!mainApplying" :keyboard="!mainApplying">
      <a-spin :spinning="mainDiffLoading">
        <a-alert v-if="mainDiffError" type="error" show-icon message="主配置读取失败" :description="mainDiffError" />
        <template v-else-if="mainDiff">
          <a-alert :type="mainDiff.restart_required ? 'warning' : 'success'" show-icon
            :message="mainStateLabels[mainDiff.state]"
            :description="mainDiff.restart_required ? mainRestartWarning : '主配置一致，不需要重启 Filebeat。'" />
          <a-descriptions v-if="mainDiff.changes.length" :column="1" size="small">
            <a-descriptions-item v-for="change in mainDiff.changes" :key="change.field" :label="mainFieldLabels[change.field]">
              {{ change.field === 'output.elasticsearch.credentials' ? '凭据已变更（不显示内容）' : `${mainDiffValues[change.current]} → ${mainDiffValues[change.expected]}` }}
            </a-descriptions-item>
          </a-descriptions>
        </template>
        <a-space>
          <a-button size="small" :disabled="mainDiffLoading || mainApplying" @click="loadMainDiff">重新检查</a-button>
          <a-button v-if="canExecute && mainDiff?.restart_required" type="primary" size="small"
            :disabled="mainDiffLoading" :loading="mainApplying" @click="applyMainConfig">确认下发主配置</a-button>
        </a-space>
      </a-spin>
    </a-modal>

    <a-modal v-model:open="batchMainConfirmOpen" title="确认批量下发 Filebeat 主配置" centered
      ok-text="确认下发" :confirm-loading="batchLoading === 'batch-apply_main'" @ok="applyBatchMainConfig">
      <a-alert type="warning" show-icon :message="mainRestartWarning" />
      <p>本次将检查并按需更新以下 {{ batchMainTargets.length }} 台主机：</p>
      <ul><li v-for="target in batchMainTargets" :key="target.id">{{ target.label }}</li></ul>
    </a-modal>

    <a-modal
      v-model:open="batchJobVisible"
      :title="batchJobTitle"
      :footer="null"
      width="640px"
    >
      <div v-if="batchJob" class="batch-job">
        <a-progress :percent="batchJobPercent" :status="batchJob.is_running ? 'active' : (batchJob.failed_count ? 'exception' : 'success')" />
        <div class="batch-job__counts">
          <span>共 {{ batchJob.total_count }} 台</span>
          <span class="ok">成功 {{ batchJob.success_count }}</span>
          <span class="fail">失败 {{ batchJob.failed_count }}</span>
          <span>待处理 {{ batchJob.pending_count }}</span>
          <span v-if="batchJob.is_running">并发 {{ batchJob.concurrency }} 台</span>
        </div>
        <a-alert
          v-if="batchJob.is_running"
          type="info"
          show-icon
          :message="`作业在后台按并发上限推进，关掉这个窗口不会中断；失败的主机会在下面逐台列出。`"
        />
        <a-alert
          v-else
          :type="batchJob.failed_count ? 'warning' : 'success'"
          show-icon
          :message="batchJob.message || '作业已结束'"
        />
        <div v-if="batchJobFailedItems.length" class="batch-job__failures">
          <p class="batch-job__failures-title">失败主机（{{ batchJobFailedItems.length }}）</p>
          <ul>
            <li v-for="item in batchJobFailedItems" :key="item.id">
              <strong>{{ item.host_name || item.host_ip || `Host-${item.host_id}` }}</strong>
              <span class="reason">{{ item.message || '未返回原因' }}</span>
            </li>
          </ul>
        </div>
      </div>
    </a-modal>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { checkPermission } from '@/directives/permission/permission'
const canView = computed(() => checkPermission('monitor:view') && checkPermission('monitor:log_collect:view'))
// 纳管/删除会在主机上安装/卸载，不能用 ANY 数组代替这组交集权限。
const canExecute = computed(() => canView.value && checkPermission('monitor:log_collect:execute'))
const canCreate = computed(() => canExecute.value && checkPermission('monitor:log_collect:create'))
const canDelete = computed(() => canExecute.value && checkPermission('monitor:log_collect:delete'))
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'

import {
  batchCreateLogCollectionTargets,
  batchDeleteLogCollectionTargets,
  batchStartLogCollectionTargets,
  batchStopLogCollectionTargets,
  cancelLogCollectionTarget,
  applyFilebeatMainConfig,
  checkLogCollectionStatus,
  createLogBatchJob,
  getActiveLogBatchJob,
  getLogBatchJob,
  getFilebeatMainConfigDiff,
  getLogTargetConfigDiff,
  getMonitorInstallHistoryList,
  retryLogCollectionTarget,
  startLogCollectionService,
  stopLogCollectionService,
} from '@/api/monitor'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import { formatTimeWithTimezone } from '@/util/timezone'
import { useHostTargetTable } from '@/util/hostTargetTable'
import store from '@/store'
import HostTargetPanel from '../components/HostTargetPanel.vue'
import LogConfigDiffDialog from '../log-center/LogConfigDiffDialog.vue'
import { reportTargetBatch } from '../targetBatch'

// 「日志管理 → 日志采集」：Filebeat 纳管目标的独立页面。
//
// 从「智能监控 → 纳管目标」拆出来的原因：那是 exporter 与 Filebeat 混在一张表里用 segmented 切换，
// 而 Filebeat 的纳管/安装/启停与配置状态本就属于日志管理，与日志存储/处理规则/
// 保留档位同属一条链路；拆开后监控页只留 exporter。两者消费的是同一份主机视角数据
// （GET /monitor/targets/host-overview/），主机树/分页/行选择/状态刷新走 @/util/hostTargetTable 共享。
// 主配置在本页管理；业务采集片段由日志中心下发。

const router = useRouter()
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)

const COLUMNS = [
  { title: '主机名', dataIndex: 'host_name', key: 'host_name', width: 180, fixed: 'left' },
  { title: 'IP', dataIndex: 'host_ip', key: 'host_ip', width: 140 },
  { title: 'Filebeat 状态', key: 'filebeat_status', width: 150 },
  { title: '业务采集配置', key: 'filebeat_config_state', width: 240 },
  { title: 'Filebeat 主配置', key: 'filebeat_main_config', width: 240 },
  { title: 'Filebeat 下发', key: 'last_applied_time', width: 170 },
  { title: 'Filebeat 错误', key: 'last_error', width: 200 },
  { title: '操作', key: 'action', width: 250, fixed: 'right' },
]
const scrollX = computed(() => COLUMNS.reduce((total, column) => total + Number(column.width || 0), 0))

const managedFilter = ref('')
const configStateFilter = ref('')
const configStateError = ref('')
const configStateFilterOptions = [
  { value: 'synced', label: '已同步' },
  { value: 'drift', label: '下发记录不一致' },
  { value: 'never', label: '从未下发' },
  { value: 'unknown', label: '未知' },
]

const batchLoading = ref('')
const createLoading = reactive({})
const retryLoading = reactive({})
const startLoading = reactive({})
const stopLoading = reactive({})
const cancelLoading = reactive({})
const deleteLoading = reactive({})
const statusLoading = reactive({})
const realStatusMap = reactive({})
const mainStateById = reactive({})
const MAIN_CONFIG_CHECK_CONCURRENCY = 5
const batchMainConfigIdsByJob = new Map()

const table = useHostTargetTable({
  canSelect: () => canExecute.value,
  extraQuery: () => ({
    filebeat_managed: managedFilter.value || undefined,
    config_state: configStateFilter.value || undefined,
  }),
  // 列表加载后为当前页已纳管且 agent 在线的 Filebeat 查一次真实运行态（后端执行 systemctl status
  // 并回写 runtime_status）。不查的话界面会一直显示上次安装/下发时落库的旧状态。
  refreshRowStatuses: async (hosts) => {
    const ids = hosts
      .filter((item) => item.host_agent_online && item.filebeat && item.filebeat.managed)
      .map((item) => item.filebeat.id)
      .filter(Boolean)
    scheduleMainConfigChecks(hosts)
    scheduleBusinessChecks()
    await Promise.all(ids.map(async (id) => {
      try {
        const job = parseApiData(await checkLogCollectionStatus(id))
        if (job && job.exit_code !== undefined && job.exit_code !== null) {
          realStatusMap[id] = { exitCode: Number(job.exit_code), checkedAt: new Date().toISOString() }
        }
      } catch (error) {
        console.warn('[filebeat_status] 查询运行状态失败', id, error?.response?.data?.msg || error?.message)
      }
    }))
  },
  onLoaded: (data) => {
    configStateError.value = data.config_state_error || ''
  },
})

function parseApiData(resp) {
  return resp?.data?.data || {}
}

// ---- 选项与选中集合 ----

const selectedRows = computed(() => table.selectedRows.value)
const selectedManagedIds = computed(() =>
  selectedRows.value.filter((item) => item.filebeat?.managed).map((item) => item.filebeat.id).filter(Boolean),
)
const selectedUnmanaged = computed(() =>
  selectedRows.value.filter((item) => item.filebeat && !item.filebeat.managed),
)

const mainStateLabels = {
  checking: '检查中',
  offline: 'Agent 离线',
  uninitialized: '未初始化',
  drift: '待更新',
  synced: '已同步',
  failed: '读取失败',
}
const mainStateColors = {
  checking: 'processing',
  offline: 'default',
  uninitialized: 'default',
  drift: 'orange',
  synced: 'green',
  failed: 'red',
}
const mainFieldLabels = {
  configuration: '主配置',
  'path.data': '数据目录',
  'filebeat.inputs': '内联输入',
  'filebeat.config.inputs': '输入加载路径与热加载',
  'filebeat.config.modules': '模块加载路径与热加载',
  'output.elasticsearch.hosts': 'Elasticsearch 目标',
  'output.elasticsearch.credentials': 'Elasticsearch 凭据',
  'output.elasticsearch.ssl.verification_mode': 'TLS 校验',
}
const mainDiffValues = {
  missing: '缺失', different: '与期望不同', unreadable: '不可读', invalid: '无效',
  canonical: '标准配置', managed: '平台配置', malformed: '格式错误', noncanonical: '非标准配置',
}
const mainRestartWarning = '只有主配置有变化的主机会重启 Filebeat；该主机的业务和审计采集会短暂中断。'
const mainTarget = ref(null)
const mainDiffOpen = ref(false)
const mainDiff = ref(null)
const mainDiffLoading = ref(false)
const mainDiffError = ref('')
const mainApplying = ref(false)
const batchMainConfirmOpen = ref(false)
const batchMainTargets = ref([])

function mainConfigTarget(row) {
  return { id: row.filebeat.id, label: row.host_name || row.host_ip || `主机 ${row.host_id}` }
}

function openMainDiff(row) {
  if (mainApplying.value) return
  if (mainStateById[row.filebeat.id] === 'checking') return
  mainTarget.value = mainConfigTarget(row)
  mainDiffOpen.value = true
  loadMainDiff()
}

function validateMainConfigDiff(data) {
  if (!['uninitialized', 'drift', 'synced'].includes(data.state)
    || typeof data.restart_required !== 'boolean'
    || !Array.isArray(data.changes)) {
    throw new Error('主配置差异回执无效')
  }
  return data
}

async function inspectMainConfig(id) {
  mainStateById[id] = 'checking'
  try {
    const data = validateMainConfigDiff(parseApiData(await getFilebeatMainConfigDiff(id)))
    mainStateById[id] = data.state
    return data
  } catch (error) {
    mainStateById[id] = 'failed'
    throw error
  }
}

function scheduleMainConfigChecks(hosts) {
  const ids = []
  for (const host of hosts) {
    const filebeat = host.filebeat
    if (!filebeat?.managed || !filebeat.agent_installed || !filebeat.id) continue
    if (!host.host_agent_online) {
      mainStateById[filebeat.id] = 'offline'
      continue
    }
    if (mainStateById[filebeat.id] && mainStateById[filebeat.id] !== 'offline') continue
    mainStateById[filebeat.id] = 'checking'
    ids.push(filebeat.id)
  }

  if (!ids.length) return
  // 只检查当前页尚无结果的主机，限制并发，避免定时列表刷新重复探测或集中压到 Agent。
  void (async () => {
    for (let index = 0; index < ids.length; index += MAIN_CONFIG_CHECK_CONCURRENCY) {
      const batch = ids.slice(index, index + MAIN_CONFIG_CHECK_CONCURRENCY)
      await Promise.all(batch.map(async (id) => {
        try {
          await inspectMainConfig(id)
        } catch (error) {
          console.warn('[filebeat_main_config] 查询主配置状态失败', id, error?.response?.data?.msg || error?.message)
        }
      }))
    }
  })()
}

async function loadMainDiff() {
  const target = mainTarget.value
  if (!target) return
  mainDiff.value = null
  mainDiffError.value = ''
  mainDiffLoading.value = true
  try {
    const data = await inspectMainConfig(target.id)
    if (mainTarget.value === target) mainDiff.value = data
  } catch (error) {
    if (mainTarget.value === target) mainDiffError.value = error?.response?.data?.msg || error?.message || '读取主配置失败'
  } finally {
    if (mainTarget.value === target) mainDiffLoading.value = false
  }
}

async function applyMainConfig() {
  if (!canExecute.value || !mainTarget.value || !mainDiff.value?.restart_required || mainApplying.value) return
  mainApplying.value = true
  try {
    const result = parseApiData(await applyFilebeatMainConfig(mainTarget.value.id))
    if (typeof result.restarted !== 'boolean') throw new Error('主配置下发回执无效')
    message.success(result.restarted ? '主配置已下发，Filebeat 已重启' : '主配置无变化，未重启 Filebeat')
    await Promise.all([loadMainDiff(), table.load()])
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '主配置下发失败')
  } finally {
    mainApplying.value = false
  }
}

function openBatchMainConfirm() {
  if (!canExecute.value || !selectedManagedIds.value.length) return
  batchMainTargets.value = selectedRows.value.filter((row) => row.filebeat?.managed && row.filebeat.id).map(mainConfigTarget)
  batchMainConfirmOpen.value = true
}

async function applyBatchMainConfig() {
  if (!canExecute.value || !batchMainTargets.value.length) return
  const ids = batchMainTargets.value.map((target) => target.id)
  if (await handleStartLogBatch('apply_main', ids)) {
    batchMainConfirmOpen.value = false
  }
}

// ---- 批量作业进度 ----
// 作业在后台按有界并发推进（安装 20 / 下发 5 台并发，见 §9 第 9 条），这里只轮询作业详情：
// 进度、成功/失败台数、失败主机与原因。关掉弹窗不停作业——作业是服务端的事实，与页面无关。
const LOG_BATCH_LABELS = { apply_main: '下发主配置', install: '重新安装 Filebeat', delete: '卸载并删除 Filebeat' }
const LOG_BATCH_POLL_INTERVAL = 2000
const batchJobVisible = ref(false)
const batchJob = ref(null)
const batchJobAction = ref('apply')
let batchJobTimer = null
let batchJobPollGeneration = 0

const batchJobTitle = computed(() => `${LOG_BATCH_LABELS[batchJobAction.value] || '批量作业'}进度`)
const batchJobFailedItems = computed(() =>
  (batchJob.value?.items || []).filter((item) => item.status === 'failed'),
)
const batchJobPercent = computed(() => {
  const job = batchJob.value
  if (!job?.total_count) return 0
  return Math.round(((job.success_count + job.failed_count) / job.total_count) * 100)
})

function openBatchJobProgress(jobId, action) {
  batchJobAction.value = action
  batchJob.value = { id: jobId, total_count: 0, success_count: 0, failed_count: 0, pending_count: 0, status: 'pending', items: [] }
  batchJobVisible.value = true
  startBatchJobPolling(jobId)
}

function startBatchJobPolling(jobId) {
  stopBatchJobPolling()
  const generation = batchJobPollGeneration
  const poll = async () => {
    try {
      const job = parseApiData(await getLogBatchJob(jobId))
      if (generation !== batchJobPollGeneration) return
      batchJob.value = job
      if (!job.is_running) {
        stopBatchJobPolling()
        if (batchJobAction.value === 'apply_main') {
          const ids = batchMainConfigIdsByJob.get(jobId)
            || table.hosts.value.filter((host) => host.filebeat?.managed && host.filebeat?.agent_installed)
              .map((host) => host.filebeat.id)
          ids.forEach((id) => delete mainStateById[id])
          batchMainConfigIdsByJob.delete(jobId)
        }
        await table.load()
        return
      }
    } catch (error) {
      if (generation !== batchJobPollGeneration) return
      batchMainConfigIdsByJob.delete(jobId)
      stopBatchJobPolling()
      return
    }
    batchJobTimer = setTimeout(poll, LOG_BATCH_POLL_INTERVAL)
  }
  poll()
}

function stopBatchJobPolling() {
  batchJobPollGeneration += 1
  if (batchJobTimer) {
    clearTimeout(batchJobTimer)
    batchJobTimer = null
  }
}

// 刷新页面后接着看还在跑的作业：作业在服务端，页面只是它的视图。
async function resumeActiveBatchJob() {
  for (const action of ['delete', 'apply_main', 'install']) {
    try {
      const job = parseApiData(await getActiveLogBatchJob(action))
      if (job?.id) {
        openBatchJobProgress(job.id, action)
        return
      }
    } catch (error) {
      // 查询失败不打扰用户：没有进行中的作业才是常态。
    }
  }
}

// ---- 运行态与配置状态展示 ----

// systemctl status 退出码语义：0=运行中，3=inactive/已停止，其余视为异常。
function realStatusInfo(targetId) {
  const cached = realStatusMap[targetId]
  if (!cached || !cached.checkedAt) return null
  const exitCode = Number(cached.exitCode)
  if (exitCode === 0) return { status: 'running', text: '运行中', color: 'success', tooltip: 'Filebeat 正常运行' }
  if (exitCode === 3) return { status: 'stopped', text: '已停止', color: 'warning', tooltip: 'Filebeat 服务已停止' }
  return { status: 'error', text: '异常', color: 'error', tooltip: 'Filebeat 运行异常' }
}

function filebeatStatusText(record) {
  const real = realStatusInfo(record?.id)
  if (real) return real.text
  if (!record || !record.managed) return '未安装'
  if (record.install_status === 'pending') return '安装中'
  if (record.install_status === 'failed') return '安装失败'
  if (record.agent_installed) {
    if (record.runtime_status === 'running') return '运行中'
    if (record.runtime_status === 'stopped') return '已停止'
    if (record.runtime_status === 'error') return '异常'
    return '已安装'
  }
  return '未安装'
}

function filebeatStatusColor(record) {
  const real = realStatusInfo(record?.id)
  if (real) return real.color
  if (!record || !record.managed) return 'default'
  if (record.install_status === 'pending') return 'processing'
  if (record.install_status === 'failed') return 'error'
  if (record.agent_installed) {
    if (record.runtime_status === 'running') return 'success'
    if (record.runtime_status === 'stopped') return 'warning'
    if (record.runtime_status === 'error') return 'error'
    return 'success'
  }
  return 'default'
}

function filebeatStatusTooltip(record) {
  const real = realStatusInfo(record?.id)
  if (real) return real.tooltip
  if (!record || !record.managed) return '未纳管 Filebeat 日志采集'
  if (record.install_status === 'pending') return '任务执行中，请稍候'
  if (record.install_status === 'failed') return record.last_error || '安装失败，请点击重试'
  if (record.agent_installed) {
    if (record.runtime_status === 'running') return 'Filebeat 正常运行'
    if (record.runtime_status === 'stopped') return 'Filebeat 服务已停止'
    if (record.runtime_status === 'error') return record.last_error || 'Filebeat 运行异常'
  }
  return ''
}

const businessDiffOpen = ref(false)
const businessTarget = ref(null)
const businessDiff = ref(null)
const businessDiffError = ref('')
const businessDiffLoading = ref(false)
const businessDiffState = ref('')
const businessChecks = reactive({})
const businessRequests = reactive(new Map())
const BUSINESS_CHECK_CONCURRENCY = 3
let businessChecksActive = true
let businessRequest = 0

function matchingBusinessCheck(record) {
  const check = businessChecks[record.id]
  return check?.expected === record.expected_fingerprint && check?.applied === record.config_fingerprint ? check : undefined
}

function scheduleBusinessChecks() {
  if (!businessChecksActive || !canView.value) return
  // Each completion fills a slot from the current page, never from an old pagination queue.
  for (const { filebeat } of table.hosts.value) {
    if (!filebeat?.id || !filebeat.managed || !filebeat.agent_installed) continue
    if (!filebeat.host_agent_online) {
      delete businessChecks[filebeat.id]
      continue
    }
    if (businessRequests.size >= BUSINESS_CHECK_CONCURRENCY) continue
    if (!filebeat.expected_fingerprint || businessRequests.has(filebeat.id) || matchingBusinessCheck(filebeat)) continue
    void inspectBusinessConfig(filebeat)
  }
}

function inspectBusinessConfig(record) {
  const id = record.id
  const pending = businessRequests.get(id)
  if (pending) return pending
  const request = readBusinessConfig(record).then((result) => {
    const current = table.hosts.value.find((row) => row.filebeat?.id === id)?.filebeat
    if (current?.host_agent_online !== false) {
      const { expected, applied, state, error } = result
      businessChecks[id] = { expected, applied, state, error }
    }
    return result
  }).finally(() => {
    businessRequests.delete(id)
    scheduleBusinessChecks()
  })
  businessRequests.set(id, request)
  return request
}

async function readBusinessConfig(record) {
  const expected = record.expected_fingerprint
  const applied = record.config_fingerprint
  try {
    const diff = parseApiData(await getLogTargetConfigDiff(record.id, undefined, { suppressBusinessErrorMessage: true }))
    const summary = diff.summary
    const counts = ['added', 'removed', 'changed', 'unchanged', 'unread'].map((key) => summary?.[key])
    if (!Array.isArray(diff.files) || !counts.every((count) => Number.isInteger(count) && count >= 0)
      || counts.reduce((total, count) => total + count, 0) !== diff.files.length) {
      throw new Error('业务采集差异回执无效')
    }
    let state = 'unverified'
    // The list fingerprint comes from a validated render; do not certify a different snapshot.
    if (expected && expected === diff.expected_fingerprint && applied === diff.applied_fingerprint_from_db
      && !diff.read_error && !summary.unread) {
      if (!diff.files.length) state = 'empty'
      else if (summary.removed === diff.files.length) state = 'cleanup'
      else if (summary.added || summary.removed || summary.changed) state = 'changed'
      else state = ''
    }
    return { expected, applied, state, diff, error: diff.read_error || '' }
  } catch (error) {
    return { expected, applied, state: 'unverified', diff: null,
      error: error?.response?.data?.msg || error?.message || '读取业务采集差异失败' }
  }
}

function openBusinessDiff(row) {
  if (!canView.value || !row.filebeat?.managed || !row.filebeat.id) return
  businessTarget.value = { ...mainConfigTarget(row), record: row.filebeat }
  businessDiffOpen.value = true
  loadBusinessDiff()
}

async function loadBusinessDiff() {
  const target = businessTarget.value
  if (!canView.value || !target) return
  const request = ++businessRequest
  businessDiff.value = null
  businessDiffState.value = ''
  businessDiffError.value = ''
  businessDiffLoading.value = true
  const current = table.hosts.value.find((row) => row.filebeat?.id === target.id)?.filebeat
  const { diff, state, error, expected, applied } = await inspectBusinessConfig(current || target.record)
  if (request !== businessRequest) return
  const latest = table.hosts.value.find((row) => row.filebeat?.id === target.id)?.filebeat
  businessDiff.value = diff
  businessDiffState.value = latest && (latest.expected_fingerprint !== expected || latest.config_fingerprint !== applied)
    ? 'unverified' : state
  businessDiffError.value = diff ? '' : error
  businessDiffLoading.value = false
}

function businessCheckState(record) {
  if (record.host_agent_online === false) return 'unverified'
  if (businessRequests.has(record.id)) return 'checking'
  return matchingBusinessCheck(record)?.state || ''
}

// 配置状态与运行态正交：配置一致不代表进程在跑，进程在跑也不代表配置是最新的。
function configStateText(record) {
  if (!record || !record.managed) return '未纳管'
  switch (businessCheckState(record)) {
    case 'checking': return '检查中'
    case 'empty': return '无业务采集'
    case 'cleanup': return '待清理'
    case 'changed': return '片段有差异'
    case 'unverified': return '无法确认'
  }
  switch (record.config_state) {
    case 'synced':
      return '已同步'
    case 'drift':
      return '下发记录不一致'
    case 'never':
      return '从未下发'
    default:
      return '未知'
  }
}

function configStateColor(record) {
  if (!record || !record.managed) return 'default'
  switch (businessCheckState(record)) {
    case 'checking': return 'processing'
    case 'empty':
    case 'unverified': return 'default'
    case 'cleanup':
    case 'changed': return 'warning'
  }
  switch (record.config_state) {
    case 'synced':
      return 'success'
    case 'drift':
    case 'never':
      return 'warning'
    default:
      return 'default'
  }
}

function configStateTooltip(record) {
  if (!record || !record.managed) return ''
  switch (businessCheckState(record)) {
    case 'checking': return '正在只读比对主机上的业务采集片段'
    case 'empty': return '期望配置与主机上都没有业务采集片段，无需下发'
    case 'cleanup': return '当前无需业务采集，但主机上仍有旧片段，请先核对清单'
    case 'changed': return '主机上的片段与期望配置不同，可查看业务差异'
    case 'unverified': return record.host_agent_online === false
      ? 'Agent 离线，无法确认主机上的业务片段'
      : matchingBusinessCheck(record)?.error || '业务片段尚未完整核对，可重新查看业务差异'
  }
  if (record.config_state === 'unknown') {
    return configStateError.value || '配置状态暂时无法计算'
  }
  const lines = []
  if (record.config_state === 'synced') {
    lines.push(`已下发记录与当前期望一致（覆盖 ${record.config_service_num || 0} 个服务）`)
  } else if (record.config_state === 'drift') {
    lines.push('当前期望与上次下发记录的指纹不同，请查看业务差异确认实际片段')
  } else if (record.config_state === 'never') {
    lines.push('该主机从未下发过采集配置')
  }
  if (record.expected_fingerprint && record.expected_fingerprint !== record.config_fingerprint) {
    lines.push(`期望指纹：${record.expected_fingerprint.slice(0, 12)}…`)
  }
  const warnings = Array.isArray(record.config_warnings) ? record.config_warnings : []
  if (warnings.length) lines.push(...warnings.slice(0, 3))
  return lines.join('\n')
}

function formatTimelineTime(value) {
  if (!value) return '-'
  return formatTimeWithTimezone(value, store.state.user?.timezone || 'Asia/Shanghai')
}

function canCancelTarget(record) {
  return ['pending', 'running'].includes(String(record?.install_status || '').toLowerCase())
}

// ---- 批量与单台动作 ----

// 启停是同步的短操作，删除走批量作业。
const BATCH_ACTIONS = {
  start: { label: '批量启动', request: batchStartLogCollectionTargets },
  stop: { label: '批量停止', request: batchStopLogCollectionTargets },
}

async function handleBatch(action) {
  if (!canExecute.value) return
  const config = BATCH_ACTIONS[action]
  const ids = [...selectedManagedIds.value]
  if (!config || !ids.length) return
  batchLoading.value = action
  try {
    await reportTargetBatch(config.label, config.request(ids))
    table.clearSelection()
    await Promise.all([table.load(), table.loadGroupTree()])
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || `${config.label}失败`)
  } finally {
    batchLoading.value = ''
  }
}

// 纳管并安装：安装部分由后端建了批量作业，把进度弹窗接上（失败原因逐台可见）。
function followCreatedInstallBatch(data) {
  if (data?.install_batch?.id) {
    openBatchJobProgress(data.install_batch.id, 'install')
  }
}

// 后端建作业并入队；安装及主配置下发共用现有作业进度。
async function handleStartLogBatch(action, ids) {
  if (!canExecute.value) return
  batchLoading.value = `batch-${action}`
  try {
    const job = parseApiData(await createLogBatchJob(action, ids))
    message.success(`${LOG_BATCH_LABELS[action] || '批量作业'}已入队，共 ${job.total_count} 台`)
    if (action === 'apply_main') batchMainConfigIdsByJob.set(job.id, ids)
    openBatchJobProgress(job.id, action)
    table.clearSelection()
    await table.load()
    return true
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '批量作业创建失败')
    return false
  } finally {
    batchLoading.value = ''
  }
}

function handleBatchInstall() {
  if (!canExecute.value) return
  const ids = [...selectedManagedIds.value]
  if (ids.length) handleStartLogBatch('install', ids)
}

async function handleBatchCreate() {
  if (!canCreate.value) return
  const hostIds = selectedUnmanaged.value.map((item) => item.host_id)
  if (!hostIds.length) return
  batchLoading.value = 'create'
  try {
    const data = await reportTargetBatch('纳管并下发安装', batchCreateLogCollectionTargets(hostIds, true))
    // 安装走批量作业（后端入队），前台不再逐台等；进度在作业弹窗里看。
    followCreatedInstallBatch(data)
    table.clearSelection()
    await Promise.all([table.load(), table.loadGroupTree()])
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '纳管失败')
  } finally {
    batchLoading.value = ''
  }
}

async function handleCreateOne(record) {
  if (!canCreate.value) return
  createLoading[record.host_id] = true
  try {
    const data = await reportTargetBatch('纳管并下发安装', batchCreateLogCollectionTargets([record.host_id], true))
    followCreatedInstallBatch(data)
    await Promise.all([table.load(), table.loadGroupTree()])
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '纳管失败')
  } finally {
    createLoading[record.host_id] = false
  }
}

function openBatchDeleteConfirm() {
  if (!canDelete.value) return
  const selected = selectedRows.value.filter((item) => item.filebeat?.managed)
  if (!selected.length) return
  openDeleteConfirm({
    title: '确认批量删除 Filebeat 目标',
    summary: LOG_TARGET_DELETE_SUMMARY,
    items: selected.map((item) => `${item.host_name || item.host_ip || `Host-${item.host_id}`} - Filebeat`),
    onConfirm: async () => {
      batchLoading.value = 'delete'
      try {
        await submitLogTargetDelete(selected.map((item) => item.filebeat.id))
        table.clearSelection()
      } finally {
        batchLoading.value = ''
      }
    },
  })
}

const LOG_TARGET_DELETE_SUMMARY = '已安装或安装状态不明确的目标会先卸载 Filebeat，成功后才删除纳管记录。失败时保留目标，安装历史和已采集日志不会被删除。'

async function submitLogTargetDelete(ids) {
  const job = parseApiData(await batchDeleteLogCollectionTargets(ids))
  message.success(`删除作业已入队，共 ${job.total_count} 台`)
  openBatchJobProgress(job.id, 'delete')
}

function openDeleteConfirmFor(record) {
  if (!canDelete.value) return
  const hostLabel = record.host_name || record.host_ip || String(record.host || '-')
  openDeleteConfirm({
    title: '确认删除 Filebeat 目标',
    summary: LOG_TARGET_DELETE_SUMMARY,
    items: [`${hostLabel} - Filebeat`],
    onConfirm: async () => {
      deleteLoading[record.id] = true
      try {
        await submitLogTargetDelete([record.id])
      } finally {
        deleteLoading[record.id] = false
      }
    },
  })
}

async function handleRetry(record) {
  if (!canExecute.value) return
  retryLoading[record.id] = true
  try {
    await retryLogCollectionTarget(record.id)
    message.success('已下发 Filebeat 重新安装任务，请稍后刷新查看结果')
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || 'Filebeat 重新安装失败')
  } finally {
    retryLoading[record.id] = false
    await table.load()
  }
}

async function openRetryConfirm(record) {
  if (!canExecute.value) return
  if (!record?.host_agent_online) return
  const hostLabel = record.host_name || record.host_ip || String(record.host || '-')
  await openDeleteConfirm({
    title: '确认重新安装',
    okText: '确认',
    summary: '将从 djadmin 本地仓库选择与目标系统架构匹配的 Filebeat tar.gz 包并重新安装。',
    items: [`${hostLabel} - Filebeat`],
    onConfirm: () => {
      void handleRetry(record)
    },
  })
}

async function handleCheckStatus(record) {
  statusLoading[record.id] = true
  try {
    const job = parseApiData(await checkLogCollectionStatus(record.id))
    if (job && job.exit_code !== undefined && job.exit_code !== null) {
      realStatusMap[record.id] = { exitCode: Number(job.exit_code), checkedAt: new Date().toISOString() }
    }
    message.success('Filebeat 状态已更新')
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || 'Filebeat 状态检查失败')
  } finally {
    statusLoading[record.id] = false
  }
}

async function handleStartService(record) {
  if (!canExecute.value) return
  startLoading[record.id] = true
  try {
    const result = parseApiData(await startLogCollectionService(record.id))
    if (result?.status === 'success' && result?.exit_code === 0) {
      message.success('Filebeat 启动成功')
    } else {
      message.error(`Filebeat 启动失败：${result?.stderr || result?.error_message || result?.status}`)
    }
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || 'Filebeat 启动失败')
  } finally {
    startLoading[record.id] = false
    await table.load()
  }
}

async function handleStopService(record) {
  if (!canExecute.value) return
  stopLoading[record.id] = true
  try {
    const result = parseApiData(await stopLogCollectionService(record.id))
    if (result?.status === 'success' && result?.exit_code === 0) {
      message.success('Filebeat 停止成功')
    } else {
      message.error(`Filebeat 停止失败：${result?.stderr || result?.error_message || result?.status}`)
    }
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || 'Filebeat 停止失败')
  } finally {
    stopLoading[record.id] = false
    await table.load()
  }
}

async function handleCancelTarget(record) {
  if (!canExecute.value) return
  if (!canCancelTarget(record)) return
  cancelLoading[record.id] = true
  try {
    await cancelLogCollectionTarget(record.id)
    message.success('任务已取消')
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '取消任务失败')
  } finally {
    cancelLoading[record.id] = false
    await table.load()
  }
}

// ---- 作业日志与提示 ----

// 安装历史不再单独占运行记录中心的 tab：取该目标最新一条历史关联的自动化作业 id，跳到作业日志。
async function openInstallHistoryJob(filter) {
  let jobId = null
  try {
    const historyData = parseApiData(await getMonitorInstallHistoryList({
      page: 1, page_size: 1, ordering: '-id', ...filter,
    }))
    const rows = Array.isArray(historyData?.results) ? historyData.results : []
    const parsed = Number(rows[0]?.automation_job_id_snapshot)
    if (Number.isInteger(parsed) && parsed > 0) jobId = parsed
  } catch (_error) {
    // 查询失败不阻断入口，下面统一提示。
  }
  if (!jobId) {
    message.warning('未找到该目标对应的自动化作业日志')
    return
  }
  router.push({ path: '/sys/automation/logs', query: { job_id: String(jobId) } })
}

async function openJobLog(record) {
  await openInstallHistoryJob({ log_collection_target_id: String(record.id) })
}

// ---- 刷新生命周期 ----

let refreshTimer = null

async function loadAll() {
  await Promise.all([table.load(), table.loadGroupTree()])
}

function startRefresh() {
  stopRefresh()
  businessChecksActive = true
  scheduleBusinessChecks()
  refreshTimer = window.setInterval(() => {
    if (table.loading.value) return
    loadAll()
  }, 30000)
}

function stopRefresh() {
  businessChecksActive = false
  if (refreshTimer) {
    window.clearInterval(refreshTimer)
    refreshTimer = null
  }
}

// 页面切走时暂停轮询，避免后台持续请求（与其它页面同一约定）。
useKeepAliveRefreshLifecycle(startRefresh, stopRefresh)

onMounted(async () => {
  await loadAll()
  // 回到页面时接着看还没跑完的批量作业（作业在服务端，与页面生命周期无关）。
  await resumeActiveBatchJob()
})
onBeforeUnmount(() => {
  stopRefresh()
  stopBatchJobPolling()
})
</script>

<style scoped>
.batch-job__counts {
  display: flex;
  gap: 16px;
  margin: 12px 0;
  color: #595959;
}

.batch-job__counts .ok {
  color: #52c41a;
}

.batch-job__counts .fail {
  color: #ff4d4f;
}

.batch-job__failures {
  margin-top: 12px;
  max-height: 240px;
  overflow-y: auto;
}

.batch-job__failures-title {
  margin: 0 0 6px;
  color: #595959;
}

.batch-job__failures ul {
  margin: 0;
  padding-left: 18px;
}

.batch-job__failures .reason {
  margin-left: 8px;
  color: #8c8c8c;
}

.page-head {
  margin-bottom: 12px;
}

.page-head h3 {
  margin: 0 0 4px;
}

.page-head__hint {
  margin: 0;
  color: #8c8c8c;
  font-size: 13px;
}

/* 行内动作收进下拉面板，避免操作列被十来个按钮撑到不可用。 */
.row-action-menu {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 150px;
  padding: 8px;
  background: #fff;
  border-radius: 6px;
  box-shadow: 0 3px 6px -4px rgb(0 0 0 / 12%), 0 6px 16px 0 rgb(0 0 0 / 8%);
}
</style>
