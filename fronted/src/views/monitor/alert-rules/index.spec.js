import { flushPromises, mount } from '@vue/test-utils'
import Antd, { Modal } from 'ant-design-vue'
import { describe, expect, it, vi } from 'vitest'
import * as api from '@/api/monitor'
import { getApplicationList } from '@/api/assets/application'
import { checkPermission } from '@/directives/permission/permission'
import request from '@/util/request'
import AlertRules from './index.vue'
import VmalertEvaluator from '../components/VmalertEvaluator.vue'

const defaultGroup = { id: 'default-id', name: 'default', interval_seconds: 60, scope: 'host', application_id: null }

vi.mock('@/directives/permission/permission', () => ({
  checkPermission: vi.fn((permission) => ['monitor:view', 'monitor:create', 'monitor:update', 'monitor:execute', 'monitor:delete'].includes(permission)),
}))

vi.mock('@/util/request', () => ({ default: { patch: vi.fn() } }))
vi.mock('@/api/assets/application', () => ({ getApplicationList: vi.fn() }))

vi.mock('@/api/monitor', () => ({
  getManagedAlertRules: vi.fn(async () => ({ data: { data: { groups: [defaultGroup], results: [] } } })),
  getVmalertStatus: vi.fn(async () => ({
    data: { data: { process: { store_dir: '/srv/djadmin/vmalert', healthy: false }, published_version: '', loaded: false } },
  })),
  uploadVmalertPackage: vi.fn(async () => ({ data: { data: { digest: 'uploaded-digest' } } })),
  activateVmalertPackage: vi.fn(async () => ({ data: { data: {} } })),
  deleteManagedAlertRules: vi.fn(),
  deleteManagedAlertGroups: vi.fn(),
  publishManagedAlertRules: vi.fn(),
  validateManagedAlertRule: vi.fn(),
  saveManagedAlertRule: vi.fn(),
  saveManagedAlertGroup: vi.fn(),
}))

describe('vmalert rule validation', () => {
  it('validates the draft through vmalert and reports an unavailable evaluator without saving or publishing', async () => {
    const wrapper = mount(AlertRules, {
      global: {
        plugins: [Antd],
        stubs: {
          FontAwesomeIcon: true,
          ATable: true,
          AModal: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
        },
      },
    })
    const button = (text) => wrapper.findAll('button').find((item) => item.text().trim() === text)
    try {
      await flushPromises()
      await wrapper.findAll('[role="menuitem"]').find((item) => item.text().startsWith('default')).trigger('click')
      await button('新增规则').trigger('click')
      const duration = wrapper.findAll('.ant-form-item').find((item) => item.text().includes('持续时间 for（秒）'))
      expect(duration.element.closest('.ant-col-xs-24.ant-col-sm-12').closest('.ant-row').textContent).toContain('评估间隔（秒）')
      expect(duration.get('input').element.value).toBe('300')
      expect(button('验证规则').element.disabled).toBe(true)
      const name = wrapper.findAll('.ant-form-item').find((item) => item.text().includes('名称'))
      await name.get('input').setValue('Host down')
      await wrapper.get('textarea').setValue('up == 0')
      const description = wrapper.findAll('.ant-form-item').find((item) => item.text().includes('描述（description）'))
      await description.get('textarea').setValue('{{ $labels.instance }} is unreachable')
      api.validateManagedAlertRule.mockResolvedValueOnce({ data: { code: 200, data: null } })
      await button('验证规则').trigger('click')
      await flushPromises()
      expect(api.validateManagedAlertRule).toHaveBeenCalledWith(expect.objectContaining({
        name: 'Host down', expression: 'up == 0', group: 'default', for_seconds: 300, description: '{{ $labels.instance }} is unreachable',
      }))
      expect(wrapper.get('.ant-alert-success .ant-alert-message').text()).toBe('vmalert 规则校验通过')

      await description.get('textarea').setValue('{{ $labels.instance }} is down')
      expect(wrapper.text()).not.toContain('校验通过')
      api.validateManagedAlertRule.mockRejectedValueOnce(new Error('无法通过 vmalert 验证规则，请确认评估器已运行后重试'))
      await button('验证规则').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('请确认评估器已运行后重试')
      expect(api.saveManagedAlertRule).not.toHaveBeenCalled()
      expect(api.publishManagedAlertRules).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })
})

it('shows publication separately from the rule switch, filters rules, and switches groups', async () => {
  api.getManagedAlertRules.mockResolvedValueOnce({ data: { data: { groups: [defaultGroup, { id: 'infra-id', name: 'infra', interval_seconds: 30 }], results: [
    { id: 'published', group: 'default', name: 'Published rule', expression: 'up == 0', enabled: false, publication_status: 'published' },
    { id: 'modified', group: 'default', name: 'Modified rule', expression: 'vector(1)', enabled: true, publication_status: 'modified' },
    { id: 'infra-rule', group: 'infra', name: 'Infra rule', expression: 'up > 0', enabled: true, publication_status: 'unpublished' },
  ] } } })
  const wrapper = mount(AlertRules, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true } } })
  try {
    await flushPromises()
    expect(wrapper.find('[aria-label="评估器状态"]').exists()).toBe(false)
    const cells = (id) => wrapper.get(`tr[data-row-key="${id}"]`).findAll('td').map((cell) => cell.text())
    const menuItem = (label) => wrapper.findAll('[role="menuitem"]').find((item) => item.text().startsWith(label))
    expect(menuItem('全部组').classes()).toContain('ant-menu-item-selected')
    expect(cells('published')).toEqual(expect.arrayContaining(['default', '已发布']))
    expect(cells('modified')).toContain('有未发布修改')
    expect(wrapper.get('[aria-label="Published rule规则开关"]').attributes('aria-checked')).toBe('false')
    expect(wrapper.get('[aria-label="Modified rule规则开关"]').attributes('aria-checked')).toBe('true')
    expect(cells('infra-rule')).toContain('infra')
    expect(wrapper.find('[aria-label="删除规则组"]').exists()).toBe(false)
    await wrapper.get('input[placeholder="搜索名称 / PromQL"]').setValue('vector')
    expect(wrapper.find('tr[data-row-key="published"]').exists()).toBe(false)
    expect(wrapper.find('tr[data-row-key="modified"]').exists()).toBe(true)
    await wrapper.get('input[placeholder="搜索名称 / PromQL"]').setValue('')
    await wrapper.get('input[placeholder="搜索规则组"]').setValue('infra')
    expect(menuItem('default')).toBeUndefined()
    expect(menuItem('全部组')).toBeDefined()
    await menuItem('infra').trigger('click')
    expect(wrapper.find('tr[data-row-key="infra-rule"]').exists()).toBe(true)
    expect(wrapper.find('tr[data-row-key="modified"]').exists()).toBe(false)
    expect(wrapper.get('[aria-label="删除规则组"]').element.disabled).toBe(true)
    await menuItem('全部组').trigger('click')
    expect(cells('published')).toContain('default')
    expect(cells('infra-rule')).toContain('infra')
  } finally {
    wrapper.unmount()
  }
})

