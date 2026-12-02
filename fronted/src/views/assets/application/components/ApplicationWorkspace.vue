<template>
  <div class="application-workspace">
    <a-tabs v-model:activeKey="activeTab">
      <a-tab-pane key="profiles" tab="集群模型" />
      <a-tab-pane key="applications" tab="应用定义" />
    </a-tabs>

    <a-row :gutter="12" class="tools">
      <a-col flex="360px">
        <a-input-search :value="keyword" :placeholder="searchPlaceholder" allow-clear enter-button @update:value="value => { keyword = value; schedule(value) }" @search="submitNow" />
      </a-col>
      <a-col flex="auto" class="right-tools">
        <a-space>
          <a-button v-permission="'assets:applications:create'" size="large" @click="openCurrentTabCreateDialog">
            <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
            <span>&nbsp;{{ createButtonLabel }}</span>
          </a-button>
          <a-tooltip title="刷新">
            <a-button type="primary" ghost :loading="loading || runtimeRefreshing" @click="handleManualRefresh">
              <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" :spin="loading || runtimeRefreshing" />
              <span>&nbsp;刷新</span>
            </a-button>
          </a-tooltip>
        </a-space>
      </a-col>
    </a-row>

    <div class="workspace-body">
      <div class="workspace-main">
    <a-table
      :row-key="getWorkspaceRowKey"
      :columns="currentColumns"
      :data-source="rows"
      :loading="loading"
      :pagination="pagination"
      :scroll="currentTableScroll"
      size="small"
      :locale="tableLocale"
      @change="handleTableChange"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="activeTab === 'projects' && column.key === 'business_system_names'">
          <a-space wrap><a-tag v-for="name in record.business_system_names || []" :key="name">{{ name }}</a-tag><span v-if="!record.business_system_names?.length">-</span></a-space>
        </template>
        <template v-else-if="activeTab === 'projects' && column.key === 'enabled'">
          <EnabledSwitch v-model:checked="record.enabled" :endpoint="`assets/projects/${record.id}/`" permission="assets:applications:update" />
        </template>
        <template v-else-if="activeTab === 'projects' && column.key === 'action'">
          <a-space>
            <AssetFormAction @open="openProject(record, $event)" />
            <a-tooltip title="删除"><a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteProject(record)"><FontAwesomeIcon :icon="['fas', 'trash-can']" /></a-button></a-tooltip>
          </a-space>
        </template>
        <template v-else-if="activeTab === 'profiles' && column.key === 'profile_type'">
          <a-tag :color="record.profile_type === 'builtin' ? 'blue' : 'orange'">{{ record.profile_type === 'builtin' ? '内置' : '自定义' }}</a-tag>
        </template>
        <template v-else-if="activeTab === 'profiles' && column.key === 'cluster_type'">
          <a-tag>{{ clusterTypeLabels[record.cluster_type] || record.cluster_type }}</a-tag>
        </template>
        <template v-else-if="activeTab === 'profiles' && column.key === 'enabled'">
          <EnabledSwitch v-model:checked="record.enabled" :endpoint="`assets/cluster-profiles/${record.id}/`" permission="assets:applications:update" :read-only="record.profile_type !== 'custom'" />
        </template>
        <template v-else-if="activeTab === 'profiles' && column.key === 'action'">
          <a-space>
            <a-tooltip v-if="canCreate" title="创建集群">
              <a-button v-permission="'assets:service-tree:manage'" data-create-cluster-profile size="small" @click="createClusterFromProfile(record)">
                <FontAwesomeIcon :icon="['fas', 'diagram-project']" />
              </a-button>
            </a-tooltip>
            <AssetFormAction :editable="record.profile_type === 'custom'" @open="openClusterProfile(record, $event)" />
            <a-tooltip v-if="record.profile_type === 'custom'" title="删除"><a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteClusterProfile(record)"><FontAwesomeIcon :icon="['fas', 'trash-can']" /></a-button></a-tooltip>
          </a-space>
        </template>
        <template v-else-if="activeTab === 'applications' && column.key === 'category'">
          <a-tag>{{ categoryLabels[record.category] || record.category }}</a-tag>
        </template>
        <template v-else-if="activeTab === 'applications' && column.key === 'versions'">
          <a-space wrap>
            <a-tag v-for="version in record.versions" :key="version.id" color="blue">{{ version.version }}</a-tag>
            <span v-if="!record.versions?.length">-</span>
          </a-space>
        </template>
        <template v-else-if="activeTab === 'applications' && column.key === 'enabled'">
          <EnabledSwitch v-model:checked="record.enabled" :endpoint="`assets/applications/${record.id}/`" permission="assets:applications:update" />
        </template>
        <template v-else-if="activeTab === 'applications' && column.key === 'action'">
          <a-space>
            <AssetFormAction @open="openApplication(record, $event)" />
            <a-tooltip v-if="canView" key="application-versions" title="版本管理">
              <a-button size="small" @click="openVersions(record)">
                <FontAwesomeIcon :icon="['fas', 'code-branch']" />
              </a-button>
            </a-tooltip>
            <a-tooltip v-if="canView" key="application-templates" title="部署模板管理">
              <a-button data-manage-application-templates size="small" @click="openTemplateManager(record)">
                <FontAwesomeIcon :icon="['fas', 'file-lines']" />
              </a-button>
            </a-tooltip>
            <a-tooltip key="application-delete" title="删除">
              <a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteApplication(record)">
                <FontAwesomeIcon :icon="['fas', 'trash-can']" />
              </a-button>
            </a-tooltip>
          </a-space>
        </template>
        <template v-else-if="activeTab === 'deployments' && column.key === 'host'">
          <div>{{ record.host_name || '-' }}</div>
          <span class="secondary">{{ record.host_ip || '-' }}</span>
        </template>
        <template v-else-if="activeTab === 'deployments' && column.key === 'control_type'">
          <a-tag :color="controlTypeColors[record.control_type]">{{ controlTypeLabels[record.control_type] || record.control_type }}</a-tag>
        </template>
        <template v-else-if="activeTab === 'deployments' && column.key === 'runtime_status'">
          <div class="runtime-status-line">
            <a-badge :status="runtimeStatusMap[record.runtime_status]?.badge || 'default'" :text="runtimeStatusMap[record.runtime_status]?.label || '未知'" />
            <a-tooltip v-if="record.runtime_status === 'error' && record.runtime_status_output" placement="top" :title="record.runtime_status_output">
              <InfoCircleOutlined class="runtime-error-detail" aria-label="查看检查失败原因" />
            </a-tooltip>
          </div>
          <span class="secondary">{{ formatDateTime(record.last_status_check_time) }}</span>
        </template>
        <template v-else-if="activeTab === 'deployments' && column.key === 'action'">
          <a-space>
            <a-tooltip v-if="record.control_type !== 'external_ha'" key="deployment-start" title="启动">
              <a-button
                v-permission="'assets:applications:update'"
                data-control-action="start"
                size="small"
                type="primary"
                ghost
                :loading="isControlLoading(record.id, 'start')"
                :disabled="isDeploymentBusy(record.id)"
                @click="confirmApplicationControl(record, 'start')"
              >
                <FontAwesomeIcon :icon="['fas', 'play']" />
              </a-button>
            </a-tooltip>
            <a-tooltip v-if="record.control_type !== 'external_ha'" key="deployment-stop" title="停止">
              <a-button
                v-permission="'assets:applications:update'"
                data-control-action="stop"
                size="small"
                danger
                :loading="isControlLoading(record.id, 'stop')"
                :disabled="isDeploymentBusy(record.id)"
                @click="confirmApplicationControl(record, 'stop')"
              >
                <FontAwesomeIcon :icon="['fas', 'stop']" />
              </a-button>
            </a-tooltip>
            <AssetFormAction @open="openDeployment(record, $event)" />
            <a-tooltip key="deployment-delete" title="删除">
              <a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteDeployment(record)">
                <FontAwesomeIcon :icon="['fas', 'trash-can']" />
              </a-button>
            </a-tooltip>
          </a-space>
        </template>
      </template>
    </a-table>
      </div>
    </div>

    <ProjectDialog
      :read-only="dialogReadOnly || (selectedProjectId ? !canUpdate : !canCreate)"
      :open="projectDialogOpen"
      :project-id="selectedProjectId"
      @update:open="projectDialogOpen = $event"
      @saved="handleSaved"
    />
    <ApplicationServiceDialog
      :open="serviceDialogOpen"
      :service-id="selectedServiceId"
      :cluster-profile-id="selectedServiceClusterProfileId"
      @update:open="serviceDialogOpen = $event"
      @saved="handleServiceSaved"
    />
    <ClusterProfileDialog
      :read-only="dialogReadOnly || (selectedClusterProfileId ? !canUpdate : !canCreate)"
      :open="clusterProfileDialogOpen"
      :profile-id="selectedClusterProfileId"
      @update:open="clusterProfileDialogOpen = $event"
      @saved="handleSaved"
    />
    <Dialog
      :read-only="dialogReadOnly || (selectedApplication ? !canUpdate : !canCreate)"
      :open="applicationDialogOpen"
      :item_id="selectedApplication?.id || -1"
      :title="selectedApplication ? `${dialogReadOnly || !canUpdate ? '查看' : '编辑'}-${selectedApplication.name}` : '新增应用'"
      appname="应用"
      @update:open="applicationDialogOpen = $event"
      @initList="reload(false)"
    />
    <VersionDialog
      :open="versionDialogOpen"
      :application="selectedApplication"
      @update:open="versionDialogOpen = $event"
      @changed="reload(false)"
    />
    <TemplateManagerDialog
      :open="templateManagerOpen"
      :application="templateManagerApplication"
      @update:open="templateManagerOpen = $event"
      @changed="reload(false)"
    />
    <DeploymentDialog
      :read-only="dialogReadOnly || (selectedDeployment ? !canUpdate : !canCreate)"
      :open="deploymentDialogOpen"
      :deployment-id="selectedDeployment?.id || null"
      @update:open="deploymentDialogOpen = $event"
      @saved="handleSaved"
    />
  </div>
