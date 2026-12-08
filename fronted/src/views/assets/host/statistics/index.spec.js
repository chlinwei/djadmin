import { flushPromises, mount } from '@vue/test-utils'
import Antd, { Select } from 'ant-design-vue'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { getHostStatistics } from '@/api/assets/host'
import HostStatistics from './index.vue'

vi.mock('@/api/assets/host', () => ({ getHostStatistics: vi.fn() }))

let wrapper

afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
    vi.clearAllMocks()
})

const response = {
    data: {
        code: 200,
        data: {
            total_hosts: 10,
            recognized_os_hosts: 8,
            os_versions: [
                { name: 'ubuntu', version: '22.04', count: 5 },
                { name: 'rocky', version: '9', count: 3 },
                { name: '未知', version: '未识别版本', count: 2 },
            ],
            kernels: [
                { name: '6.8.0-31', count: 4 },
                { name: '6.8.0', count: 2 },
                { name: '5.14.0-1', count: 3 },
                { name: '未知', count: 1 },
            ],
            architectures: [{ name: 'x86_64', count: 8 }, { name: '未知', count: 2 }],
            agent_versions: [{ name: '1.2.3', count: 7 }, { name: '未知', count: 3 }],
            agent_status: { online: 6, disconnected: 2, never_connected: 2 },
            collection_status: { collected: 8, failed: 1, never_collected: 1 },
            groups: [{ id: 3, name: '应用组' }],
            environments: [{ id: 9, name: '生产' }],
        },
    },
}

async function mountStatistics() {
    const router = createRouter({
        history: createMemoryHistory(),
        routes: [
            { path: '/assets/hosts/statistics', component: HostStatistics },
            { path: '/assets/hosts', component: { template: '<div />' } },
        ],
    })
    await router.push('/assets/hosts/statistics')
    wrapper = mount({
        template: '<router-view v-slot="{ Component, route }"><keep-alive include="view_assets_hosts_statistics"><component :is="Component" :key="route.path" /></keep-alive></router-view>',
    }, {
        global: { plugins: [Antd, router], stubs: ['FontAwesomeIcon'] },
    })
    return router
}

it('loads current host distributions and groups kernel versions by major and minor', async () => {
    getHostStatistics.mockResolvedValue(response)
    const router = await mountStatistics()
    await flushPromises()

    expect(getHostStatistics).toHaveBeenCalledOnce()
    expect(wrapper.text()).not.toContain('统计口径')
    expect(wrapper.text()).not.toContain('主机信息采集')
    expect(wrapper.find('a[href*="collection_status"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('操作系统未知')
    expect(wrapper.text()).toContain('ubuntu · 22.04')
    expect(wrapper.text()).toContain('6.8')
    expect(wrapper.text()).toContain('6 台')
    expect(wrapper.text()).toContain('5.14')

    const [environment, group] = wrapper.findAllComponents(Select)
    environment.vm.$emit('update:value', 9)
    environment.vm.$emit('change', 9)
    group.vm.$emit('update:value', 3)
    group.vm.$emit('change', 3)
    await flushPromises()
    expect(getHostStatistics).toHaveBeenLastCalledWith({ group_id: 3, environment: 9 })
    expect(wrapper.get('a[href*="agent_status=online"]').text()).toBe('在线 6 台')
    const offline = wrapper.get('a[href*="agent_status=offline"]')
    expect(offline.text()).toBe('离线 4 台')
    expect(wrapper.text()).toContain('其中从未连接 2 台')
    await offline.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ group_id: '3', environment: '9', agent_status: 'offline' })
})

it('shows first-load feedback and refreshes a cached tab without blanking its last result', async () => {
    let finishFirstLoad
    getHostStatistics.mockReturnValueOnce(new Promise((resolve) => { finishFirstLoad = resolve }))
    const router = await mountStatistics()

    expect(getHostStatistics).toHaveBeenCalledOnce()
    expect(wrapper.get('[role="status"]').text()).toContain('正在加载主机统计')
    expect(wrapper.text()).not.toContain('纳管主机')
    finishFirstLoad(response)
    await flushPromises()
    expect(wrapper.text()).toContain('纳管主机')

    await router.push('/assets/hosts')
    let failRefresh
    getHostStatistics.mockReturnValueOnce(new Promise((_, reject) => { failRefresh = reject }))
    await router.push('/assets/hosts/statistics')
    await flushPromises()
    expect(getHostStatistics).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('纳管主机')
    failRefresh(new Error('请求超时'))
    await flushPromises()
    expect(wrapper.text()).toContain('请求超时')
    expect(wrapper.text()).toContain('当前显示上次成功加载的统计')
    expect(wrapper.text()).toContain('纳管主机')

    let finishScopedLoad
    getHostStatistics.mockReturnValueOnce(new Promise((resolve) => { finishScopedLoad = resolve }))
    const environment = wrapper.findAllComponents(Select)[0]
    environment.vm.$emit('update:value', 9)
    environment.vm.$emit('change', 9)
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('正在加载主机统计')
    expect(wrapper.text()).not.toContain('纳管主机')
    finishScopedLoad(response)
    await flushPromises()
    expect(wrapper.get('a[href*="environment=9"]').exists()).toBe(true)
})
