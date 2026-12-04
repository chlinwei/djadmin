import { afterEach, expect, it, vi } from 'vitest'
import { getToken } from '@/api/user/index.js'
import router, { getDynamicalRoutes, staticRouterMap } from './index'
import { checkPermission } from '@/directives/permission/permission'

vi.mock('@/api/user/index.js', () => ({ getToken: vi.fn() }))
vi.mock('@/api/menu/index.js', () => ({ getMenuList: () => [] }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))

afterEach(() => vi.resetAllMocks())

it('resolves bookmarked Linux host audit logs and requires every view permission', () => {
  const params = { ruleId: '4', hostId: '8', auditKey: 'dj0123456789abcdef01234567' }
  const route = router.resolve({ name: '主机审计日志', params })
  expect(route.path).toBe(`/sys/security/linux-audit/rules/4/hosts/8/events/${params.auditKey}`)
  const direct = router.resolve(route.path)
  expect(direct.params).toEqual(params)
  const guard = direct.matched.at(-1).beforeEnter
  expect(guard()).toEqual({ path: '/login' })
  getToken.mockReturnValue('token')
  const required = ['security:linux-audit:view', 'assets:hosts:view', 'security:linux-audit:events']
  for (const omitted of required) {
    checkPermission.mockImplementation((code) => required.includes(code) && code !== omitted)
    expect(guard()).toEqual({ path: '/index' })
  }
  checkPermission.mockImplementation((code) => required.includes(code))
  expect(guard()).toBe(true)
})

it('guards the SSH audit route with login and both view permissions and prevents dynamic replacement', () => {
  const path = '/sys/security/linux-login'
  const route = staticRouterMap.find((entry) => entry.path === '/').children.find((entry) => entry.path === path)
  expect(route.beforeEnter()).toEqual({ path: '/login' })
  getToken.mockReturnValue('token')
  for (const perm of ['security:linux-login:view', 'assets:hosts:view']) {
    checkPermission.mockImplementation((code) => code === perm)
    expect(route.beforeEnter()).toEqual({ path: '/index' })
  }
  checkPermission.mockImplementation((code) => ['security:linux-login:view', 'assets:hosts:view'].includes(code))
  expect(route.beforeEnter()).toBe(true)
  expect(getDynamicalRoutes([{ path, name: 'SSH 登录审计', component: 'security/linux-login/index' }])).toEqual([])
})