it('pages locally, counts matching rules and resets the page when filtering', async () => {
  const results = Array.from({ length: 24 }, (_, i) => ({
    id: `rule-${i}`, group: 'default', name: `Rule ${i}`, expression: i < 21 ? 'up' : 'down', enabled: true,
  }))
  api.getManagedAlertRules.mockResolvedValueOnce({ data: { data: { groups: [defaultGroup], results } } })
  const wrapper = mount(AlertRules, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true } } })
  try {
    await flushPromises()
    const rows = () => wrapper.findAll('tr[data-row-key]')
    expect(rows()).toHaveLength(10)
    expect(wrapper.text()).toContain('共 24 条记录')
    await wrapper.get('.ant-pagination-item-3').trigger('click')
    expect(rows()).toHaveLength(4)
    await wrapper.get('input[placeholder="搜索名称 / PromQL"]').setValue('up')
    expect(wrapper.text()).toContain('共 21 条记录')
    expect(rows()[0].attributes('data-row-key')).toBe('rule-0')
    expect(rows()).toHaveLength(10)
    expect(wrapper.find('.ant-pagination-options-quick-jumper').exists()).toBe(true)
    expect(wrapper.find('.ant-pagination-options-size-changer').exists()).toBe(true)
  } finally {
    wrapper.unmount()
  }
})

it('asks for confirmation before publishing rules', async () => {
  const wrapper = mount(AlertRules, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true, ATable: true } } })
  try {
    await wrapper.findAll('button').find((button) => button.text() === '发布规则').trigger('click')
    await flushPromises()
    const dialog = document.querySelector('.ant-modal-confirm')
    expect(dialog.closest('.ant-modal-wrap').classList.contains('ant-modal-centered')).toBe(true)
    expect(dialog.textContent).toContain('发布当前草稿供 vmalert 加载？')
    expect(api.publishManagedAlertRules).not.toHaveBeenCalled()
  } finally {
    Modal.destroyAll()
    wrapper.unmount()
  }
})

