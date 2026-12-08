import { expect, it, vi } from 'vitest'
import { getToken } from '@/api/user/index.js'
import { checkPermission } from '@/directives/permission/permission'
import router from './index'

vi.mock('@/api/user/index.js', () => ({ getToken: vi.fn() }))
vi.mock('@/api/menu/index.js', () => ({ getMenuList: () => [] }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))

it('异常实例独立页面仅要求登录、服务树和应用查看权限', () => {
  const route = router.resolve('/assets/service-tree/abnormal-instances?project_ids=5')
  expect(route.name).toBe('异常实例明细')
  const guard = route.matched.at(-1).beforeEnter
  expect(guard()).toEqual({ path: '/login' })
  getToken.mockReturnValue('token')
  const required = ['assets:service-tree:view', 'assets:applications:view']
  for (const permission of required) {
    checkPermission.mockImplementation((code) => code === permission)
    expect(guard()).toEqual({ path: '/index' })
  }
  checkPermission.mockImplementation((code) => required.includes(code))
  expect(guard()).toBe(true)
})
