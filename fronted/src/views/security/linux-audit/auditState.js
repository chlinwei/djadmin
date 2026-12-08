import dayjs from 'dayjs'
import { reactive } from 'vue'
import { formatTimeWithTimezone, toUtcQueryISOString } from '@/util/timezone'
import { toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'

export const accessOptions = [
  { value: 'w', label: '写入 (w)' },
  { value: 'a', label: '属性变更 (a)' },
  { value: 'wa', label: '写入和属性变更 (wa)' },
  { value: 'r', label: '读取请求 (r)' },
  { value: 'x', label: '执行请求 (x)' },
]

export const ruleTypes = { file: '单文件', directory: '目录树', command: '命令执行', permission: '权限变更', syscall: '自定义 syscall' }
export const syscallArchitectures = { x86_64: 'x86-64', aarch64: 'AArch64' }
export const commandPresets = {
  privileged_exec: '特权命令（有登录身份，有效 UID 为 0）',
  user_exec: '普通用户命令（有登录身份，有效 UID 非 0）',
  no_login_exec: '无登录身份的命令（包括通常由服务启动的进程）',
}
export const permissionPresets = { account_config: '账号与 sudo 配置', file_ownership: '文件模式与属主' }
export const ownershipChanges = { mode: '模式（chmod）', owner: '属主或属组（chown）', both: '模式及属主或属组' }
export const accountTargets = ['/etc/passwd', '/etc/group', '/etc/sudoers', '/etc/sudoers.d']
export const auditOptions = (labels) => Object.entries(labels).map(([value, label]) => ({ value, label }))
export const isAuditKey = (key) => /^dj[0-9a-f]{24}$/.test(key)

export function auditRuleForm(rule) {
  const config = rule?.rule_config
  const type = rule ? rule.rule_type : 'file'
  return {
    name: rule?.name ?? '', type,
    path: (type === 'file' ? rule?.path : config?.path) ?? '',
    permissions: (type === 'file' ? rule?.permissions : config?.permissions) ?? 'wa',
    preset: type === 'permission' ? config?.preset : 'account_config',
    commandPreset: type === 'command' ? config?.preset : 'privileged_exec',
    targets: config?.targets?.slice() ?? [], changes: config?.changes ?? 'both',
    ownershipTarget: config?.target_type ?? 'directory',
    architecture: config?.architecture ?? 'x86_64', syscalls: config?.syscalls?.join(', ') ?? '',
    syscallAuid: config?.auid?.toString() ?? '', syscallExe: config?.exe ?? '',
    syscallSuccess: config?.success == null ? undefined : config.success ? 'yes' : 'no',
    syscallExit: config?.exit?.toString() ?? '',
    archiveTier: rule?.archive_tier || undefined,
  }
}

export function auditRuleTarget(rule) {
  const config = rule.rule_config
  if (rule.rule_type === 'syscall' && config) return `${syscallArchitectures[config.architecture]} · ${config.syscalls.join(', ')}`
  return rule.path || config?.path || config?.targets?.join('、') ||
    (rule.rule_type === 'command' ? commandPresets[config?.preset] : '')
}

export function auditRuleLabel(rule) {
  const target = auditRuleTarget(rule)
  return target ? `${rule.name}（${target}）` : rule.name
}

export const auditMaxRangeMs = 24 * 3_600_000
// A past-year preset can span 366 days when it includes February 29.
export const auditArchiveMaxRangeMs = 366 * auditMaxRangeMs
export const auditRangeFormat = 'YYYY-MM-DD HH:mm:ss'

export function auditRulePayload(form) {
  const name = form.name.trim()
  const { type, path, permissions, preset, commandPreset, targets, changes, ownershipTarget } = form
  if (!name || [...name].length > 120 || name.includes('\0')) throw new Error('规则名称长度须为 1 至 120 字符，且不得包含空字符')
  const rule = { name, rule_type: type }
  if (type === 'command') {
    if (!Object.hasOwn(commandPresets, commandPreset)) throw new Error('请选择命令审计预设')
    return { ...rule, rule_config: { preset: commandPreset } }
  }
  if (type === 'syscall') return { ...rule, rule_config: syscallRuleConfig(form) }
  if (type === 'permission' && preset === 'account_config') {
    if (!targets.length || new Set(targets).size !== targets.length || targets.some(target => !accountTargets.includes(target))) {
      throw new Error('请至少选择一项账号或 sudo 配置')
    }
    return { ...rule, rule_config: { preset, targets } }
  }
  const ownership = type === 'permission' && preset === 'file_ownership'
  if (!ownership && type !== 'file' && type !== 'directory') throw new Error('请选择支持的审计规则类型和预设')
  if (ownership && !['file', 'directory'].includes(ownershipTarget)) throw new Error('请选择权限审计目标类型')
  const target = type === 'file' || (ownership && ownershipTarget === 'file') ? '文件' : '目录'
  validatePath(path, target)
  if (ownership) {
    if (!Object.hasOwn(ownershipChanges, changes)) throw new Error('请选择要审计的变更')
    return { ...rule, rule_config: { preset, path, changes, ...(ownershipTarget === 'file' ? { target_type: 'file' } : {}) } }
  }
  if (!accessOptions.some((option) => option.value === permissions)) throw new Error(`请选择${target}审计权限`)
  return type === 'file' ? { ...rule, path, permissions } : { ...rule, rule_config: { path, permissions } }
}

function validatePath(path, target) {
  // 不规范化用户输入：审计目标必须与用户明确填写的路径一致。
  if (path.length > 512 || !path.startsWith('/') || /[^A-Za-z0-9._/-]/.test(path) ||
      path.split('/').slice(1).some((part) => !part || part === '.' || part === '..')) {
    throw new Error(`请输入一个绝对${target}路径，不得包含空格、空路径段、点路径段或 Shell 特殊字符`)
  }
}

function syscallRuleConfig({ architecture, syscalls, syscallAuid, syscallExe, syscallSuccess, syscallExit }) {
  if (!Object.hasOwn(syscallArchitectures, architecture)) throw new Error('请选择目标主机的原生架构')
  const names = syscalls.split(/[\s,，]+/).filter(Boolean)
  if (!names.length || names.length > 8 || names.some(name => name === 'all' || !/^[a-z][a-z0-9_]{0,62}$/.test(name)) ||
      new Set(names).size !== names.length) throw new Error('请输入 1–8 个不同的 syscall 名称，不接受编号、通配符或 all')
  const config = { architecture, syscalls: names }
  if (syscallAuid !== '') {
    if (!/^\d+$/.test(syscallAuid) || Number(syscallAuid) > 4294967295) throw new Error('登录 UID 须为 0 至 4294967295 的整数')
    config.auid = Number(syscallAuid)
  }
  if (syscallExe !== '') {
    validatePath(syscallExe, '可执行文件')
    config.exe = syscallExe
  }
  if (syscallSuccess != null) {
    if (!['yes', 'no'].includes(syscallSuccess)) throw new Error('请选择有效的系统调用结果条件')
    config.success = syscallSuccess === 'yes'
  }
  if (syscallExit !== '') {
    const exit = Number(syscallExit)
    if (!/^-?\d+$/.test(syscallExit) || exit < -2147483648 || exit > 2147483647) throw new Error('返回码须为有符号 32 位整数')
    config.exit = exit
  }
  return config
}

export function auditEventParams(scope, defaultMinutes, { range, timezone, presetEndpoints, archive }) {
  if (!scope.key && !scope.keys?.length) throw new Error('请选择审计键')
  if (!range) {
    const now = Date.now()
    return {
      ...scope,
      from: toUtcQueryISOString(new Date(now - defaultMinutes * 60_000)),
      to: toUtcQueryISOString(new Date(now)),
    }
  }
  if (!range[0]?.isValid() || !range[1]?.isValid()) throw new Error('请选择有效的开始时间和结束时间')
  const [from, to] = range.map((endpoint) => {
    // 快捷选项已经是绝对时间；手选日期按用户时区解释。
    if (presetEndpoints.has(endpoint)) return endpoint.toISOString()
    const wallTime = endpoint.format(auditRangeFormat)
    let utc = toUtcQueryISOStringByUserTimezone(endpoint, timezone)
    if (formatTimeWithTimezone(utc, timezone, auditRangeFormat) !== wallTime) {
      utc = toUtcQueryISOString(dayjs.tz(wallTime, timezone))
      if (formatTimeWithTimezone(utc, timezone, auditRangeFormat) !== wallTime) {
        throw new Error('所选时间在用户时区不存在，请调整后重试')
      }
    }
    return utc
  })
  const duration = Date.parse(to) - Date.parse(from)
  if (duration <= 0 || duration > (archive ? auditArchiveMaxRangeMs : auditMaxRangeMs)) {
    throw new Error(`开始时间须早于结束时间，且查询范围不得超过 ${archive ? '366 天' : '24 小时'}`)
  }
  return { ...scope, from, to }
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