</template>

<script setup>
import AssetFormAction from './AssetFormAction.vue'
import { checkPermission } from '@/directives/permission/permission'
import { canView, canCreate, canUpdate, canDelete } from './assetPermissions'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { InfoCircleOutlined } from '@ant-design/icons-vue'
import store from '@/store'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import { useListFilter } from '@/util/listFilter'
import { formatTimeWithTimezone } from '@/util/timezone'
import { asArray } from '@/util/normalize'
import {
  batchDeleteApplication,
  controlApplicationDeployment,
  batchDeleteProjects,
  batchDeleteClusterProfiles,
  batchDeleteApplicationDeployments,
  getProjectList,
  getClusterProfileList,
  getApplicationDeploymentList,
  getApplicationList,
} from '@/api/assets/application'
import Dialog from './Dialog.vue'
import VersionDialog from './VersionDialog.vue'
import TemplateManagerDialog from './TemplateManagerDialog.vue'
import DeploymentDialog from './DeploymentDialog.vue'
import ApplicationServiceDialog from './ApplicationServiceDialog.vue'
import ClusterProfileDialog from './ClusterProfileDialog.vue'
import ProjectDialog from './ProjectDialog.vue'

const props = defineProps({
  serviceScope: { type: Object, default: () => ({}) },
})
const emit = defineEmits(['data-changed'])
const activeTab = ref('applications')
const keyword = ref('')
const rows = ref([])
const loading = ref(false)
const dialogReadOnly = ref(false)
const projectDialogOpen = ref(false)
const selectedProjectId = ref(null)
const serviceDialogOpen = ref(false)
const selectedServiceId = ref(null)
const selectedServiceClusterProfileId = ref(null)
const clusterProfileDialogOpen = ref(false)
const selectedClusterProfileId = ref(null)
const applicationDialogOpen = ref(false)
const versionDialogOpen = ref(false)
// Portal 的关闭动画由 Modal 管理；父层不能按固定延时卸载其 DOM 锚点。
const templateManagerOpen = ref(false)
const templateManagerApplication = ref(null)
const deploymentDialogOpen = ref(false)
const selectedApplication = ref(null)
const selectedDeployment = ref(null)
const runtimeRefreshing = ref(false)
const deploymentControlLoading = reactive({})
const paginationState = reactive({ current: 1, pageSize: 10, total: 0 })

