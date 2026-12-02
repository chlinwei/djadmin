import { mount, flushPromises } from '@vue/test-utils'
import Antd, { Table } from 'ant-design-vue'
import { expect, it, vi } from 'vitest'
import WebSshAudit from './index.vue'
import { getAuditWebSshSessions } from '@/api/sys/audit.js'

vi.mock('@/api/sys/audit.js', () => ({ getAuditWebSshSessions: vi.fn() }))

it('自动筛选会话时回到首页，忽略输出草稿与旧响应，清空只加载一次', async () => {
  vi.useFakeTimers()
  const response = id => ({ data: { data: { count: 40, results: [{ id }] } } })
  getAuditWebSshSessions.mockResolvedValue(response(1))
  const wrapper = mount(WebSshAudit, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true } } })
  try {
    await flushPromises()
    const table = wrapper.getComponent(Table)
    table.vm.$emit('change', { current: 2, pageSize: 10 })
    await flushPromises()
    const keyword = wrapper.get('input[placeholder="ID / 实例名 / IP / 用户"]')
    const output = wrapper.get('input[placeholder="输出记录关键字"]')
    await output.setValue('unsubmitted')
    getAuditWebSshSessions.mockClear()
    let finishOld
    getAuditWebSshSessions.mockReturnValueOnce(new Promise(resolve => { finishOld = resolve }))
    await keyword.setValue('n')
    await keyword.setValue('node')
    expect(getAuditWebSshSessions).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(400)
    expect(getAuditWebSshSessions).toHaveBeenCalledTimes(1)
    expect(getAuditWebSshSessions.mock.lastCall[0]).toMatchObject({
      keyword: 'node', output_keyword: undefined, pageNumber: 1,
    })
    await output.trigger('keydown', { key: 'Enter', keyCode: 13 })
    await flushPromises()
    expect(getAuditWebSshSessions.mock.lastCall[0].output_keyword).toBe('unsubmitted')
    finishOld(response(2))
    await flushPromises()
    expect(table.props('dataSource')).toEqual([{ id: 1 }])

    await output.setValue('later draft')
    await wrapper.get('.ant-input-clear-icon').trigger('click')
    await vi.advanceTimersByTimeAsync(400)
    expect(getAuditWebSshSessions).toHaveBeenCalledTimes(3)
    expect(getAuditWebSshSessions.mock.lastCall[0]).toMatchObject({ keyword: undefined, output_keyword: 'unsubmitted' })
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})
