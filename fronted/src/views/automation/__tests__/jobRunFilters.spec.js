import { mount, flushPromises } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { defineComponent, provide } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { expect, it, vi } from 'vitest'
import { getJobList, getTaskList } from '@/api/sys/automation'
import { useAutomationLogsController } from '../logs/center/controller'
import JobRunRecords from '../logs/tabs/JobRunRecordsTab/index.vue'

vi.mock('@/api/sys/automation', () => ({ getJobList: vi.fn(), getTaskList: vi.fn() }))
vi.mock('@/api/user', () => ({ getToken: vi.fn() }))
vi.mock('@/api/sys/sysconfig', () => ({ getConfigByKey: vi.fn(), CONFIG_KEYS: {} }))
vi.mock('@/util/request', () => ({ getWebSocketBaseUrl: vi.fn() }))

const logsPath = '/sys/automation/logs'
async function openLogs(url) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: logsPath, component: { template: '<div />' } }] })
  await router.push(url)
  const empty = { data: { data: { results: [], count: 0 } } }
  getTaskList.mockResolvedValue(empty)
  getJobList.mockResolvedValue(empty)
  const wrapper = mount(defineComponent({
    components: { JobRunRecords },
    setup() { provide('automationLogsCtx', useAutomationLogsController()) },
    template: '<JobRunRecords />',
  }), { global: { plugins: [Antd, router], stubs: { FontAwesomeIcon: true }, directives: { permission: () => {} } } })
  await flushPromises()
  return { wrapper, router }
}

it('轮询和发起人搜索不带入未提交的记录 ID 与日志全文；精确查询清理其余条件', async () => {
  vi.useFakeTimers()
  const { wrapper } = await openLogs(`${logsPath}?keyword=initial`)
  try {
    const initiator = wrapper.get('input[placeholder="按发起人搜索"]')
    const id = wrapper.get('input[placeholder="按执行记录ID搜索"]')
    const output = wrapper.get('input[placeholder="按日志过滤"]')
    await id.setValue('91')
    await output.setValue('fulltext')
    await vi.advanceTimersByTimeAsync(4900)
    await initiator.setValue('new')
    await vi.advanceTimersByTimeAsync(100)
    expect(getJobList.mock.lastCall[0]).toMatchObject({ keyword: 'initial', output_keyword: undefined })
    expect(getJobList.mock.lastCall[0]).not.toHaveProperty('job_id')
    await vi.advanceTimersByTimeAsync(300)
    expect(getJobList.mock.lastCall[0]).toMatchObject({ page: 1, keyword: 'new', output_keyword: undefined })
    expect(getJobList.mock.lastCall[0]).not.toHaveProperty('job_id')
    await output.trigger('keydown', { key: 'Enter', keyCode: 13 })
    expect(getJobList.mock.lastCall[0].output_keyword).toBe('fulltext')
    await initiator.setValue('pending')
    await id.trigger('keydown', { key: 'Enter', keyCode: 13 })
    const count = getJobList.mock.calls.length
    await vi.advanceTimersByTimeAsync(400)
    expect(getJobList).toHaveBeenCalledTimes(count)
    expect(getJobList.mock.lastCall[0]).toMatchObject({ job_id: '91', page: 1, output_keyword: undefined })
    expect(getJobList.mock.lastCall[0]).not.toHaveProperty('keyword')
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('清除直达任务 ID 后同步 URL，重新打开时不再恢复精确过滤', async () => {
  const { wrapper, router } = await openLogs(`${logsPath}?job_id=978&keep=1#records`)
  let url
  try {
    const id = wrapper.get('input[placeholder="按执行记录ID搜索"]')
    expect(id.element.value).toBe('978')
    expect(getJobList.mock.lastCall[0].job_id).toBe('978')
    await id.element.closest('.ant-input-search').querySelector('.ant-input-clear-icon').click()
    await flushPromises()
    expect(id.element.value).toBe('')
    expect(getJobList.mock.lastCall[0]).not.toHaveProperty('job_id')
    url = router.currentRoute.value.fullPath
    expect(url).toBe(`${logsPath}?keep=1#records`)
  } finally {
    wrapper.unmount()
  }
  const reopened = await openLogs(url)
  try {
    expect(reopened.wrapper.get('input[placeholder="按执行记录ID搜索"]').element.value).toBe('')
    expect(getJobList.mock.lastCall[0]).not.toHaveProperty('job_id')
  } finally {
    reopened.wrapper.unmount()
  }
})
