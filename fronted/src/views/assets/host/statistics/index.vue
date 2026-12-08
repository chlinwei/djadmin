<template>
    <div class="host-statistics-page">
        <a-card :bordered="false" :body-style="{ display: 'none' }" class="page-header">
            <template #title>
                <a-space>
                    <FontAwesomeIcon :icon="['fas', 'chart-pie']" />
                    <span>主机统计</span>
                    <a-tag color="blue">当前画像</a-tag>
                </a-space>
            </template>
            <template #extra>
                <a-space>
                    <a-button :loading="loading" @click="loadStatistics">
                        <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" />
                        <span>&nbsp;刷新</span>
                    </a-button>
                    <a-button @click="router.push('/assets/hosts')">
                        <FontAwesomeIcon :icon="['fas', 'arrow-left']" />
                        <span>&nbsp;返回主机列表</span>
                    </a-button>
                </a-space>
            </template>
        </a-card>

        <div class="scope-filters">
            <a-select
                v-model:value="environment"
                aria-label="环境"
                placeholder="全部环境"
                :options="environmentOptions"
                :getPopupContainer="getPopupContainer"
                :virtual="false"
                allow-clear
                class="scope-filter"
                @change="loadStatistics"
            />
            <a-select
                v-model:value="groupId"
                aria-label="主机分组"
                placeholder="全部分组"
                :options="groupOptions"
                :getPopupContainer="getPopupContainer"
                :virtual="false"
                allow-clear
                class="scope-filter"
                @change="loadStatistics"
            />
        </div>

        <a-alert
            v-if="errorMessage"
            type="error"
            show-icon
            :message="errorMessage"
            :description="statistics ? '当前显示上次成功加载的统计。' : undefined"
            class="load-error"
        />

        <a-card v-if="loading && !statistics">
            <div role="status">正在加载主机统计…</div>
            <a-skeleton active :paragraph="{ rows: 2 }" />
        </a-card>
        <a-spin v-if="statistics" :spinning="loading">
            <a-row :gutter="[16, 16]" class="summary-row">
                <a-col :xs="24" :md="8">
                    <a-card>
                        <a-statistic title="纳管主机" :value="statistics.total_hosts" suffix="台" />
                    </a-card>
                </a-col>
                <a-col :xs="24" :md="8">
                    <a-card>
                        <a-statistic title="已识别操作系统" :value="statistics.recognized_os_hosts" suffix="台" />
                    </a-card>
                </a-col>
                <a-col :xs="24" :md="8">
                    <a-card>
                        <a-statistic title="操作系统未知" :value="unknownOSHosts" suffix="台" />
                    </a-card>
                </a-col>
            </a-row>

            <a-row :gutter="[16, 16]" class="summary-row">
                <a-col :span="24">
                    <a-card title="Agent 连接">
                        <a-row :gutter="[12, 12]">
                            <a-col v-for="item in agentStatuses" :key="item.key" :span="8">
                                <router-link
                                    v-if="item.link && item.count > 0"
                                    :to="{ path: '/assets/hosts', query: { ...scopeQuery, agent_status: item.key } }"
                                    class="status-link"
                                >{{ item.label }} {{ item.count }} 台</router-link>
                                <span v-else>{{ item.label }} {{ item.count }} 台</span>
                            </a-col>
                        </a-row>
                    </a-card>
                </a-col>
            </a-row>

            <a-row :gutter="[16, 16]">
                <a-col v-for="section in sections" :key="section.key" :xs="24" :xl="12">
                    <a-card :title="section.title" class="distribution-card">
                        <div v-if="section.rows.length" class="distribution-list">
                            <div v-for="row in section.rows" :key="row.key" class="distribution-row">
                                <div class="distribution-label" :title="row.label">{{ row.label }}</div>
                                <div
                                    class="distribution-track"
                                    role="progressbar"
                                    :aria-label="`${row.label}: ${row.count} 台`"
                                    :aria-valuenow="row.count"
                                    :aria-valuemin="0"
                                    :aria-valuemax="statistics.total_hosts"
                                >
                                    <div class="distribution-bar" :style="{ width: `${row.percent}%` }" />
                                </div>
                                <div class="distribution-count">{{ row.count }} 台</div>
                            </div>
                        </div>
                        <a-empty v-else description="暂无数据" />
                    </a-card>
                </a-col>
            </a-row>
        </a-spin>
    </div>
</template>

