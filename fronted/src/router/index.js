import { createRouter, createWebHistory } from 'vue-router'
import { getToken } from '@/api/user/index.js'
import { getMenuList } from '@/api/menu/index.js'
import { canViewLinuxLogin, linuxLoginPath } from '@/util/linuxLoginPermissions'
import { canViewHostAuditEvents, hostAuditArchiveRoute, hostAuditEventsRoute, ruleAuditEventsRoute } from '@/views/security/linux-audit/eventRoute'
import { serviceTreeAbnormalRoute } from '@/views/assets/service-tree/navigation'
import { canViewAbnormalInstances } from '@/views/assets/service-tree/configPermissions'
import { checkPermission } from '@/directives/permission/permission'
// 菜单动态入口不包含测试文件，避免组件测试及 Vitest 被打入生产懒加载包。
export const modules = import.meta.glob(["../views/**", "!../views/**/*.{spec,test}.{js,ts}"]);

function guardHostAuditEvents() {
    if (!getToken()) return { path: '/login' }
    return canViewHostAuditEvents() || { path: '/index' }
}

export const staticRouterMap = [
    {
        path: '/login',
        name: 'login',
        component: () => import('../views/Login.vue')
    },
    {
        path: '/assets/hosts/webssh',
        name: 'webssh-page',
        component: () => import('../views/assets/host/webssh/index.vue')
    },
    {
        path: '/',
        name: 'dashbaord',
        component: () => import('../layout/index.vue'),
        redirect: '/index',
        children: [
            {
                path: '/index',
                name: '首页',
                component: () => import('../views/index/index.vue'),
            },
            {
                path: '/docs',
                name: '文档中心',
                component: () => import('../views/docs/index.vue'),
                // Common documentation is available to every signed-in user, independent of RBAC menus.
                beforeEnter: () => getToken() ? true : { path: '/login' },
            },
            {
                path: '/sys/userCenter',
                name: '个人中心',
                component: () => import('../views/userCenter/index.vue')
            },
            {
                path: '/sys/scheduler',
                name: '定时任务中心',
                component: () => import('../views/sys/scheduler/index.vue'),
            },
            {
                path: '/sys/automation',
                name: '自动化任务',
                component: () => import('../views/automation/automationtask/index.vue'),
            },
            {
                path: '/sys/inspection',
                name: '巡检中心',
                component: () => import('../views/inspection/index.vue'),
            },
            {
                path: '/sys/user-groups',
                name: '用户组',
                component: () => import('../views/sys/usergroups/index.vue'),
            },
            {
                path: '/sys/security/issues',
                name: '安全问题',
                component: () => import('../views/security/issues/index.vue'),
            },
            {
                path: '/sys/security/issues/:id',
                name: '安全问题详情',
                component: () => import('../views/security/issues/detail.vue'),
            },
            {
                path: '/sys/security/issues/:id/history',
                name: '安全问题检查记录',
                component: () => import('../views/security/issues/detail.vue'),
                props: { fullHistory: true },
            },
            {
                path: '/sys/security/baseline',
                name: '基线扫描',
                component: () => import('../views/security/baseline/index.vue'),
            },
            {
                path: '/sys/security/linux-audit',
                name: 'Linux 审计',
                component: () => import('../views/security/linux-audit/index.vue'),
            },
            {
                path: '/sys/security/linux-audit/rules/:ruleId/events',
                name: ruleAuditEventsRoute,
                component: () => import('../views/security/linux-audit/events.vue'),
                props: route => ({ ruleId: route.params.ruleId, allHosts: true, hostId: route.query.host_id }),
                beforeEnter: guardHostAuditEvents,
            },
            {
                path: '/sys/security/linux-audit/rules/:ruleId/hosts/:hostId/events/:auditKey',
                name: hostAuditEventsRoute,
                component: () => import('../views/security/linux-audit/events.vue'),
                props: true,
                beforeEnter: guardHostAuditEvents,
            },
            {
                path: '/sys/security/linux-audit/hosts/:hostId/archive',
                name: hostAuditArchiveRoute,
                component: () => import('../views/security/linux-audit/archive.vue'),
                props: true,
                beforeEnter: guardHostAuditEvents,
            },
            {
                path: linuxLoginPath,
                name: 'SSH 登录审计',
                component: () => import('../views/security/linux-login/index.vue'),
                beforeEnter: () => {
                    if (!getToken()) return { path: '/login' }
                    return canViewLinuxLogin() || { path: '/index' }
                },
            },
            {
                path: '/sys/security/baseline/scans/:id',
                name: '扫描详情页',
                component: () => import('../views/security/baseline/scanDetail.vue'),
            },
            {
                path: '/sys/automation/logs',
                name: '运行记录中心',
                component: () => import('../views/automation/logs/index.vue'),
            },
            {
                path: '/sys/automation/templates',
                name: '模板',
                component: () => import('../views/automation/templates/index.vue'),
            },
            {
                path: '/sys/automation/inventory',
                name: 'Inventory管理',
                component: () => import('../views/automation/inventory/index.vue'),
            },
            {
                // 监控中心菜单已按职能分组（监控告警/通知管理/日志管理），旧扁平地址全部重定向兜底。
                path: '/monitor',
                redirect: '/monitor/alerting/dashboard',
            },
            {
                path: '/monitor/alerting/dashboard',
                name: '智能监控',
                component: () => import('../views/monitor/index.vue'),
            },
            {
                path: '/monitor/alerting/rules',
                name: '告警规则',
                component: () => import('../views/monitor/alert-rules/index.vue'),
            },
            {
                path: '/monitor/alert-rules',
                redirect: '/monitor/alerting/rules',
            },
            {
                path: '/monitor/alerting/alerts',
                name: '告警',
                component: () => import('../views/monitor/alerts/index.vue'),
            },
            {
                path: '/monitor/alerts',
                redirect: '/monitor/alerting/alerts',
            },
            {
                path: '/monitor/alerting/explore',
                name: 'Explore',
                component: () => import('../views/monitor/explore/index.vue'),
            },
            {
                path: '/monitor/explore',
                redirect: '/monitor/alerting/explore',
            },
            {
                path: '/monitor/notification/media',
                name: '媒介',
                component: () => import('../views/monitor/media/index.vue'),
            },
            {
                path: '/monitor/media',
                redirect: '/monitor/notification/media',
            },
            {
                path: '/monitor/notification/policies',
                name: '通知策略',
                component: () => import('../views/monitor/notification-policies/index.vue'),
            },
            {
                path: '/monitor/notification/maintenance',
                name: '维护窗口',
                component: () => import('../views/monitor/maintenance/index.vue'),
            },
            {
                path: '/monitor/notification-policies',
                redirect: '/monitor/notification/policies',
            },
            {
                // 旧「告警路由」页已被通知策略树取代：旧地址（菜单/收藏）一律重定向。
                path: '/monitor/alert-routes',
                redirect: '/monitor/notification/policies',
            },
            {
                // 「存储水位」页已并入「日志中心」（能力逐条对照后无遗漏，菜单由迁移 000038 删除）：
                // 旧地址一律重定向兜底，收藏/书签不断链。
                path: '/monitor/logging/overview',
                redirect: '/monitor/logging/center',
            },
            {
                // 日志中心：把「日志存储水位」「日志查询」「逻辑服务的日志配置」合成一个入口
                // （左侧服务树 + 右侧三个 tab）。页面形态与取舍见
                // docs/architecture/LOG_COLLECTION_ARCHITECTURE.md §9.5。
                path: '/monitor/logging/center',
                name: '日志中心',
                component: () => import('../views/monitor/log-center/index.vue'),
            },
            {
                // 日志采集（Filebeat 纳管目标）：从「智能监控 → 纳管目标」拆出，见
                // docs/architecture/SYSTEM_MANAGEMENT_AUDIT.md#menu-structure。exporter 目标留在智能监控页。
                path: '/monitor/logging/collectors',
                name: '日志采集',
                component: () => import('../views/monitor/log-collectors/index.vue'),
            },
            {
                path: '/monitor/logging/storage',
                name: '日志存储',
                component: () => import('../views/monitor/log-storage/index.vue'),
            },
            {
                path: '/monitor/log-storage',
                redirect: '/monitor/logging/storage',
            },
            {
                path: '/monitor/logging/parsers',
                name: '日志处理规则',
                component: () => import('../views/monitor/log-parsers/index.vue'),
            },
            {
                path: '/monitor/log-parsers',
                redirect: '/monitor/logging/parsers',
            },
            {
                path: '/monitor/logging/retention',
                name: '日志保留档位',
                component: () => import('../views/monitor/log-retention/index.vue'),
            },
            {
                path: '/monitor/log-retention',
                redirect: '/monitor/logging/retention',
            },
            {
                path: '/assets/hosts',
                name: '主机管理',
                component: () => import('../views/assets/host/index.vue'),
                alias: ['/assets/host', '/assets/hosts/index', '/assets/host/index', '/assets'],
            },
            {
                path: '/assets/hosts/statistics',
                name: '主机统计',
                component: () => import('../views/assets/host/statistics/index.vue'),
            },
            {
                path: '/assets/projects',
                name: '项目管理',
                component: () => import('../views/assets/projects/index.vue'),
                alias: ['/assets/projects/index'],
            },
            {
                path: '/assets/applications',
                name: '应用管理',
                component: () => import('../views/assets/application/index.vue'),
                alias: ['/assets/application', '/assets/applications/index', '/assets/application/index'],
            },
            {
                path: '/assets/environments',
                name: '环境管理',
                component: () => import('../views/assets/environments/index.vue'),
                alias: ['/assets/environments/index'],
            },
            {
                path: '/assets/applications/:applicationId([1-9]\\d*)/deployment-templates',
                name: '部署模板管理',
                component: () => import('../views/assets/application/components/TemplateManager.vue'),
                props: (route) => ({ applicationId: Number(route.params.applicationId) }),
                beforeEnter: () => {
                    if (!getToken()) return { path: '/login' }
                    return checkPermission('assets:applications:view') || { path: '/index' }
                },
            },
            {
                path: '/assets/credentials',
                name: '凭据管理',
                component: () => import('../views/assets/credential/index.vue'),
                alias: ['/assets/credential', '/assets/credentials/index', '/assets/credential/index'],
            },
            {
                path: '/assets/service-tree',
                name: '服务树管理',
                component: () => import('../views/assets/service-tree/index.vue'),
                alias: ['/assets/service-tree/index'],
            },
            {
                path: serviceTreeAbnormalRoute,
                name: '异常实例明细',
                component: () => import('../views/assets/service-tree/AbnormalInstances.vue'),
                beforeEnter: () => {
                    if (!getToken()) return { path: '/login' }
                    return canViewAbnormalInstances() || { path: '/index' }
                },
            },
            {
                path: '/assets/hosts/detail/:id',
                name: '主机监控',
                component: () => import('../views/assets/host/detail/index.vue'),
            },
        ]
    },
]

