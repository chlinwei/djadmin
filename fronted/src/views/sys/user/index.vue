<template>
    <Dialog :open="open" @update:open="(value) => { open = value }" :user_id="user_id" :title="title"
        :read-only="user_id !== -1 && (protectedUser || user_status)" @initUserList="HandleInitUserList" />

    <RoleAssign :open2="open2" @update:open2="(value) => { open2 = value }" :user_id2="user_id2" :title="roleassign_title"
        @initUserList="HandleInitUserList" />

    <a-modal v-model:open="chainOpen" :title="'通知链路-' + chainUsername" width="760px" :footer="null" centered>
        <UserNotificationChain v-if="chainOpen" :user-id="chainUserId" />
    </a-modal>

    <a-row class="tools" :gutter="16">
        <a-col :span="7">
            <a-input-search class="tool-item" :value="SearchText" placeholder="用户名/手机号/备注" enter-button size="large"
                allow-clear @update:value="value => { SearchText = value; schedule(value) }" @search="submitNow" />
        </a-col>
    <a-col class="AddBtn tool-item" v-permission.remove="'system:users:create'">
      <a-button size="large" @click="HandleAddUser">
        <FontAwesomeIcon :icon="['fas','fa-plus-circle']"></FontAwesomeIcon>
        <span>&nbsp;新增</span>
    </a-button>
    </a-col>
        <a-col class="BatchDelUserBtn tool-item" v-if="state.selectedRowKeys.length >= 1" v-permission.remove="'system:users:delete'">
            <a-button size="large" type="primary" :loading="state.loading" danger @click="openBatchDeleteConfirm">
                <FontAwesomeIcon :icon="'fa-trash'" />批量删除
            </a-button>
        </a-col>
        <a-col>
            <div class="selectedItems" v-if="state.selectedRowKeys.length >= 1">
                <span style="height: 100%;">已选择{{ state.selectedRowKeys.length }}项</span>
            </div>

        </a-col>
    </a-row>
    <a-row>
        <a-col :span="24">
        <!-- 注意需要rowKey -->
        <a-table :scroll="{ x: 2000 }" :row-selection="{ selectedRowKeys: state.selectedRowKeys, onChange: onSelectChange }"
            rowKey="id" :columns="columns" :data-source="users" :pagination="pagination" :loading="loading"
            size="small" :locale="tableLocale" @change="handleTableChange">
            <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'roles'">
                    <span>
                        <a-tag color="orange" v-for="role in record.roles" :key="role.id">
                            {{ role.name }}
                        </a-tag>
                    </span>
                </template>
                <template v-else-if="column.key === 'status'">
                    <span>
                        <EnabledSwitch :checked="record.status === 1"
                            @change="(checked) => onChangeStatus(checked, record.id)" :disabled="user_status || statusUpdating[record.id]" :loading="statusUpdating[record.id]" />
                    </span>
                </template>
                <template v-else-if="column.key === 'create_time'">
                    <span>{{ formatDateTime(record.create_time) }}</span>
                </template>
                <template v-else-if="column.key === 'action'" >
                    <div :key="record.id">
                        <a-row :gutter="6" class="action_row">
                            <a-col v-permission.remove="'system:users:update'">
                                <a-tooltip title="分配角色">
                                    <a-button type="primary" id="assignRole"
                                        @click="handleRoleAssign(record.id, record.username)">分配角色</a-button>
                                </a-tooltip>
                            </a-col>
                            <a-col class="resetPwd" v-if="!record.roles.some(role => role.code === 'admin')"  v-permission.remove="'system:users:update'">
                                <a-popconfirm placement="bottom" title="您确定要重置密码？" ok-text="确认" cancel-text="取消"
                                    @confirm="resetPwdconfirm(record.id)" @cancel="cancel"
                                    :overlayStyle="{ width: '200px', minHeight: '150px' }">
                                    <a-tooltip title="重置密码">
                                        <a-button :loading="rowLoadingStates2[record.id]">
                                            重置密码
                                        </a-button>
                                    </a-tooltip>
                                </a-popconfirm>
                            </a-col>
                            <a-col v-permission.remove="'system:users:update'">
                                <a-tooltip title="通知链路">
                                    <a-button @click="openNotificationChain(record.id, record.username)">通知链路</a-button>
                                </a-tooltip>
                            </a-col>
                            <a-col v-if="record.username !== 'admin' && !user_status">
                                <a-tooltip title="编辑">
                                    <a-button type="primary" @click="openUser(record)">
                                        <FontAwesomeIcon :icon="['fa','edit']" />
                                    </a-button>
                                </a-tooltip>
                            </a-col>
                            <a-col v-else-if="checkPermission('system:users:view')"><ViewRecordButton @click="openUser(record)" /></a-col>
                            <a-col v-if="record.username != 'admin'" v-permission.remove="'system:users:delete'">
                                <a-tooltip title="删除">
                                    <a-button class="delBtn" :loading="rowLoadingStates[record.id]" danger type="primary"
                                        @click="openDeleteUserConfirm(record)">
                                        <FontAwesomeIcon :icon="['fa','trash']" />
                                    </a-button>
                                </a-tooltip>
                            </a-col>
                        </a-row>
                    </div>
                </template>
            </template>
        </a-table>
        </a-col>

    </a-row>