const categoryLabels = { web_container: 'Web 容器', database: '数据库', cache: '缓存', message_queue: '消息中间件', middleware: '中间件', business: '业务应用', other: '其他' }
const controlTypeLabels = { systemd: 'Systemd', command: '命令行', external_ha: '外部 HA', docker: 'Docker', docker_compose: 'Docker Compose' }
const clusterTypeLabels = { ha: 'HA 集群', custom: '自定义集群' }
const controlTypeColors = { systemd: 'blue', command: 'orange', external_ha: 'gold', docker: 'cyan', docker_compose: 'geekblue' }
const runtimeStatusMap = {
  unknown: { label: '未知', badge: 'default' },
  running: { label: '运行中', badge: 'success' },
  stopped: { label: '已停止', badge: 'error' },
  error: { label: '检查失败', badge: 'warning' },
}
const projectColumns = [
  { title: '项目名称', dataIndex: 'name', key: 'name', sorter: true, width: 220 },
  { title: '编码', dataIndex: 'code', key: 'code', width: 180 },
  { title: '关联业务系统', dataIndex: 'business_system_names', key: 'business_system_names', width: 320 },
  { title: '负责人', dataIndex: 'owner', key: 'owner', width: 160 },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '备注', dataIndex: 'remark', key: 'remark', width: 240 },
  { title: '操作', key: 'action', width: 120, fixed: 'right' },
]

