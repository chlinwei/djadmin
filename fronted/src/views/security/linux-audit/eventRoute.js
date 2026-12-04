import { checkPermission } from '@/directives/permission/permission'

export const hostAuditEventsRoute = '主机审计日志'
export const hostAuditArchiveRoute = '主机跨规则归档'

export function canViewHostAuditEvents() {
  return ['security:linux-audit:view', 'assets:hosts:view', 'security:linux-audit:events']
    .every(checkPermission)
}
