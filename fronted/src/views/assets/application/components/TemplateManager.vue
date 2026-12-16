<template>
  <a-card :title="`${application?.name || '应用'} - 部署模板管理`">
    <a-alert v-if="loadError" type="error" show-icon :message="loadError" />
    <div v-if="application" class="template-manager-content">
      <div class="template-manager-toolbar">
        <a-input-search :value="keyword" placeholder="搜索部署模板名称" allow-clear
          @update:value="value => { keyword = value; schedule(value) }" @search="submitNow" />
        <a-button v-permission="'assets:applications:create'" type="primary" @click="openCreate">
          <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
          <span>&nbsp;新增模板</span>
        </a-button>
      </div>

      <a-table
        row-key="id"
        size="small"
        :columns="columns"
        :data-source="templates"
        :loading="loading"
        :pagination="pagination"
        @change="changePage"
        :scroll="{ x: 1200 }"
        :locale="tableLocale"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'control_type'">
            <a-tag :color="controlTypeColors[record.control_type]">{{ controlTypeLabels[record.control_type] || record.control_type }}</a-tag>
          </template>
          <template v-else-if="column.key === 'service_count'">
            <a-tooltip :title="record.service_count ? '已被逻辑服务引用，需先解除引用才能删除' : '无逻辑服务引用，可直接删除'">
              <a-tag :color="record.service_count ? 'blue' : 'default'">{{ record.service_count ?? 0 }}</a-tag>
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <EnabledSwitch v-model:checked="record.enabled" :endpoint="`assets/application-deployment-templates/${record.id}/`" permission="assets:applications:update" />
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space>
              <ViewRecordButton v-if="canView && !canUpdate" data-view-template @click="openView(record)" />
              <a-tooltip v-if="canView && canUpdate" title="编辑">
                <a-button v-permission="'assets:applications:update'" size="small" type="primary" @click="openEdit(record)">
                  <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
                </a-button>
              </a-tooltip>
              <a-tooltip title="复制">
                <a-button v-permission="'assets:applications:create'" size="small" @click="openCopy(record)">
                  <FontAwesomeIcon :icon="['fas', 'copy']" />
                </a-button>
              </a-tooltip>
              <a-tooltip title="删除">
                <a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDelete(record)">
                  <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                </a-button>
              </a-tooltip>
            </a-space>
          </template>
        </template>
      </a-table>
    </div>
  </a-card>

  <TemplateDialog
    :open="templateDialogOpen"
    :template-id="selectedTemplateId"
    :copy-from-id="selectedTemplateCopyId"
    :read-only="templateReadOnly || (!!selectedTemplateId && !canUpdate)"
    :initial-application-id="applicationId"
    @update:open="templateDialogOpen = $event"
    @saved="handleTemplateSaved"
  />
</template>

