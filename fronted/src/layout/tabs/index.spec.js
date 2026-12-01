import { flushPromises, mount } from '@vue/test-utils'
import Antd, { Tooltip } from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/router', async () => {
  const { createMemoryHistory, createRouter } = await import('vue-router')
  return { default: createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/index', name: '首页', component: { template: '<div />' } },
      { path: '/assets/service-tree/index', name: '服务树', component: { template: '<div />' } },
      { path: '/monitor/logging/center', name: '日志中心', component: { template: '<div />' } },
      { path: '/monitor/alerts', name: '告警', component: { template: '<div />' } },
      { path: '/monitor/notification/maintenance', name: '维护窗口', component: { template: '<div />' } },
    ],
  }) }
})
vi.mock('@/api/menu/index.js', () => ({
  getMenuList: () => [
    { id: 1, name: '资产管理', path: '/assets', menu_type: 'M', location: 1, children: [
      { id: 2, name: '服务树', path: '/assets/service-tree/index', menu_type: 'C' },
    ] },
    { id: 3, name: '监控中心', path: '/monitor', menu_type: 'M', location: 1, children: [
      { id: 4, name: '日志中心', path: '/monitor/logging/center', menu_type: 'C' },
    ] },
  ],
}))

import router from '@/router'
import store from '@/store/index.js'
import Tabs from './index.vue'
import Menu from '@/layout/menu/index.vue'

let wrapper
afterEach(() => {
  wrapper?.unmount()
  vi.useRealTimers()
  vi.restoreAllMocks()
  store.commit('close_all_tabs')
})

it('快速掠过关闭按钮不弹提示，停留后提示在下方且不拦截点击', async () => {
  await router.push('/assets/service-tree/index')
  wrapper = mount(Tabs, { attachTo: document.body, global: { plugins: [Antd, store, router] } })
  await flushPromises()
  vi.useFakeTimers()

  const button = wrapper.get('.tabs-action-btn')
  const tip = () => document.querySelector('[role="tooltip"]')
  await button.trigger('mouseenter')
  await vi.advanceTimersByTimeAsync(150)
  await button.trigger('mouseleave', { relatedTarget: document.body })
  await vi.advanceTimersByTimeAsync(400)
  expect(tip()).toBeNull()

  await button.trigger('mouseenter')
  await vi.advanceTimersByTimeAsync(400)
  const popup = tip()?.closest('.ant-tooltip')
  expect(popup?.textContent).toContain('关闭全部标签页（保留首页）')
  expect(wrapper.getComponent(Tooltip).props('placement')).toBe('bottomRight')
  expect(popup.style.pointerEvents).toBe('none')

  await button.trigger('click')
  await vi.useRealTimers()
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/index')
  expect(store.state.tabs.every(({ key }) => key === '/index')).toBe(true)
})

describe('service tree tab navigation', () => {
  it.each([
    ['/assets/service-tree/index', '服务树', 'dependencies'],
    ['/monitor/logging/center', '日志中心', 'config'],
  ])('updates one %s tab without duplicate navigation and reopens its latest location', async (path, title, panel) => {
    await router.push(path)
    wrapper = mount({
      components: { Menu, Tabs },
      template: '<Menu /><Tabs />',
    }, { global: {
      plugins: [Antd, store, router],
      components: { FontAwesomeIcon: { template: '<span />' } },
    } })
    await flushPromises()
    expect(wrapper.find('.ant-menu-item-selected').text()).toBe(title)
    const push = vi.spyOn(router, 'push')
    const location = `${path}?application_service_id=21&panel=${panel}`
    await router.replace(location)
    await flushPromises()

    expect(store.state.tabs).toEqual([{ title, key: location }])
    expect(store.state.selectedKeys).toEqual([path])
    expect(wrapper.find('.ant-menu-item-selected').text()).toBe(title)
    expect(push).not.toHaveBeenCalled()
    await router.push('/index')
    await flushPromises()
    expect(wrapper.find('.ant-menu-item-selected').text()).toBe('首页')
    store.state.activeKey = location
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe(location)
    expect(store.state.tabs.filter((tab) => tab.title === title)).toHaveLength(1)
    expect(wrapper.find('.ant-menu-item-selected').text()).toBe(title)
  })
})

it('reuses the maintenance tab when an alert prefill is consumed and the list is reopened', async () => {
  const path = '/monitor/notification/maintenance'
  const title = '维护窗口'
  await router.push('/monitor/alerts')
  wrapper = mount(Tabs, { global: { plugins: [Antd, store, router] } })
  const expectMaintenanceTab = (key) => {
    expect(store.state.tabs.filter(tab => tab.title === title)).toEqual([{ title, key }])
    expect(store.state.activeKey).toBe(key)
  }

  const prefill = `${path}?alertname=InstanceDown`
  await router.push(prefill)
  await flushPromises()
  expectMaintenanceTab(prefill)

  // The maintenance page clears the one-time prefill with router.replace.
  await router.replace(path)
  await flushPromises()
  expectMaintenanceTab(path)

  await router.push('/monitor/alerts')
  await router.push(path)
  await flushPromises()
  expectMaintenanceTab(path)
  expect(router.currentRoute.value.query).toEqual({})
})
