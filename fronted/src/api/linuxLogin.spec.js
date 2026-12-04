import { expect, it, vi } from 'vitest'
import request from '@/util/request'
import { enableLinuxLoginIfNotEnabled, getLinuxLoginSettings, listLinuxLoginEvents, updateLinuxLoginSettings } from './linuxLogin'

vi.mock('@/util/request', () => ({ default: { get: vi.fn(), put: vi.fn(), post: vi.fn() } }))

it('查询通过 GET URL 参数，只有主机采集设置使用 PUT', async () => {
  const data = { enabled: false, source: 'auth', tier_id: 3, tiers: [] }
  request.get.mockResolvedValue({ data: { code: 200, data } })
  request.put.mockResolvedValue({ data: { code: 200, data } })
  const filters = { from: '2026-03-08T05:00:00Z', to: '2026-03-08T06:00:00Z', host_id: 7, source_ip: '::1', pageNumber: 3, pageSize: 20 }
  await Promise.all([listLinuxLoginEvents(filters), getLinuxLoginSettings(7), updateLinuxLoginSettings(7, data)])
  expect(request.get.mock.calls.map(([url, params]) => [url, params])).toEqual([
    ['sys/security/linux-login/events/', filters],
    ['sys/security/linux-login/hosts/7/settings/', {}],
  ])
  expect(request.put).toHaveBeenCalledWith('sys/security/linux-login/hosts/7/settings/', {
    enabled: false, tier_id: 3,
  }, { suppressBusinessErrorMessage: true, timeout: 75_000 })
  request.get.mockResolvedValueOnce({ data: { code: 503, msg: 'archive unavailable' } })
  await expect(listLinuxLoginEvents(filters)).rejects.toThrow('archive unavailable')
})

it('批量开启使用独立动作和逐主机超时', async () => {
  const data = { tier_id: 3 }
  request.post.mockResolvedValue({ data: { code: 200, data: { skipped: true } } })
  await expect(enableLinuxLoginIfNotEnabled(7, data)).resolves.toEqual({ skipped: true })
  expect(request.post).toHaveBeenCalledWith('sys/security/linux-login/hosts/7/enable/', data, 75_000,
    { suppressBusinessErrorMessage: true })
})
