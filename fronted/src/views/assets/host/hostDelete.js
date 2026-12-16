import { message } from 'ant-design-vue'
import { batchDeleteHost, getHostDeleteReferences } from '@/api/assets/host/index.js'
import { checkPermission } from '@/directives/permission/permission'
import { openDeleteConfirm, showDeleteBlocked } from '@/util/deleteConfirm'

const blockers = {
    deployment: '部署实例：到应用部署实例列表迁移或删除，仅移出服务树不够',
    shared_log: '共享日志源：在日志配置中撤销该主机的共享源',
    linux_audit: 'Linux 审计绑定（规则 ID）：到 Linux 审计规则中解除主机绑定',
    ssh_audit: 'SSH 登录审计（主机 ID）：在主机的登录审计设置停用并等待应用成功',
    webssh_active: '未结束的 WebSSH 会话：关闭会话后重试',
    automation_active: '未结束的自动化执行（主机结果 ID）：等待作业结束或取消作业',
    agent_active: '未结束的 Agent 作业：等待作业结束后重试',
    install_active: '未结束或状态待确认的监控安装/卸载作业：查看安装历史后重试',
}

const uninstall = {
    monitor: ['监控 Exporter', ['monitor:view', 'monitor:update', 'monitor:delete', 'monitor:execute']],
    log_target: ['日志采集 Filebeat', ['monitor:view', 'monitor:log_collect:view', 'monitor:log_collect:delete', 'monitor:log_collect:execute']],
}

const deleted = {
    credential: '主机凭据绑定（不删除凭据库条目）',
    system_snapshot: '系统快照',
    hardware_snapshot: '硬件快照',
    disk_snapshot: '磁盘快照',
    runtime_snapshot: '运行快照',
}

const retained = {
    webssh_history: 'WebSSH 会话历史',
    automation_history: '自动化执行历史',
    agent_history: 'Agent 作业历史',
    install_history: 'Exporter / Filebeat 安装和卸载历史',
}

function describeReferences(references, hosts) {
    const labels = new Map(hosts.map(({ id, label }) => [id, label]))
    const groups = { blocked: [], blockedIds: new Set(), uninstall: [], deleted: [], retained: [] }
    for (const { host_id, kind, reference_count, example_id } of references) {
        const detail = `${labels.get(host_id) || `主机 #${host_id}`} · ${reference_count} 条，示例 #${example_id}`
        if (Object.hasOwn(uninstall, kind)) {
            const [label, permissions] = uninstall[kind]
            const missing = permissions.find((permission) => !checkPermission(permission))
            if (missing) {
                groups.blockedIds.add(host_id)
                groups.blocked.push(`必须先处理｜缺少 ${label} 退役权限：${missing}｜${detail}`)
            } else {
                groups.uninstall.push(`退役时自动卸载｜${label}｜${detail}`)
            }
        }
        else if (Object.hasOwn(deleted, kind)) groups.deleted.push(`随主机删除｜${deleted[kind]}｜${detail}`)
        else if (kind === 'install_removal_pending') groups.uninstall.push(`继续已有卸载作业｜${detail}`)
        else if (Object.hasOwn(retained, kind)) groups.retained.push(`保留历史｜${retained[kind]}｜${detail}`)
        else {
            groups.blockedIds.add(host_id)
            groups.blocked.push(`必须先处理｜${Object.hasOwn(blockers, kind) ? blockers[kind] : '未知引用，请联系管理员'}｜${detail}`)
        }
    }
    return groups
}

export async function confirmHostDeletion(hosts) {
    const ids = hosts.map(({ id }) => id)
    if (!ids.length) return []
    const references = []
    try {
        // Keep each GET within the API's ID and URL-length limits.
        for (let offset = 0; offset < ids.length; offset += 100) {
            const response = await getHostDeleteReferences(ids.slice(offset, offset + 100))
            references.push(...response.data.data.references)
        }
    } catch (error) {
        if (error?.response?.data?.code !== 301) {
            message.error(`无法检查主机删除影响：${error?.message || '查询失败'}`)
        }
        return []
    }
    const { blocked, blockedIds } = describeReferences(references, hosts)
    const eligible = hosts.filter(({ id }) => !blockedIds.has(id))
    if (!eligible.length) {
        showDeleteBlocked({
            title: '暂不能删除主机',
            summary: '先处理下列阻塞项，再重新发起删除。此时不会删除任何记录。',
            items: blocked,
        })
        return []
    }

    const { uninstall: automatic, deleted: cleanup, retained: history } =
        describeReferences(references.filter(({ host_id }) => !blockedIds.has(host_id)), eligible)
    let accepted = []
    await openDeleteConfirm({
        title: ids.length > 1 ? '确认批量退役主机' : '确认退役主机',
        summary: `将提交 ${eligible.length} 台主机的退役作业。卸载失败将保留主机；有阻塞项的主机不会提交。`,
        items: [...eligible.map(({ label }) => label), ...automatic, ...cleanup, ...history, ...blocked],
        async onConfirm() {
            let payload
            try {
                payload = (await batchDeleteHost(eligible.map(({ id }) => id))).data
            } catch (error) {
                if (error?.isAxiosError) throw error
                payload = error?.response?.data
                if (payload?.code === 301) return
                if (!payload?.data?.results) {
                    message.error(payload?.msg || error?.message || '无法提交退役作业')
                    return
                }
            }
            const results = payload?.data?.results
            if (!Array.isArray(results)) {
                message.error('无法确认退役作业是否已提交，请刷新列表查看')
                return
            }
            accepted = results.filter((item) => item.ok && item.detail?.job_id).map((item) => item.id)
            const rejected = results.filter((item) => !item.ok)
            if (rejected.length) {
                showDeleteBlocked({
                    title: '部分或全部退役未提交',
                    items: rejected.map((item) => `主机 #${item.id}：${item.message}`),
                })
            }
        },
    })
    return accepted
}
