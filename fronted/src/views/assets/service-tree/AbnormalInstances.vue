<template>
  <a-card>
    <RouterLink :to="treeLocation(scope)">返回服务树</RouterLink>
    <a-alert v-if="hostError" type="warning" show-icon message="主机名称加载失败" :description="hostError" />
    <ServiceTreeNodeContent :scope="scope" :host-snapshots="hostSnapshots" abnormal-only @navigate="openDeployment" />
  </a-card>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { getHostList } from '@/api/assets/host'
import { checkPermission } from '@/directives/permission/permission'
import { fetchAllPages } from '@/util/fetchAllPages'
import { serviceTreeScopeQuery, useServiceTreeLocation } from '@/util/serviceTreeLocation'
import ServiceTreeNodeContent from './ServiceTreeNodeContent.vue'

const router = useRouter()
const scope = ref({ nodeType: 'all', nodeTitle: '全部业务' })
const hostSnapshots = ref([])
const hostError = ref('')
useServiceTreeLocation(scope, ref('info'), { panels: ['info'], label: '异常实例', readRootFilters: true })

function treeLocation(target) {
  return { path: '/assets/service-tree/index', query: serviceTreeScopeQuery(target) }
}

async function openDeployment(target) {
  try {
    await router.push(treeLocation(target))
  } catch (error) {
    message.error(error?.message || '无法打开部署实例')
  }
}

onMounted(async () => {
  if (!checkPermission('assets:hosts:view')) return
  try {
    hostSnapshots.value = await fetchAllPages(getHostList)
  } catch (error) {
    hostError.value = error?.response?.data?.msg || error?.message || '请刷新页面后重试'
  }
})
</script>