it('requires one application for application groups, clears it for host groups and does not publish', async () => {
  const permissions = checkPermission.getMockImplementation()
  checkPermission.mockImplementation(permission => permission === 'assets:applications:view' || permissions(permission))
  getApplicationList.mockResolvedValue({ data: { data: { results: [
    { id: 12, name: '订单 MySQL' },
    { id: 42, name: '支付 MySQL' },
  ], totalPages: 1 } } })
  api.saveManagedAlertGroup.mockResolvedValue({ data: { data: { id: 'mysql' } } })
  const wrapper = mount(AlertRules, { global: { plugins: [Antd], stubs: {
    FontAwesomeIcon: true,
    ATable: true,
    AModal: { props: ['open'], template: '<div v-if="open"><slot /><button @click="$emit(\'ok\')">保存组</button></div>' },
    ASelect: { name: 'ScopedSelect', props: ['value', 'options', 'mode', 'placeholder'], template: '<div />' },
  } } })
  try {
    await flushPromises()
    const selects = () => wrapper.findAllComponents({ name: 'ScopedSelect' })
    const scope = () => selects().find(select => select.props('options')?.some(({ value }) => value === 'application'))
    const application = () => selects().find(select => select.props('placeholder') === '请选择一个应用')
    const button = (label) => wrapper.findAll('button').find(item => item.text().trim() === label)
    await button('新增规则组').trigger('click')
    expect(scope().props('value')).toBe('host')
    expect(application()).toBeUndefined()
    scope().vm.$emit('update:value', 'application')
    await flushPromises()
    expect(application().props('mode')).toBeUndefined()
    expect(application().props('options')).toEqual([
      { value: 12, label: '订单 MySQL' },
      { value: 42, label: '支付 MySQL' },
    ])
    await button('保存组').trigger('click')
    expect(api.saveManagedAlertGroup).not.toHaveBeenCalled()
    application().vm.$emit('update:value', 12)
    await button('保存组').trigger('click')
    await flushPromises()
    expect(api.saveManagedAlertGroup).toHaveBeenLastCalledWith({
      id: '', name: '', interval_seconds: 60, scope: 'application', application_id: 12,
    })

    await wrapper.vm.openGroup({ id: 'mysql', name: 'mysql', interval_seconds: 30, scope: 'application', application_id: 12 })
    await flushPromises()
    expect(application().props('value')).toBe(12)
    scope().vm.$emit('update:value', 'host')
    await flushPromises()
    expect(application()).toBeUndefined()
    await button('保存组').trigger('click')
    await flushPromises()
    expect(api.saveManagedAlertGroup).toHaveBeenLastCalledWith({
      id: 'mysql', name: 'mysql', interval_seconds: 30, scope: 'host', application_id: null,
    })
    expect(api.publishManagedAlertRules).not.toHaveBeenCalled()
  } finally {
    checkPermission.mockImplementation(permissions)
    wrapper.unmount()
  }
})

it('toggles only the draft status and refreshes the publication label after confirmation', async () => {
  const alertRule = {
    id: 'existing', group: 'default', name: 'HostDown', expression: 'up == 0', enabled: true, publication_status: 'published',
  }
  const listing = (rule) => ({ data: { data: { groups: [defaultGroup], results: [rule] } } })
  api.getManagedAlertRules.mockResolvedValueOnce(listing(alertRule))
  const wrapper = mount(AlertRules, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true } } })
  try {
    await flushPromises()
    const toggle = () => wrapper.get('[aria-label="HostDown规则开关"]')
    request.patch.mockRejectedValueOnce(new Error('评估器不可用'))
    await toggle().trigger('click')
    await flushPromises()
    expect(toggle().attributes('aria-checked')).toBe('true')

    request.patch.mockResolvedValueOnce({ data: { code: 200, data: { enabled: false } } })
    api.getManagedAlertRules.mockResolvedValueOnce(listing({ ...alertRule, enabled: false, publication_status: 'modified' }))
    await toggle().trigger('click')
    await flushPromises()
    expect(request.patch).toHaveBeenLastCalledWith('monitor/alert-rules/existing/enabled/', { enabled: false })
    expect(toggle().attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).toContain('有未发布修改')
    expect(api.publishManagedAlertRules).not.toHaveBeenCalled()
  } finally {
    wrapper.unmount()
  }

  const originalCheck = checkPermission.getMockImplementation()
  checkPermission.mockImplementation((permission) => permission === 'monitor:view')
  api.getManagedAlertRules.mockResolvedValueOnce(listing(alertRule))
  const readOnly = mount(AlertRules, { global: { plugins: [Antd], stubs: { FontAwesomeIcon: true } } })
  try {
    await flushPromises()
    expect(readOnly.get('[aria-label="HostDown规则开关"]').element.disabled).toBe(true)
  } finally {
    readOnly.unmount()
    checkPermission.mockImplementation(originalCheck)
  }
})