// KeepAlive 的 include 按“组件名”匹配，而本项目几乎所有页面都是 index.vue 且未声明 name，
// Vue 会把它们的名字统统推断成 index，无法按名字分别控制各页面的缓存资格。
// 按路由记录路径盖一个唯一名字，使缓存项与 include 一一对应。
export function keepAliveNameOf(path) {
    const normalized = String(path || '').replace(/^\/+/, '').replace(/[^A-Za-z0-9]+/g, '_')
    return `view_${normalized || 'root'}`
}

// 别名路由（alias）会生成独立 record，其 record.path 是别名，但与它共享同一个组件对象；
// 组件名是按原 route.path 盖的，所以取缓存名必须先归一到 aliasOf.path，否则 include 与
// 组件名对不上，页面不会被缓存，已有缓存也可能被提前释放。
export function keepAliveNameOfRecord(record) {
    if (!record) return ''
    const base = record.aliasOf && record.aliasOf.path ? record.aliasOf.path : record.path
    return keepAliveNameOf(base)
}

function withKeepAliveName(loader, path) {
    if (typeof loader !== 'function') {
        return loader
    }
    const name = keepAliveNameOf(path)
    return async () => {
        const loaded = await loader()
        const component = loaded?.default ?? loaded
        if (component && typeof component === 'object') {
            component.name = name
        }
        return component
    }
}

