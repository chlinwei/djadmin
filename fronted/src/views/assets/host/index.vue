<template>
    <!-- KeepAlive 只搬移一个真实根节点，不逐个搬移表格和弹窗占位。 -->
    <div class="host-page-root">
    <a-row :gutter="16" :wrap="false" class="host-page">
        <!-- 只隐藏而不卸载，保留分组搜索及选中状态。 -->
        <a-col :id="groupPanelId" v-show="!groupPanelCollapsed" :span="6" class="host-group-panel">
            <a-card title="主机分组" size="small" class="group-card" :body-style="{ padding: '12px' }">
                <template #extra>
                    <a-space>
                        <a-button size="small" v-permission="'assets:hostgroups:create'" @click="handleCreateGroup">
                            <FontAwesomeIcon :icon="['fas', 'fa-plus']" />
                        </a-button>
                        <a-button size="small" type="primary" ghost class="refresh-btn" @click="refreshGroups">刷新</a-button>
                    </a-space>
                </template>

                <a-input-search
                    v-model:value="groupSearchText"
                    class="group-search"
                    placeholder="搜索分组名称"
                    allow-clear
                />

                <div class="group-toolbar">
                    <a-button size="small" block class="all-group-btn" @click="selectAllGroups">全部分组</a-button>
                </div>

                <a-spin :spinning="groupLoading" wrapper-class-name="group-list-scroll">
                    <a-menu
                        mode="inline"
                        :selected-keys="selectedGroupKeys"
                    >
                        <a-menu-item
                            v-for="group in filteredGroups"
                            :key="group.key"
                            @click="onGroupSelect(group)"
                            @contextmenu="onGroupRightClick({ event: $event, node: group })"
                        >
                            <span>{{ group.name }}</span>
                            <template v-if="group.key !== ungroupedGroup.key">({{ group.host_count }})</template>
                        </a-menu-item>
                    </a-menu>
                    <a-empty v-if="!groupLoading && !filteredGroups.length" description="暂无分组" />
                </a-spin>

                <!-- 右键上下文菜单 -->
                <div
                    v-if="groupContextMenu.visible"
                    class="group-context-menu"
                    :style="{ left: groupContextMenu.x + 'px', top: groupContextMenu.y + 'px' }"
                    @mouseleave="closeGroupContextMenu"
                >
                    <a-menu>
                        <a-menu-item v-if="checkPermission('assets:hostgroups:create')" key="create" @click="handleContextCreate">
                            <FontAwesomeIcon :icon="['fas', 'fa-plus']" />
                            <span>&nbsp;新增</span>
                        </a-menu-item>
                        <a-menu-item
                            key="edit"
                            :disabled="groupContextMenu.node?.key === 0"
                            @click="handleContextEdit"
                            v-if="canViewGroup"
                        >
                            <FontAwesomeIcon :icon="['fas', canEditGroup ? 'pen-to-square' : 'eye']" />
                            <span>&nbsp;{{ canEditGroup ? '编辑' : '查看' }}</span>
                        </a-menu-item>
                        <a-menu-item
                            key="delete"
                            danger
                            class="delBtn"
                            :disabled="groupContextMenu.node?.key === 0"
                            @click="handleContextDelete"
                            v-if="checkPermission('assets:hostgroups:delete')"
                        >
                            <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                            <span>&nbsp;删除</span>
                        </a-menu-item>
                    </a-menu>
                </div>
            </a-card>
        </a-col>

        <a-tooltip :title="groupPanelCollapsed ? '展开主机分组' : '收起主机分组'" placement="top">
            <a-button
                class="group-panel-toggle"
                :aria-label="groupPanelCollapsed ? '展开主机分组' : '收起主机分组'"
                :aria-expanded="!groupPanelCollapsed"
                :aria-controls="groupPanelId"
                @click="toggleGroupPanel"
            >
                <span aria-hidden="true">{{ groupPanelCollapsed ? '▶' : '◀' }}</span>
            </a-button>
        </a-tooltip>

        <a-col flex="1" class="host-list-panel">
            <a-row class="tools" :gutter="16">
                <a-col :span="7">
                    <a-input-search
                        class="tool-item"
                        :value="searchText"
                        placeholder="实例名 / Agent ID / IP / 备注"
                        allow-clear
                        enter-button
                        size="large"
                        @update:value="value => scheduleHostFilter('keyword', value)"
                        @search="submitHostFilter('keyword')"
                    />
                </a-col>
                <a-col :span="4">
                    <a-input-search
                        class="tool-item"
                        :value="hostIdSearchText"
                        placeholder="按ID查找"
                        allow-clear
                        enter-button
                        size="large"
                        @update:value="value => scheduleHostFilter('id', value)"
                        @search="submitHostFilter('id')"
                    />
                </a-col>
                <a-col class="tool-item">
                    <a-radio-group
                        v-model:value="agentStatusFilter"
                        button-style="solid"
                        size="large"
                        @change="submitNow"
                    >
                        <a-radio-button value="all">全部状态</a-radio-button>
                        <a-radio-button value="online">在线</a-radio-button>
                        <a-radio-button value="offline">离线</a-radio-button>
                        <a-radio-button value="clock_abnormal">时钟异常</a-radio-button>
                    </a-radio-group>
                </a-col>
                <a-col class="tool-item">
                    <a-select
                        :value="scopeEnvironmentId || undefined"
                        :options="hostEnvironmentFilterOptions"
                        :loading="hostEnvironmentLoading"
                        :getPopupContainer="getPopupContainer"
                        :virtual="false"
                        aria-label="按环境筛选"
                        placeholder="全部环境"
                        class="host-environment-filter"
                        size="large"
                        allow-clear
                        show-search
                        option-filter-prop="label"
                        @dropdown-visible-change="loadHostEnvironmentOptions"
                        @change="changeHostEnvironment"
                    />
                </a-col>
                <a-col class="AddBtn tool-item" v-permission="'assets:hosts:create'">
                    <a-button size="large" @click="handleAdd">
                        <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
                        <span>&nbsp;新增主机</span>
                    </a-button>
                </a-col>
                <a-col class="tool-item" v-permission="'assets:hosts:update'">
                    <a-button size="large" type="primary" @click="openAgentManage">
                        <FontAwesomeIcon :icon="['fas', 'download']" />
                        <span>&nbsp;管理 Agent</span>
                    </a-button>
                </a-col>
                <a-col class="tool-item" v-permission="'assets:hosts:update'">
                    <a-button size="large" @click="openAgentPackageManagerFromToolbar">
                        <FontAwesomeIcon :icon="['fas', 'box-open']" />
                        <span>&nbsp;Agent 包</span>
                    </a-button>
                </a-col>
                <a-col class="tool-item" v-permission="'assets:hosts:view'">
                    <a-button size="large" type="primary" ghost class="refresh-btn" @click="pendingHostFilter ? submitNow() : refreshList()" :disabled="loading">
                        <FontAwesomeIcon :icon="['fas', 'arrows-rotate']" :spin="loading" />
                        <span>&nbsp;刷新</span>
                    </a-button>
                </a-col>
                <a-col class="tool-item" v-permission="'assets:hosts:view'">
                    <a-button size="large" @click="router.push('/assets/hosts/statistics')">
                        <FontAwesomeIcon :icon="['fas', 'chart-pie']" />
                        <span>&nbsp;主机统计</span>
                    </a-button>
                </a-col>
                <a-col class="tool-item" v-permission="'assets:hosts:view'">
                    <a-button size="large" @click="resetAllFilters" :disabled="loading">
                        <FontAwesomeIcon :icon="['fas', 'rotate-left']" />
                        <span>&nbsp;重置</span>
                    </a-button>
                </a-col>
                <a-col v-if="canConfigureLoginAudit" class="tool-item">
                    <a-dropdown trigger="click" :disabled="!state.selectedRowKeys.length" :getPopupContainer="getPopupContainer">
                        <a-button size="large" :disabled="!state.selectedRowKeys.length">
                            批量登录审计&nbsp;<FontAwesomeIcon :icon="['fas', 'angle-down']" />
                        </a-button>
                        <template #overlay>
                            <a-menu>
                                <a-menu-item key="enable" @click="openBatchLoginAudit(false)">批量开启</a-menu-item>
                                <a-menu-item key="disable" @click="openBatchLoginAudit(true)">批量关闭</a-menu-item>
                            </a-menu>
                        </template>
                    </a-dropdown>
                </a-col>
                <a-col class="BatchDelBtn tool-item" v-if="state.selectedRowKeys.length >= 1" v-permission="'assets:hosts:delete'">
                    <a-button size="large" type="primary" :loading="state.loading" danger @click="openBatchDeleteHostConfirm">
                        <FontAwesomeIcon :icon="['fas', 'trash-can']" />批量删除
                    </a-button>
                </a-col>
                <a-col>
                    <div class="selectedItems" v-if="state.selectedRowKeys.length >= 1">
                        <span style="height: 100%;">已选择{{ state.selectedRowKeys.length }}项</span>
                    </div>
                </a-col>
            </a-row>

            <a-card size="small" :bordered="false" class="list-card host-card">
                <template #title>
                    <span>主机列表</span>
                    <a-tag v-if="selectedGroupId" color="cyan" style="margin-left: 8px;">{{ selectedGroupName || '当前分组' }}</a-tag>
                    <a-tag v-else color="default" style="margin-left: 8px;">全部分组</a-tag>
                    <a-tag v-if="scopeEnvironmentId" color="cyan">{{ hostEnvironmentLabel }}</a-tag>
                </template>

                <a-alert v-if="hostListError" type="error" show-icon message="主机列表加载失败" :description="hostListError" />
                <a-table
                    v-else
                    :scroll="{ x: 1800 }"
                    :row-selection="{ selectedRowKeys: state.selectedRowKeys, onChange: onSelectChange }"
                    rowKey="id"
                    :columns="columns"
                    :data-source="datasources"
                    :pagination="pagination"
                    :loading="loading"
                    :row-class-name="getRowClassName"
                    size="small"
                    :locale="tableLocale"
                    @change="handleTableChange"
                >
                    <template #bodyCell="{ column, record }">
                        <template v-if="column.key === 'instance_name'">
                            <a v-if="canViewHost" href="#" @click.prevent="onSaveOrCreate(record.id)">{{ record.instance_name }}</a>
                            <template v-else>{{ record.instance_name }}</template>
                            <a-tooltip v-if="hostRetirements[record.id]" :title="hostRetirements[record.id].message || '等待卸载并清理纳管记录'">
                                <a-tag :color="hostRetirements[record.id].status === 'failed' ? 'error' : 'processing'">
                                    {{ hostRetirements[record.id].status === 'failed' ? '退役失败' : '退役中' }}
                                </a-tag>
                            </a-tooltip>
                        </template>
                            <template v-else-if="column.key === 'hostname'">
                                <span class="hostname-value">{{ record.system?.hostname || '-' }}</span>
                            </template>
                        <template v-else-if="column.key === 'agent_status'">
                            <a-tooltip v-if="record.agent_online">
                                <template #title>
                                    <div>状态由 Agent 长连接判定</div>
                                    <div v-if="record.system?.agent_last_seen_at" style="margin-top: 4px; opacity: 0.85;">
                                        最后心跳：{{ formatDateTime(record.system.agent_last_seen_at) }}
                                    </div>
                                </template>
                                <a-tag color="success">在线</a-tag>
                            </a-tooltip>
                            <a-tooltip v-if="record.agent_online && agentClockLabel(record.agent_clock)" placement="top">
                                <template #title>
                                    <template v-if="record.agent_clock">
                                        <div>测量时间：{{ formatDateTime(record.agent_clock.measured_at) }}</div>
                                        <div>往返耗时：{{ record.agent_clock.rtt_ms }} 毫秒</div>
                                        <div>请检查主机及 API 节点的 NTP 同步。</div>
                                    </template>
                                    <div v-else>没有可用的近期测量，可能是 Agent 版本未支持或连接延迟过高。</div>
                                </template>
                                <a-tag :color="record.agent_clock?.status === 'critical' ? 'error' : record.agent_clock ? 'warning' : 'default'">
                                    {{ agentClockLabel(record.agent_clock) }}
                                </a-tag>
                            </a-tooltip>
                            <a-tooltip v-if="!record.agent_online">
                                <template #title>
                                    <div>状态由 Agent 长连接判定</div>
                                    <div v-if="record.system?.agent_last_seen_at" style="margin-top: 4px; opacity: 0.85;">
                                        最后心跳：{{ formatDateTime(record.system.agent_last_seen_at) }}
                                    </div>
                                    <div v-else style="margin-top: 4px; opacity: 0.85;">暂无心跳</div>
                                </template>
                                <a-tag color="error">离线</a-tag>
                            </a-tooltip>
                        </template>
                        <template v-else-if="column.key === 'os_info'">
                            <span>{{ formatOsInfo(record) }}</span>
                        </template>
                        <template v-else-if="column.key === 'cpu_cores'">
                            <span>{{ record.hardware?.cpu_cores ?? '-' }} 核</span>
                        </template>
                        <template v-else-if="column.key === 'memory_gb'">
                            <span>{{ formatSize(record.hardware?.memory_gb) }}</span>
                        </template>
                        <template v-else-if="column.key === 'agent_version'">
                            <span>{{ record.system?.agent_version || '-' }}</span>
                        </template>
                        <template v-else-if="column.key === 'create_time'">
                            {{ formatDateTime(record.create_time) }}
                        </template>
                        <template v-else-if="column.key === 'action'">
                            <div :key="record.id">
                                <a-row :gutter="6" class="action_row" :wrap="false">
                                    <a-col v-permission="'assets:hosts:view'">
                                        <a-tooltip title="查看监控" placement="top">
                                            <a-button type="link" size="small" class="host-detail-action detail-action" @click="openDetail(record.id)">
                                                <FontAwesomeIcon :icon="['fas', 'eye']" />
                                                <span>监控</span>
                                            </a-button>
                                        </a-tooltip>
                                    </a-col>
                                    <a-col v-if="canViewHost">
                                        <a-tooltip v-if="canEditHost" title="编辑" placement="top">
                                            <a-button type="primary" @click="onSaveOrCreate(record.id)">
                                                <FontAwesomeIcon :icon="['fa', 'edit']" />
                                            </a-button>
                                        </a-tooltip>
                                        <ViewRecordButton v-else @click="onSaveOrCreate(record.id)" />
                                    </a-col>
                                    <a-col v-permission="'assets:hosts:create'">
                                        <a-tooltip title="克隆（复制分组/环境/监控项等配置，新建一台主机）">
                                            <a-button @click="handleCloneHost(record)">
                                                <FontAwesomeIcon :icon="['fas', 'clone']" />
                                            </a-button>
                                        </a-tooltip>
                                    </a-col>
                                    <a-col v-permission="'assets:hosts:execute'">
                                        <a-tooltip :title="getWebSshActionTooltip(record)" placement="top">
                                            <a-button :disabled="!canOpenWebSsh(record)" @click="openWebSsh(record)">
                                                <FontAwesomeIcon :icon="['fas', 'terminal']" />
                                            </a-button>
                                        </a-tooltip>
                                    </a-col>
                                    <a-col v-permission="'assets:hosts:delete'">
                                        <a-tooltip :title="hostRetirements[record.id]?.status === 'failed' ? '重试退役' : '删除'">
                                            <a-button class="delBtn" :loading="rowLoadingStates['delete_' + record.id]" danger type="primary"
                                                :disabled="isHostRetiring(record.id)"
                                                @click="openDeleteHostConfirm(record)">
                                                <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                                            </a-button>
                                        </a-tooltip>
                                    </a-col>
                                </a-row>
                            </div>
                        </template>
                    </template>
                </a-table>
            </a-card>
        </a-col>
    </a-row>

            <BatchLoginSettings v-if="canConfigureLoginAudit && loginAuditHosts.length" :hosts="loginAuditHosts"
                :disable="batchLoginAuditDisable" @close="loginAuditHosts = []" />

                    <a-modal
                v-model:open="agentManageVisible"
                title="批量管理 Agent"
                ok-text="提交任务"
                cancel-text="取消"
                :confirm-loading="agentManageLoading"
                @ok="submitAgentManage"
                @cancel="closeAgentManage"
            >
                <a-alert
                    type="info"
                    show-icon
                    :message="`已选择 ${state.selectedRowKeys.length} 台主机`"
                    :description="agentManageOperation === 'install'
                        ? '支持 root 用户及具备 sudo 免密或密码提权权限的普通用户 SSH 凭证。'
                        : '更新走已建立的 Agent 通道自动完成，无需 SSH 凭证；仅对当前在线的主机生效。'"
                    style="margin-bottom: 16px"
                />
                <div class="agent-package-info">
                    <a-spin v-if="agentPackageLoading" size="small" />
                    <template v-else>
                        <a-alert
                            v-if="!activeAgentPackage"
                            type="warning"
                            show-icon
                            message="未上传 Agent 包"
                            description="未上传 Agent 包，将回退使用服务端构建产物 dj_agent/bin/dj-agent（路径依赖部署目录，不可靠）。"
                            style="margin-bottom: 8px"
                        />
                        <a-alert
                            v-else
                            type="success"
                            show-icon
                            :message="`当前 Agent 包已激活`"
                            :description="`sha256: ${shortSha(activeAgentPackage.sha256)} ｜ 上传时间：${formatDateTime(activeAgentPackage.create_time)}`"
                            style="margin-bottom: 8px"
                        />
                    </template>
                    <a-button type="link" size="small" style="padding: 0" @click="openAgentPackageManager">
                        Agent 包管理
                    </a-button>
                </div>
                <a-form layout="vertical">
                    <a-form-item label="操作">
                        <a-radio-group v-model:value="agentManageOperation">
                            <a-radio value="install">安装 / 重装</a-radio>
                            <a-radio value="update">更新</a-radio>
                        </a-radio-group>
                    </a-form-item>
                    <a-form-item v-if="agentManageOperation === 'install'" label="SSH 凭证" required>
                        <a-select
                            v-model:value="agentManageCredentialId"
                            :options="agentCredentialOptions"
                            :getPopupContainer="getPopupContainer"
                            :virtual="false"
                            placeholder="请选择 SSH 凭证"
                            :disabled="!agentCredentialOptions.length"
                            show-search
                            option-filter-prop="label"
                        />
                    </a-form-item>
                </a-form>
            </a-modal>

            <a-modal
                v-model:open="agentPackageManagerVisible"
                title="Agent 包管理"
                :footer="null"
                width="560px"
            >
                <!-- 单包语义：服务端仅保留一个当前包，重复上传直接覆盖 -->
                <a-alert
                    v-if="!agentPackageManagerLoading && !activeAgentPackage"
                    type="warning"
                    show-icon
                    message="尚未上传 Agent 包"
                    description="上传后安装/更新任务将使用该包下发；未上传时回退使用服务端构建产物（路径依赖部署目录，不可靠）。"
                    style="margin-bottom: 12px"
                />
                <a-descriptions
                    v-else-if="activeAgentPackage"
                    :column="1"
                    size="small"
                    bordered
                    style="margin-bottom: 12px"
                >
                    <a-descriptions-item label="状态">
                        <a-tag color="green">当前包</a-tag>
                    </a-descriptions-item>
                    <a-descriptions-item label="sha256">
                        <span>{{ shortSha(activeAgentPackage.sha256) }}</span>
                    </a-descriptions-item>
                    <a-descriptions-item label="大小">
                        <span>{{ formatBytes(activeAgentPackage.size_bytes) }}</span>
                    </a-descriptions-item>
                    <a-descriptions-item label="上传时间">
                        <span>{{ formatDateTime(activeAgentPackage.create_time) }}</span>
                    </a-descriptions-item>
                </a-descriptions>
                <div style="display: flex; gap: 8px">
                    <a-button type="primary" size="small" :loading="agentPackageUploading" @click="openAgentPackageUpload">
                        {{ activeAgentPackage ? '重新上传（覆盖）' : '上传 Agent 包' }}
                    </a-button>
                    <a-button size="small" :disabled="!activeAgentPackage" :loading="agentPackageDownloadLoading" @click="downloadAgentPackageFile">
                        下载
                    </a-button>
                    <a-button size="small" danger :disabled="!activeAgentPackage" @click="submitDeleteAgentPackages">
                        删除
                    </a-button>
                </div>
                <!-- 直接触发系统文件选择，选完即上传覆盖，不再弹二次确认弹窗。
                     二进制无固定扩展名，accept 不限制；仅前端校验非空。 -->
                <input
                    ref="agentPackageFileInputRef"
                    type="file"
                    style="display: none"
                    @change="onAgentPackageFileChange"
                />
            </a-modal>

    <Dialog
        :open="groupDialogVisible"
        @update:open="(value) => { groupDialogVisible = value }"
        :item_id="groupDialogId"
        :read-only="groupDialogId !== -1 && !canEditGroup"
        :title="groupDialogTitle"
        @initList="refreshGroups"
    />

    <a-modal
        cancelText="取消"
        okText="保存"
        destroyOnClose
        :open="dialogVisible"
        :title="dialogTitle"
        :confirm-loading="hostSaving"
        :cancel-button-props="{ disabled: hostSaving }"
        :closable="!hostSaving"
        :keyboard="!hostSaving"
        :mask-closable="!hostSaving"
        @ok="handleOk"
        @cancel="handleCancel"
        width="680px"
    >
        <a-spin :spinning="dialogLoading || hostSaving">
            <a-form
                v-if="!dialogLoading"
                :label-col="{ span: 6 }"
                :wrapper-col="{ span: 18 }"
                :model="form"
                ref="formRef"
                name="basic"
                autocomplete="off"
                :rules="rules"
            >
                <a-form-item name="instance_name" label="实例名">
                    <a-input v-model:value="form.instance_name" :readonly="hostReadOnly" placeholder="例如：app-01" />
                </a-form-item>
                <a-form-item name="ip" label="IP 地址">
                    <a-input v-model:value="form.ip" :readonly="hostReadOnly" placeholder="主机的唯一标识，例如：192.168.1.10" />
                </a-form-item>
                <a-form-item name="group_id" label="主机分组">
                    <a-select
                        v-model:value="form.group_id"
                        placeholder="请选择分组"
                        :disabled="hostReadOnly"
                        :options="hostReadOnly ? selectedGroupOptions : groupOptions"
                        :getPopupContainer="getPopupContainer"
                        :virtual="false"
                        allowClear
                        show-search
                        option-filter-prop="label"
                        :dropdown-style="{ maxHeight: '300px', overflow: 'auto' }"
                    />
                </a-form-item>
                <a-form-item name="environment" label="所属环境">
                    <a-select v-model:value="form.environment" :disabled="hostReadOnly" :options="hostReadOnly ? selectedEnvironmentOptions : environmentOptions" :getPopupContainer="getPopupContainer" :virtual="false" allow-clear placeholder="请选择环境" />
                </a-form-item>
                <a-form-item name="webssh_default_username" label="WebSSH 默认用户">
                    <a-select
                        v-model:value="form.webssh_default_username"
                        :disabled="hostReadOnly"
                        :options="formWebSshDefaultUserOptions"
                        :getPopupContainer="getPopupContainer"
                        placeholder="请选择默认用户"
                        show-search
                    />
                </a-form-item>
                <a-form-item name="webssh_login_users" label="WebSSH 可选用户列表">
                    <div class="webssh-user-tags-wrap">
                        <a-tag
                            v-for="user in formWebSshUserTagList"
                            :key="user"
                            :closable="!hostReadOnly"
                            @close.prevent="removeFormWebSshUserTag(user)"
                        >{{ user }}</a-tag>
                    </div>
                    <a-space v-if="!hostReadOnly" style="margin-top: 8px; width: 100%">
                        <a-input
                            v-model:value="formWebSshNewUser"
                            placeholder="输入用户名后点击添加"
                            @pressEnter="addFormWebSshUserTag"
                        />
                        <a-button type="primary" @click="addFormWebSshUserTag">添加</a-button>
                    </a-space>
                </a-form-item>
                <a-form-item name="remark" label="备注">
                    <a-textarea v-model:value="form.remark" :readonly="hostReadOnly" :rows="3" placeholder="可填写业务用途、负责人等信息" />
                </a-form-item>
                <HostLoginAuditSettings v-if="dialogVisible && form.id !== -1 && canViewLoginAudit"
                    ref="loginAuditSettings" :key="form.id" :host-id="form.id" />
            </a-form>
        </a-spin>
        <template v-if="hostReadOnly && !canConfigureLoginAudit" #footer><a-button @click="handleCancel">关闭</a-button></template>
    </a-modal>

    <a-modal
        v-model:open="webSshUserSelectorVisible"
        title="设置 WebSSH 登录用户"
        ok-text="打开终端"
        cancel-text="取消"
        :confirm-loading="webSshOpening"
        @ok="confirmOpenWebSshWithUser"
        @cancel="cancelOpenWebSshWithUser"
    >
        <a-form layout="vertical">
            <a-form-item label="目标主机">
                <a-input :value="webSshHostTitle" disabled />
            </a-form-item>
            <a-form-item label="登录用户" required>
                <a-select
                    v-model:value="webSshTargetUsername"
                    :options="webSshUserSelectOptions"
                    :getPopupContainer="getPopupContainer"
                    placeholder="请选择登录用户"
                    show-search
                />
            </a-form-item>
            <a-alert
                type="info"
                show-icon
                message="说明"
                description="可选用户列表和默认用户请在“编辑主机”中维护。终端会在 agent 侧尝试切换到该系统用户后再启动。"
                style="margin-bottom: 4px"
            />
        </a-form>
    </a-modal>

    </div>
