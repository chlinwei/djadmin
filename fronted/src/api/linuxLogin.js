import request from '@/util/request'

const root = 'sys/security/linux-login/'
const quiet = { suppressBusinessErrorMessage: true }
const settingsPath = (hostId) => `${root}hosts/${encodeURIComponent(hostId)}/settings/`

async function responseData(pending) {
  const { data } = await pending
  if (data?.code !== 200 || !data.data) throw new Error(data?.msg || '请求失败')
  return data.data
}

export const listLinuxLoginEvents = (params) =>
  responseData(request.get(`${root}events/`, params, null, quiet))

export const getLinuxLoginStatistics = (params) =>
  responseData(request.get(`${root}statistics/`, params, null, quiet))

export const getCurrentLinuxLoginSessions = (ids) =>
  responseData(request.get(`${root}current-sessions/`, { ids: ids.join(',') }, 22_000, quiet))

export const listLinuxLoginHistoryHosts = () =>
  responseData(request.get(`${root}hosts/`, {}, null, quiet))

export const getLinuxLoginSettings = (hostId) =>
  responseData(request.get(settingsPath(hostId), {}, null, quiet))

// Writes can spend up to 65 seconds provisioning storage and confirming the Agent receipt.
const writeTimeout = 75_000

export const updateLinuxLoginSettings = (hostId, { enabled, tier_id }) =>
  responseData(request.put(settingsPath(hostId), { enabled, tier_id }, { ...quiet, timeout: writeTimeout }))

export const enableLinuxLoginIfNotEnabled = (hostId, { tier_id }) =>
  responseData(request.post(`${root}hosts/${encodeURIComponent(hostId)}/enable/`, { tier_id }, writeTimeout, quiet))
