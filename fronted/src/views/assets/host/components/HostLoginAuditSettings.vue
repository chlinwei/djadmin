<template>
    <a-form-item label="SSH 登录审计">
        <a-spin :spinning="loading">
            <a-alert v-if="loadError" type="error" show-icon message="无法读取登录审计设置" :description="loadError">
                <template #action><a-button size="small" @click="load">重试</a-button></template>
            </a-alert>
            <a-space v-else-if="settings" direction="vertical">
                <a-tag :color="settings.applied && !statusUnknown ? (settings.enabled ? 'green' : 'default') : 'orange'">
                    {{ statusUnknown ? '当前状态未知' : settings.applied ? (settings.enabled ? '已开启' : '未开启') : `Agent 未确认（计划${settings.enabled ? '开启' : '停用'}）` }}
                </a-tag>
                <a-space>
                    <a-switch v-model:checked="enabled" :disabled="!canConfigure || saving" aria-label="启用 SSH 登录审计" />
                    <a-select v-model:value="tierId" :options="tiers" :getPopupContainer="getPopupContainer"
                        :disabled="!canConfigure || !enabled || saving" aria-label="登录审计保留档位"
                        placeholder="选择保留档位" class="login-audit-tier" />
                </a-space>
                <a-alert v-if="saveError" type="error" show-icon message="登录审计设置未确认保存" :description="saveError" />
                <FilebeatMainConfigLink v-if="saveError" />
            </a-space>
        </a-spin>
    </a-form-item>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import FilebeatMainConfigLink from '@/components/FilebeatMainConfigLink.vue'
import { getLinuxLoginSettings, updateLinuxLoginSettings } from '@/api/linuxLogin'
import { canConfigureLinuxLogin } from '@/util/linuxLoginPermissions'
import { resolvePopupContainerByContext } from '@/util/popupContainer'

const props = defineProps({ hostId: { type: Number, required: true } })
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const canConfigure = computed(canConfigureLinuxLogin)
const settings = ref(null)
const enabled = ref(false)
const tierId = ref()
const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const saveError = ref('')
const statusUnknown = ref(false)
const tiers = computed(() => {
    if (!settings.value) return []
    const options = settings.value.tiers.map(({ id, code, name }) => ({ value: id, label: name || code }))
    const current = settings.value.tier_id
    if (current && !options.some(({ value }) => value === current)) {
        options.push({ value: current, label: `档位 #${current}（不可选）`, disabled: true })
    }
    return options
})
const needsSave = computed(() => Boolean(canConfigure.value && settings.value &&
    (Boolean(saveError.value) || !settings.value.applied || enabled.value !== settings.value.enabled ||
        (enabled.value && tierId.value !== settings.value.tier_id))))

function validate() {
    if (!needsSave.value) return true
    if (!enabled.value || tiers.value.some((option) => option.value === tierId.value && !option.disabled)) return true
    saveError.value = '开启登录审计时请选择有效的保留档位'
    return false
}

function applySettings(data) {
    settings.value = data
    statusUnknown.value = false
    enabled.value = data.enabled
    tierId.value = data.tier_id || undefined
}

async function load() {
    if (loading.value) return
    loading.value = true
    loadError.value = ''
    try {
        applySettings(await getLinuxLoginSettings(props.hostId))
    } catch (error) {
        loadError.value = error.message || '请稍后重试'
    } finally {
        loading.value = false
    }
}

async function save() {
    if (!needsSave.value) return true
    if (saving.value || !validate()) return false
    saving.value = true
    saveError.value = ''
    try {
        const data = await updateLinuxLoginSettings(props.hostId, {
            enabled: enabled.value,
            tier_id: enabled.value ? tierId.value : 0,
        })
        applySettings(data)
        return data.applied === true
    } catch (error) {
        saveError.value = error.message || '请稍后重试'
        // A timeout can follow reservation or even confirmation; reload status without discarding the draft.
        try {
            settings.value = await getLinuxLoginSettings(props.hostId)
            statusUnknown.value = false
        } catch {
            statusUnknown.value = true
            saveError.value += '；无法读取当前状态，请稍后重试'
        }
        return false
    } finally {
        saving.value = false
    }
}

onMounted(load)
defineExpose({ needsSave, validate, save })
</script>

<style scoped>
.login-audit-tier { min-width: 180px; }
</style>