<script setup>
import { computed, onActivated, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { getHostStatistics } from '@/api/assets/host'
import { resolvePopupContainerByContext } from '@/util/popupContainer'

// Vue 热更新会用新组件定义覆盖运行时名称；保留与路由缓存名单一致的名称。
defineOptions({ name: 'view_assets_hosts_statistics' })

const router = useRouter()
const loading = ref(false)
const errorMessage = ref('')
const snapshot = ref(null)
const groupId = ref()
const environment = ref()
const groupOptions = ref([])
const environmentOptions = ref([])
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const scopeQuery = computed(() => ({
    ...(groupId.value ? { group_id: groupId.value } : {}),
    ...(environment.value ? { environment: environment.value } : {}),
}))
const scopeKey = computed(() => `${groupId.value || 0}:${environment.value || 0}`)
const statistics = computed(() => snapshot.value?.scope === scopeKey.value ? snapshot.value.data : null)
let requestId = 0

const agentStatuses = computed(() => {
    const { online, disconnected, never_connected } = statistics.value.agent_status
    return [
        { key: 'online', label: '在线', count: online, link: true },
        // 主机管理的「离线」包含所有没有当前会话的主机。
        { key: 'offline', label: '离线', count: disconnected + never_connected, link: true },
        { key: 'never_connected', label: '其中从未连接', count: never_connected },
    ]
})

const unknownOSHosts = computed(() => Math.max(
    0,
    statistics.value.total_hosts - statistics.value.recognized_os_hosts,
))

function sortedRows(rows, keyOf, labelOf) {
    const values = rows.map((row) => ({
        key: keyOf(row),
        label: labelOf(row),
        count: Number(row.count) || 0,
    }))
    const maxCount = Math.max(0, ...values.map((row) => row.count))
    return values
        .sort((left, right) => right.count - left.count || left.label.localeCompare(right.label))
        .map((row) => ({
            ...row,
            percent: maxCount ? Math.round((row.count / maxCount) * 100) : 0,
        }))
}

function kernelMajorMinor(version) {
    const match = String(version || '').match(/^(\d+\.\d+)(?:\.|$)/)
    return match ? match[1] : String(version || '未知')
}

const sections = computed(() => {
    const kernelsByVersion = new Map()
    for (const row of statistics.value.kernels) {
        const label = kernelMajorMinor(row.name)
        kernelsByVersion.set(label, (kernelsByVersion.get(label) || 0) + Number(row.count || 0))
    }

    return [
        {
            key: 'os',
            title: '操作系统版本',
            rows: sortedRows(
                statistics.value.os_versions,
                (row) => `${row.name}|${row.version}`,
                (row) => `${row.name} · ${row.version}`,
            ),
        },
        {
            key: 'kernel',
            title: '内核版本（主版本.次版本）',
            rows: sortedRows(
                [...kernelsByVersion].map(([name, count]) => ({ name, count })),
                (row) => row.name,
                (row) => row.name,
            ),
        },
        {
            key: 'architecture',
            title: 'CPU 架构',
            rows: sortedRows(
                statistics.value.architectures,
                (row) => row.name,
                (row) => row.name,
            ),
        },
        {
            key: 'agent',
            title: 'Agent 版本',
            rows: sortedRows(
                statistics.value.agent_versions,
                (row) => row.name,
                (row) => row.name,
            ),
        },
    ]
})

async function loadStatistics() {
    const currentRequest = ++requestId
    const scope = scopeKey.value
    loading.value = true
    errorMessage.value = ''
    try {
        const response = await getHostStatistics(scopeQuery.value)
        if (currentRequest !== requestId) return
        const data = response?.data?.data
        if (response?.data?.code !== 200) {
            throw new Error(response?.data?.msg || '主机统计加载失败')
        }
        if (!data
            || !Number.isFinite(Number(data.total_hosts))
            || !Number.isFinite(Number(data.recognized_os_hosts))
            || !Array.isArray(data.os_versions)
            || !Array.isArray(data.kernels)
            || !Array.isArray(data.architectures)
            || !Array.isArray(data.agent_versions)
            || !Array.isArray(data.groups)
            || !Array.isArray(data.environments)
            || !['online', 'disconnected', 'never_connected'].every((key) =>
                Number.isInteger(data.agent_status?.[key]) && data.agent_status[key] >= 0)) {
            throw new Error('主机统计接口返回格式无效')
        }
        groupOptions.value = data.groups.map(({ id, name }) => ({ value: id, label: name }))
        environmentOptions.value = data.environments.map(({ id, name }) => ({ value: id, label: name }))
        snapshot.value = { scope, data }
    } catch (error) {
        if (currentRequest !== requestId) return
        errorMessage.value = error?.response?.data?.msg || error?.message || '主机统计加载失败'
    } finally {
        if (currentRequest === requestId) loading.value = false
    }
}

function loadWhenVisible() {
    // 首次进入缓存页会同时触发 mounted 和 activated，不重复发请求。
    if (!loading.value) loadStatistics()
}

onMounted(loadWhenVisible)
onActivated(loadWhenVisible)
</script>

<style scoped>
.host-statistics-page {
    padding: 16px;
}

.page-header {
    margin-bottom: 16px;
}

.load-error {
    margin-bottom: 16px;
}

.summary-row {
    margin-bottom: 16px;
}

.scope-filters {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-bottom: 16px;
}

.scope-filter {
    width: 180px;
    max-width: 100%;
}

.status-link {
    font-weight: 600;
}

.distribution-card {
    min-height: 260px;
}

.distribution-list {
    display: flex;
    flex-direction: column;
    gap: 14px;
    max-height: 360px;
    overflow-y: auto;
    padding: 4px 2px;
}

.distribution-row {
    display: grid;
    grid-template-columns: minmax(110px, 1fr) minmax(80px, 2fr) 64px;
    align-items: center;
    gap: 12px;
}

.distribution-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.distribution-track {
    height: 10px;
    overflow: hidden;
    border-radius: 999px;
    background: #f0f0f0;
}

.distribution-bar {
    height: 100%;
    min-width: 2px;
    border-radius: inherit;
    background: linear-gradient(90deg, #1677ff, #69b1ff);
    transition: width 180ms ease;
}

.distribution-count {
    color: #595959;
    text-align: right;
    white-space: nowrap;
}

@media (max-width: 640px) {
    .host-statistics-page {
        padding: 8px;
    }

    .distribution-row {
        grid-template-columns: minmax(90px, 1fr) minmax(40px, 1.4fr) 56px;
        gap: 8px;
    }
}
</style>
