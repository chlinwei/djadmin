<template>
    <Dialog :open="itemAssignVisible" @update:open="(value) => { itemAssignVisible = value }" :item_id="item_id"
        :title="item_assign_title" :read-only="item_id === -1 ? !canCreate : !canEdit" @initList="initList" />
    <a-row class="tools" :gutter="16">
        <a-col :span="7">
            <a-input-search class="tool-item" :value="SearchText" placeholder="全局搜索" enter-button size="large"
                allow-clear @update:value="value => { SearchText = value; schedule(value) }" @search="submitNow" />
        </a-col>
        <a-col class="AddBtn tool-item" v-permission="'assets:credentials:create'">
            <a-button size="large" @click="HandleAdd">
                <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
                <span>&nbsp新增</span>
            </a-button>
        </a-col>
        <a-col class="BatchAddBtn tool-item" v-permission="'assets:credentials:create'">
            <a-upload accept=".csv" :before-upload="beforeUpload" :custom-request="HandleBatchAdd" @change="uploadChange" :fileList=fileList>
                <a-button size="large" :loading="uploading">
                    <upload-outlined></upload-outlined>
                    <span>&nbsp{{uploading ? '上传中': '批量导入'}}</span>
                </a-button>
            </a-upload>

        </a-col>
        <a-col class="BatchDelBtn tool-item" v-if="state.selectedRowKeys.length >= 1" 
            v-permission="'assets:credentials:delete'">
            <a-button size="large" type="primary" :loading="state.loading" danger @click="openBatchDeleteConfirm">
                <FontAwesomeIcon :icon="['fas', 'trash-can']" />批量删除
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
                :columns="columns" :scroll="{ x: 900 }" :data-source="datasources" :pagination="pagination" :loading="loading"
                onSelectChange="onSelectChange" @change="handleTableChange" size="small" :locale="tableLocale">
                
                <template #bodyCell="{ column, record }">
                    <template v-if="column.key === 'create_time'">
                        {{ formatDateTime(record.create_time) }}
                    </template>
                    <template v-if="column.key === 'action'">
                        <div :key="record.id">
                            <a-row :gutter="6" class="action_row">
                                <a-col v-if="canView">
                                    <a-tooltip v-if="canEdit" title="编辑" placement="top">
                                        <a-button type="primary" @click="onSaveOrCreate(record.id, record.name)">
                                            <FontAwesomeIcon :icon="['fa', 'edit']" />
                                        </a-button>
                                    </a-tooltip>
                                    <ViewRecordButton v-else @click="onSaveOrCreate(record.id, record.name)" />
                                </a-col>
                                <a-col v-permission="'assets:credentials:delete'">
                                    <a-tooltip title="删除">
                                        <a-button class="delBtn" :loading="rowLoadingStates[record.id]" danger
                                            type="primary" @click="openDeleteRecordConfirm(record)">
                                            <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                                        </a-button>
                                    </a-tooltip>
                                </a-col>
                            </a-row>
                        </div>
                    </template>
                    <template v-else-if="column.key === 'name'">
                        <span>
                        <FontAwesomeIcon v-if="record.port" :icon="['fas', 'fa-key']" />&nbsp; 
                        <a v-if="canView" href="#" @click.prevent="onSaveOrCreate(record.id, record.name)">{{ record.name }}</a>
                        <template v-else>{{ record.name }}</template>
                        </span>
                    </template>
                    <template v-else-if="column.key === 'username'">
                        <span v-if="record.auth_type === 3">不适用</span>
                        <span v-else-if="record.username">
                            <FontAwesomeIcon :icon="['fas', 'fa-user']" />&nbsp;{{ record.username }}
                        </span>
                        <span v-else>-</span>
                    </template>
                    <template v-else-if="column.key === 'auth_type'">
                        <span> <FontAwesomeIcon v-if="record.password || record.private_key" :icon="['fas', 'fa-lock']" />&nbsp; {{ AUTH_TYPE_MAP[record.auth_type] }}</span>
                    </template>
                    
                </template>
            </a-table>
        </a-col>
    </a-row>
