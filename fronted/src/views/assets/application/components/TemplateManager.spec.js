import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import store from '@/store'
import permission from '@/directives/permission/index.js'

vi.mock('@/api/assets/application', () => ({
  getApplicationById: vi.fn(async () => ({ data: { data: { id: 1, name: 'Tomcat' } } })),
  getApplicationDeploymentTemplateList: vi.fn(() => Promise.resolve({
    data: { data: { results: [
      { id: 2, name: 'tomcat-systemd', application: 1, application_name: 'Tomcat', control_type: 'systemd', run_user: 'app', app_home: '/srv/tomcat', enabled: true, service_count: 0 },
    ], count: 1 } },
  })),
  batchDeleteApplicationDeploymentTemplates: vi.fn(() => Promise.resolve({ data: { data: null } })),
  getApplicationList: vi.fn(async () => ({ data: { data: { results: [{ id: 1, name: 'Tomcat' }] } } })),
  getApplicationDeploymentTemplate: vi.fn(async () => ({ data: { data: {
    id: 2, application: 1, name: 'tomcat-systemd', control_type: 'systemd', service_name: 'tomcat', run_user: 'app',
  } } })),
  saveApplicationDeploymentTemplate: vi.fn(async () => ({ data: { data: { id: 2 } } })),
}))

vi.mock('@/api/monitor', () => ({
  getLogProcessingRules: vi.fn(async () => ({ data: { data: { results: [] } } })),
  getLogCollectionFilterRules: vi.fn(async () => ({ data: { data: { results: [] } } })),
}))

vi.mock('@/util/deleteConfirm', () => ({
  openDeleteConfirm: vi.fn(),
}))

import * as applicationApi from '@/api/assets/application'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import TemplateManager from './TemplateManager.vue'
import TemplateDialog from './TemplateDialog.vue'

const TemplateDialogStub = {
  name: 'TemplateDialog',
  props: ['open', 'templateId', 'copyFromId', 'initialApplicationId', 'readOnly'],
  template: '<div class="template-dialog-stub" />',
}

function mountPage(stubs = {}) {
  return mount(TemplateManager, {
    props: { applicationId: 1 },
    attachTo: document.body,
    global: {
      plugins: [Antd],
      stubs: {
        TemplateDialog: TemplateDialogStub,
        FontAwesomeIcon: true,
        ...stubs,
      },
      directives: {
        permission,
      },
    },
  })
}