</template>

<script setup>
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import ViewRecordButton from '@/components/ViewRecordButton.vue'

// 缓存
defineOptions({
    name: 'user'
})
import { ref } from 'vue'
import { getUserList } from '@/api/user/index.js';
import { usePagination } from 'vue-request';
import { computed, reactive } from 'vue';
import { createPagination, tableLocale } from '@/util/tableStyle'
import { changeUserStatus } from '@/api/user/index.js';
import { message } from 'ant-design-vue';
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { useListFilter } from '@/util/listFilter'
import Dialog from '@/views/sys/user/components/Dialog.vue';
import RoleAssign from '@/views/sys/user/components/RoleAssign.vue';
import UserNotificationChain from '@/views/monitor/alerts/UserNotificationChain.vue';
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'

import {checkPermission} from '@/directives/permission/permission'
const user_status = computed(() => !checkPermission("system:users:update"))
const statusUpdating = reactive({})
const roleassign_title = ref("角色分配")

const SearchText = ref('')
const columns = [
    { title: '用户名', dataIndex: 'username', fixed: true, width: 100, key: 'username', sorter:true, sortDirections: ['ascend', 'descend'] },
    { title: '角色', dataIndex: 'roles', key: 'roles', width: 150 },
    { title: '手机号', dataIndex: 'phonenumber', key: 'phonenumber', width: 100 },
    { title: '状态', dataIndex: 'status', key: 'status', width: 80 },
    { title: '创建时间', dataIndex: 'create_time', key: 'create_time', width: 80 ,sorter:true,sortDirections: ['ascend', 'descend']},
    { title: '备注', dataIndex: 'remark', key: 'remark', width: 200 },
    { title: '操作', key: 'action', fixed: 'right', width: 400 },
]

const normalizeUtcTime = (value) => {
    if (!value || typeof value !== 'string') {
        return value
    }
    const text = value.trim()
    if (!text) {
        return value
    }
    if (/[zZ]$|[+-]\d{2}:\d{2}$/.test(text)) {
        return text
    }
    return `${text.replace(' ', 'T')}Z`
}

const formatDateTime = (value) => {
    if (!value) {
        return '-'
    }
    try {
        return formatTimeWithTimezone(normalizeUtcTime(value), store.state.user?.timezone || 'Asia/Shanghai', 'YYYY-MM-DD HH:mm:ss')
    } catch (error) {
        return value
    }
}

let lastSearchKeyword = ''
const onChangeStatus = async (checked, id) => {
    if (user_status.value || statusUpdating[id]) return
    statusUpdating[id] = true
    try {
        const result = await changeUserStatus(id, checked ? 1 : 0)
        if (result.data.code !== 200) throw new Error(result.data.msg || '状态修改失败')
        await runAsync({ ...listParams.value?.[0], page: current.value, size: pageSize.value, search: lastSearchKeyword })
        message.success("状态修改成功")
    } catch (error) {
        message.error(error?.message || '状态修改失败')
    } finally {
        statusUpdating[id] = false
    }
}
const total = ref(1)

let listSequence = 0
const queryData = params => {
    const sequence = ++listSequence
    return getUserList(params).then(res => {
        if (sequence !== listSequence) return []
        if (res.data.code == 200) {
            total.value = res.data.data.count
            return res.data.data.results

        }

    });
};

const resolveSelectedDeleteItems = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    const rows = Array.isArray(users.value) ? users.value : []
    const selectedRows = rows.filter((item) => selectedIds.includes(item.id))
    if (selectedRows.length) {
        return selectedRows.map((item) => `用户: ${item.username || `#${item.id}`}`)
    }
    return selectedIds.map((id) => `用户ID: ${id}`)
}

const openBatchDeleteConfirm = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    openDeleteConfirm({
        title: '确认批量删除用户',
        summary: `即将删除 ${selectedIds.length} 个用户，请确认影响清单。`,
        items: resolveSelectedDeleteItems(),
        onConfirm: () => confirm(),
    })
}

