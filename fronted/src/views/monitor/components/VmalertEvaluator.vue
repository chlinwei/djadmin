<template>
  <a-card title="vmalert 评估器">
    <a-alert v-if="runtimeError" type="warning" show-icon :message="runtimeError" />
    <a-space role="status" aria-label="评估器状态">
      <span>评估器状态</span>
      <a-tag :color="evaluatorStatus.color">{{ evaluatorStatus.text }}</a-tag>
    </a-space>
    <a-descriptions v-if="runtime" :column="1" size="small">
      <a-descriptions-item label="存储目录">
        <code>{{ runtime.process.store_dir }}</code>
      </a-descriptions-item>
      <a-descriptions-item label="已请求版本">{{ runtime.process.requested || '未启用' }}</a-descriptions-item>
      <a-descriptions-item label="运行版本">{{ runtime.process.healthy ? runtime.process.running : '未就绪' }}</a-descriptions-item>
      <a-descriptions-item label="已发布规则版本">{{ runtime.published_version || '未发布' }}</a-descriptions-item>
      <a-descriptions-item label="加载状态">
        {{ runtime.loaded ? '已加载' : runtime.published_version ? '待加载或未确认' : '未发布' }}
      </a-descriptions-item>
    </a-descriptions>
    <a-space wrap>
      <a-upload v-if="canOperate" accept=".tar.gz" :show-upload-list="false" :before-upload="upload">
        <a-button :loading="busy === 'upload'">上传 vmalert 安装包</a-button>
      </a-upload>
      <a-button v-if="canActivate" :loading="busy === 'activate'" @click="confirmActivate">启用版本</a-button>
      <span v-if="uploadedDigest">已上传：{{ uploadedDigest }}</span>
      <a-button :loading="loading" @click="load">刷新</a-button>
    </a-space>
    <div v-if="busy === 'upload'">
      <a-progress v-if="uploadPercent !== null" :percent="uploadPercent" status="active" />
      <span role="status">{{ uploadPercent === 100 ? '传输完成，正在等待后端校验并保存…' : '正在上传安装包…' }}</span>
    </div>
  </a-card>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { activateVmalertPackage, getVmalertStatus, uploadVmalertPackage } from '@/api/monitor'
import { checkPermission } from '@/directives/permission/permission'

const props = defineProps({ active: { type: Boolean, default: true } })
const canOperate = computed(() => checkPermission('monitor:update') && checkPermission('monitor:execute'))
const runtime = ref(null)
const runtimeError = ref('')
const uploadedDigest = ref('')
const requestedDigest = ref('')
const canActivate = computed(() => canOperate.value && !!uploadedDigest.value && uploadedDigest.value !== requestedDigest.value)
const uploadPercent = ref(null)
const loading = ref(false)
const busy = ref('')
const evaluatorStatus = computed(() => {
  const process = runtime.value?.process
  const requested = requestedDigest.value
  if (!process && runtimeError.value) return { text: '无法读取状态', color: 'red' }
  if (!requested) return process ? { text: '未启用', color: 'default' } : { text: '读取中', color: 'blue' }
  if (process?.healthy && process.running === requested) return { text: '运行中', color: 'green' }
  if (process?.failed === requested) {
    return { text: '启动失败', color: 'red', warning: '请求版本启动失败，请检查评估器日志' }
  }
  return { text: '已请求启用，等待就绪', color: 'orange' }
})
let loadSequence = 0
const errorText = (error) => error?.response?.data?.msg || error?.message || '操作失败'

async function load() {
  const sequence = ++loadSequence
  loading.value = true
  runtimeError.value = ''
  try {
    const { data } = await getVmalertStatus()
    if (sequence !== loadSequence) return
    requestedDigest.value = data.data.process.requested || ''
    runtime.value = data.data
    runtimeError.value = runtime.value.runtime_error || evaluatorStatus.value.warning || ''
  } catch (error) {
    if (sequence !== loadSequence) return
    runtime.value = null
    runtimeError.value = errorText(error)
  } finally {
    if (sequence === loadSequence) loading.value = false
  }
}

async function perform(action, request, onSuccess) {
  if (busy.value) return
  busy.value = action
  try {
    const { data } = await request()
    onSuccess(data.data)
  } catch (error) {
    message.error(errorText(error))
  } finally {
    busy.value = ''
  }
}

function upload(file) {
  if (!canOperate.value || busy.value) return false
  uploadPercent.value = null
  perform('upload', () => uploadVmalertPackage(file, ({ loaded, total }) => {
    if (total > 0) uploadPercent.value = Math.min(100, Math.floor(loaded * 100 / total))
  }), ({ digest }) => {
    uploadedDigest.value = digest
    message.success(digest === requestedDigest.value ? '安装包已上传，该版本已请求启用' : '安装包已上传，尚未启用')
  })
  return false
}

function confirmActivate() {
  if (!canActivate.value || busy.value) return
  const digest = uploadedDigest.value
  Modal.confirm({
    centered: true,
    title: '启用上传的版本并重启评估器？',
    okText: '确认启用',
    cancelText: '取消',
    onOk: () => canActivate.value && uploadedDigest.value === digest && perform('activate', () => activateVmalertPackage(digest), () => {
      requestedDigest.value = digest
      message.success('已请求启用，请刷新查看进程状态')
      load()
    }),
  })
}

watch(() => props.active, (active) => {
  if (active) load()
}, { immediate: true })
</script>
