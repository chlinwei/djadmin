import { flushPromises, mount } from '@vue/test-utils'
import Antd from 'ant-design-vue'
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

it('loads current host distributions and groups kernel versions by major and minor', async () => {
    getHostStatistics.mockResolvedValue({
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
            },
        },
    })
    const router = createRouter({
        history: createMemoryHistory(),
        routes: [{ path: '/assets/hosts/statistics', component: HostStatistics }],
    })
    await router.push('/assets/hosts/statistics')
    wrapper = mount(HostStatistics, {
        global: { plugins: [Antd, router], stubs: ['FontAwesomeIcon'] },
    })
    await flushPromises()

    expect(getHostStatistics).toHaveBeenCalledOnce()
    expect(wrapper.text()).toContain('操作系统未知')
    expect(wrapper.text()).toContain('ubuntu · 22.04')
    expect(wrapper.text()).toContain('6.8')
    expect(wrapper.text()).toContain('6 台')
    expect(wrapper.text()).toContain('5.14')
})