</template>

<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import { useListFilter } from '@/util/listFilter'
defineOptions({
    name: 'host'
})

import { computed, onMounted, onBeforeUnmount, reactive, ref, useId, watch } from 'vue'
import { message } from 'ant-design-vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { useRoute, useRouter } from 'vue-router'
import {
    batchRefreshHostInfo,
    getHostById,
    getHostList,
    getHostRetirements,
    getHostStatistics,
    getCredentialOptionList,
    installAgents,
    saveOrCreateHost,
} from '@/api/assets/host/index.js'
import {
    batchDeleteAgentPackages,
    downloadAgentPackage,
    listAgentPackages,
    uploadAgentPackage,
} from '@/api/assets/agentPackage.js'
import { getHostGroupTree, getHostGroupById, batchDeleteHostGroups } from '@/api/assets/hostgroup/index.js'
import { getConfigByKey, CONFIG_KEYS } from '@/api/sys/sysconfig.js'
import { checkPermission } from '@/directives/permission/permission'
import { getBusinessEnvironmentList } from '@/api/assets/application'
import { assertBatchDeleteSucceeded, openDeleteConfirm } from '@/util/deleteConfirm'
import { confirmHostDeletion } from './hostDelete'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { agentClockLabel, isAgentClockAbnormal } from '@/util/agentClock'
import { canConfigureLinuxLogin, canViewLinuxLogin } from '@/util/linuxLoginPermissions'
import BatchLoginSettings from './components/BatchLoginSettings.vue'
import HostLoginAuditSettings from './components/HostLoginAuditSettings.vue'
import Dialog from './components/HostGroupDialog/index.vue'
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'
import { getHostDisplayName } from './utils/hostGroupUtils'
import {
    formatDateTimeWithTimezone,
    formatOsInfo,
    formatSize,
    formatBytes,
} from './utils/hostDisplayUtils'

