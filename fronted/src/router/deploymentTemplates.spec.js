import { expect, it, vi } from 'vitest'
import { getToken } from '@/api/user/index.js'
import { checkPermission } from '@/directives/permission/permission'
import router, { staticRouterMap } from './index'

vi.mock('@/api/user/index.js', () => ({ getToken: vi.fn() }))
vi.mock('@/api/menu/index.js', () => ({ getMenuList: () => [] }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))

it('resolves a direct template URL with application scope and read permission', () => {
  const resolved = router.resolve('/assets/applications/42/deployment-templates')
  expect(resolved.name).toBe('部署模板管理')
  const route = staticRouterMap.find((entry) => entry.path === '/').children.find((entry) => entry.name === resolved.name)
  expect(route.props(resolved)).toEqual({ applicationId: 42 })
  expect(route.beforeEnter()).toEqual({ path: '/login' })
  getToken.mockReturnValue('token')
  expect(route.beforeEnter()).toEqual({ path: '/index' })
  checkPermission.mockImplementation((permission) => permission === 'assets:applications:view')
  expect(route.beforeEnter()).toBe(true)
})
