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
export const getAuditRule = (id) => auditResponseData(request.get(`${rules}${id}/`, {}, null, quiet))
export const createAuditRule = (rule) => auditResponseData(request.post(rules, rule, null, quiet))
export const updateAuditRule = (id, rule) => auditResponseData(request.patch(`${rules}${id}/`, rule, quiet))
export const batchDeleteAuditRules = (ids) => auditResponseData(request.post(`${rules}batch-delete/`, { ids }))
export const applyAuditRule = (id, hostId, version) =>
  auditResponseData(request.post(`${rules}${id}/apply/`, { host_id: hostId, version }, agentTimeout, quiet))
export const revokeAuditRule = (id, hostId, version) =>
  auditResponseData(request.post(`${rules}${id}/revoke/`, { host_id: hostId, version }, agentTimeout, quiet))
export const inspectAuditHost = (hostId) => auditResponseData(request.get(`${root}hosts/${hostId}/inspect/`, {}, agentTimeout, quiet))
export const queryAuditEvents = (hostId, params) => auditResponseData(request.get(`${root}hosts/${hostId}/events/`, params, agentTimeout, quiet))
export const listAuditArchiveTiers = () => auditResponseData(request.get(`${root}archive/tiers/`, {}, null, quiet))
export const queryAuditArchiveEvents = (hostId, params) =>
  auditResponseData(request.get(`${root}hosts/${hostId}/archive/events/`, params, agentTimeout, quiet))