function stampKeepAliveNames(routes) {
    routes.forEach((route) => {
        if (route.component) {
            route.component = withKeepAliveName(route.component, route.path)
        }
        if (Array.isArray(route.children)) {
            stampKeepAliveNames(route.children)
        }
    })
    return routes
}

stampKeepAliveNames(staticRouterMap)

function resolveMenuComponent(componentPath) {
    if (!componentPath) {
        return null
    }

    const normalized = String(componentPath)
        .trim()
        .replace(/^\/+/, '')
        .replace(/\.vue$/i, '')

    const candidateKeys = [
        `../views/${normalized}.vue`,
        `../views/${normalized}/index.vue`,
        `../views/${normalized}`,
        `../views/${normalized}.vue`
            .replace('sys/audit/', 'audit/')
            .replace('/applications/', '/application/')
            .replace('/credentials/', '/credential/')
            .replace('/usercenter/', '/userCenter/'),
        `../views/${normalized}/index.vue`
            .replace('sys/audit/', 'audit/')
            .replace('/applications/', '/application/')
            .replace('/credentials/', '/credential/')
            .replace('/usercenter/', '/userCenter/'),
    ]

    for (const key of candidateKeys) {
        if (modules[key]) {
            return modules[key]
        }
    }

    return null
}

function collectLeafRoutes(menuList, collector = []) {
    if (!Array.isArray(menuList)) {
        return collector
    }

    menuList.forEach((item) => {
        const children = Array.isArray(item?.children) ? item.children : []
        const component = resolveMenuComponent(item?.component)

        // The static SSH audit route owns this guard even when the menu provides a component.
        if (item?.path && item.path !== linuxLoginPath && component) {
            collector.push({
                path: item.path,
                name: item.name,
                component: withKeepAliveName(component, item.path),
            })
        }

        if (children.length) {
            collectLeafRoutes(children, collector)
        }
    })

    return collector
}

