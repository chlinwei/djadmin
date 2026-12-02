<template>
    <Dialog :open="open" @update:open="(value) => { open = value }" :role_id="role_id" :title="title"
        :read-only="role_id !== -1 && (protectedRole || !checkPermission('system:roles:update'))" @initList="initList" />

    <MenuAssign :open="menuAssignVisible" @update:menuAssignVisible="(value) => { menuAssignVisible = value }"
        :role_id="role_id" :title="menu_assign_title" @initList="initList" />

    <a-row class="tools" :gutter="16">
        <a-col :span="7">
            <a-input-search class="tool-item" :value="SearchText" placeholder="角色名/权限字符/备注" enter-button size="large"
                allow-clear @update:value="value => { SearchText = value; schedule(value) }" @search="submitNow" />

        </a-col>
        <a-col class="AddBtn tool-item" v-permission.remove="'system:roles:create'">
            <a-button size="large" @click="HandleAdd">
                <FontAwesomeIcon :icon="['fas','fa-plus-circle']">
                </FontAwesomeIcon>
                <span>&nbsp;新增</span>
            </a-button>
        </a-col>
        <a-col class="BatchDelUserBtn tool-item" v-if="state.selectedRowKeys.length >= 1" v-permission.remove="'system:roles:delete'">
            <a-button size="large" type="primary" :loading="state.loading" danger @click="openBatchDeleteConfirm">
                <FontAwesomeIcon :icon="['fas','trash-can']" />批量删除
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
            <a-table :row-selection="{ selectedRowKeys: state.selectedRowKeys, onChange: onSelectChange }" rowKey="id"
                :columns="columns" :data-source="users" :pagination="pagination" :loading="loading" :scroll="{ x: 1000 }"
                size="small" :locale="tableLocale" @change="handleTableChange">
                <template #bodyCell="{ column, record }">
                    <template v-if="column.key === 'create_time'">
                        <span>{{ formatDateTime(record.create_time) }}</span>
                    </template>
                    <template v-if="column.key === 'action'">
                        <div :key="record.id">
                            <a-row :gutter="6" class="action_row">
                                <a-col  v-permission.remove="'system:roles:update'">
                                    <a-tooltip title="分配权限">
                                        <a-button type="primary" id="assignRole"
                                            @click="handleMenuAssign(record.id, record.name)">分配权限</a-button>
                                    </a-tooltip>
                                </a-col>
                                <a-col v-if="canEditRole(record)">
                                    <a-tooltip title="编辑">
                                        <a-button type="primary" @click="openRole(record)">
                                            <FontAwesomeIcon :icon="['fa','edit']" />
                                        </a-button>
                                    </a-tooltip>
                                </a-col>
                                <a-col v-else-if="checkPermission('system:roles:view')"><ViewRecordButton @click="openRole(record)" /></a-col>
                                <a-col v-permission.remove="'system:roles:delete'">
                                    <a-tooltip title="删除">
                                        <a-button class="delBtn" :loading="rowLoadingStates[record.id]" danger
                                            type="primary" @click="openDeleteRoleConfirm(record)">
                                            <FontAwesomeIcon :icon="['fas','trash-can']" />
                                        </a-button>
                                    </a-tooltip>
                                </a-col>
                            </a-row>
                        </div>
                    </template>
                </template>
            </a-table>
        </a-col>
        <!-- 注意需要rowKey -->

    </a-row>
</template>
  
<script setup>

// 缓存
defineOptions({
    name: 'role'
})
import { ref } from 'vue'
import { getRoleList } from '@/api/role/index.js';
import { usePagination } from 'vue-request';
import { computed, reactive } from 'vue';
import { createPagination, tableLocale } from '@/util/tableStyle'
import { message } from 'ant-design-vue';
import Dialog from '@/views/sys/role/components/Dialog.vue';
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import MenuAssign from '@/views/sys/role/components/MenuAssign.vue';
import {checkPermission} from '@/directives/permission/permission'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { useListFilter } from '@/util/listFilter'
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'

const menu_assign_title = ref("")

