import { flushPromises, mount } from '@vue/test-utils'
import Antd, { Tooltip } from 'ant-design-vue'
import { describe, expect, it, vi } from 'vitest'
import CredentialPage from './index.vue'
import { checkPermission } from '@/directives/permission/permission'

import { getCredentailList } from '@/api/assets/credential'

vi.mock('vue-router', () => ({ useRoute: () => ({ query: { search: 'SSH' } }) }))
vi.mock('@/util/request', () => ({ default: {} }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))
vi.mock('@/api/assets/credential', () => ({
  getCredentailList: vi.fn(async () => ({
    data: { code: 200, data: { results: [{ id: 8, name: '生产 SSH' }], count: 40 } },
  })),
}))
const dialog = { props: ['open', 'item_id', 'readOnly'], emits: ['update:open'], template: '<div />' }

describe('凭证列表入口', () => {
  it('应用密码的用户名显示不适用，SSH 用户名仅在有值时显示图标', async () => {
    getCredentailList.mockResolvedValueOnce({
      data: { code: 200, data: { results: [
        { id: 1, name: '应用密码', auth_type: 3, password: '******', username: '' },
        { id: 2, name: 'SSH', auth_type: 1, password: '******', username: 'root' },
        { id: 3, name: 'SSH 无用户', auth_type: 1, password: '******', username: '' },
      ], count: 3 } },
    })
    const wrapper = mount(CredentialPage, {
      global: { plugins: [Antd], directives: { permission: () => {} }, stubs: { Dialog: dialog, FontAwesomeIcon: true } },
    })
    try {
      await flushPromises()
      const usernameCells = wrapper.findAll('tbody tr.ant-table-row').map(row => row.findAll('td')[2])
      expect(usernameCells.map(cell => cell.text())).toEqual(['不适用', 'root', '-'])
      expect(usernameCells.map(cell => cell.find('font-awesome-icon-stub').exists())).toEqual([false, true, false])
    } finally { wrapper.unmount() }
  })

  it('首个请求使用路由关键词；新搜索回到第一页并保留分页大小和排序', async () => {
    getCredentailList.mockClear()
    const wrapper = mount(CredentialPage, {
      global: { plugins: [Antd], directives: { permission: () => {} }, stubs: { Dialog: dialog, FontAwesomeIcon: true } },
    })
    try {
      await flushPromises()
      expect(getCredentailList.mock.calls).toEqual([[{ page: 1, size: 10, search: 'SSH' }]])
      wrapper.findComponent({ name: 'ATable' }).vm.$emit('change', { current: 2, pageSize: 20 }, {}, { order: 'ascend', field: 'name' })
      await flushPromises()
      const input = wrapper.get('input.ant-input')
      await input.setValue('new')
      await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
      await flushPromises()
      expect(getCredentailList).toHaveBeenLastCalledWith({ page: 1, size: 20, search: 'new', ordering: 'name' })
    } finally { wrapper.unmount() }
  })
  it.each([true, false])('名称和唯一配置按钮打开相同表单，更新权限=%s', async editable => {
    checkPermission.mockImplementation(code => code === 'assets:credentials:view' || (editable && code === 'assets:credentials:update'))
    const wrapper = mount(CredentialPage, {
      global: { plugins: [Antd], directives: { permission: () => {} }, stubs: { Dialog: dialog, FontAwesomeIcon: true } },
    })
    try {
      await flushPromises()
      const form = wrapper.findComponent(dialog)
      await wrapper.get('td a').trigger('click')
      expect(form.props()).toMatchObject({ item_id: 8, open: true, readOnly: !editable })
      form.vm.$emit('update:open', false)
      await flushPromises()
      const config = wrapper.findAllComponents(Tooltip).filter(t => ['编辑', '查看'].includes(t.props('title')))
      expect(config.map(t => t.props('title'))).toEqual([editable ? '编辑' : '查看'])
      await config[0].get('button').trigger('click')
      expect(form.props()).toMatchObject({ item_id: 8, open: true, readOnly: !editable })
    } finally { wrapper.unmount() }
  })
})