export function getDynamicalRoutes(menuList) {
    return collectLeafRoutes(menuList, [])
}

function addTree(indexRoute, treeList) {
    treeList.forEach(tree => {
        const normalizedComponent = String(tree.component || '')
            .replace('sys/audit/', 'audit/')
        let component_url = `../views/${normalizedComponent}.vue`;
        let treeRoute = {}
        if (tree.children) {
            treeRoute = {
                path: tree.path,
                name: tree.name,
                component: modules[`${component_url}`],
                children: []
            }

        } else {
            treeRoute = {
                path: tree.path,
                name: tree.name,
                component: modules[`${component_url}`]
            }
        }
        indexRoute.children.push(treeRoute)
        if (tree.children) {
            addTree(treeRoute, tree.children)
        }
    }
    )
    return indexRoute;

}

const router = createRouter({
    history: createWebHistory(import.meta.env.BASE_URL),
    routes: staticRouterMap
})

router.beforeEach((to) => {
    if (to.name !== '主机管理' || !Object.hasOwn(to.query, 'collection_status')) return
    // 在标签栏记录地址前清理已移除的采集统计下钻参数，保留其他主机筛选。
    const query = { ...to.query }
    delete query.collection_status
    return { path: to.path, query, hash: to.hash, replace: true }
})

export default router


export function addDynamicRoutes() {
    if (!getToken()) {
        return
    }
    for (const route of getDynamicalRoutes(getMenuList())) {
        if (!router.hasRoute(route.name)) {
            router.addRoute('dashbaord', route)
        }
    }
}
