import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { applyFilebeatMainConfig, createLogBatchJob, getFilebeatMainConfigDiff, getLogTargetConfigDiff } from '@/api/monitor'
import CollectorsPage from './index.vue'
import LogConfigDiffDialog from '../log-center/LogConfigDiffDialog.vue'

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('ant-design-vue', () => ({ message: { success: vi.fn(), error: vi.fn() } }))
vi.mock('@/api/monitor', () => ({
  applyFilebeatMainConfig: vi.fn(),
  batchDeleteLogCollectionTargets: vi.fn(),
  batchStartLogCollectionTargets: vi.fn(),
  batchStopLogCollectionTargets: vi.fn(),
  checkLogCollectionStatus: vi.fn(() => Promise.resolve({ data: { data: { exit_code: 0 } } })),
  createLogBatchJob: vi.fn(),
  getFilebeatMainConfigDiff: vi.fn(),
  getLogTargetConfigDiff: vi.fn(),
  getActiveLogBatchJob: vi.fn(() => Promise.resolve({})),
  getLogBatchJob: vi.fn(() => Promise.resolve({ data: { data: { is_running: false } } })),
}))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))
vi.mock('@/util/keepAliveRefresh', () => ({ useKeepAliveRefreshLifecycle: vi.fn() }))
vi.mock('@/util/hostTargetTable', () => ({ useHostTargetTable: vi.fn() }))

import { checkPermission } from '@/directives/permission/permission'
import { useHostTargetTable } from '@/util/hostTargetTable'

const host = { host_id: 14, host_name: 'collector-14', filebeat: { id: 21, managed: true, agent_installed: true } }
const response = (data) => ({ data: { data } })
const mountPage = () => shallowMount(CollectorsPage, { global: { config: { warnHandler: () => {} } } })

beforeEach(() => {
  vi.clearAllMocks()
  checkPermission.mockReturnValue(true)
  useHostTargetTable.mockReturnValue({
    keyword: ref(''), groupKeyword: ref(''), groupExpandedKeys: ref([]), hosts: ref([host]),
    loading: ref(false), rowSelection: ref({}), selectedHostIds: ref([14]), groupTreeData: ref([]),
    selectedGroupKeys: ref([]), selectedRows: ref([host]), pagination: {},
    load: vi.fn(), loadGroupTree: vi.fn(), clearSelection: vi.fn(),
  })
})