const SearchText = ref('')
const columns = [
    { title: '角色名', dataIndex: 'name', fixed: true, width: 100, key: 'name' },
    { title: '权限字符', dataIndex: 'code', key: 'code', width: 150 },
    { title: '创建时间', dataIndex: 'create_time', key: 'create_time', width: 80,sorter: true},
    { title: '备注', dataIndex: 'remark', key: 'remark', width: 200 },
    { title: '操作', key: 'action', fixed: 'right', width: 330 },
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
const total = ref(1)

let listSequence = 0
const queryData = params => {
    const sequence = ++listSequence
    return getRoleList(params).then(res => {
        if (sequence !== listSequence) return []
        if (res.data.code == 200) {
            total.value = res.data.data.count
            return res.data.data.results
        } else {
            message.error("获取角色列表失败")
            return []
        }

    });
};

const resolveSelectedDeleteItems = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    const rows = Array.isArray(users.value) ? users.value : []
    const selectedRows = rows.filter((item) => selectedIds.includes(item.id))
    if (selectedRows.length) {
        return selectedRows.map((item) => `角色: ${item.name || `#${item.id}`}`)
    }
    return selectedIds.map((id) => `角色ID: ${id}`)
}

const openBatchDeleteConfirm = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    openDeleteConfirm({
        title: '确认批量删除角色',
        summary: `即将删除 ${selectedIds.length} 个角色，请确认影响清单。`,
        items: resolveSelectedDeleteItems(),
        onConfirm: () => confirm(),
    })
}

const openDeleteRoleConfirm = (record) => {
    openDeleteConfirm({
        title: '确认删除角色',
        summary: '删除后不可恢复。',
        items: [`角色: ${record?.name || `#${record?.id || '-'}`}`],
        onConfirm: () => delconfirm(record.id),
    })
}

const {
    data: users,
    params: listParams,
    run,
    loading,
    current,
    pageSize,
} = usePagination(queryData,
    {
        pagination: { currentKey: 'page', pageSizeKey: 'size' }
    })



const pagination = computed(() => createPagination(total.value, pageSize.value, { current: current.value }))
const handleTableChange = (page, filters, sorter) => {
    let sorter_str = ""
    if (sorter.order && sorter.field === 'create_time') {
        sorter_str = sorter.order === 'descend' ? '-create_time' : 'create_time'
    }

    if (sorter_str) {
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
const role_id = ref(-1)
const open = ref(false)
const protectedRole = ref(false)
const isProtectedRole = row => row.name === 'admin' || row.code === 'admin'
const canEditRole = row => !isProtectedRole(row) && checkPermission('system:roles:update')
const openRole = (record) => {
    protectedRole.value = isProtectedRole(record)
    open.value = true;
    title.value = canEditRole(record) ? '角色修改' : '查看角色'
    role_id.value = record.id
}
const initList = (res) => {
    run({ ...listParams.value?.[0], page: current.value, size: pageSize.value, search: lastSearchKeyword })
}
// 新增角色
const HandleAdd = () => {
    open.value = true;
    title.value = "角色添加"
    role_id.value = -1
}
// 删除角色
const state = reactive({
    selectedRowKeys: [],
    // Check here to configure the default column
    loading: false,
});

const onSelectChange = selectedRowKeys => {
    state.selectedRowKeys = selectedRowKeys;
};


import { batchDeleteRole } from '@/api/role/index.js';

// 批量删除权限
const confirm = () => {
    state.loading = true;
    return batchDeleteRole(state.selectedRowKeys).then((res) => {
        if (res.data.code == 200) {
            initList();
            message.success("删除角色成功");
            state.selectedRowKeys = []
        } else {
            message.error("删除角色失败:" + res.data.msg);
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
const delconfirm = (id) => {
    setRowLoading(id, true)
    return batchDeleteRole([id]).then((res) => {
        if (res.data.code == 200) {
            initList();
            message.success("删除成功");
        } else {
            message.error("删除失败: " + res.data.msg);
        }

    }).finally(() => {
        setRowLoading(id, false)
    })
}
// 角色分配
const menuAssignVisible = ref(false)

const handleMenuAssign = (id, name) => {
    menuAssignVisible.value = true
    role_id.value = id
    console.log(role_id.value)
    menu_assign_title.value = "权限分配-" + name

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
}

.tool-item {
    height: 200px !important;
}

.selectedItems span {
    line-height: 40px;
    /* 匹配按钮高度 */
    vertical-align: middle;
    font-size: 20px;
}
</style>