const clusterProfileColumns = [
  { title: '模型名称', dataIndex: 'name', key: 'name', sorter: true, width: 190 },
  { title: '编码', dataIndex: 'code', key: 'code', width: 170 },
  { title: '应用', dataIndex: 'application_name', key: 'application_name', width: 160 },
  { title: '类型', key: 'profile_type', width: 100 },
  { title: '集群类型', key: 'cluster_type', width: 180 },
  { title: '已建集群', dataIndex: 'service_count', key: 'service_count', width: 100 },
  { title: '状态', key: 'enabled', width: 90 },
  { title: '操作', key: 'action', width: 160, fixed: 'right' },
]
const applicationColumns = [
  { title: '应用名称', dataIndex: 'name', key: 'name', sorter: true, width: 180 },
  { title: '编码', dataIndex: 'code', key: 'code', width: 150 },
  { title: '类别', key: 'category', width: 120 },
  { title: '厂商', dataIndex: 'vendor', key: 'vendor', width: 150 },
  { title: '版本', key: 'versions', width: 240 },
  { title: '部署数', dataIndex: 'deployment_count', key: 'deployment_count', width: 90 },
  { title: '模板数', dataIndex: 'deployment_template_count', key: 'deployment_template_count', width: 90 },
  { title: '状态', key: 'enabled', width: 90 },
  { title: '备注', dataIndex: 'remark', key: 'remark' },
  { title: '操作', key: 'action', width: 340, fixed: 'right' },
]
const deploymentColumns = [
  { title: '实例名称', dataIndex: 'instance_name', key: 'instance_name', sorter: true, width: 180 },
  { title: '业务系统', dataIndex: 'business_system_name', key: 'business_system_name', width: 160 },
  { title: '应用', dataIndex: 'application_name', key: 'application_name', width: 160 },
  { title: '版本', dataIndex: 'version', key: 'version', width: 120 },
  { title: '主机', key: 'host', width: 190 },
  { title: '环境', dataIndex: 'environment_name', key: 'environment_name', width: 120 },
  { title: '部署模板', dataIndex: 'template_name', key: 'template_name', width: 180 },
  { title: '控制方式', key: 'control_type', width: 150 },
  { title: '运行状态', key: 'runtime_status', width: 160 },
  { title: '操作', key: 'action', width: 190, fixed: 'right' },
]
const currentColumns = computed(() => ({ projects: projectColumns, profiles: clusterProfileColumns, applications: applicationColumns, deployments: deploymentColumns }[activeTab.value]))
const currentTableScroll = computed(() => ({ x: ({ projects: 1240, profiles: 1220, applications: 1140, deployments: 1440 }[activeTab.value]) }))
const createButtonLabel = computed(() => ({ projects: '新增项目', profiles: '新增自定义集群', applications: '新增应用', deployments: '登记实例' }[activeTab.value]))
const searchPlaceholder = computed(() => ({ projects: '搜索项目、编码或业务系统', profiles: '搜索集群模型、编码或应用', applications: '搜索应用、编码或厂商', deployments: '搜索应用、版本、主机或实例' }[activeTab.value]))
let runtimePollTimer = null
let runtimePollInFlight = false
let workspaceActive = true
let reloadSequence = 0
const appliedKeyword = ref('')
const { schedule, submitNow, cancel } = useListFilter(() => {
  appliedKeyword.value = keyword.value
  return reload(true)
})
const runtimePollIntervalMs = 10000
const pagination = computed(() => createPagination(paginationState.total, paginationState.pageSize, { current: paginationState.current }))