const searchText = ref('')
const groupSearchText = ref('')
const groupPanelId = useId()
const groupPanelCollapsed = ref(false)
const activeSearchText = ref('')
const hostIdSearchText = ref('')
const activeHostIdFilter = ref(null)
const agentStatusFilter = ref('all')
const scopeEnvironmentId = ref(0)
const hostEnvironmentOptions = ref([])
const hostEnvironmentLoading = ref(false)
const hostEnvironmentLoaded = ref(false)
const ungroupedGroup = { key: 'ungrouped', name: '未分组' }
const selectedGroupId = ref(0)
const selectedGroupName = ref('全部分组')
const groupDialogVisible = ref(false)
const groupDialogTitle = ref('新增分组')
const groupDialogId = ref(-1)
const loading = ref(false)
const hostListError = ref('')
const groupLoading = ref(false)
const dialogVisible = ref(false)
const dialogTitle = ref('新增主机')
const dialogLoading = ref(false)
const formRef = ref(null)
const webSshHostTitle = ref('')
const webSshUserSelectorVisible = ref(false)
const webSshTargetUsername = ref('root')
const webSshUserList = ref(['root'])
const webSshOpening = ref(false)
const webSshPendingHostRecord = ref(null)
const syncingRouteFilters = ref(false)
const agentManageVisible = ref(false)
const agentManageLoading = ref(false)
const agentManageOperation = ref('install')
const agentManageCredentialId = ref(undefined)
const agentCredentials = ref([])
const agentPackages = ref([])
const agentPackageLoading = ref(false)
const agentPackageManagerVisible = ref(false)
const agentPackageManagerLoading = ref(false)
const agentPackageDownloadLoading = ref(false)
const agentPackageUploading = ref(false)
const agentPackageFileInputRef = ref(null)
const canConfigureLoginAudit = computed(canConfigureLinuxLogin)
const canViewLoginAudit = computed(canViewLinuxLogin)
const loginAuditSettings = ref(null)
const hostSaving = ref(false)
const loginAuditHosts = ref([])
const batchLoginAuditDisable = ref(false)

