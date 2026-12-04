import request from '@/util/request'

const root = 'sys/security/linux-audit/'
const rules = `${root}rules/`
const quiet = { suppressBusinessErrorMessage: true }
// 等待后端完成 Agent 核验和持久化，避免客户端先超时导致操作结果不确定。
const agentTimeout = 45_000

export async function auditResponseData(pending) {
  const { data } = await pending
  if (data?.code !== 200) throw new Error(data?.msg || '请求失败')
  return data.data
}

export const listAuditRules = (params) => auditResponseData(request.get(rules, params, null, quiet))
export const getAuditRule = (id, params = {}, signal) =>
  auditResponseData(request.get(`${rules}${id}/`, params, null, signal ? { ...quiet, signal } : quiet))
export const createAuditRule = (rule) => auditResponseData(request.post(rules, rule, null, quiet))
export const updateAuditArchiveTier = (id, archiveTier) =>
  auditResponseData(request.put(`${rules}${id}/archive-tier/`, { archive_tier: archiveTier }, quiet))
export const batchDeleteAuditRules = (ids) =>
  auditResponseData(request.post(`${rules}batch-delete/`, { ids }, 75_000, quiet))
export const applyAuditRule = (id, hostId, version, ruleType) =>
  auditResponseData(request.post(`${rules}${id}/apply/`, { host_id: hostId, version, rule_type: ruleType }, agentTimeout, quiet))
export const revokeAuditRule = (id, hostId, version, ruleType) =>
  auditResponseData(request.post(`${rules}${id}/revoke/`, { host_id: hostId, version, rule_type: ruleType }, agentTimeout, quiet))
export const inspectAuditHost = (hostId) => auditResponseData(request.get(`${root}hosts/${hostId}/inspect/`, {}, agentTimeout, quiet))
export const queryAuditEvents = (hostId, params, signal) =>
  auditResponseData(request.get(`${root}hosts/${hostId}/events/`, params, agentTimeout, signal ? { ...quiet, signal } : quiet))
export const listAuditArchiveTiers = () => auditResponseData(request.get(`${root}archive/tiers/`, {}, null, quiet))
export const syncAuditArchive = (id) =>
  auditResponseData(request.post(`${rules}${id}/sync-archive/`, {}, 90_000, quiet))
export function queryAuditArchiveEvents(hostId, { keys, ...params }, signal) {
  const options = signal ? { ...quiet, signal } : quiet
  if (!keys) return auditResponseData(request.get(`${root}hosts/${hostId}/archive/events/`, params, agentTimeout, options))
  const query = new URLSearchParams(params)
  // Gin reads repeated `keys`, not the `keys[]` produced by Axios for a plain array.
  for (const key of keys) query.append('keys', key)
  return auditResponseData(request.get(`${root}hosts/${hostId}/archive/events/`, query, agentTimeout, options))
}
