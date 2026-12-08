import { expect, it, vi } from 'vitest'
import router from './index'

vi.mock('@/api/user/index.js', () => ({ getToken: vi.fn() }))
vi.mock('@/api/menu/index.js', () => ({ getMenuList: () => [] }))
vi.mock('../layout/index.vue', () => ({ default: {} }))
vi.mock('../views/assets/host/index.vue', () => ({ default: {} }))

it('removes retired collection filters from host URLs without dropping active filters', async () => {
    await router.push('/assets/hosts?collection_status=collected')
    expect(router.currentRoute.value.fullPath).toBe('/assets/hosts')

    await router.push('/assets/hosts?collection_status=failed&agent_status=offline&group_id=3&environment=9#list')
    expect(router.currentRoute.value.fullPath).toBe('/assets/hosts?agent_status=offline&group_id=3&environment=9#list')
})
