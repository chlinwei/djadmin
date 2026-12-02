<template>
    <div class="host-statistics-page">
        <a-card :bordered="false" class="page-header">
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

            <a-alert
                type="info"
                show-icon
                message="统计口径"
                description="按主机最近一次采集并保存的信息统计；未采集或无法识别的字段会计入“未知”。此页不表示历史版本变化。"
                class="scope-alert"
            />
        </a-card>

        <a-alert v-if="errorMessage" type="error" show-icon :message="errorMessage" class="load-error" />

        <a-spin :spinning="loading">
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
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { getHostStatistics } from '@/api/assets/host'

const router = useRouter()
const loading = ref(false)
const errorMessage = ref('')
const statistics = ref({
    total_hosts: 0,
    recognized_os_hosts: 0,
    os_versions: [],
    kernels: [],
    architectures: [],
    agent_versions: [],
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
    loading.value = true
    errorMessage.value = ''
    try {
        const response = await getHostStatistics()
        const data = response?.data?.data
        if (!data
            || !Number.isFinite(Number(data.total_hosts))
            || !Number.isFinite(Number(data.recognized_os_hosts))
            || !Array.isArray(data.os_versions)
            || !Array.isArray(data.kernels)
            || !Array.isArray(data.architectures)
            || !Array.isArray(data.agent_versions)) {
            throw new Error('主机统计接口返回格式无效')
        }
        statistics.value = data
    } catch (error) {
        errorMessage.value = error?.response?.data?.msg || error?.message || '主机统计加载失败'
    } finally {
        loading.value = false
    }
}

onMounted(loadStatistics)
</script>

<style scoped>
.host-statistics-page {
    padding: 16px;
}

.page-header {
    margin-bottom: 16px;
}

.scope-alert {
    margin-top: 8px;
}

.load-error {
    margin-bottom: 16px;
}

.summary-row {
    margin-bottom: 16px;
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