async function reload(resetPage = false) {
  if (resetPage) paginationState.current = 1
  const requestedTab = activeTab.value
  const currentSequence = ++reloadSequence
  loading.value = true
  try {
    const params = { page: paginationState.current, page_size: paginationState.pageSize, search: appliedKeyword.value }
    if (requestedTab === 'deployments') {
      if (props.serviceScope.deploymentId) params.id = props.serviceScope.deploymentId
      else if (props.serviceScope.applicationServiceId) params.application_service = props.serviceScope.applicationServiceId
      else if (props.serviceScope.businessSystemId) {
        params.application_service__business_system = props.serviceScope.businessSystemId
      }
      if (props.serviceScope.environment) {
        params.application_service__environment = props.serviceScope.environment
      }
    }
    const listRequests = {
      projects: getProjectList,
      profiles: getClusterProfileList,
      applications: getApplicationList,
      deployments: getApplicationDeploymentList,
    }
    const response = await listRequests[requestedTab](params)
    if (currentSequence !== reloadSequence || activeTab.value !== requestedTab) return
    const data = response?.data?.data || {}
    // API 结果在 UI 层必须先归一化为数组，避免后端返回 null/undefined 时直接塞进 v-for / a-menu。
    rows.value = asArray(data.results)
    paginationState.total = Number(data.count || 0)
  } finally {
    if (currentSequence === reloadSequence) loading.value = false
  }
}