let hostListAutoRefreshTimer = null
let hostPageActive = true

const DEFAULT_HOST_LIST_REFRESH_INTERVAL_SECONDS = 5
const MIN_HOST_LIST_REFRESH_INTERVAL_SECONDS = 3
const MAX_HOST_LIST_REFRESH_INTERVAL_SECONDS = 300
const hostListRefreshIntervalSeconds = ref(DEFAULT_HOST_LIST_REFRESH_INTERVAL_SECONDS)

const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)

const state = reactive({
    selectedRowKeys: [],
    loading: false,
})

const rowLoadingStates = reactive({})
const groups = ref([])
const datasources = ref([])
const hostListQueryToken = ref(0)

const WEBSSH_USERNAME_REGEXP = /^[a-zA-Z_][a-zA-Z0-9._-]{0,63}$/

const normalizeWebSshUserList = (rawInput) => {
    const rawItems = Array.isArray(rawInput)
        ? rawInput
        : String(rawInput || '').split(/\s+/)
    const items = rawItems
        .flatMap((item) => String(item || '').split(/\s+/))
        .map((item) => item.trim())
        .filter((item) => item && WEBSSH_USERNAME_REGEXP.test(item))
    const uniqueItems = [...new Set(items)]
    return uniqueItems.length ? uniqueItems : ['root']
}

const webSshUserSelectOptions = computed(() => {
    return (webSshUserList.value || []).map((item) => ({ label: item, value: item }))
})

const applyWebSshUserList = (users) => {
    const normalizedUsers = normalizeWebSshUserList(users)
    webSshUserList.value = normalizedUsers
    if (!normalizedUsers.includes(webSshTargetUsername.value)) {
        webSshTargetUsername.value = normalizedUsers[0] || 'root'
    }
}

const resolveHostPreferredWebSshUser = (record) => {
    const users = normalizeWebSshUserList(record?.webssh_login_users)
    const defaultUser = String(record?.webssh_default_username || '').trim()
    if (defaultUser && users.includes(defaultUser)) {
        return defaultUser
    }
    return users[0] || 'root'
}

const form = reactive({
    id: -1,
    ip: '',
    environment: null,
    group_id: undefined,
    remark: '',
    instance_name: '',
    webssh_default_username: 'root',
    webssh_login_users: 'root',
})
const environmentOptions = ref([])
const selectedGroupOptions = ref([])
const selectedEnvironmentOptions = ref([])
const canViewHost = computed(() => checkPermission('assets:hosts:view'))
const canEditHost = computed(() => checkPermission('assets:hosts:update'))
const canViewGroup = computed(() => checkPermission('assets:hostgroups:view'))
const canEditGroup = computed(() => checkPermission('assets:hostgroups:update'))
const hostReadOnly = computed(() => form.id !== -1 && !canEditHost.value)
const formWebSshNewUser = ref('')
const formWebSshUserTagList = computed(() => normalizeWebSshUserList(form.webssh_login_users))
const formWebSshDefaultUserOptions = computed(() => {
    return formWebSshUserTagList.value.map((item) => ({ label: item, value: item }))
})

const addFormWebSshUserTag = () => {
    const candidate = String(formWebSshNewUser.value || '').trim()
    if (!candidate) {
        return
    }
    if (!WEBSSH_USERNAME_REGEXP.test(candidate)) {
        message.warning('用户名格式非法，请输入合法 Linux 用户名')
        return
    }
    const nextUsers = normalizeWebSshUserList([...formWebSshUserTagList.value, candidate])
    form.webssh_login_users = nextUsers.join(' ')
    formWebSshNewUser.value = ''
    normalizeFormWebSshUserSettings()
}

const removeFormWebSshUserTag = (user) => {
    const nextUsers = normalizeWebSshUserList(
        formWebSshUserTagList.value.filter((item) => item !== user),
    )
    form.webssh_login_users = nextUsers.join(' ')
    normalizeFormWebSshUserSettings()
}

const normalizeFormWebSshUserSettings = () => {
    const users = normalizeWebSshUserList(form.webssh_login_users)
    const defaultUser = String(form.webssh_default_username || '').trim()
    form.webssh_login_users = users.join(' ')
    form.webssh_default_username = users.includes(defaultUser) ? defaultUser : (users[0] || 'root')
}

const rules = {
    instance_name: [{ required: true, message: '请输入实例名' }],
    ip: [{ required: true, message: '请输入 IP 地址' }],
}

const hostActionCodes = [
    'assets:hosts:view',
    'assets:hosts:create',
    'assets:hosts:execute',
    'assets:hosts:delete',
]
const visibleHostActionCount = hostActionCodes.filter((code) => checkPermission(code)).length
const columns = [
    { title: '实例名', dataIndex: 'instance_name', key: 'instance_name', width: 160 },
    { title: '状态', dataIndex: 'agent_status', key: 'agent_status', width: 185 },
    { title: '主机名称', dataIndex: 'hostname', key: 'hostname', width: 160 },
    { title: 'IP 地址', dataIndex: 'ip', key: 'ip', width: 150 },
    { title: 'OS', dataIndex: 'os_version', key: 'os_info', width: 220 },
    { title: 'Agent 版本', dataIndex: 'agent_version', key: 'agent_version', width: 160 },
    { title: 'CPU 核数', dataIndex: 'cpu_cores', key: 'cpu_cores', width: 100 },
    { title: '内存', dataIndex: 'memory_gb', key: 'memory_gb', width: 110 },
    { title: '备注', dataIndex: 'remark', key: 'remark', ellipsis: true },
    { title: '创建时间', dataIndex: 'create_time', key: 'create_time', width: 190, sorter: true },
    {
        title: '操作',
        key: 'action',
        fixed: 'right',
        width: Math.max(96, visibleHostActionCount * 64 + 16 + (canViewHost.value ? 80 : 0)),
    },
]

const pagination = reactive(createPagination())
const hostOrdering = ref('')

const filteredGroups = computed(() => {
    const search = groupSearchText.value.trim().toLowerCase()
    return [ungroupedGroup, ...groups.value].filter((group) => group.name.toLowerCase().includes(search))
})

const groupOptions = computed(() => groups.value.map((group) => ({ label: group.name, value: group.key })))

const loadGroups = async () => {
    if (!canViewGroup.value) return
    groupLoading.value = true
    try {
        const res = await getHostGroupTree()
        if (res.data.code === 200) {
            groups.value = res.data.data.map((group) => ({ ...group, key: group.id }))
            const selected = groups.value.find((group) => group.key === selectedGroupId.value)
            if (selected) selectedGroupName.value = selected.name
        } else {
            message.error(res.data.msg || '获取分组失败')
        }
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || '获取分组失败')
    } finally {
        groupLoading.value = false
    }
}

const mergeUpdatedHosts = (updatedHosts) => {
    const rows = Array.isArray(updatedHosts) ? updatedHosts : []
    if (!rows.length) {
        return
    }
    const incoming = new Map(rows.map((item) => [item.id, item]))
    const mergedRows = (datasources.value || []).map((item) => incoming.get(item.id) || item)
    datasources.value = filterHostsByAgentStatus(mergedRows)
}

const filterHostsByAgentStatus = (rows) => {
    if (agentStatusFilter.value === 'online') {
        return rows.filter((item) => item?.agent_online === true)
    }
    if (agentStatusFilter.value === 'offline') {
        return rows.filter((item) => item?.agent_online !== true)
    }
    if (agentStatusFilter.value === 'clock_abnormal') {
        return rows.filter((item) => item.agent_online && isAgentClockAbnormal(item.agent_clock))
    }
    return rows
}

// 列表接口返回的行不含 system/hardware 运行时详情，它们由二阶段
// batchRefreshHostInfo 合并进来。自动刷新（refreshRuntime=false）不触发采集，
// 但整表替换会把已合并的字段冲掉，导致 CPU/内存/OS 列刷新后变 '-'；
// 这里按 id 保留旧行的运行时字段。
const preserveRuntimeFields = (freshRows) => {
    const previous = new Map((datasources.value || []).map((item) => [item.id, item]))
    return (freshRows || []).map((row) => {
        const old = previous.get(row.id)
        if (!old) return row
        return {
            ...row,
            system: row.system ?? old.system,
            hardware: row.hardware ?? old.hardware,
        }
    })
}

const agentCredentialOptions = computed(() => {
    return agentCredentials.value
        .map((credential) => ({
            label: `${credential.name || `凭证-${credential.id}`} (${credential.username}@${credential.port})`,
            value: credential.id,
        }))
})

const loadAgentCredentials = async () => {
    try {
        const res = await getCredentialOptionList({ page: 1, size: 200, ordering: 'name' })
        const payload = res?.data?.data || {}
        agentCredentials.value = Array.isArray(payload.results) ? payload.results : []
    } catch (error) {
        agentCredentials.value = []
        message.error('获取 SSH 凭证列表失败')
    }
}

const closeAgentManage = () => {
    agentManageVisible.value = false
}

// Agent 包管理（dj-agent 二进制包）--------------------------------------------------
const shortSha = (sha) => String(sha || '').slice(0, 12) || '-'

// 安装/更新响应携带的 agent_package 拼进成功提示；无该字段时（旧后端）保持原提示
const buildAgentPackageHint = (pkg) => {
    if (!pkg) {
        return ''
    }
    if (pkg.source === 'build') {
        return '（包：构建产物）'
    }
    return `（包：${pkg.source || 'uploaded'}，sha256 ${shortSha(pkg.sha256)}）`
}


