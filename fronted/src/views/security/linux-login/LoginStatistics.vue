<template>
  <p v-if="scope" class="login-stat-note">
    账号 <strong>{{ scope.account }}</strong> 在主机 <strong>{{ scope.host }}</strong> 的 SSH 登录统计
    <span v-if="scope.source_ip">（来源 IP：{{ scope.source_ip }}）</span><br />
    {{ binLabel(scope) }}
  </p>
  <div class="login-stat-summary">
    <div v-for="{ title, count, result } in summary" :key="title">
      <a-statistic :title="title" :value="count">
        <template #formatter>
          <a href="#" :aria-label="`查看${title}明细`" @click.prevent="emit('details', { result })">{{ count }}</a>
        </template>
      </a-statistic>
    </div>
  </div>
  <p class="login-stat-note">只统计已入库的 SSH 认证事件，不代表独立连接或在线会话。</p>
  <a-empty v-if="!data.success && !data.failure" description="当前范围没有已入库的 SSH 认证事件" />
  <template v-else>
    <a-card title="认证趋势" size="small">
      <div class="login-stat-trend">
        <table>
          <thead><tr><th scope="col">时间段</th><th scope="col">成功</th><th scope="col">失败</th></tr></thead>
          <tbody>
            <tr v-for="bin in data.trend" :key="bin.from">
              <th scope="row">
                <a v-if="Date.parse(bin.from) < Date.parse(bin.to)" href="#" @click.prevent="emit('details', binRange(bin))">{{ binLabel(bin) }}</a>
                <span v-else>{{ binLabel(bin) }}</span>
              </th>
              <td>
                <a-progress :percent="percent(bin.success)" :show-info="false" size="small" status="success" />
                {{ bin.success }}
              </td>
              <td>
                <a-progress :percent="percent(bin.failure)" :show-info="false" size="small" status="exception" />
                {{ bin.failure }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </a-card>
    <div class="login-stat-ranks">
      <a-card v-for="{ title, rows, field } in ranks" :key="field" :title="title" size="small">
        <a-empty v-if="!rows.length" description="没有可排序的失败事件" />
        <ol v-else class="login-stat-rank">
          <li v-for="row in rows" :key="row.key">
            <a href="#" @click.prevent="emit('details', { result: 'failure', [field]: row.key })">{{ row.label }}</a>
            <span>{{ row.count }}</span>
          </li>
        </ol>
      </a-card>
    </div>
  </template>
</template>

<script setup>
import { computed } from 'vue'
import { formatTimeWithTimezone } from '@/util/timezone'

const props = defineProps({ data: { type: Object, required: true }, scope: Object, timezone: { type: String, required: true } })
const emit = defineEmits(['details'])
const summary = computed(() => [
  { title: '认证事件总数', count: props.data.success + props.data.failure },
  { title: '认证成功', count: props.data.success, result: 'success' },
  { title: '认证失败', count: props.data.failure, result: 'failure' },
])
const ranks = computed(() => [
  { title: '失败来源 IP Top 10', rows: props.data.source_ips, field: 'ip' },
  { title: '失败目标主机 Top 10', rows: props.data.hosts, field: 'host' },
])
const peak = computed(() => Math.max(1, ...props.data.trend.flatMap(({ success, failure }) => [success, failure])))
const percent = (count) => 100 * count / peak.value
const binRange = ({ from, to }) => ({ from, to })
const binLabel = ({ from, to }) => [from, to].map((time) => formatTimeWithTimezone(time, props.timezone)).join(' ～ ')
</script>

<style scoped>
.login-stat-summary, .login-stat-ranks { display: grid; gap: 12px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); }
.login-stat-ranks { margin-top: 12px; }
.login-stat-note { margin: 12px 0; }
.login-stat-trend { max-height: 360px; overflow: auto; }
.login-stat-trend table { width: 100%; min-width: 570px; }
.login-stat-trend th, .login-stat-trend td { padding: 4px 8px; text-align: left; }
.login-stat-trend th[scope='row'] { font-weight: normal; }
.login-stat-trend td { width: 25%; }
.login-stat-rank { margin: 0; padding-inline-start: 24px; }
.login-stat-rank li span { float: right; margin-inline-start: 8px; }
</style>