describe('vmalert package activation', () => {
  it('tracks transfer progress, waits for validation, and activates only after confirmation', async () => {
    let finishUpload
    let finishStatus
    api.uploadVmalertPackage.mockImplementationOnce(() => new Promise((resolve) => { finishUpload = resolve }))
    const wrapper = mount(VmalertEvaluator, {
      global: {
        plugins: [Antd],
        stubs: {
          ASpace: { template: '<div><slot /></div>' },
          ACard: { template: '<div><slot /></div>' },
          AUpload: {
            props: ['beforeUpload'],
            template: '<div><input data-test="upload" type="file" @change="choose"><slot /></div>',
            methods: { choose() { this.beforeUpload(new File(['archive'], 'vmutils.tar.gz')) } },
          },
        },
      },
    })
    try {
      await flushPromises()
      const evaluatorStatus = () => wrapper.get('[aria-label="评估器状态"]').text()
      expect(evaluatorStatus()).toContain('未启用')
      expect(wrapper.get('.ant-descriptions code').text()).toBe('/srv/djadmin/vmalert')
      expect(wrapper.find('.ant-descriptions input').exists()).toBe(false)
      const button = (text) => wrapper.findAll('button').find((item) => item.text().replace(/\s/g, '') === text)
      expect(button('启用版本')).toBeUndefined()
      await wrapper.get('[data-test="upload"]').trigger('change')
      await flushPromises()
      const [file, onProgress] = api.uploadVmalertPackage.mock.calls[0]
      expect(file.name).toBe('vmutils.tar.gz')
      expect(wrapper.get('span[role="status"]').text()).toContain('正在上传')
      onProgress({ loaded: 3, total: 4 })
      await flushPromises()
      expect(wrapper.get('.ant-progress').text()).toContain('75%')
      onProgress({ loaded: 4, total: 4 })
      await flushPromises()
      expect(wrapper.get('span[role="status"]').text()).toContain('等待后端校验并保存')
      expect(button('启用版本')).toBeUndefined()
      finishUpload({ data: { data: { digest: 'uploaded-digest' } } })
      await flushPromises()
      expect(wrapper.find('.ant-progress').exists()).toBe(false)
      expect(api.activateVmalertPackage).not.toHaveBeenCalled()
      expect(wrapper.text()).toContain('已上传：uploaded-digest')
      api.getVmalertStatus.mockImplementationOnce(() => new Promise((resolve) => { finishStatus = resolve }))
      await button('启用版本').trigger('click')
      await flushPromises()
      const activateDialog = [...document.querySelectorAll('.ant-modal-centered .ant-modal-confirm')]
        .find((dialog) => dialog.textContent.includes('启用上传的版本并重启评估器？'))
      expect(api.activateVmalertPackage).not.toHaveBeenCalled()
      activateDialog.querySelector('.ant-modal-confirm-btns .ant-btn-primary').click()
      await flushPromises()
      expect(api.activateVmalertPackage).toHaveBeenCalledTimes(1)
      expect(api.activateVmalertPackage).toHaveBeenCalledWith('uploaded-digest')
      expect(button('启用版本')).toBeUndefined()
      expect(evaluatorStatus()).toContain('已请求启用，等待就绪')
      finishStatus({ data: { data: { process: { requested: 'uploaded-digest', healthy: false } } } })
      await flushPromises()
      expect(button('启用版本')).toBeUndefined()

      const refresh = () => button('刷新').trigger('click')
      api.getVmalertStatus.mockResolvedValueOnce({
        data: { data: { process: { requested: 'uploaded-digest', running: 'old-digest', healthy: true, failed: 'uploaded-digest' } } },
      })
      await refresh()
      await flushPromises()
      expect(evaluatorStatus()).toContain('启动失败')
      api.getVmalertStatus.mockResolvedValueOnce({
        data: { data: { process: { requested: 'uploaded-digest', running: 'uploaded-digest', healthy: true } } },
      })
      await refresh()
      await flushPromises()
      expect(evaluatorStatus()).toContain('运行中')

      api.uploadVmalertPackage.mockResolvedValueOnce({ data: { data: { digest: 'different-digest' } } })
      await wrapper.get('[data-test="upload"]').trigger('change')
      await flushPromises()
      expect(button('启用版本')).toBeDefined()
    } finally {
      Modal.destroyAll()
      wrapper.unmount()
    }
  })
})
