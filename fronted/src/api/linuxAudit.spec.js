import { beforeEach, expect, it, vi } from 'vitest'
import request from '@/util/request'
import { applyAuditRule, getAuditRule, inspectAuditHost, listAuditArchiveTiers, listAuditRules, queryAuditArchiveEvents, queryAuditEvents, revokeAuditRule, syncAuditArchive, updateAuditArchiveTier } from './linuxAudit'

vi.mock('@/util/request', () => ({ default: { get: vi.fn(), post: vi.fn(), put: vi.fn() } }))

beforeEach(() => {
  vi.resetAllMocks()
  const response = { data: { code: 200, msg: 'success', data: {} } }
  request.get.mockResolvedValue(response)
  request.post.mockResolvedValue(response)
  request.put.mockResolvedValue(response)
})

it('发送只读 GET，并为 Agent 请求保留核验与持久化时间', async () => {
  const page = { page: 2, page_size: 20 }
  const params = { key: 'key-7', from: '2026-12-01T00:00:00Z', to: '2026-12-01T01:00:00Z' }
  await Promise.all([listAuditRules(page), getAuditRule(4), getAuditRule(4, { include: 'assigned_hosts' }),
    listAuditArchiveTiers(), inspectAuditHost(7), queryAuditEvents(7, params), queryAuditArchiveEvents(7, params)])
  expect(request.get.mock.calls.map(([url, query]) => [url, query])).toEqual([
    ['sys/security/linux-audit/rules/', page],
    ['sys/security/linux-audit/rules/4/', {}],
    ['sys/security/linux-audit/rules/4/', { include: 'assigned_hosts' }],
    ['sys/security/linux-audit/archive/tiers/', {}],
    ['sys/security/linux-audit/hosts/7/inspect/', {}],
    ['sys/security/linux-audit/hosts/7/events/', params],
    ['sys/security/linux-audit/hosts/7/archive/events/', params],
  ])
  expect(request.post).not.toHaveBeenCalled()
  for (const [, , timeout] of request.get.mock.calls.slice(4)) expect(timeout).toBeGreaterThanOrEqual(40_000)
})

it('主机规则应用与撤销绑定规则类型、版本和目标主机', async () => {
  await Promise.all([applyAuditRule(4, 7, 2, 'directory'), revokeAuditRule(4, 7, 2, 'directory')])
  expect(request.post.mock.calls.map(([url, data]) => [url, data])).toEqual([
    ['sys/security/linux-audit/rules/4/apply/', { host_id: 7, version: 2, rule_type: 'directory' }],
    ['sys/security/linux-audit/rules/4/revoke/', { host_id: 7, version: 2, rule_type: 'directory' }],
  ])
  for (const [, , timeout] of request.post.mock.calls) expect(timeout).toBeGreaterThanOrEqual(40_000)
})

it('跨规则归档用 GET 的重复 keys 参数传递版本键和游标', async () => {
  await queryAuditArchiveEvents(7, { keys: ['key-a', 'key-b'], from: 'start', to: 'end', cursor: 'next' })
  const [url, query] = request.get.mock.lastCall
  expect(url).toBe('sys/security/linux-audit/hosts/7/archive/events/')
  expect([...query]).toEqual([['from', 'start'], ['to', 'end'], ['cursor', 'next'], ['keys', 'key-a'], ['keys', 'key-b']])
  expect(request.post).not.toHaveBeenCalled()
})

it('以规则为范围同步归档，不指定单台主机', async () => {
  await syncAuditArchive(4)
  expect(request.post).toHaveBeenCalledWith('sys/security/linux-audit/rules/4/sync-archive/', {}, 90_000, expect.any(Object))
})

it('独立更新规则保留档位只发送 archive_tier，空字符串停用归档', async () => {
  await updateAuditArchiveTier(4, '')
  expect(request.put).toHaveBeenCalledWith('sys/security/linux-audit/rules/4/archive-tier/', { archive_tier: '' }, expect.any(Object))
})