function stopRuntimePolling() {
  if (runtimePollTimer) clearInterval(runtimePollTimer)
  runtimePollTimer = null
}
function scheduleRuntimePolling() {
  stopRuntimePolling()
  if (!workspaceActive || !canUpdate.value || activeTab.value !== 'deployments') return
  runtimePollTimer = setInterval(() => {
    void refreshVisibleRuntimeStatuses({ background: true })
  }, runtimePollIntervalMs)
}
async function refreshVisibleRuntimeStatuses({ background = false } = {}) {
  if (!workspaceActive || !canUpdate.value || activeTab.value !== 'deployments' || (background && (loading.value || runtimePollInFlight))) return
  // 旧页的状态轮询不能覆盖用户刚提交的筛选或翻页。
  const sequence = reloadSequence
  const deployments = rows.value.filter((record) => !isDeploymentBusy(record.id))
  if (deployments.length === 0) return
  if (background) runtimePollInFlight = true
  else runtimeRefreshing.value = true
  try {
    for (let index = 0; index < deployments.length; index += 3) {
      if (!workspaceActive || activeTab.value !== 'deployments' || sequence !== reloadSequence) return
      const batch = deployments.slice(index, index + 3)
      await Promise.allSettled(batch.map((record) => controlApplicationDeployment(
        record.id,
        'status',
        { suppressBusinessErrorMessage: true },
      )))
    }
    if (workspaceActive && activeTab.value === 'deployments' && sequence === reloadSequence) await reload(false)
  } finally {
    if (background) runtimePollInFlight = false
    else runtimeRefreshing.value = false
  }
}
async function startRuntimePolling() {
  stopRuntimePolling()
  await refreshVisibleRuntimeStatuses({ background: true })
  scheduleRuntimePolling()
}
async function handleManualRefresh() {
  if (keyword.value !== appliedKeyword.value) return submitNow()
  if (canUpdate.value && activeTab.value === 'deployments') {
    stopRuntimePolling()
    await refreshVisibleRuntimeStatuses()
    scheduleRuntimePolling()
    return
  }
  await reload(false)
}
async function loadActiveTab(nextTab) {
  cancel()
  keyword.value = ''
  appliedKeyword.value = ''
  rows.value = []
  paginationState.total = 0
  await reload(true)
  if (nextTab === 'deployments') startRuntimePolling()
}
function getWorkspaceRowKey(record) {
  return `${activeTab.value}-${record.id}`
}
async function handleTableChange(page) {
  paginationState.current = page.current
  paginationState.pageSize = page.pageSize
  await reload(false)
  if (activeTab.value === 'deployments') startRuntimePolling()
}
function openApplication(record = null, readOnly = false) {
  if (record ? !canView.value : !canCreate.value) return
  dialogReadOnly.value = readOnly
  selectedApplication.value = record
  applicationDialogOpen.value = true
}
function openProject(record = null, readOnly = false) {
  if (record ? !canView.value : !canCreate.value) return
  dialogReadOnly.value = readOnly
  selectedProjectId.value = record?.id || null
  projectDialogOpen.value = true
}
function createClusterFromProfile(record) {
  if (!canCreate.value || !checkPermission('assets:service-tree:manage')) return
  selectedServiceId.value = null
  selectedServiceClusterProfileId.value = record.id
  serviceDialogOpen.value = true
}
function openClusterProfile(record = null, readOnly = false) {
  if (record ? !canView.value : !canCreate.value) return
  dialogReadOnly.value = readOnly
  selectedClusterProfileId.value = record?.id || null
  clusterProfileDialogOpen.value = true
}
async function handleSaved() {
  await reload(false)
  emit('data-changed')
}
// 删除流程只差在文案与删除接口，收尾刷新统一走 handleSaved。
function confirmDelete({ title, summary, items, remove, successMessage = '删除成功' }) {
  if (!canDelete.value) return
  openDeleteConfirm({
    title,
    summary,
    items,
    onConfirm: async () => {
      if (!canDelete.value) return
      await remove()
      message.success(successMessage)
      await handleSaved()
    },
  })
}
async function handleServiceSaved() {
  emit('data-changed')
  selectedServiceClusterProfileId.value = null
  await reload(false)
}
function openVersions(record) {
  if (!canView.value) return
  selectedApplication.value = record
  versionDialogOpen.value = true
}
function openTemplateManager(record) {
  if (!canView.value) return
  templateManagerApplication.value = record
  templateManagerOpen.value = true
}
function openDeployment(record = null, readOnly = false) {
  if (record ? !canView.value : !canCreate.value) return
  dialogReadOnly.value = readOnly
  selectedDeployment.value = record
  deploymentDialogOpen.value = true
}
function openCurrentTabCreateDialog() {
  if (activeTab.value === 'projects') openProject()
  else if (activeTab.value === 'profiles') openClusterProfile()
  else if (activeTab.value === 'applications') openApplication()
  // 部署实例('deployments')无法从这里新增，需要先通过服务树定位到具体逻辑服务。
}
function confirmDeleteProject(record) {
  confirmDelete({
    title: '删除项目',
    summary: '删除项目只会解除项目关联，不会删除业务系统和服务。',
    items: [record.name || record.code || record.id],
    remove: () => batchDeleteProjects([record.id]),
  })
}
function confirmDeleteClusterProfile(record) {
  confirmDelete({
    title: '删除集群模型',
    summary: '仍被逻辑服务引用的集群模型不能删除。',
    items: [record.name || record.code || record.id],
    remove: () => batchDeleteClusterProfiles([record.id]),
  })
}
function formatDateTime(value) {
  return value ? formatTimeWithTimezone(value, store.state.user?.timezone || 'Asia/Shanghai') : '-'
}
function controlLoadingKey(deploymentId, action) {
  return `${deploymentId}:${action}`
}
function isControlLoading(deploymentId, action) {
  return Boolean(deploymentControlLoading[controlLoadingKey(deploymentId, action)])
}
function isDeploymentBusy(deploymentId) {
  return ['start', 'stop', 'status'].some((action) => isControlLoading(deploymentId, action))
}
async function runApplicationControl(record, action) {
  if (!canUpdate.value) return
  const loadingKey = controlLoadingKey(record.id, action)
  deploymentControlLoading[loadingKey] = true
  try {
    const response = await controlApplicationDeployment(record.id, action)
    const data = response?.data?.data || {}
    const actionLabel = { start: '启动', stop: '停止', status: '状态' }[action]
    if (action === 'status') {
      await reload(false)
      Modal.info({
        title: `${record.instance_name} - 应用状态`,
        content: `${runtimeStatusMap[data.runtime_status]?.label || '未知'}${data.output ? `：${data.output}` : ''}`,
        okText: '关闭',
      })
    } else {
      message.success(`${record.instance_name} ${actionLabel}成功`)
      try {
        const statusResponse = await controlApplicationDeployment(record.id, 'status')
        const statusData = statusResponse?.data?.data || {}
        const expectedStatus = action === 'start' ? 'running' : 'stopped'
        if (statusData.runtime_status !== expectedStatus) {
          message.warning(
            `${actionLabel}命令成功，但状态复查为${runtimeStatusMap[statusData.runtime_status]?.label || '未知'}`,
          )
        }
      } catch {
        message.warning(`${actionLabel}命令成功，但自动状态复查失败`)
      }
      await reload(false)
    }
  } finally {
    delete deploymentControlLoading[loadingKey]
  }
}
function confirmApplicationControl(record, action) {
  if (!canUpdate.value) return
  const actionLabel = action === 'start' ? '启动' : '停止'
  Modal.confirm({
    title: `确认${actionLabel}应用`,
    content: `${record.application_name} / ${record.instance_name} / ${record.host_name || record.host_ip}`,
    okText: `确认${actionLabel}`,
    cancelText: '取消',
    okButtonProps: action === 'stop' ? { danger: true } : {},
    onOk: () => runApplicationControl(record, action),
  })
}
function confirmDeleteApplication(record) {
  confirmDelete({
    title: '确认删除应用',
    summary: '应用版本和未被保护的关联资产将一并删除。',
    items: [`应用: ${record.name}`],
    remove: () => batchDeleteApplication([record.id]),
    successMessage: '应用删除成功',
  })
}
function confirmDeleteDeployment(record) {
  confirmDelete({
    title: '确认删除部署实例',
    summary: '仅删除该主机上的实例登记，不会删除应用版本或部署模板。',
    items: [`${record.application_name} / ${record.instance_name} / ${record.host_ip}`],
    remove: () => batchDeleteApplicationDeployments([record.id]),
    successMessage: '部署实例删除成功',
  })
}