const activeAgentPackage = computed(() => {
    return agentPackages.value.find((item) => item.is_active) || agentPackages.value[0] || null
})

const loadAgentPackages = async () => {
    agentPackageLoading.value = true
    agentPackageManagerLoading.value = true
    try {
        const res = await listAgentPackages()
        const payload = res?.data?.data || null
        // 单包语义：服务端直接返回当前包对象，无包时为空
        agentPackages.value = payload && payload.id ? [payload] : []
    } catch (error) {
        // 列表拉取失败不阻塞安装/更新流程，仅在包管理弹窗内提示
        agentPackages.value = []
        if (agentPackageManagerVisible.value) {
            message.error('获取 Agent 包信息失败')
        }
    } finally {
        agentPackageLoading.value = false
        agentPackageManagerLoading.value = false
    }
}

// 工具栏独立入口：不选主机也能上传/管理 Agent 包
const openAgentPackageManagerFromToolbar = () => {
    openAgentPackageManager()
}

const openAgentPackageManager = () => {
    agentPackageManagerVisible.value = true
    loadAgentPackages()
}

// 点击「上传/重新上传」直接唤起系统文件选择，选完立即上传覆盖，不再弹二次确认弹窗。
const openAgentPackageUpload = () => {
    if (agentPackageUploading.value) {
        return
    }
    agentPackageFileInputRef.value?.click()
}

const resetAgentPackageFileInput = () => {
    if (agentPackageFileInputRef.value) {
        agentPackageFileInputRef.value.value = ''
    }
}

const onAgentPackageFileChange = () => {
    if (agentPackageFileInputRef.value?.files?.[0]) {
        submitUploadAgentPackage()
    }
}

const submitUploadAgentPackage = async () => {
    const file = agentPackageFileInputRef.value?.files?.[0]
    if (!file) {
        message.warning('请选择 dj-agent 二进制文件')
        return
    }
    agentPackageUploading.value = true
    try {
        const res = await uploadAgentPackage(file)
        if (res?.data?.code !== 200) {
            message.error(res?.data?.msg || 'Agent 包上传失败')
            return
        }
        message.success('Agent 包上传成功')
        await loadAgentPackages()
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || 'Agent 包上传失败')
    } finally {
        agentPackageUploading.value = false
        resetAgentPackageFileInput()
    }
}

// 下载当前包：blob 响应（走统一鉴权），按 dj-agent 文件名保存
const downloadAgentPackageFile = async () => {
    agentPackageDownloadLoading.value = true
    try {
        const res = await downloadAgentPackage()
        const blob = res?.data
        if (!(blob instanceof Blob)) {
            message.error('下载 Agent 包失败')
            return
        }
        const url = URL.createObjectURL(blob)
        const link = document.createElement('a')
        link.href = url
        link.download = 'dj-agent'
        document.body.appendChild(link)
        link.click()
        document.body.removeChild(link)
        URL.revokeObjectURL(url)
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || '下载 Agent 包失败')
    } finally {
        agentPackageDownloadLoading.value = false
    }
}

const submitDeleteAgentPackages = () => {
    const current = activeAgentPackage.value
    if (!current) {
        return
    }
    openDeleteConfirm({
        title: '删除 Agent 包',
        items: [`sha256 ${shortSha(current.sha256)}`],
        onConfirm: async () => {
            try {
                const res = await batchDeleteAgentPackages([current.id])
                if (res?.data?.code !== 200) {
                    message.error(res?.data?.msg || '删除 Agent 包失败')
                    return
                }
                const failed = (res.data.data?.results || []).filter((item) => item?.ok === false)
                if (failed.length) {
                    message.warning(`删除失败：${failed[0]?.message || '未知错误'}`)
                } else {
                    message.success('Agent 包已删除')
                }
                await loadAgentPackages()
            } catch (error) {
                if (error?.isAxiosError) {
                    message.error(error?.message || '删除 Agent 包失败')
                } else {
                    throw error
                }
            }
        },
    })
}
// ----------------------------------------------------------------------------------

const openAgentManage = () => {
    if (!state.selectedRowKeys.length) {
        message.warning('请先在主机列表中选择目标主机')
        return
    }
    const selectedHosts = datasources.value.filter((host) => state.selectedRowKeys.includes(host.id))
    // 主机身份只有实例名（没有独立 agent_id），无法再用「是否已绑定」判断安装还是更新：
    // 改为按 agent 在线状态给默认值——全部在线说明已有 gRPC 通道走更新，否则走 SSH 安装。
    // 用户仍可在弹窗里用单选手动指定（提交时按各自的必要条件校验）。
    agentManageOperation.value = selectedHosts.every((host) => host.agent_online === true) ? 'update' : 'install'
    if (!agentCredentials.value.length) {
        loadAgentCredentials()
    }
    agentManageCredentialId.value = undefined
    agentManageVisible.value = true
    // 弹窗打开时刷新当前激活包信息（失败不阻塞安装/更新流程）
    loadAgentPackages()
}

const submitAgentManage = async () => {
    if (agentManageOperation.value === 'install' && !agentManageCredentialId.value) {
        message.warning('请选择 SSH 凭证')
        return
    }
    const selectedHosts = datasources.value.filter((host) => state.selectedRowKeys.includes(host.id))
    if (agentManageOperation.value === 'update' && selectedHosts.some((host) => host.agent_online !== true)) {
        // 更新走已建立的 gRPC 通道让 agent 自己替换并重启，离线主机没有通道可下发。
        message.warning('更新操作仅支持当前在线的主机，请去掉离线主机后重试')
        return
    }
    agentManageLoading.value = true
    try {
        const res = await installAgents({
            host_ids: state.selectedRowKeys,
            operation: agentManageOperation.value,
            // 更新不需要 SSH 凭证，只在安装/重装时传。
            credential_id: agentManageOperation.value === 'install' ? agentManageCredentialId.value : undefined,
        })
        if (res?.data?.code !== 200) {
            message.error(res?.data?.msg || 'Agent 任务提交失败')
            return
        }
        const executionId = Number(res.data.data?.automation_job_id || 0)
        if (!Number.isInteger(executionId) || executionId <= 0) {
            message.error('Agent 任务已提交，但未返回运行记录 ID')
            return
        }
        message.success(`已提交 ${res.data.data?.jobs?.length || 0} 个 Agent 任务${buildAgentPackageHint(res.data.data?.agent_package)}`)
        closeAgentManage()
        state.selectedRowKeys = []
        await router.push({
            path: '/sys/automation/logs',
            query: { job_id: String(executionId) },
        })
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || 'Agent 任务提交失败')
    } finally {
        agentManageLoading.value = false
    }
}

const setHostListError = (detail) => {
    hostListError.value = detail || '请刷新后重试'
    datasources.value = []
    pagination.total = 0
    state.selectedRowKeys = []
}

const loadHostList = async ({ refreshRuntime = true } = {}) => {
    const queryToken = ++hostListQueryToken.value
    // 下钻只读取统计对应的集合，避免自动采集改变本次查看的结果。
    refreshRuntime = refreshRuntime && !['online', 'offline'].includes(route.query.agent_status)
    loading.value = true
    hostListError.value = ''
    try {
        const params = {
            page: pagination.current,
            size: pagination.pageSize,
            search: activeSearchText.value,
            ordering: hostOrdering.value,
        }
        if (activeHostIdFilter.value) {
            params.host_id = activeHostIdFilter.value
        }
        if (agentStatusFilter.value !== 'all') {
            params.agent_status = agentStatusFilter.value
        }
        if (scopeEnvironmentId.value) {
            params.environment = scopeEnvironmentId.value
        }
        if (selectedGroupId.value && selectedGroupId.value !== 0) {
            params.group_id = selectedGroupId.value
        }

        let res
        try {
            res = await getHostList(params)
        } catch (error) {
            if (hostListQueryToken.value !== queryToken) return
            setHostListError(error?.response?.data?.msg || error?.message)
            return
        }
        if (hostListQueryToken.value !== queryToken) {
            return
        }
        if (res.data.code === 200) {
            const rows = Array.isArray(res.data.data.results) ? res.data.data.results : []
            const mergedRows = refreshRuntime ? rows : preserveRuntimeFields(rows)
            const filteredRows = filterHostsByAgentStatus(mergedRows)
            datasources.value = filteredRows
            pagination.total = res.data.data.count || 0
            if (checkPermission('assets:hosts:delete') && filteredRows.length) {
                const ids = filteredRows.map(({ id }) => id)
                try {
                    const retirements = []
                    for (let offset = 0; offset < ids.length; offset += 100) {
                        const result = await getHostRetirements(ids.slice(offset, offset + 100))
                        retirements.push(...result.data.data.results)
                    }
                    if (hostListQueryToken.value !== queryToken) return
                    hostRetirements.value = Object.fromEntries(retirements.filter(({ status }) => status !== 'success').map((item) => [item.host_id, item]))
                } catch (error) {
                    if (hostListQueryToken.value !== queryToken) return
                    message.error('无法刷新主机退役状态')
                }
            }

            // 两阶段加载：先渲染已落库列表，再读取在线主机的当前事实。
            // 这是查看，不要求主机修改权限。
            if (refreshRuntime && filteredRows.length) {
                const onlineIds = filteredRows
                    .filter((item) => item?.agent_online === true)
                    .map((item) => item.id)
                    .filter((id) => Number.isInteger(id) || /^\d+$/.test(String(id)))
                    .map((id) => Number(id))
                if (onlineIds.length) {
                    batchRefreshHostInfo(onlineIds)
                        .then((refreshRes) => {
                            if (hostListQueryToken.value !== queryToken) {
                                return
                            }
                            if (refreshRes?.data?.code === 200) {
                                mergeUpdatedHosts(refreshRes?.data?.data?.hosts)
                            }
                        })
                        .catch(() => {
                            // 二阶段刷新失败不打断列表渲染，避免频繁提示干扰操作。
                        })
                }
            }
        } else {
            setHostListError(res.data.msg)
        }
    } finally {
        if (hostListQueryToken.value === queryToken) loading.value = false
    }
}