</template>
<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { ref, reactive } from 'vue';
import { usePagination } from 'vue-request';
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { message } from 'ant-design-vue';
import { createPagination, tableLocale } from '@/util/tableStyle'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { useListFilter } from '@/util/listFilter'
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'
import { checkPermission } from '@/directives/permission/permission'
const canView = computed(() => checkPermission('assets:credentials:view'))
const canEdit = computed(() => checkPermission('assets:credentials:update'))
const canCreate = computed(() => checkPermission('assets:credentials:create'))
// 主机跳转携带的凭证名直接用于首个请求，不触发输入防抖。
const SearchText = ref(String(useRoute().query.search || ''))
const lastSearchKeyword = ref(SearchText.value)
const rowLoadingStates = reactive({
});

const setRowLoading = (id, isLoading) => {
    rowLoadingStates[id] = isLoading;
};
const state = reactive({
    selectedRowKeys: [],
    // Check here to configure the default column
    loading: false,
});
import { getCredentailList } from '@/api/assets/credential';
const AUTH_TYPE_MAP = {
    1: "密码认证",
    2: "公钥认证",
    3: "应用密码"
}
const columns = [
    {
        title: '凭证名称',
        dataIndex: 'name',
        key: 'name',
        sorter: true,
    },
    {
        title: '用户名称',
        dataIndex: 'username',
        key: 'username',
        sorter: true,
    },
    {
        title: '认证类型',
        dataIndex: 'auth_type',
        key: 'auth_type',
        sorter: true,
        customRender: ({ text }) => AUTH_TYPE_MAP[text] || text,
    },
    {
        title: '创建时间',
        dataIndex: 'create_time',
        key: 'create_time',
        sorter: true,
    },

    {
        title: '备注',
        dataIndex: 'remark',
        key: 'remark',
    },
    {
        title: '操作',
        key: 'action', fixed: 'right', width: 128
    }
];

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

const total = ref(0)

let listSequence = 0
const queryData = params => {
    const sequence = ++listSequence
    return getCredentailList(params).then(res => {
        if (sequence !== listSequence) return []
        if (res.data.code == 200) {
            total.value = res.data.data.count
            return res.data.data.results
        } else {
            message.error("获取Credential列表失败")
            return []
        }

    });
};



const {
    data: datasources,
    params: listParams,
    run,
    loading,
    current,
    pageSize,
} = usePagination(queryData,
    {
        defaultParams: [{ page: 1, size: 10, search: lastSearchKeyword.value }],
        pagination: {currentKey: 'page', pageSizeKey: 'size' ,}
    })

const resolveSelectedDeleteItems = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    const rows = Array.isArray(datasources.value) ? datasources.value : []
    const selectedRows = rows.filter((item) => selectedIds.includes(item.id))
    if (selectedRows.length) {
        return selectedRows.map((item) => `凭证: ${item.name || `#${item.id}`}`)
    }
    return selectedIds.map((id) => `凭证ID: ${id}`)
}

const openBatchDeleteConfirm = () => {
    const selectedIds = Array.isArray(state.selectedRowKeys) ? state.selectedRowKeys : []
    openDeleteConfirm({
        title: '确认批量删除凭证',
        summary: `即将删除 ${selectedIds.length} 项凭证，请确认影响清单。`,
        items: resolveSelectedDeleteItems(),
        onConfirm: () => confirm(),
    })
}

