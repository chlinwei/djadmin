import { beforeEach, describe, expect, it, vi } from 'vitest'
import { batchDeleteHost, getHostDeleteReferences } from '@/api/assets/host/index.js'
import { openDeleteConfirm, showDeleteBlocked } from '@/util/deleteConfirm'
import { confirmHostDeletion } from './hostDelete'

vi.mock('ant-design-vue', () => ({ message: { error: vi.fn() }, Modal: { confirm: vi.fn(), warning: vi.fn() } }))
vi.mock('@/api/assets/host/index.js', () => ({ batchDeleteHost: vi.fn(), getHostDeleteReferences: vi.fn() }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: () => true }))
vi.mock('@/util/deleteConfirm', () => ({
    assertBatchDeleteSucceeded: vi.fn(),
    openDeleteConfirm: vi.fn(),
    showDeleteBlocked: vi.fn(),
}))

const hosts = [{ id: 2, label: 'Redis 主机 #2' }, { id: 3, label: '主机 #3' }]
const reference = (kind) => ({ host_id: 2, kind, reference_count: 6, example_id: 7001 })
const preview = (...kinds) => ({ data: { data: { references: kinds.map(reference) } } })
const accepted = (...ids) => ({ data: { data: { results: ids.map((id) => ({ id, ok: true, detail: { job_id: id + 100 } })) } } })

describe('host deletion', () => {
    beforeEach(() => {
        vi.resetAllMocks()
        openDeleteConfirm.mockImplementation(async ({ onConfirm }) => {
            try {
                await onConfirm()
                return true
            } catch {
                return false
            }
        })
    })

    it('shows blockers without offering to delete, including the host and example record', async () => {
        getHostDeleteReferences.mockResolvedValue(preview('deployment', 'credential', 'webssh_history'))
        expect(await confirmHostDeletion([hosts[0]])).toEqual([])
        expect(openDeleteConfirm).not.toHaveBeenCalled()
        expect(batchDeleteHost).not.toHaveBeenCalled()
        expect(showDeleteBlocked.mock.calls[0][0].items).toEqual([
            expect.stringMatching(/^必须先处理.*部署实例.*Redis 主机 #2.*6 条.*#7001/),
        ])
    })

    it('submits retirement with monitoring, Filebeat, owned data and finished history', async () => {
        getHostDeleteReferences.mockResolvedValue(preview('monitor', 'log_target', 'system_snapshot', 'webssh_history', 'install_history'))
        batchDeleteHost.mockResolvedValue(accepted(2, 3))
        expect(await confirmHostDeletion(hosts)).toEqual([2, 3])
        expect(batchDeleteHost).toHaveBeenCalledWith([2, 3])
        expect(openDeleteConfirm.mock.calls[0][0].items).toEqual([
            'Redis 主机 #2', '主机 #3',
            expect.stringMatching(/^退役时自动卸载.*Exporter/),
            expect.stringMatching(/^退役时自动卸载.*Filebeat/),
            expect.stringMatching(/^随主机删除.*系统快照/),
            expect.stringMatching(/^保留历史.*WebSSH 会话历史/),
            expect.stringMatching(/^保留历史.*Exporter \/ Filebeat/),
        ])
    })

    it('submits only hosts without manual blockers', async () => {
        getHostDeleteReferences.mockResolvedValue(preview('deployment'))
        batchDeleteHost.mockResolvedValue(accepted(3))
        expect(await confirmHostDeletion(hosts)).toEqual([3])
        expect(batchDeleteHost).toHaveBeenCalledWith([3])
    })

    it('retains accepted IDs when another host is blocked after confirmation', async () => {
        getHostDeleteReferences.mockResolvedValue(preview())
        batchDeleteHost.mockRejectedValue(Object.assign(new Error('部分未提交'), {
            response: { data: { code: 10001, data: { results: [
                { id: 2, ok: false, message: '出现新的 SSH 审计引用' },
                { id: 3, ok: true, detail: { job_id: 103 } },
            ] } } },
        }))
        expect(await confirmHostDeletion(hosts)).toEqual([3])
        expect(showDeleteBlocked).toHaveBeenCalledWith(expect.objectContaining({
            items: [expect.stringContaining('出现新的 SSH 审计引用')],
        }))
    })
})