describe('整机业务采集差异', () => {
  const filebeat = {
    ...host.filebeat, host_agent_online: true, config_state: 'drift',
    expected_fingerprint: 'empty-config', config_fingerprint: 'prior-config',
  }
  const row = { ...host, filebeat }

  it.each([
    ['无业务采集', 'empty', {}, [], ''],
    ['待清理', 'cleanup', { removed: 1 }, [{ status: 'removed' }], ''],
    ['无法确认', 'unverified', { unread: 1 }, [{ status: 'changed', applied_truncated: true }], ''],
    ['无法确认', 'unverified', {}, [], 'Agent 离线'],
  ])('区分 %s（%s）', async (label, state, counts, files, readError) => {
    checkPermission.mockImplementation((permission) => permission !== 'monitor:log_collect:execute')
    getLogTargetConfigDiff.mockResolvedValue(response({
      expected_fingerprint: 'empty-config', applied_fingerprint_from_db: 'prior-config',
      files, summary: { added: 0, removed: 0, changed: 0, unchanged: 0, unread: 0, ...counts },
      read_error: readError,
    }))
    const page = mountPage()
    useHostTargetTable.mock.results.at(-1).value.hosts.value = [row]
    expect(page.vm.configStateText(filebeat)).toBe('下发记录不一致')

    page.vm.openBusinessDiff(row)
    await flushPromises()

    expect(getLogTargetConfigDiff).toHaveBeenCalledTimes(1)
    expect(getLogTargetConfigDiff).toHaveBeenCalledWith(21, undefined, { suppressBusinessErrorMessage: true })
    expect(page.findComponent(LogConfigDiffDialog).props('hostCheckState')).toBe(state)
    expect(page.vm.configStateText(filebeat)).toBe(label)
    expect(page.vm.configStateText({ ...filebeat, expected_fingerprint: 'new-config' })).toBe('下发记录不一致')
    expect(applyFilebeatMainConfig).not.toHaveBeenCalled()
    page.unmount()
  })

  it('automatically checks only eligible visible rows, even for read-only users, and reuses the result', async () => {
    checkPermission.mockImplementation((permission) => permission !== 'monitor:log_collect:execute')
    const payload = response({
      expected_fingerprint: 'empty-config', applied_fingerprint_from_db: 'prior-config',
      files: [], summary: { added: 0, removed: 0, changed: 0, unchanged: 0, unread: 0 }, read_error: '',
    })
    let resolveCheck
    getLogTargetConfigDiff.mockReturnValueOnce(new Promise((resolve) => { resolveCheck = resolve }))
    const page = mountPage()
    const { refreshRowStatuses } = useHostTargetTable.mock.calls.at(-1)[0]
    const table = useHostTargetTable.mock.results.at(-1).value
    table.hosts.value = [
      row,
      { ...row, filebeat: { ...filebeat, id: 22, host_agent_online: false } },
      { ...row, filebeat: { ...filebeat, id: 23, agent_installed: false } },
    ]
    await refreshRowStatuses(table.hosts.value)
    expect(page.vm.configStateText(filebeat)).toBe('检查中')
    page.vm.openBusinessDiff(row)
    expect(getLogTargetConfigDiff).toHaveBeenCalledTimes(1)

    resolveCheck(payload)
    await flushPromises()
    expect(page.vm.configStateText(filebeat)).toBe('无业务采集')
    expect(page.findComponent(LogConfigDiffDialog).props('hostCheckState')).toBe('empty')
    await refreshRowStatuses(table.hosts.value)
    expect(getLogTargetConfigDiff).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('limits automatic requests and skips queued rows after pagination changes', async () => {
    const resolvers = []
    getLogTargetConfigDiff.mockImplementation(() => new Promise((resolve) => resolvers.push(resolve)))
    const page = mountPage()
    const { refreshRowStatuses } = useHostTargetTable.mock.calls.at(-1)[0]
    const table = useHostTargetTable.mock.results.at(-1).value
    const rows = (ids) => ids.map((id) => ({ ...row, filebeat: { ...filebeat, id } }))
    table.hosts.value = rows([21, 22, 23, 24, 25])
    await refreshRowStatuses(table.hosts.value)
    table.hosts.value = rows([26, 27])
    await refreshRowStatuses(table.hosts.value)
    expect(getLogTargetConfigDiff.mock.calls.map(([id]) => id)).toEqual([21, 22, 23])

    const payload = response({
      expected_fingerprint: 'empty-config', applied_fingerprint_from_db: 'prior-config',
      files: [{ status: 'added' }], summary: { added: 1, removed: 0, changed: 0, unchanged: 0, unread: 0 },
    })
    resolvers[0](payload)
    await flushPromises()
    expect(getLogTargetConfigDiff.mock.calls.map(([id]) => id)).toEqual([21, 22, 23, 26])
    resolvers[1](payload)
    await flushPromises()
    resolvers.slice(2).forEach((resolve) => resolve(payload))
    await flushPromises()
    expect(getLogTargetConfigDiff.mock.calls.map(([id]) => id)).toEqual([21, 22, 23, 26, 27])
    expect(page.vm.configStateText(table.hosts.value[0].filebeat)).toBe('片段有差异')
    page.unmount()
  })
})

describe('Filebeat 主配置', () => {
  it('automatically checks installed hosts on the current page and avoids repeating successful checks', async () => {
    getFilebeatMainConfigDiff.mockResolvedValue(response({ state: 'synced', changes: [], restart_required: false }))
    const page = mountPage()
    const refreshRowStatuses = useHostTargetTable.mock.calls.at(-1)[0].refreshRowStatuses
    const onlineHost = { ...host, host_agent_online: true }

    await refreshRowStatuses([onlineHost])
    await flushPromises()

    expect(getFilebeatMainConfigDiff).toHaveBeenCalledTimes(1)
    expect(getFilebeatMainConfigDiff).toHaveBeenCalledWith(21)
    expect(page.vm.mainStateById[21]).toBe('synced')

    await refreshRowStatuses([onlineHost])
    await flushPromises()
    expect(getFilebeatMainConfigDiff).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('lets a read-only user inspect drift but does not send an apply request', async () => {
    checkPermission.mockImplementation((permission) => permission !== 'monitor:log_collect:execute')
    getFilebeatMainConfigDiff.mockResolvedValue(response({ state: 'drift', changes: [], restart_required: true }))
    const page = mountPage()
    page.vm.openMainDiff(host)
    await flushPromises()
    expect(page.vm.mainStateById[21]).toBe('drift')
    await page.vm.applyMainConfig()
    expect(applyFilebeatMainConfig).not.toHaveBeenCalled()
    page.unmount()
  })

  it('submits only main config and checks its status again after applying', async () => {
    getFilebeatMainConfigDiff
      .mockResolvedValueOnce(response({ state: 'uninitialized', changes: [], restart_required: true }))
      .mockResolvedValueOnce(response({ state: 'synced', changes: [], restart_required: false }))
    applyFilebeatMainConfig.mockResolvedValue(response({ restarted: true }))
    const page = mountPage()
    page.vm.openMainDiff(host)
    await flushPromises()
    await page.vm.applyMainConfig()
    expect(applyFilebeatMainConfig).toHaveBeenCalledWith(21)
    expect(getFilebeatMainConfigDiff).toHaveBeenCalledTimes(2)
    expect(page.vm.mainStateById[21]).toBe('synced')
    page.unmount()
  })

  it('uses the confirmed host snapshot for a batch main-config job', async () => {
    createLogBatchJob.mockResolvedValue(response({ id: 17, total_count: 1 }))
    const page = mountPage()
    page.vm.openBatchMainConfirm()
    expect(createLogBatchJob).not.toHaveBeenCalled()
    useHostTargetTable.mock.results.at(-1).value.selectedRows.value = []
    await page.vm.applyBatchMainConfig()
    expect(createLogBatchJob).toHaveBeenCalledWith('apply_main', [21])
    expect(page.vm.batchMainConfirmOpen).toBe(false)
    page.unmount()
  })
})