const resolveConfigIntValue = (response, fallbackValue) => {
    const rawValue = response?.data?.value ?? response?.data?.data?.value
    const parsed = Number(rawValue)
    if (!Number.isFinite(parsed) || parsed <= 0) {
        return fallbackValue
    }
    return Math.floor(parsed)
}

const stopHostListAutoRefresh = () => {
    if (hostListAutoRefreshTimer) {
        window.clearInterval(hostListAutoRefreshTimer)
        hostListAutoRefreshTimer = null
    }
}

const startHostListAutoRefresh = () => {
    stopHostListAutoRefresh()
    // 轮询用于实时同步 agent 在线状态，间隔由系统参数控制。
    hostListAutoRefreshTimer = window.setInterval(() => {
        if (loading.value || dialogVisible.value) {
            return
        }
        // 自动轮询只刷新列表与在线状态，不触发按需主机信息拉取，避免高频采集。
        loadHostList({ refreshRuntime: false })
    }, hostListRefreshIntervalSeconds.value * 1000)
}

const loadHostListRefreshIntervalConfig = async () => {
    if (!checkPermission('sys:config:list')) return
    try {
        const res = await getConfigByKey(CONFIG_KEYS.HOST_MANAGE_REFRESH_INTERVAL_SECONDS)
        const configValue = resolveConfigIntValue(res, DEFAULT_HOST_LIST_REFRESH_INTERVAL_SECONDS)
        hostListRefreshIntervalSeconds.value = Math.max(
            MIN_HOST_LIST_REFRESH_INTERVAL_SECONDS,
            Math.min(MAX_HOST_LIST_REFRESH_INTERVAL_SECONDS, configValue),
        )
    } catch (error) {
        hostListRefreshIntervalSeconds.value = DEFAULT_HOST_LIST_REFRESH_INTERVAL_SECONDS
    }
}

const refreshList = async () => {
    await loadHostList()
}

const refreshGroups = async () => {
    await loadGroups()
    await refreshList()
}

const selectedGroupKeys = computed(() => [selectedGroupId.value])

const selectAllGroups = async () => {
    if (pendingHostFilter === 'id') cancelHostFilter()
    selectedGroupId.value = 0
    selectedGroupName.value = '全部分组'
    activeHostIdFilter.value = null
    hostIdSearchText.value = ''
    await submitNow()
}

// 右键菜单状态
const groupContextMenu = reactive({
    visible: false,
    x: 0,
    y: 0,
    node: null,
})

const onGroupRightClick = ({ event, node }) => {
    if (node.key === ungroupedGroup.key) {
        closeGroupContextMenu()
        return
    }
    event.preventDefault()
    groupContextMenu.node = node
    groupContextMenu.x = event.clientX
    groupContextMenu.y = event.clientY
    groupContextMenu.visible = true
}

const closeGroupContextMenu = () => {
    groupContextMenu.visible = false
}

const toggleGroupPanel = () => {
    closeGroupContextMenu()
    groupPanelCollapsed.value = !groupPanelCollapsed.value
}

const hostDeletePending = ref(false)
const hostRetirements = ref({})
const isHostRetiring = (id) => ['pending', 'running'].includes(hostRetirements.value[id]?.status)
const hostDeleteTarget = (id, host) => ({
    id,
    label: host ? `主机: ${getHostDisplayName(host)} (${host.ip || '-'}) #${id}` : `主机 #${id}`,
})

const requestHostDeletion = async (hosts, batch) => {
    if (hostDeletePending.value || !hosts.length) return
    hostDeletePending.value = true
    const rowLoadingKey = `delete_${hosts[0].id}`
    if (!batch) rowLoadingStates[rowLoadingKey] = true
    try {
        const accepted = new Set(await confirmHostDeletion(hosts))
        if (accepted.size) {
            state.selectedRowKeys = state.selectedRowKeys.filter((id) => !accepted.has(id))
            message.success(`已提交 ${accepted.size} 台主机的退役作业`)
            await loadHostList({ refreshRuntime: false })
        }
    } finally {
        hostDeletePending.value = false
        if (!batch) rowLoadingStates[rowLoadingKey] = false
    }
}

const openBatchDeleteHostConfirm = () => {
    const rows = new Map(datasources.value.map((host) => [host.id, host]))
    return requestHostDeletion(state.selectedRowKeys.map((id) => hostDeleteTarget(id, rows.get(id))), true)
}

const openDeleteHostConfirm = (record) => requestHostDeletion([hostDeleteTarget(record.id, record)], false)

const openGroupDeleteConfirm = async (groupNode) => {
    try {
        const res = await getHostGroupById(groupNode.key)
        if (res.data.code !== 200) throw new Error(res.data.msg || '获取分组详情失败')
        const group = res.data.data
        if (group.host_count > 0) {
            message.warning(`该分组包含 ${group.host_count} 台主机，请先移出主机后再删除`)
            return
        }
        openDeleteConfirm({
            title: '确认删除主机分组',
            summary: '仅删除空分组，不会删除主机。',
            items: [`分组: ${group.name} (ID: ${group.id})`],
            onConfirm: () => deleteGroup(group.id),
        })
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || '获取分组详情失败')
    }
}

const deleteGroup = async (id) => {
    let res
    try {
        res = await batchDeleteHostGroups([id])
    } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || '删除失败')
        throw error
    }
    assertBatchDeleteSucceeded(res, [id])
    message.success('删除成功')
    await loadGroups()
    if (selectedGroupId.value === id) await selectAllGroups()
}

const handleContextCreate = () => {
    if (!checkPermission('assets:hostgroups:create')) return
    closeGroupContextMenu()
    handleCreateGroup()
}

const handleContextEdit = () => {
    const node = groupContextMenu.node
    closeGroupContextMenu()
    openGroup(node)
}

const openGroup = (node) => {
    if (!canViewGroup.value || !node || node.key === 0) return
    groupDialogId.value = node.key
    groupDialogTitle.value = canEditGroup.value ? '编辑分组' : '查看分组'
    groupDialogVisible.value = true
}

const handleContextDelete = async () => {
    if (!checkPermission('assets:hostgroups:delete')) return
    const node = groupContextMenu.node
    closeGroupContextMenu()
    if (!node || node.key === 0) return
    const groupNode = groups.value.find((group) => group.key === node.key)
    if (!groupNode) {
        message.error('分组信息不存在，请刷新后重试')
        return
    }
    await openGroupDeleteConfirm(groupNode)
}

const handleCreateGroup = () => {
    if (!checkPermission('assets:hostgroups:create')) return
    groupDialogId.value = -1
    groupDialogTitle.value = '新增分组'
    groupDialogVisible.value = true
}

const onGroupSelect = async (group) => {
    if (syncingRouteFilters.value) {
        return
    }
    cancelHostFilter()
    selectedGroupId.value = group.key
    selectedGroupName.value = group.name
    searchText.value = ''
    activeSearchText.value = ''
    hostIdSearchText.value = ''
    activeHostIdFilter.value = null
    pagination.current = 1
    await refreshList()
}

const resetForm = () => {
    form.id = -1
    form.instance_name = ''
    form.ip = ''
    form.environment = null
    form.group_id = selectedGroupId.value > 0 ? selectedGroupId.value : undefined
    form.remark = ''
    form.webssh_default_username = 'root'
    form.webssh_login_users = 'root'
    formWebSshNewUser.value = ''
}

const handleAdd = async () => {
    if (!checkPermission('assets:hosts:create')) return
    hostFormGeneration++
    dialogLoading.value = false
    resetForm()
    loadEnvironmentOptions()
    dialogTitle.value = '新增主机'
    dialogVisible.value = true
}

// 克隆主机：以已有主机为模板填表（分组/环境/WebSSH 用户等照搬）。
// 实例名加 -copy 后缀，IP 清空由用户填写（服务端按 IP 唯一校验并标识），提交走新增逻辑。
const handleCloneHost = async (record) => {
    if (!checkPermission('assets:hosts:create')) return
    const current = ++hostFormGeneration
    resetForm()
    loadEnvironmentOptions()
    dialogTitle.value = '克隆主机'
    dialogLoading.value = true
    dialogVisible.value = true
    getHostById(record.id)
        .then((res) => {
            if (current !== hostFormGeneration) return
            if (res.data.code === 200) {
                const data = res.data.data || {}
                form.id = -1
                form.instance_name = `${data.instance_name || ''}-copy`
                form.ip = ''
                form.environment = data.environment ?? null
                form.group_id = data.group ?? data.group_id ?? undefined
                form.remark = data.remark || ''
                form.webssh_default_username = String(data.webssh_default_username || 'root').trim() || 'root'
                form.webssh_login_users = String(data.webssh_login_users || 'root').trim() || 'root'
                formWebSshNewUser.value = ''
                normalizeFormWebSshUserSettings()
            } else {
                message.error(res.data.msg || '获取主机详情失败')
                dialogVisible.value = false
            }
        })
        .catch(() => {
            if (current !== hostFormGeneration) return
            message.error('获取主机详情失败')
            dialogVisible.value = false
        })
        .finally(() => {
            if (current === hostFormGeneration) dialogLoading.value = false
        })
}

const handleApiError = (err) => {
    // 从响应中提取错误数据
    const responseData = err?.response?.data || err?.data
    // 如果是统一格式的错误响应（code 和 msg），data 字段才是实际错误内容
    let errorObj = responseData
    if (responseData && responseData.data && typeof responseData.data === 'object') {
        errorObj = responseData.data
    }
    
    if (errorObj && typeof errorObj === 'object') {
        const firstKey = Object.keys(errorObj)[0]
        const msg = Array.isArray(errorObj[firstKey]) ? errorObj[firstKey][0] : errorObj[firstKey]
        if (msg) { message.error(msg); return }
    }
    message.error('操作失败，请稍后重试')
}