const openDeleteUserConfirm = (record) => {
    openDeleteConfirm({
        title: '确认删除用户',
        summary: '删除后不可恢复。',
        items: [`用户: ${record?.username || `#${record?.id || '-'}`}`],
        onConfirm: () => delUserconfirm(record.id),
    })
}

const {
    data: users,
    params: listParams,
    run,
    runAsync,
    loading,
    current,
    pageSize,
} = usePagination(queryData,
    {
        pagination: { currentKey: 'page', pageSizeKey: 'size' }
    })



const pagination = computed(() => createPagination(total.value, pageSize.value, { current: current.value }))
const handleTableChange = (page, filters, sorter) => {

    var sorter_str = ""
    if (sorter.order) {
        // 不为空，说明有排序
        if (sorter.order == "descend") {
            sorter_str = sorter_str + '-' + sorter.field
        } else {
            sorter_str = sorter_str + sorter.field
        }
        run({
            size: page.pageSize,
            page: page?.current,
            search: lastSearchKeyword,
            ordering: sorter_str,
            ...filters,
        })
    } else {
        run({
            size: page.pageSize,
            page: page?.current,
            search: lastSearchKeyword,
            ...filters,
        })
    }
};

const { schedule, submitNow } = useListFilter(() => {
    lastSearchKeyword = SearchText.value
    run({ ...listParams.value?.[0], page: 1, size: pageSize.value, search: lastSearchKeyword })
})

const title = ref("")
const user_id = ref(-1)
const open = ref(false)
const protectedUser = ref(false)
const openUser = (record) => {
    protectedUser.value = record.username === 'admin'
    open.value = true;
    title.value = protectedUser.value || user_status.value ? '查看用户' : '用户修改'
    user_id.value = record.id
}
const HandleInitUserList = (res) => {
    run({ ...listParams.value?.[0], page: current.value, size: pageSize.value, search: lastSearchKeyword })
}
// 新增用户
const HandleAddUser = () => {
    open.value = true;
    title.value = "用户添加"
    user_id.value = -1
}
// 删除用户
const state = reactive({
    selectedRowKeys: [],
    // Check here to configure the default column
    loading: false,
});

const onSelectChange = selectedRowKeys => {
    state.selectedRowKeys = selectedRowKeys;
};


import { batchDeleteUser } from '@/api/user/index.js';

// 批量删除用户
const confirm = () => {
    state.loading = true;
    return batchDeleteUser(state.selectedRowKeys).then((res) => {
        if (res.data.code == 200) {
            HandleInitUserList();
            message.success("删除成功");
            state.selectedRowKeys = [];
        } else {
            message.error("删除失败:" + res.data.msg);
        }

    }).finally(() => {
        state.loading = false;
    })
}

const rowLoadingStates = reactive({
});
const setRowLoading = (id, isLoading) => {
    rowLoadingStates[id] = isLoading;
};
const delUserconfirm = (user_id) => {
    setRowLoading(user_id, true)
    return batchDeleteUser([user_id]).then((res) => {
        if (res.data.code == 200) {
            HandleInitUserList();
            message.success("删除成功");
        } else {
            message.error("删除失败: " + res.data.msg);
        }
    }).finally(() => setRowLoading(user_id, false))
}
const rowLoadingStates2 = reactive({
});
const setRowLoading2 = (id, isLoading) => {
    rowLoadingStates2[id] = isLoading;
};
// 重置密码
import { resetPwd } from '@/api/user/index.js';
const resetPwdconfirm = (id) => {
    setRowLoading2(id, true)
    resetPwd(id).then((res) => {
        if (res.data.code == 200) {
            HandleInitUserList();
            message.success("重置密码成功，新密码为：" + res.data.data.password);
        } else {
            message.error("重置密码失败:" + res.data.msg);
        }
    }).finally(()=>{
        setRowLoading2(id, false)
    })
}
const cancel = () => {
}

// 角色分配
const open2 = ref(false)
const user_id2 = ref(-1)

const handleRoleAssign = (id, username) => {
    open2.value = true
    user_id2.value = id
    roleassign_title.value = "角色分配-" + username

}

// 通知链路诊断弹窗
const chainOpen = ref(false)
const chainUserId = ref(null)
const chainUsername = ref('')
const openNotificationChain = (id, username) => {
    chainUserId.value = id
    chainUsername.value = username || `#${id}`
    chainOpen.value = true
}


</script>

<style scoped>
.actionRow {
    vertical-align: middle;
}

.actionRow>a-col {
    height: 100%;
}

.tools {
    margin-bottom: 20px;
    height: 50px;
    ;
}

.tool-item {
    height: 200px !important;
}

.selectedItems span {
    line-height: 40px;
    /* 匹配按钮高度 */
    vertical-align: middle;
    font-size: 20px;
}</style>