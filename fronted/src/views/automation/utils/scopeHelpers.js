export const LIMIT_INPUT_PLACEHOLDER = '例如：host:pvg-esb4-204 10.25.* path:wuhan/pvg4'

export function formatMatchedHostTitle(host) {
  const displayName = String(host?.host_name || '').trim()
  const ip = String(host?.host_ip || '').trim()
  if (displayName && ip && displayName !== ip) {
    return `${displayName}(${ip})`
  }
  return displayName || ip || '-'
}

export function splitLimitTokens(limitText) {
  return String(limitText || '')
    .replace(/,/g, ' ')
    .split(/\s+/)
    .map((item) => item.trim())
    .filter(Boolean)
}

export function resolveMatchedHostLimitToken(host) {
  const hostName = String(host?.host_name || '').trim()
  const hostIp = String(host?.host_ip || '').trim()
  if (hostName && !/[\s,]/.test(hostName)) {
    return `host:${hostName}`
  }
  if (hostIp) {
    return hostIp
  }
  const hostId = Number(host?.host_id || 0)
  if (Number.isInteger(hostId) && hostId > 0) {
    return String(hostId)
  }
  return ''
}

export function hasLimitToken(limitText, tokenText) {
  const token = String(tokenText || '').trim()
  if (!token) {
    return false
  }
  const tokens = splitLimitTokens(limitText)
  const lowerToken = token.toLowerCase()
  return tokens.some((item) => String(item || '').trim().toLowerCase() === lowerToken)
}

export function toggleLimitToken(limitText, tokenText) {
  const token = String(tokenText || '').trim()
  const tokens = splitLimitTokens(limitText)
  if (!token) {
    return String(limitText || '').trim()
  }

  const lowerToken = token.toLowerCase()
  const negativeToken = `!${token}`.toLowerCase()
  const normalized = tokens.filter((item) => {
    const text = String(item || '').trim().toLowerCase()
    return text !== negativeToken
  })

  const exists = normalized.some((item) => String(item || '').trim().toLowerCase() === lowerToken)
  if (exists) {
    return normalized
      .filter((item) => String(item || '').trim().toLowerCase() !== lowerToken)
      .join(' ')
      .trim()
  }

  return [...normalized, token].join(' ').trim()
}

export function removeLimitToken(limitText, tokenText) {
  const token = String(tokenText || '').trim()
  if (!token) {
    return String(limitText || '').trim()
  }

  const lowerToken = token.toLowerCase()
  return splitLimitTokens(limitText)
    .filter((item) => String(item || '').trim().toLowerCase() !== lowerToken)
    .join(' ')
    .trim()
}

export function goToAssetHostDetail(router, hostId) {
  const normalizedHostId = Number(hostId)
  if (!Number.isSafeInteger(normalizedHostId) || normalizedHostId <= 0) return
  return router.push({ name: '主机监控', params: { id: String(normalizedHostId) } })
}