function pauseWorkspacePolling() {
  workspaceActive = false
  stopRuntimePolling()
}
useKeepAliveRefreshLifecycle(
  () => {
    workspaceActive = true
    if (activeTab.value === 'deployments') startRuntimePolling()
  },
  pauseWorkspacePolling,
)

watch(activeTab, (nextTab) => {
  stopRuntimePolling()
  void loadActiveTab(nextTab)
})

watch(() => props.serviceScope, () => {
  stopRuntimePolling()
  cancel()
  appliedKeyword.value = keyword.value
  // 业务系统详情/增删改已改由服务树页面接管，这里只剩下部署实例这一个下钻目标。
  const targetTab = 'deployments'
  if (activeTab.value !== targetTab) {
    activeTab.value = targetTab
    return
  }
  void reload(true).then(() => {
    if (activeTab.value === 'deployments') startRuntimePolling()
  })
}, { deep: true })

onMounted(async () => {
  await reload(true)
  if (activeTab.value === 'deployments') startRuntimePolling()
})
onBeforeUnmount(pauseWorkspacePolling)
</script>

<style scoped>
.application-workspace { padding: 0 2px; }
.workspace-body { display: flex; align-items: flex-start; gap: 12px; }
.workspace-main { flex: 1; min-width: 0; }
.tools { margin-bottom: 16px; }
.right-tools { display: flex; justify-content: flex-end; }
.secondary { color: rgba(0, 0, 0, 0.45); font-size: 12px; }
.runtime-status-line { display: inline-flex; align-items: center; gap: 6px; }
.runtime-error-detail { color: #d48806; cursor: help; }
</style>
