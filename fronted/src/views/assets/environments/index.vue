<template>
  <section class="environment-page">
    <a-row :gutter="12" class="tools">
      <a-col flex="360px"><a-input-search :value="keyword" placeholder="搜索环境、编码" allow-clear enter-button @update:value="value => { keyword = value; schedule(value) }" @search="submitNow" /></a-col>
      <a-col flex="auto" class="right-tools">
        <a-space>
          <a-button v-permission="'assets:applications:create'" size="large" @click="openEnvironment()"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" /><span>&nbsp;新增环境</span></a-button>
          <a-tooltip title="刷新"><a-button type="primary" ghost :loading="loading" @click="submitNow"><FontAwesomeIcon :icon="['fas', 'arrows-rotate']" /><span>&nbsp;刷新</span></a-button></a-tooltip>
        </a-space>
      </a-col>
    </a-row>
    <a-table row-key="id" :columns="columns" :data-source="environments" :loading="loading" :pagination="false" size="small" :locale="tableLocale" :scroll="{ x: 1200 }">
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'enabled'"><EnabledSwitch v-model:checked="record.enabled" :endpoint="`assets/business-environments/${record.id}/`" permission="assets:applications:update" /></template>
        <template v-else-if="column.key === 'action'"><a-space>
          <AssetFormAction @open="openEnvironment(record, $event)" />
          <a-tooltip title="删除"><a-button v-permission="'assets:applications:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDelete(record)"><FontAwesomeIcon :icon="['fas', 'trash-can']" /></a-button></a-tooltip>
        </a-space></template>
      </template>
    </a-table>
    <BusinessEnvironmentDialog :read-only="dialogReadOnly || (selectedId ? !canUpdate : !canCreate)" :open="dialogOpen" :environment-id="selectedId" @update:open="dialogOpen = $event" @saved="loadEnvironments" />
  </section>
</template>

<script setup>
import AssetFormAction from '../application/components/AssetFormAction.vue'
import { canView, canCreate, canUpdate, canDelete } from '../application/components/assetPermissions'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { tableLocale } from '@/util/tableStyle'
import { useListFilter } from '@/util/listFilter'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { batchDeleteBusinessEnvironments, getBusinessEnvironmentList } from '@/api/assets/application'
import BusinessEnvironmentDialog from '../application/components/BusinessEnvironmentDialog.vue'

const environments = ref([])
const keyword = ref('')
const loading = ref(false)
const dialogReadOnly = ref(false)
const dialogOpen = ref(false)
const selectedId = ref(null)
const columns = [
  { title: '环境名称', dataIndex: 'name', key: 'name', width: 220 },
  { title: '环境编码', dataIndex: 'code', key: 'code', width: 180 },
  { title: '顺序', dataIndex: 'order', key: 'order', width: 100 },
  { title: '负责人', dataIndex: 'owner', key: 'owner', width: 180 },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '备注', dataIndex: 'remark', key: 'remark', width: 260 },
  { title: '操作', key: 'action', fixed: 'right', width: 120 },
]
const { schedule, submitNow } = useListFilter(loadEnvironments)
let listSequence = 0
async function loadEnvironments() {
  const sequence = ++listSequence
  loading.value = true
  try {
    const response = await getBusinessEnvironmentList({ page: 1, page_size: 1000, search: keyword.value })
    if (sequence === listSequence) environments.value = response?.data?.data?.results || []
  } finally {
    if (sequence === listSequence) loading.value = false
  }
}
function openEnvironment(record = null, readOnly = false) {
  if (record ? !canView.value : !canCreate.value) return
  dialogReadOnly.value = readOnly
  selectedId.value = record?.id || null
  dialogOpen.value = true
}
function confirmDelete(record) {
  if (!canDelete.value) return
  openDeleteConfirm({
    title: '删除环境',
    summary: '仍被逻辑服务或部署实例引用的环境不能删除。',
    items: [record.name || record.code || record.id],
    onConfirm: async () => {
      if (!canDelete.value) return
      await batchDeleteBusinessEnvironments([record.id])
      message.success('删除成功')
      await loadEnvironments()
    },
  })
}
onMounted(loadEnvironments)
</script>