const openDeleteRecordConfirm = (record) => {
    openDeleteConfirm({
        title: '确认删除凭证',
        summary: '删除后不可恢复。',
        items: [`凭证: ${record?.name || `#${record?.id || '-'}`}`],
        onConfirm: () => delconfirm(record.id),
    })
}



const pagination = computed(() => createPagination(total.value, pageSize.value, {
    current: current.value,
    responsive: true,
}))

const refreshCredentialList = () => {
    run({ ...listParams.value?.[0], page: current.value, size: pageSize.value, search: lastSearchKeyword.value })
}

const initList = () => {
    refreshCredentialList()
}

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
            search: lastSearchKeyword.value,
            ordering: sorter_str,
            ...filters,
        })
    } else {
        run({
            size: page.pageSize,
            page: page?.current,
            search: lastSearchKeyword.value,
            ...filters,
        })
    }
};

const { schedule, submitNow } = useListFilter(() => {
    lastSearchKeyword.value = SearchText.value
    run({ ...listParams.value?.[0], page: 1, size: pageSize.value, search: lastSearchKeyword.value })
})

const onSelectChange = selectedRowKeys => {
    state.selectedRowKeys = selectedRowKeys;
};
// 删除
import { batchDeleteCredential } from '@/api/assets/credential/index'
const delconfirm = (id) => {
    var ids = [id]
    setRowLoading(id, true)
    return batchDeleteCredential(ids).then((res) => {
        if (res.data.code == 200) {
            message.success("删除Credential成功")
            refreshCredentialList()
            state.selectedRowKeys = state.selectedRowKeys.filter((item) => item !== id)
        } else {
            message.error("删除Credential失败")
        }

    }).finally(() => {
        setRowLoading(id, false)
    })
}
// 批量删除

// 批量删除权限
const confirm = () => {
    state.loading = true;
    state.selectedRowKeys.forEach((e) => {
        setRowLoading(e, true)
    })
    const ids = [...state.selectedRowKeys]
    return batchDeleteCredential(ids).then((res) => {
        if (res.data.code == 200) {
            refreshCredentialList();
            message.success("删除Credential成功");
            state.selectedRowKeys = []
        } else {
            message.error("删除Credential失败:" + res.data.msg);
        }

    }).finally(() => {
        state.loading = false;
        ids.forEach((e) => {
            setRowLoading(e, false)
        })
    })
}

// 批量导入
import { UploadOutlined } from '@ant-design/icons-vue'
import { batchUpload } from '@/api/assets/credential/index'
const uploading = ref(false)
// 已上传的文件
const fileList = ref([])
const beforeUpload = (file) => {
  const isCSV = file.name.endsWith('.csv')
  if (!isCSV) message.error('仅支持CSV格式')
  return isCSV
}
const HandleBatchAdd = async ({ file, onSuccess, onError }) => {
    uploading.value = true
    try {
        const { data } = await batchUpload(file)
        onSuccess(data)
        message.success(`已导入 ${data.data.count} 条凭证`)
        initList()
    } catch (error) {
        // 失败由请求层展示逐行原因；原子导入不刷新为“部分成功”。
        if (error?.isAxiosError) message.error(error.message || '上传失败')
        onError(error)
    } finally {
        uploading.value = false
    }
}
const uploadChange = (info)=>{
    console.log(info.file.status)
}

// Dialog
import Dialog from '@/views/assets/credential/components/Dialog.vue'
const itemAssignVisible = ref(false)
const item_assign_title = ref("错误界面")
const item_id = ref(-1)
const onSaveOrCreate = (id, name) => {
    if (!canView.value) return
    itemAssignVisible.value = true
    item_id.value = id
    item_assign_title.value = `${canEdit.value ? '编辑' : '查看'}凭证 - ${name}`
}
// 新增
const HandleAdd = () => {
    if (!canCreate.value) return
    item_id.value = -1
    itemAssignVisible.value = true
    item_assign_title.value = "创建凭证"
}

</script>
<style scoped>
.tools {
    margin-bottom: 20px;
    height: 50px;
}

.selectedItems span {
    line-height: 40px;
    /* 匹配按钮高度 */
    vertical-align: middle;
    font-size: 20px;
}
</style>