<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { canCreate, canDelete, canView, canUpdate } from './assetPermissions'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import { onDeactivated, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { useListFilter } from '@/util/listFilter'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import {
  batchDeleteApplicationDeploymentTemplates,
  getApplicationById,
  getApplicationDeploymentTemplateList,
} from '@/api/assets/application'
import TemplateDialog from './TemplateDialog.vue'

const props = defineProps({
  applicationId: { type: Number, required: true },
})

const controlTypeLabels = { systemd: 'Systemd', command: '命令行', external_ha: '外部 HA', docker: 'Docker', docker_compose: 'Docker Compose' }
const controlTypeColors = { systemd: 'blue', command: 'orange', external_ha: 'gold', docker: 'cyan', docker_compose: 'geekblue' }
const columns = [
  { title: '模板名称', dataIndex: 'name', key: 'name', width: 200 },
  { title: '控制方式', key: 'control_type', width: 130 },
  { title: '关联逻辑服务', key: 'service_count', width: 120 },
  { title: '运行用户', dataIndex: 'run_user', key: 'run_user', width: 120 },
  { title: 'App Home', dataIndex: 'app_home', key: 'app_home', width: 260 },
  { title: '状态', key: 'enabled', width: 90 },
  { title: '备注', dataIndex: 'remark', key: 'remark', width: 200 },
  { title: '操作', key: 'action', width: 220, fixed: 'right' },
]
const templates = ref([])
const application = ref(null)
const keyword = ref('')
const loadError = ref('')
const pagination = reactive(createPagination(0, 20))
const loading = ref(false)
const templateDialogOpen = ref(false)
const selectedTemplateId = ref(null)
const selectedTemplateCopyId = ref(null)
const templateReadOnly = ref(false)

let listSequence = 0
let appliedSearch = ''
const { schedule, submitNow } = useListFilter(() => {
  appliedSearch = keyword.value.trim()
  pagination.current = 1
  return loadTemplates()
})

async function loadTemplates() {
  const sequence = ++listSequence
  loading.value = true
  loadError.value = ''
  try {
    const response = await getApplicationDeploymentTemplateList({
      application: props.applicationId, search: appliedSearch, page: pagination.current, page_size: pagination.pageSize,
    })
    if (sequence !== listSequence) return
    const { results, count } = response.data.data
    templates.value = results
    pagination.total = count
  } catch (error) {
    if (sequence === listSequence) {
      templates.value = []
      pagination.total = 0
      loadError.value = error?.response?.data?.msg || error?.message || '部署模板加载失败'
    }
  } finally {
    if (sequence === listSequence) loading.value = false
  }
}

function changePage(page) {
  pagination.current = page.current
  pagination.pageSize = page.pageSize
  return loadTemplates()
}

function openCreate() {
  if (!canCreate.value) return
  templateReadOnly.value = false
  selectedTemplateId.value = null
  selectedTemplateCopyId.value = null
  templateDialogOpen.value = true
}
function openEdit(record) {
  if (!canView.value || !canUpdate.value) return
  templateReadOnly.value = false
  selectedTemplateId.value = record.id
  selectedTemplateCopyId.value = null
  templateDialogOpen.value = true
}
function openCopy(record) {
  if (!canView.value || !canCreate.value) return
  templateReadOnly.value = false
  selectedTemplateId.value = null
  selectedTemplateCopyId.value = record.id
  templateDialogOpen.value = true
}
function openView(record) {
  if (!canView.value) return
  templateReadOnly.value = true
  selectedTemplateId.value = record.id
  selectedTemplateCopyId.value = null
  templateDialogOpen.value = true
}

async function handleTemplateSaved() {
  await loadTemplates()
}

function confirmDelete(record) {
  if (!canDelete.value) return
  openDeleteConfirm({
    title: '确认删除部署模板',
    summary: '已被逻辑服务引用的模板不能删除；未被引用的模板连同其端口/路径/日志定义等子项一起删除。',
    items: [`${application.value?.name || '应用'} / ${record.name}`],
    onConfirm: async () => {
      if (!canDelete.value) return
      const response = await batchDeleteApplicationDeploymentTemplates([record.id])
      // 批删接口是"逐条汇总、HTTP 仍 200"，必须看每条 ok：
      // 模板被引用/删除受外键保护时后端返回 ok:false，不看就会把失败当成功。
      const failed = (response?.data?.data?.results || []).find((item) => item.id === record.id && item.ok === false)
      if (failed) {
        message.error(failed.message || '部署模板删除失败')
        return
      }
      message.success('部署模板删除成功')
      if (templates.value.length === 1 && pagination.current > 1) pagination.current--
      await loadTemplates()
    },
  })
}

onMounted(async () => {
  try {
    const response = await getApplicationById(props.applicationId)
    application.value = response.data.data
  } catch (error) {
    loadError.value = error?.response?.data?.msg || error?.message || '应用加载失败'
    return
  }
  await loadTemplates()
})
onDeactivated(() => { templateDialogOpen.value = false })
</script>

<style scoped>
.template-manager-toolbar {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}
.template-manager-toolbar :deep(.ant-input-search) { max-width: 360px; }
</style>
