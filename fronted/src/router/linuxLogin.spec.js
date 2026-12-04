import { afterEach, expect, it, vi } from 'vitest'
import { getToken } from '@/api/user/index.js'
import router, { getDynamicalRoutes, staticRouterMap } from './index'
import { checkPermission } from '@/directives/permission/permission'

vi.mock('@/api/user/index.js', () => ({ getToken: vi.fn() }))
vi.mock('@/api/menu/index.js', () => ({ getMenuList: () => [] }))
vi.mock('@/directives/permission/permission', () => ({ checkPermission: vi.fn() }))

afterEach(() => vi.resetAllMocks())

const auditKey = 'dj0123456789abcdef01234567'
it.each([
  ['规则全部主机日志', { ruleId: '4' }, '/sys/security/linux-audit/rules/4/events'],
  ['主机审计日志', { ruleId: '4', hostId: '8', auditKey }, `/sys/security/linux-audit/rules/4/hosts/8/events/${auditKey}`],
  ['主机跨规则归档', { hostId: '8' }, '/sys/security/linux-audit/hosts/8/archive'],
])('resolves bookmarked %s and requires every view permission', (name, params, path) => {
  const route = router.resolve({ name, params })
  expect(route.path).toBe(path)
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
