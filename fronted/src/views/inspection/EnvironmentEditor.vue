<template>
  <section :aria-label="label">
    <div class="environment-heading">
      <span>{{ label }}（{{ entries.length }}）</span>
      <a-button v-if="!readOnly" :size="isCheck ? 'small' : 'large'" @click="entries.push({ name: '', value: '' })">
        <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加变量
      </a-button>
    </div>
    <div class="environment-hint">
      {{ isCheck
        ? '仅注入本检查项的所有采集命令。引用组共享变量时直接选择同名变量，不支持别名。'
        : '共享变量须由检查项显式引用才会注入命令。密码由任务绑定授权时选择，不在巡检组中填写。' }}
      固定值可留空，留空表示空字符串。
    </div>
    <div v-for="(entry, index) in entries" :key="index" class="environment-row">
      <a-select
        :value="isReference(entry) ? referenceKey : 'literal'"
        aria-label="变量来源"
        :options="sourceOptions"
        :disabled="readOnly"
        :getPopupContainer="getPopupContainer"
        @change="(source) => changeSource(index, source)"
      />
      <a-select
        v-if="isCheck && isReference(entry)"
        v-model:value="entry.name"
        aria-label="引用组共享变量"
        placeholder="选择同名共享变量"
        :options="sharedOptions"
        :disabled="readOnly"
        :getPopupContainer="getPopupContainer"
        show-search
        option-filter-prop="label"
      />
      <a-input v-else v-model:value="entry.name" :readonly="readOnly" aria-label="变量名" placeholder="变量名，如 LC_ALL" />
      <a-tooltip v-if="!readOnly" title="删除" placement="top">
        <a-button class="delBtn" size="small" type="primary" danger @click="confirmRemove(entry, index)">
          <FontAwesomeIcon :icon="['fas', 'trash-can']" />
        </a-button>
      </a-tooltip>
      <div class="environment-value">
        <a-textarea
          v-if="!isReference(entry)"
          v-model:value="entry.value"
          :readonly="readOnly"
          aria-label="固定值"
          placeholder="非敏感固定值"
          :auto-size="{ minRows: 2, maxRows: 4 }"
        />
        <span v-else class="environment-hint">{{ isCheck ? '由巡检组提供' : '由任务绑定授权提供' }}</span>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed } from 'vue'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { resolvePopupContainerByContext } from '@/util/popupContainer'

const props = defineProps({
  readOnly: Boolean,
  sharedEntries: Array,
  allowCredential: Boolean,
})
const entries = defineModel('entries', { type: Array, required: true })
const isCheck = computed(() => props.sharedEntries !== undefined)
const label = computed(() => isCheck.value ? '检查项环境变量' : '组共享环境变量')
const referenceKey = computed(() => isCheck.value ? 'shared' : 'credential')
const isReference = (entry) => entry[referenceKey.value] === true
const sourceOptions = computed(() => [
  { value: 'literal', label: '固定值' },
  ...(isCheck.value || props.allowCredential || props.readOnly
    ? [{ value: referenceKey.value, label: isCheck.value ? '引用组共享变量' : '应用密码凭据' }]
    : []),
])
const sharedOptions = computed(() => {
  const options = new Map()
  for (const { name, credential } of props.sharedEntries || []) {
    const value = name?.trim()
    if (value) options.set(value, { value, label: credential ? `${value}（应用密码凭据）` : value })
  }
  return [...options.values()]
})
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)

function changeSource(index, source) {
  const { name } = entries.value[index]
  // Switching source discards the inactive field so a reference can never carry a literal.
  if (source === 'literal') entries.value[index] = { name: name ?? '', value: '' }
  else if (source === 'credential') entries.value[index] = { name, credential: true }
  else {
    const sameName = sharedOptions.value.find(({ value }) => value === name?.trim())
    entries.value[index] = { name: sameName?.value, shared: true }
  }
}

function confirmRemove(entry, index) {
  const list = entries.value
  openDeleteConfirm({
    title: '删除环境变量',
    items: [entry.name?.trim() || `变量 ${index + 1}`],
    onConfirm: () => {
      const currentIndex = list.indexOf(entry)
      if (currentIndex >= 0) list.splice(currentIndex, 1)
    },
  })
}
</script>

<style scoped>
.environment-heading { display: flex; align-items: center; justify-content: space-between; font-weight: 600; margin: 4px 0 12px; }
.environment-hint { color: rgba(0, 0, 0, .65); font-size: 12px; margin-bottom: 8px; }
.environment-row { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 2fr) auto; gap: 8px; align-items: center; margin-bottom: 12px; }
.environment-value { grid-column: 1 / -1; }
@media (max-width: 900px) {
  .environment-row { grid-template-columns: minmax(0, 1fr); }
  .environment-row > button { justify-self: start; }
}
</style>