let hostFormGeneration = 0
const onSaveOrCreate = async (id) => {
    if (!canViewHost.value) return
    const current = ++hostFormGeneration
    form.id = id
    if (canEditHost.value) loadEnvironmentOptions()
    dialogTitle.value = canEditHost.value ? '编辑主机' : '查看主机'
    dialogVisible.value = true
    dialogLoading.value = true
    getHostById(id)
        .then((res) => {
            if (current !== hostFormGeneration) return
            if (res.data.code === 200) {
                const data = res.data.data || {}
                form.id = data.id ?? id
                form.instance_name = data.instance_name || ''
                form.ip = data.ip || ''
                form.environment = data.environment ?? null
                form.group_id = data.group ?? data.group_id ?? undefined
                selectedGroupOptions.value = form.group_id ? [{ value: form.group_id, label: data.group_name }] : []
                selectedEnvironmentOptions.value = form.environment ? [{ value: form.environment, label: data.environment_name }] : []
                form.remark = data.remark || ''
                form.webssh_default_username = String(data.webssh_default_username || 'root').trim() || 'root'
                form.webssh_login_users = String(data.webssh_login_users || 'root').trim() || 'root'
                formWebSshNewUser.value = ''
                normalizeFormWebSshUserSettings()
            } else {
                message.error(res.data.msg || '获取主机详情失败')
                dialogVisible.value = false
            }
        })
        .catch(() => {
            if (current === hostFormGeneration) { message.error('获取主机详情失败'); dialogVisible.value = false }
        })
        .finally(() => {
            if (current === hostFormGeneration) dialogLoading.value = false
        })
}

const handleOk = async () => {
    if (!dialogVisible.value || dialogLoading.value || hostSaving.value) return
    if (form.id === -1 && !checkPermission('assets:hosts:create')) return
    const audit = loginAuditSettings.value
    const saveAudit = Boolean(audit?.needsSave)
    if (hostReadOnly.value && !saveAudit) return
    if (saveAudit && !audit.validate()) return
    hostSaving.value = true
    let hostSaved = false
    try {
        if (!hostReadOnly.value) {
            try {
                await formRef.value.validate()
            } catch {
                return // Ant Design displays the validation errors on the form.
            }
            if (hostReadOnly.value || !dialogVisible.value) return
            normalizeFormWebSshUserSettings()
            const payload = { ...form }
            delete payload.name
            const res = await saveOrCreateHost(payload)
            if (res.data.code !== 200) {
                handleApiError({ data: res.data })
                return
            }
            hostSaved = true
            refreshGroups()
        }
        // Host persistence and Agent confirmation are separate; keep the draft open on partial success.
        if (saveAudit && (!canConfigureLoginAudit.value || loginAuditSettings.value !== audit || !await audit.save())) {
            message.warning(hostSaved ? '主机资料已保存，登录审计设置未确认' : '登录审计设置未确认')
            return
        }
        message.success(saveAudit
            ? (hostSaved ? '主机资料和登录审计设置已保存' : '登录审计设置已保存')
            : (form.id === -1 ? '新增主机成功' : '保存主机成功'))
        dialogVisible.value = false
    } catch (error) {
        handleApiError(error)
    } finally {
        hostSaving.value = false
    }
}

const handleCancel = () => {
    if (hostSaving.value) return
    hostFormGeneration++
    dialogVisible.value = false
}

// 关键词与精确 ID 互斥，两个输入共用计时器，最后编辑的字段生效。
let pendingHostFilter = null
const hostEnvironmentLabel = computed(() => hostEnvironmentOptions.value.find(({ value }) => value === scopeEnvironmentId.value)?.label
    || datasources.value.find(({ environment }) => environment === scopeEnvironmentId.value)?.environment_name
    || `环境 #${scopeEnvironmentId.value}`)
const hostEnvironmentFilterOptions = computed(() => scopeEnvironmentId.value
    && !hostEnvironmentOptions.value.some(({ value }) => value === scopeEnvironmentId.value)
    ? [...hostEnvironmentOptions.value, { value: scopeEnvironmentId.value, label: hostEnvironmentLabel.value }]
    : hostEnvironmentOptions.value)

async function loadHostEnvironmentOptions(open) {
    if (!open || hostEnvironmentLoaded.value || hostEnvironmentLoading.value) return
    hostEnvironmentLoading.value = true
    try {
        // Use assigned environments so host viewers do not need environment-management permissions.
        const { data } = await getHostStatistics()
        if (data?.code !== 200 || !Array.isArray(data.data?.environments)) {
            throw new Error(data?.code !== 200 ? data?.msg : '环境选项数据格式无效')
        }
        hostEnvironmentOptions.value = data.data.environments.map(({ id, name }) => ({ value: id, label: name }))
        hostEnvironmentLoaded.value = true
    } catch (error) {
        message.error(error?.message || '获取主机环境筛选选项失败')
    } finally {
        hostEnvironmentLoading.value = false
    }
}

function changeHostEnvironment(id) {
    scopeEnvironmentId.value = id || 0
    state.selectedRowKeys = []
    return submitNow()
}

const validHostIdText = (text) => !text || (/^\d+$/.test(text) && Number.isSafeInteger(Number(text)) && Number(text) > 0)
const { schedule, submitNow, cancel: cancelScheduledFilter } = useListFilter(async () => {
    const field = pendingHostFilter
    pendingHostFilter = null
    if (field === 'keyword') {
        activeSearchText.value = searchText.value.trim()
        hostIdSearchText.value = ''
        activeHostIdFilter.value = null
    } else if (field === 'id') {
        const text = hostIdSearchText.value.trim()
        if (!validHostIdText(text)) {
            message.warning('请输入有效的主机ID（正整数）')
            return
        }
        activeHostIdFilter.value = text ? Number(text) : null
        searchText.value = ''
        activeSearchText.value = ''
    }
    pagination.current = 1
    await refreshList()
})
const scheduleHostFilter = (field, value) => {
    if (field === 'id') {
        hostIdSearchText.value = value
        // 输入中的非法 ID 不发请求；只有显式提交才提示校验错误。
        if (!validHostIdText(value.trim())) return cancelHostFilter()
    } else searchText.value = value
    pendingHostFilter = field
    schedule(value)
}
const submitHostFilter = (field) => {
    pendingHostFilter = field
    return submitNow()
}
const cancelHostFilter = () => {
    pendingHostFilter = null
    cancelScheduledFilter()
}

const resetAllFilters = async () => {
    cancelHostFilter()
    searchText.value = ''
    activeSearchText.value = ''
    hostIdSearchText.value = ''
    activeHostIdFilter.value = null
    agentStatusFilter.value = 'all'
    scopeEnvironmentId.value = 0
    selectedGroupId.value = 0
    selectedGroupName.value = '全部分组'
    pagination.current = 1

    const hasRouteFilters = Boolean(
        route.query.group_id || route.query.search || route.query.host_id ||
        route.query.environment || route.query.agent_status
    )
    if (hasRouteFilters) {
        await router.replace({ path: route.path, query: {} })
        return
    }
    await refreshList()
}

const handleTableChange = async (pageConfig, filters, sorter) => {
    const ordering = sorter?.field === 'create_time' && sorter.order
        ? (sorter.order === 'descend' ? '-create_time' : 'create_time')
        : ''
    pagination.current = ordering !== hostOrdering.value ? 1 : pageConfig.current
    hostOrdering.value = ordering
    pagination.pageSize = pageConfig.pageSize
    await refreshList()
}

const onSelectChange = (selectedRowKeys) => {
    state.selectedRowKeys = selectedRowKeys
}

function openBatchLoginAudit(disable) {
    if (!canConfigureLoginAudit.value || !state.selectedRowKeys.length) return
    batchLoginAuditDisable.value = disable
    const visibleHosts = new Map(datasources.value.map((host) => [host.id, host]))
    loginAuditHosts.value = state.selectedRowKeys.map((id) => {
        const host = visibleHosts.get(id)
        const name = host ? getHostDisplayName(host) : `#${id}`
        return { value: id, label: host?.ip && host.ip !== name ? `${name} (${host.ip})` : name }
    })
}

const cancel = () => {}

const openDetail = (id) => {
    router.push({ path: `/assets/hosts/detail/${id}` })
}

const openWebSsh = async (record) => {
    if (!checkPermission('assets:hosts:execute')) return
    if (!canOpenWebSsh(record)) {
        message.warning('该主机未绑定 agent 实例，无法打开 WebSSH')
        return
    }

    webSshPendingHostRecord.value = record
    webSshHostTitle.value = getHostDisplayName(record)
    const users = normalizeWebSshUserList(record?.webssh_login_users)
    applyWebSshUserList(users)
    const preferredUser = resolveHostPreferredWebSshUser(record)
    webSshTargetUsername.value = preferredUser
    webSshUserSelectorVisible.value = true
}

const confirmOpenWebSshWithUser = async () => {
    if (!checkPermission('assets:hosts:execute')) return
    const record = webSshPendingHostRecord.value
    if (!record?.id) {
        message.error('主机信息不存在，请刷新后重试')
        return
    }

    const targetUser = String(webSshTargetUsername.value || '').trim()
    if (!targetUser) {
        message.warning('请输入登录用户')
        return
    }
    if (!WEBSSH_USERNAME_REGEXP.test(targetUser)) {
        message.warning('登录用户格式非法，请输入合法 Linux 用户名')
        return
    }
    if (!webSshUserList.value.includes(targetUser)) {
        message.warning('请从当前主机配置的可选用户列表中选择登录用户')
        return
    }

    webSshOpening.value = true

    try {
        const routeData = router.resolve({
            path: '/assets/hosts/webssh',
            query: {
                host_id: record.id,
                instance_name: record.instance_name || '',
                ip: record.ip || '',
                target_user: targetUser,
            },
        })
        window.open(routeData.href, '_blank', 'noopener,noreferrer,width=1280,height=820')
        webSshUserSelectorVisible.value = false
        webSshPendingHostRecord.value = null
    } finally {
        webSshOpening.value = false
    }
}

