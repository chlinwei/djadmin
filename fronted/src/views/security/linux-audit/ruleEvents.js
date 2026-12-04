import { getAuditRule, queryAuditArchiveEvents, queryAuditEvents } from '@/api/linuxAudit'
import { auditError } from './auditState'

const parallelHosts = 4
const pageSize = 50

const newestFirst = (a, b) => Date.parse(b.time) - Date.parse(a.time) ||
  (a.id < b.id ? 1 : a.id > b.id ? -1 : 0) || a.host_id - b.host_id

async function boundHosts(ruleId, key, signal) {
  const rule = await getAuditRule(ruleId, { include: 'assigned_hosts' }, signal)
  if (rule?.id !== ruleId || rule.key !== key || !Array.isArray(rule.assigned_hosts)) {
    throw new Error('无法核验规则或当前绑定主机，请重新打开日志页')
  }
  return rule.assigned_hosts
}

async function loadStreams(streams, params, archive, signal) {
  for (let start = 0; start < streams.length; start += parallelHosts) {
    signal.throwIfAborted()
    await Promise.all(streams.slice(start, start + parallelHosts).map(async (stream) => {
      const { host, cursor } = stream
      try {
        const data = await (archive
          ? queryAuditArchiveEvents(host.id, cursor ? { ...params, cursor } : params, signal)
          : queryAuditEvents(host.id, params, signal))
        if (!Array.isArray(data?.events) || data.events.some(event =>
          typeof event?.id !== 'string' || !Number.isFinite(Date.parse(event.time))) ||
          (archive && (typeof data.next_cursor !== 'string' ||
            (data.next_cursor && (!data.events.length || data.next_cursor === cursor)))) ||
          (!archive && data.truncated !== undefined && typeof data.truncated !== 'boolean')) {
          throw new Error('审计事件列表数据无效')
        }
        stream.events = data.events.map(event => ({ ...event, host_id: host.id, host_name: host.name, host_ip: host.ip }))
          .sort(newestFirst)
        stream.index = 0
        stream.cursor = archive ? data.next_cursor : ''
        stream.truncated = !archive && data.truncated === true
        if (!archive && streams.length === 1 && typeof data.output === 'string') stream.output = data.output
      } catch (error) {
        signal.throwIfAborted()
        stream.error = auditError(error, '日志查询失败')
        stream.cursor = ''
      }
    }))
  }
}

export async function queryRuleEvents(ruleId, params, archive, previous, signal, hostId) {
  let streams
  if (previous) {
    streams = previous.streams.map(stream => ({ ...stream }))
  } else {
    const hosts = await boundHosts(ruleId, params.key, signal)
    const selected = hostId === undefined ? hosts : hosts.filter(host => host.id === hostId)
    if (hostId !== undefined && !selected.length) throw new Error('所选主机已不在当前绑定中，请清空筛选或重新打开日志页')
    streams = selected.map(host => ({ host, events: [], index: 0 }))
  }
  if (!previous) await loadStreams(streams, params, archive, signal)

  const events = []
  if (archive) {
    // Refill exhausted sources before selecting the next event, or an active
    // host's next page can incorrectly appear after older events on other hosts.
    while (events.length < pageSize) {
      const refill = streams.filter(stream => stream.cursor && stream.index === stream.events.length)
      if (refill.length) await loadStreams(refill, params, true, signal)
      let next
      for (const stream of streams) {
        if (stream.index < stream.events.length &&
          (!next || newestFirst(stream.events[stream.index], next.events[next.index]) < 0)) next = stream
      }
      if (!next) break
      events.push(next.events[next.index++])
    }
  } else {
    for (const stream of streams) events.push(...stream.events)
    events.sort(newestFirst)
  }
  return {
    params, from: params.from, to: params.to, events, streams, continued: Boolean(previous),
    output: !archive && hostId !== undefined ? streams[0]?.output : undefined,
    hasNext: archive && streams.some(stream => stream.cursor || stream.index < stream.events.length),
    failures: streams.filter(stream => stream.error),
    truncatedHosts: streams.filter(stream => stream.truncated),
  }
}
