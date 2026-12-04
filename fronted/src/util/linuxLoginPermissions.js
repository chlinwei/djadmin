import { checkPermission } from '@/directives/permission/permission'

export const linuxLoginPath = '/sys/security/linux-login'

// checkPermission(array) is OR; both read permissions are required at every entry point.
export const canViewLinuxLogin = () =>
  checkPermission('security:linux-login:view') && checkPermission('assets:hosts:view')

export const canConfigureLinuxLogin = () =>
  canViewLinuxLogin() && checkPermission('security:linux-login:configure')