const cancelOpenWebSshWithUser = () => {
    webSshUserSelectorVisible.value = false
    webSshOpening.value = false
    webSshPendingHostRecord.value = null
}

const router = useRouter()
const route = useRoute()

const applyRouteFilters = async () => {
    cancelHostFilter()
    syncingRouteFilters.value = true
    const initialHostId = Number(route.query.host_id || 0)
    const normalizedHostId = Number.isInteger(initialHostId) && initialHostId > 0 ? initialHostId : 0

    const initialGroupId = Number(route.query.group_id || 0)
    if (route.query.group_id === ungroupedGroup.key) {
        selectedGroupId.value = ungroupedGroup.key
        selectedGroupName.value = ungroupedGroup.name
    } else {
        selectedGroupId.value = Number.isInteger(initialGroupId) && initialGroupId > 0 ? initialGroupId : 0
        selectedGroupName.value = selectedGroupId.value > 0
            ? (groups.value.find((group) => group.key === selectedGroupId.value)?.name || '当前分组')
            : '全部分组'
    }

    const initialEnvironmentId = Number(route.query.environment || 0)
    scopeEnvironmentId.value = Number.isSafeInteger(initialEnvironmentId) && initialEnvironmentId > 0
        ? initialEnvironmentId : 0
    agentStatusFilter.value = ['online', 'offline', 'clock_abnormal'].includes(route.query.agent_status)
        ? route.query.agent_status : 'all'

    const initialSearchText = String(route.query.search || '').trim()

    searchText.value = initialSearchText
    activeSearchText.value = initialSearchText
    hostIdSearchText.value = normalizedHostId ? String(normalizedHostId) : ''
    activeHostIdFilter.value = normalizedHostId || null

    pagination.current = 1
    try {
        await refreshList()
    } finally {
        syncingRouteFilters.value = false
    }
}

const getRowClassName = (record) => {
    return record.collect_status === 'failed' ? 'row-collect-failed' : ''
}

const canOpenWebSsh = (record) => {
    if (!checkPermission('assets:hosts:execute')) return false
    const hasAgentInstance = Boolean(String(record?.instance_name || '').trim())
    const isAgentOnline = record?.agent_online === true
    return hasAgentInstance && isAgentOnline
}

const getWebSshActionTooltip = (record) => {
    if (!String(record?.instance_name || '').trim()) {
        return '未绑定 agent 实例，无法打开 WebSSH'
    }
    if (record?.agent_online !== true) {
        return 'Agent 离线，禁止打开 WebSSH'
    }
    return '打开WebSSH 终端'
}

const formatDateTime = (value) => {
    return formatDateTimeWithTimezone(value, formatTimeWithTimezone, store.state.user?.timezone || 'Asia/Shanghai')
}

function pauseHostPolling() {
    hostPageActive = false
    stopHostListAutoRefresh()
    loginAuditHosts.value = []
}
useKeepAliveRefreshLifecycle(() => {
    hostPageActive = true
    startHostListAutoRefresh()
}, pauseHostPolling)

async function loadEnvironmentOptions() {
    try {
        const response = await getBusinessEnvironmentList({ page: 1, page_size: 1000, enabled: true })
        environmentOptions.value = (response?.data?.data?.results || []).map((item) => ({ label: item.name, value: item.id }))
    } catch { environmentOptions.value = []; message.error('获取环境选项失败') }
}

onMounted(async () => {
    document.addEventListener('click', closeGroupContextMenu)
    await loadHostListRefreshIntervalConfig()
    await loadGroups()
    // 离开页面时首屏配置请求可能尚未完成，不要在后台重新启动轮询。
    if (hostPageActive) startHostListAutoRefresh()
})

watch(
    () => [route.path, route.query.group_id, route.query.search, route.query.host_id,
        route.query.environment, route.query.agent_status],
    async () => {
        if (route.name !== '主机管理') return
        await applyRouteFilters()
    },
    { immediate: true }
)

onBeforeUnmount(() => {
    pauseHostPolling()
    document.removeEventListener('click', closeGroupContextMenu)
})
</script>

<style scoped>
.host-environment-filter {
    width: 160px;
}

:deep(.row-collect-failed) > td {
    background-color: #fff1f0;
}

:deep(.row-collect-failed:hover) > td {
    background-color: #ffe0de !important;
}

.host-page {
    align-items: stretch;
    font-size: 15px;
    padding: 12px 6px 18px;
    background:
        radial-gradient(circle at top left, rgba(15, 23, 42, 0.04), transparent 28%),
        linear-gradient(180deg, #f8fafc 0%, #f4f7fb 100%);
    border-radius: 16px;
}

/* sticky 列不能随整行拉伸，否则没有可供吸顶的滚动距离。 */
.host-group-panel {
    position: sticky;
    top: 12px;
    align-self: flex-start;
}

.group-list-scroll {
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior-y: contain;
}

.group-panel-toggle {
    width: 18px;
    flex: 0 0 18px;
    height: auto;
    padding: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    color: #64748b;
    background: #f8fafc;
    border: 1px solid #d9e2ef;
    border-radius: 6px;
    cursor: pointer;
    user-select: none;
    margin: 0 6px 0 2px;
}

.group-panel-toggle:hover {
    color: #2563eb;
    border-color: #93c5fd;
    background: #eff6ff;
}

.group-toolbar {
    margin-bottom: 12px;
}

.list-card {
    margin-top: 12px;
}

.group-card,
.host-card {
    border: 1px solid #e5e7eb;
    border-radius: 14px;
    box-shadow: 0 10px 30px rgba(15, 23, 42, 0.06);
    overflow: hidden;
}

.group-card {
    background: linear-gradient(180deg, #ffffff 0%, #f8fafc 100%);
    border-color: #e2e8f0;
    display: flex;
    flex-direction: column;
    max-height: calc(100dvh - 24px);
}

.group-card :deep(.ant-card-head) {
    border-bottom: 1px solid #eef2f7;
    background: rgba(255, 255, 255, 0.9);
}

.group-card :deep(.ant-card-head-title),
.group-card :deep(.ant-card-extra) {
    color: #1f2937;
}

.group-card :deep(.ant-card-body) {
    background: rgba(255, 255, 255, 0.96);
    color: #334155;
    display: flex;
    flex-direction: column;
    min-height: 0;
}

.group-card :deep(.ant-card-head),
.host-card :deep(.ant-card-head) {
    border-bottom: 1px solid #eef2f7;
    background: rgba(255, 255, 255, 0.9);
}

.group-card :deep(.ant-card-body),
.host-card :deep(.ant-card-body) {
    background: rgba(255, 255, 255, 0.96);
}

.group-search {
    margin-bottom: 10px;
}

.group-card :deep(.ant-input),
.group-card :deep(.ant-input-affix-wrapper),
.group-card :deep(.ant-input-search .ant-input),
.group-card :deep(.ant-input-search .ant-btn) {
    background: #ffffff;
    border-color: #dbe4ef;
    color: #0f172a;
}

.group-card :deep(.ant-input::placeholder) {
    color: #94a3b8;
}

.all-group-btn {
    border-color: #dbe4ef;
    background: #f8fafc;
    color: #334155;
}

.all-group-btn:hover {
    border-color: #94a3b8;
    color: #0f172a;
    background: #eef2f7;
}

.host-page :deep(.ant-card-head-title) {
    color: #0f172a;
    font-weight: 700;
}

.host-page :deep(.ant-tag) {
    border: 0;
}

.host-page :deep(.ant-tag-blue) {
    background: #1677ff;
    color: #ffffff;
}

.host-page :deep(.ant-tag-green) {
    background: #16a34a;
    color: #ffffff;
}

.host-page :deep(.ant-tag-cyan) {
    background: #1677ff;
    color: #ffffff;
}

.host-page :deep(.ant-tag-default) {
    background: #e2e8f0;
    color: #334155;
    border: 0;
}

/* 分组右键菜单 */
.group-context-menu {
    position: fixed;
    z-index: 9999;
    background: #fff;
    border-radius: 6px;
    box-shadow: 0 4px 16px rgba(0, 0, 0, 0.14);
    min-width: 120px;
    padding: 4px 0;
    user-select: none;
}

.group-context-menu :deep(.ant-menu) {
    border: none;
    box-shadow: none;
}

.host-page :deep(.ant-card-head-title),
.host-page :deep(.ant-card-extra),
.host-page :deep(.ant-tabs-tab),
.host-page :deep(.ant-btn),
.host-page :deep(.ant-input),
.host-page :deep(.ant-select-selector),
.host-page :deep(.ant-menu),
.host-page :deep(.ant-table),
.host-page :deep(.ant-form-item-label > label),
.host-page :deep(.ant-modal-title),
.host-page :deep(.ant-drawer-title),
.host-page :deep(.ant-tag) {
    font-size: 15px;
}

.host-page :deep(.ant-table-thead > tr > th),
.host-page :deep(.ant-table-tbody > tr > td) {
    font-size: 15px;
}

.action_row {
    flex-wrap: nowrap;
    align-items: center;
    white-space: nowrap;
}

.action_row :deep(.ant-col) {
    flex: 0 0 auto;
}

.host-page :deep(.ant-btn-lg),
.host-page :deep(.ant-input-search .ant-input),
.host-page :deep(.ant-input-search .ant-btn) {
    font-size: 15px;
}
</style>