describe('TemplateManager', () => {
  it('saves the first template with an empty macro value through real modal portals and refreshes the empty list', async () => {
    applicationApi.getApplicationDeploymentTemplateList.mockResolvedValueOnce({ data: { data: { results: [], count: 0 } } })
    const wrapper = mountPage({ TemplateDialog: false })
    try {
      await flushPromises()
      expect(wrapper.vm.templates).toEqual([])
      await wrapper.vm.openCreate()
      await flushPromises()
      const dialog = wrapper.findComponent(TemplateDialog)
      Object.assign(dialog.vm.form, { name: 'tomcat-systemd', run_user: 'app', service_name: 'tomcat' })
      dialog.vm.addMacro()
      await flushPromises()
      await dialog.findComponent({ name: 'ATable' }).find('input.ant-input').setValue('LOG_DIR')
      await dialog.vm.saveTemplate()
      await flushPromises()
      expect(applicationApi.saveApplicationDeploymentTemplate).toHaveBeenCalledWith(
        expect.objectContaining({
          application: 1, name: 'tomcat-systemd',
          macro_definitions: [{ name: 'LOG_DIR', value: '', description: '', per_instance: false }],
        }),
      )
      expect(wrapper.vm.templateDialogOpen).toBe(false)
      expect(wrapper.vm.templates).toHaveLength(1)
      expect(document.body.textContent).toContain('tomcat-systemd')
      await wrapper.vm.openEdit({ id: 2 })
      await flushPromises()
      expect(dialog.vm.form.name).toBe('tomcat-systemd')
      await dialog.vm.saveTemplate()
      await flushPromises()
      expect(wrapper.vm.templateDialogOpen).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps the same editor instance while refreshing the list', async () => {
    const wrapper = mountPage({ TemplateDialog: false })
    try {
      await flushPromises()
      wrapper.vm.openCreate()
      await flushPromises()
      const dialog = wrapper.findComponent(TemplateDialog)
      const listContent = document.body.querySelector('.template-manager-content')
      expect(listContent).not.toBeNull()
      expect(dialog.vm.$.parent.uid).toBe(wrapper.vm.$.uid)
      expect(listContent.contains(dialog.vm.$.vnode.el)).toBe(false)
      const uid = dialog.vm.$.uid
      await wrapper.vm.handleTemplateSaved()
      await flushPromises()
      expect(wrapper.findComponent(TemplateDialog).vm.$.uid).toBe(uid)
      expect(wrapper.vm.templateDialogOpen).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('searches after typing, resets the page and clears the filter immediately', async () => {
    const wrapper = mountPage()
    try {
      await flushPromises()
      await wrapper.vm.changePage({ current: 2, pageSize: 20 })
      vi.useFakeTimers()
      const input = wrapper.get('.ant-input-search input')
      await input.setValue('systemd')
      await vi.advanceTimersByTimeAsync(349)
      expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2, search: '' }))
      await vi.advanceTimersByTimeAsync(1)
      expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenLastCalledWith(expect.objectContaining({ application: 1, page: 1, search: 'systemd' }))
      await input.setValue('')
      await flushPromises()
      expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenLastCalledWith(expect.objectContaining({ application: 1, page: 1, search: '' }))
    } finally {
      vi.useRealTimers()
      wrapper.unmount()
    }
  })

  const originalRoles = store.state.role_codes
  const originalPerms = store.state.perms
  beforeEach(() => {
    store.state.role_codes = ['admin']
    store.state.perms = []
  })
  afterEach(() => {
    store.state.role_codes = originalRoles
    store.state.perms = originalPerms
    document.body.innerHTML = ''
    vi.clearAllMocks()
  })

  it('仅应用查看权限显示可点击的查看按钮、顶部提示，且不显示写操作', async () => {
    store.state.role_codes = ['readonly']
    store.state.perms = ['assets:applications:view']
    const wrapper = mountPage()
    await flushPromises()

    const view = document.body.querySelector('[data-view-template]')
    expect(view).not.toBeNull()
    expect(view.classList.contains('ant-btn-link')).toBe(true)
    expect(view.classList.contains('detail-action')).toBe(true)
    expect(view.textContent.trim()).toBe('查看')
    const tooltip = wrapper.findAllComponents({ name: 'ATooltip' })
      .find((item) => item.props('title') === '查看')
    expect(tooltip.props('placement')).toBe('top')
    view.dispatchEvent(new MouseEvent('mouseenter', { bubbles: true }))
    await new Promise((resolve) => setTimeout(resolve, 150))
    await flushPromises()
    expect(document.body.querySelector('.ant-tooltip-inner')?.textContent).toBe('查看')
    expect([...document.body.querySelectorAll('tbody button:not([role="switch"])')].filter((button) => button.style.display !== 'none')).toEqual([view])
    expect(document.body.querySelector('tbody button[role="switch"]').disabled).toBe(true)
    const create = wrapper.findAll('.template-manager-toolbar button').find((item) => item.text().includes('新增模板'))
    expect(create.element.style.display).toBe('none')
    view.click()
    await flushPromises()
    const dialog = wrapper.findComponent(TemplateDialogStub)
    expect(dialog.props()).toMatchObject({ open: true, templateId: 2, copyFromId: null, readOnly: true })
    expect(wrapper.vm.columns.find((column) => column.key === 'action')).toMatchObject({ fixed: 'right', width: 220 })
    expect(wrapper.findComponent({ name: 'ATable' }).props('scroll')).toEqual({ x: 1200 })
    wrapper.unmount()
  })

  it('loads and shows the templates for the given application', async () => {
    const wrapper = mountPage()
    await flushPromises()

    expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenCalledWith(
      expect.objectContaining({ application: 1 }),
    )
    expect(wrapper.vm.templates).toEqual([
      expect.objectContaining({ id: 2, name: 'tomcat-systemd' }),
    ])
    expect(document.body.querySelector('[data-view-template]')).toBeNull()
    expect(wrapper.findAllComponents({ name: 'ATooltip' }).some(item => item.props('title') === '编辑')).toBe(true)
    wrapper.unmount()
  })

  it('新增模板会打开 TemplateDialog 且不带 templateId/copyFromId，并预填所属应用', async () => {
    const wrapper = mountPage()
    await flushPromises()

    await wrapper.vm.openCreate()
    const dialog = wrapper.findComponent(TemplateDialogStub)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('templateId')).toBeNull()
    expect(dialog.props('copyFromId')).toBeNull()
    expect(dialog.props('initialApplicationId')).toBe(1)
    expect(dialog.props('readOnly')).toBe(false)
    wrapper.unmount()
  })

  it('编辑/复制会分别带上对应的 templateId/copyFromId', async () => {
    const wrapper = mountPage()
    await flushPromises()

    await wrapper.vm.openEdit({ id: 2 })
    let dialog = wrapper.findComponent(TemplateDialogStub)
    expect(dialog.props('templateId')).toBe(2)
    expect(dialog.props('copyFromId')).toBeNull()
    expect(dialog.props('readOnly')).toBe(false)

    await wrapper.vm.openCopy({ id: 2 })
    dialog = wrapper.findComponent(TemplateDialogStub)
    expect(dialog.props('templateId')).toBeNull()
    expect(dialog.props('copyFromId')).toBe(2)
    expect(dialog.props('readOnly')).toBe(false)
    wrapper.unmount()
  })

  it('从查看切换到编辑、复制或新增不会残留只读状态', async () => {
    const wrapper = mountPage()
    await flushPromises()
    for (const action of ['openEdit', 'openCopy', 'openCreate']) {
      await wrapper.vm.openView({ id: 2 })
      expect(wrapper.findComponent(TemplateDialogStub).props('readOnly')).toBe(true)
      await wrapper.vm[action]({ id: 2 })
      expect(wrapper.findComponent(TemplateDialogStub).props('readOnly')).toBe(false)
    }
    wrapper.unmount()
  })
  it('保存后刷新列表', async () => {
    const wrapper = mountPage()
    await flushPromises()

    const dialog = wrapper.findComponent(TemplateDialogStub)
    await dialog.vm.$emit('saved')
    await flushPromises()

    expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('删除会调用删除确认，确认后请求删除接口并刷新列表', async () => {
    const wrapper = mountPage()
    await flushPromises()

    await wrapper.vm.confirmDelete({ id: 2, name: 'tomcat-systemd' })

    expect(openDeleteConfirm).toHaveBeenCalledWith(expect.objectContaining({
      title: '确认删除部署模板',
      items: ['Tomcat / tomcat-systemd'],
    }))

    const { onConfirm } = openDeleteConfirm.mock.calls.at(-1)[0]
    await onConfirm()

    expect(applicationApi.batchDeleteApplicationDeploymentTemplates).toHaveBeenCalledWith([2])
    expect(applicationApi.getApplicationDeploymentTemplateList).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })
})
