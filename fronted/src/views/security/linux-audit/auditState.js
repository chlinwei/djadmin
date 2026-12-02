import dayjs from 'dayjs'
import { reactive } from 'vue'
import { formatTimeWithTimezone, toUtcQueryISOString } from '@/util/timezone'
import { toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'

export const accessOptions = [
  { value: 'w', label: '写入 (w)' },
  { value: 'a', label: '属性变更 (a)' },
  { value: 'wa', label: '写入和属性变更 (wa)' },
]

export const eventWindows = [
  { value: 15, label: '15 分钟' },
  { value: 60, label: '1 小时' },
  { value: 1440, label: '24 小时' },
]

export const auditAnchorFormat = 'YYYY-MM-DD HH:mm:ss'

export function auditRulePayload(form) {
  const name = form.name.trim()
  const { path, permissions } = form
  if (!name || [...name].length > 120 || name.includes('\0')) throw new Error('规则名称长度须为 1 至 120 字符，且不得包含空字符')
  // 不规范化用户输入：审计目标必须与用户明确填写的文件路径一致。
  if (path.length > 512 || !path.startsWith('/') || /[^A-Za-z0-9._/-]/.test(path) ||
      path.split('/').slice(1).some((part) => !part || part === '.' || part === '..')) {
    throw new Error('请输入一个绝对文件路径，不得包含空格、空路径段、点路径段或 Shell 特殊字符')
  }
  if (!accessOptions.some((option) => option.value === permissions)) throw new Error('请选择文件审计权限')
  return { name, path, permissions }
}

export function auditEventParams(key, minutes, { anchor, timezone, now = Date.now() } = {}) {
  if (!key || !eventWindows.some((window) => window.value === minutes)) throw new Error('请选择审计键和查询时间范围')
  let end = now
  if (anchor) {
    if (!anchor.isValid()) throw new Error('请输入有效的截止时间')
    const wallTime = anchor.format(auditAnchorFormat)
    let utc = toUtcQueryISOStringByUserTimezone(anchor, timezone)
    if (formatTimeWithTimezone(utc, timezone, auditAnchorFormat) !== wallTime) {
      // 时钟切换附近须按指定时区解析墙上时间，不能沿用浏览器时间对应的偏移。
      utc = toUtcQueryISOString(dayjs.tz(wallTime, timezone))
      if (formatTimeWithTimezone(utc, timezone, auditAnchorFormat) !== wallTime) {
        throw new Error('该截止时间在所选时区不存在，请调整后重试')
      }
    }
    end = Date.parse(utc)
    if (end > now) throw new Error('截止时间不能晚于当前时间')
  }
  return {
    key,
    from: toUtcQueryISOString(new Date(end - minutes * 60_000)),
    to: toUtcQueryISOString(new Date(end)),
  }
}

export function auditError(error, fallback) {
  return error?.response?.data?.msg || error?.message || fallback
}

export function useAuditRead() {
  const state = reactive({ loading: false, error: '', result: null })
  let sequence = 0

  function reset() {
    ++sequence
    Object.assign(state, { loading: false, error: '', result: null })
  }

  async function run(load, fallback) {
    reset()
    const request = sequence
    state.loading = true
    try {
      const result = await load()
      // 只接受最新请求；关闭窗口或改变条件之后迟到的结果不能重新出现。
      if (request === sequence) state.result = result
    } catch (error) {
      if (request === sequence) state.error = auditError(error, fallback)
    } finally {
      if (request === sequence) state.loading = false
    }
  }

  return { state, reset, run }
}
