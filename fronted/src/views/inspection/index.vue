<template>
  <div class="inspection-page">
    <header v-show="!hasTaskEditorRoute && !hasExecutionDetailRoute && !hasGroupEditorRoute" class="page-header">
      <div>
        <h1>巡检中心</h1>
        <p>按逻辑服务组织检查，实例巡检由 Agent 并发执行。</p>
      </div>
      <div class="summary-strip">
        <div><strong>{{ groupPagination.total }}</strong><span>巡检组</span></div>
        <div><strong>{{ tasks.length }}</strong><span>巡检任务</span></div>
        <div><strong>{{ runningCount }}</strong><span>执行中</span></div>
      </div>
    </header>

    <a-tabs v-show="!hasTaskEditorRoute && !hasExecutionDetailRoute && !hasGroupEditorRoute" :activeKey="activeTab" class="workspace-tabs" @change="changeTab">
      <a-tab-pane key="tasks" tab="巡检任务">
        <a-row :gutter="16">
        <a-col :span="5">
          <a-tree
            :tree-data="taskNavTreeData"
            v-model:expanded-keys="taskNavExpanded"
            v-model:selected-keys="taskNavSelected"
            :block-node="true"
            @select="handleTaskNodeSelect"
          >
            <template #title="{ key, title }">
              <div class="service-tree-node">
                <FontAwesomeIcon :icon="taskNavIcon(key)" :class="['service-tree-icon', `service-tree-icon--${taskNavIconType(key)}`]" />
                <span class="service-tree-node-label">{{ title }}</span>
              </div>
            </template>
          </a-tree>
        </a-col>
        <a-col :span="19">
        <div class="toolbar">
          <a-button v-permission="'inspection:tasks:create'" size="large" @click="openTaskEditor()">
            <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
            <span>&nbsp;新增任务</span>
          </a-button>
          <a-button size="large" @click="loadTasks">
            <FontAwesomeIcon :icon="['fas', 'rotate']" />
            <span>&nbsp;刷新</span>
          </a-button>
          <a-tooltip v-if="canRunTask" :title="taskSelectedRowKeys.length ? `运行选中的 ${taskSelectedRowKeys.length} 个任务` : '先勾选要运行的任务'">
            <a-button size="large" type="primary" ghost :disabled="!taskSelectedRowKeys.length" :loading="batchRunningTasks" @click="confirmRunSelectedTasks">
              <FontAwesomeIcon :icon="['fas', 'fa-forward']" />
              <span>&nbsp;批量运行</span>
            </a-button>
          </a-tooltip>
        </div>
        <a-table
          row-key="id"
          :row-selection="{ selectedRowKeys: taskSelectedRowKeys, onChange: (keys) => (taskSelectedRowKeys = keys), getCheckboxProps: (record) => ({ disabled: !mayRunTask(record) }) }"
          :columns="taskColumns"
          :data-source="visibleTasks"
          :loading="taskLoading"
          :pagination="taskPagination"
          size="small"
          :locale="tableLocale"
          table-layout="fixed"
          :scroll="{ x: 1250 }"
          @change="handleTaskTableChange"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name' && canView">
              <a @click="openTaskEditor(record)">{{ record.name }}</a>
            </template>
            <template v-else-if="column.key === 'bindings'">
              <div class="task-binding-summary">
                <template v-if="record.groups?.length > 1">
                  <a v-if="canView" href="#" @click.prevent="openTaskEditor(record)">{{ record.groups.length }} 项绑定</a>
                  <strong v-else>{{ record.groups.length }} 项绑定</strong>
                  <span class="task-binding-summary-note">{{ taskBindingBreakdown(record.groups) }}</span>
                </template>
                <template v-else>
                  <template v-if="record.groups?.[0]">
                    <a-tooltip :title="record.groups[0].name" placement="top">
                      <a v-if="canView" href="#" class="task-binding-summary-line" @click.prevent="openGroupEditor(record.groups[0])">
                        {{ record.groups[0].name }}
                      </a>
                      <span v-else class="task-binding-summary-line">{{ record.groups[0].name }}</span>
                    </a-tooltip>
                  </template>
                  <span v-else class="task-binding-summary-line">{{ record.group_name || '未配置绑定' }}</span>
                  <a-tooltip :title="taskBindingTargetText(record)" placement="top">
                    <span class="task-binding-summary-line task-binding-summary-note">{{ taskBindingTargetText(record) }}</span>
                  </a-tooltip>
                </template>
              </div>
            </template>
            <template v-else-if="column.key === 'enabled'">
              <EnabledSwitch
                :checked="record.enabled === true"
                :disabled="!mayEditTask(record) || togglingTaskId === record.id"
                :loading="togglingTaskId === record.id"
                checked-children="启用"
                un-checked-children="停用"
                @change="(checked) => toggleTaskEnabled(record, checked)"
              />
            </template>
            <template v-else-if="column.key === 'action'">
              <a-space>
                <a-tooltip v-if="canView && mayEditTask(record)" title="编辑" placement="top">
                  <a-button class="task-edit-button" size="small" type="primary" @click="openTaskEditor(record)">
                    <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
                  </a-button>
                </a-tooltip>
                <ViewRecordButton v-else-if="canView" @click="openTaskEditor(record)" />
                <a-tooltip v-if="mayRunTask(record)" title="运行" placement="top">
                  <a-button size="small" type="primary" ghost :loading="runningTaskIds.has(record.id)" @click="runTask(record)">
                    <FontAwesomeIcon :icon="['fas', 'play']" />
                  </a-button>
                </a-tooltip>
                <a-tooltip title="删除" placement="top">
                  <a-button v-permission="'inspection:tasks:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteTask(record)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
        </a-col>
        </a-row>
      </a-tab-pane>

      <a-tab-pane key="schedules" tab="定时任务">
        <div class="toolbar">
          <a-button v-permission="'inspection:tasks:update'" size="large" @click="openCreateScheduleModal">
            <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
            <span>&nbsp;新增定时任务</span>
          </a-button>
          <a-button size="large" @click="loadTasks">
            <FontAwesomeIcon :icon="['fas', 'rotate']" />
            <span>&nbsp;刷新</span>
          </a-button>
        </div>
        <a-table
          row-key="id"
          :columns="scheduleColumns"
          :data-source="scheduledTasks"
          :loading="taskLoading"
          :pagination="false"
          size="small"
          :locale="tableLocale"
          :scroll="{ x: 1280 }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'inspection_name' && canView">
              <a @click="openScheduleModal(record)">{{ record.inspection_name }}</a>
            </template>
            <template v-else-if="column.key === 'group_name' && record.groups?.length > 1">
              <a-space wrap>
                <a-tag v-for="(group, index) in record.groups" :key="group.binding_id || index">{{ group.name }}</a-tag>
              </a-space>
            </template>
            <template v-else-if="column.key === 'target'">
              <a-tag v-if="record.groups?.length > 1" color="geekblue">{{ record.groups.length }} 项绑定</a-tag>
              <a-space v-else>
                <a-tag :color="record.target_type === 'host_group' ? 'gold' : 'geekblue'">
                  {{ record.target_type === 'host_group' ? '主机组' : '逻辑服务' }}
                </a-tag>
                <a-tooltip v-if="record.target_type === 'host_group'" title="查看巡检范围" placement="top">
                  <span>{{ record.target_name }}</span>
                </a-tooltip>
                <span v-else>{{ record.target_name }}</span>
              </a-space>
            </template>
            <template v-else-if="column.key === 'schedule'">
              <a-space v-if="record.cron_expression" direction="vertical" :size="0">
                <code>{{ record.cron_expression }}</code>
                <span class="schedule-next">下次 {{ formatTime(record.next_run_time) }}</span>
              </a-space>
              <span v-else class="schedule-next">未配置</span>
            </template>
            <template v-else-if="column.key === 'enabled'">
              <EnabledSwitch
                :checked="record.enabled === true"
                :disabled="!mayEditTask(record) || togglingTaskId === record.id"
                :loading="togglingTaskId === record.id"
                checked-children="启用"
                un-checked-children="停用"
                @change="(checked) => toggleTaskEnabled(record, checked)"
              />
            </template>
            <template v-else-if="column.key === 'action'">
              <a-space>
                <a-tooltip v-if="canView && mayEditTask(record)" title="编辑" placement="top">
                  <a-button size="small" type="primary" @click="openScheduleModal(record)">
                    <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
                  </a-button>
                </a-tooltip>
                <ViewRecordButton v-else-if="canView" @click="openScheduleModal(record)" />
                <a-tooltip v-if="record.cron_expression && mayEditTask(record)" title="删除" placement="top">
                  <a-button v-permission="'inspection:tasks:update'" class="delBtn" size="small" type="primary" danger @click="confirmClearSchedule(record)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-tab-pane>

      <a-tab-pane key="groups" tab="巡检组">
        <a-row :gutter="16">
        <a-col :span="5">
          <a-input v-model:value="groupNavSearch" allow-clear class="group-nav-search"
            placeholder="搜索分类或应用" aria-label="搜索分类或应用" />
          <a-tree
            :tree-data="visibleGroupNavNodes"
            v-model:selected-keys="groupNavSelected"
            :block-node="true"
            default-expand-all
            @select="handleGroupNodeSelect"
          >
            <template #title="{ key, title }">
              <div class="service-tree-node">
                <FontAwesomeIcon :icon="groupNavIcon(key)" :class="['service-tree-icon', `service-tree-icon--${groupNavIconType(key)}`]" />
                <span class="service-tree-node-label">{{ title }}</span>
              </div>
            </template>
          </a-tree>
        </a-col>
        <a-col :span="19">
        <div class="toolbar">
          <a-input v-model:value="groupListSearch" allow-clear size="large" class="group-list-search"
            placeholder="搜索巡检组名称" aria-label="搜索巡检组名称" />
          <a-button v-permission="'inspection:groups:create'" size="large" @click="openGroupEditor()">
            <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />
            <span>&nbsp;新增巡检组</span>
          </a-button>
          <a-button size="large" @click="loadGroups">
            <FontAwesomeIcon :icon="['fas', 'rotate']" />
            <span>&nbsp;刷新</span>
          </a-button>
        </div>
        <a-table
          row-key="id"
          :columns="groupColumns"
          :data-source="visibleGroups"
          :loading="groupLoading"
          :pagination="{ ...groupPagination, total: visibleGroups.length }"
          size="small"
          :locale="tableLocale"
          :scroll="{ x: 900 }"
          @change="handleGroupTableChange"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name' && canView">
              <a @click="openGroupEditor(record)">{{ record.name }}</a>
            </template>
            <template v-else-if="column.key === 'category'">
              <a-tag :color="record.category === 'application' ? 'purple' : 'green'">{{ record.category === 'application' ? (record.application_name ? `应用 · ${record.application_name}` : '应用类型') : '通用' }}</a-tag>
            </template>
            <template v-else-if="column.key === 'checks'">
              <a-space wrap>
                <a-tag
                  v-for="check in record.checks"
                  :key="check.id || check.name"
                  :color="check.enabled ? (check.severity === 'warning' ? 'orange' : 'red') : undefined"
                >
                  {{ check.name }} · {{ severityLabel(check.severity) }} · {{ check.enabled ? '启用' : '停用' }}
                </a-tag>
              </a-space>
            </template>
            <template v-else-if="column.key === 'action'">
              <a-space>
                <a-tooltip v-if="canView && canEditGroup(record)" title="编辑" placement="top">
                  <a-button size="small" type="primary" @click="openGroupEditor(record)">
                    <FontAwesomeIcon :icon="['fas', 'pen-to-square']" />
                  </a-button>
                </a-tooltip>
                <ViewRecordButton v-else-if="canView" @click="openGroupEditor(record)" />
                <a-tooltip title="删除" placement="top">
                  <a-button v-permission="'inspection:groups:delete'" class="delBtn" size="small" type="primary" danger @click="confirmDeleteGroup(record)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
        </a-col>
        </a-row>

      </a-tab-pane>

      <a-tab-pane key="executions" tab="执行记录">
        <div class="toolbar">
          <a-select
            v-model:value="executionFilters.task"
            class="filter-select"
            allow-clear
            size="large"
            show-search
            option-filter-prop="label"
            placeholder="全部任务"
            :getPopupContainer="getPopupContainer"
            @change="handleExecutionFilterChange"
          >
            <a-select-option v-for="task in tasks" :key="task.id" :value="task.id" :label="task.name">{{ task.name }}</a-select-option>
          </a-select>
          <a-select
            v-model:value="executionFilters.status"
            class="filter-select"
            allow-clear
            size="large"
            placeholder="全部状态"
            :options="statusFilterOptions"
            :getPopupContainer="getPopupContainer"
            @change="handleExecutionFilterChange"
          />
          <a-select
            v-model:value="executionFilters.trigger_type"
            class="filter-select"
            allow-clear
            size="large"
            placeholder="全部触发方式"
            :options="triggerFilterOptions"
            :getPopupContainer="getPopupContainer"
            @change="handleExecutionFilterChange"
          />
          <a-range-picker
            v-model:value="executionFilters.range"
            :show-time="executionRangeShowTime"
            :presets="executionRangePresets"
            size="large"
            format="YYYY-MM-DD HH:mm:ss"
            :placeholder="['开始时间', '结束时间']"
            :getPopupContainer="getPopupContainer"
            @openChange="handleExecutionRangeOpenChange"
            @change="handleExecutionFilterChange"
          />
          <a-button size="large" @click="loadExecutions">
            <FontAwesomeIcon :icon="['fas', 'rotate']" />
            <span>&nbsp;刷新</span>
          </a-button>
        </div>
        <a-table
          row-key="id"
          :columns="executionColumns"
          :data-source="executions"
          :loading="executionLoading"
          :pagination="executionPagination"
          size="small"
          :locale="tableLocale"
          :scroll="{ x: 1200 }"
          @change="handleExecutionTableChange"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'status'">
              <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'trigger_type'">
              <a-tag :color="record.trigger_type === 'scheduled' ? 'purple' : 'default'">
                {{ record.trigger_type === 'scheduled' ? '定时' : '手动' }}
              </a-tag>
            </template>
            <template v-else-if="column.key === 'summary'">
              {{ record.summary?.success || 0 }} 成功 / {{ record.summary?.failed || 0 }} 失败
              <a-tag v-if="record.summary?.warning" color="orange">{{ record.summary.warning }} 警告</a-tag>
            </template>
            <template v-else-if="column.key === 'create_time'">{{ formatTime(record.create_time) }}</template>
            <template v-else-if="column.key === 'action'">
              <a-space :size="6">
                <a-tooltip v-if="canView" title="详细日志" placement="top">
                  <a-button size="small" aria-label="查看巡检执行详情" @click="openExecution(record)"><FontAwesomeIcon :icon="['fas', 'list-check']" /></a-button>
                </a-tooltip>
                <a-tooltip v-if="['pending', 'running'].includes(record.status)" title="取消" placement="top">
                  <a-button
                    v-permission="'inspection:executions:cancel'"
                    danger
                    ghost
                    size="small"
                    :loading="cancelingExecutionId === record.id"
                    @click="cancelExecution(record)"
                  >取消</a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-tab-pane>
    </a-tabs>

    <a-spin v-if="hasGroupEditorRoute && !groupEditorOpen" tip="加载巡检组配置中…" />
    <section v-if="hasGroupEditorRoute && groupEditorOpen" class="group-editor" aria-labelledby="group-editor-title">
      <header class="page-header">
        <div><h1 id="group-editor-title">{{ groupReadOnly ? '查看巡检组' : groupForm.id ? '编辑巡检组' : '新增巡检组' }}</h1></div>
        <a-space>
          <a-button :disabled="savingGroup" @click="closeGroupEditor()">{{ groupEditorBackLabel }}</a-button>
          <a-button v-if="!groupReadOnly" type="primary" :loading="savingGroup" @click="submitGroup">保存</a-button>
        </a-space>
      </header>
      <a-form class="group-editor-form" layout="vertical" :disabled="groupReadOnly">
        <div class="form-grid">
          <a-form-item label="巡检组名称" required><a-input :readonly="groupReadOnly" v-model:value="groupForm.name" /></a-form-item>
        </div>
        <div class="form-grid">
          <a-form-item label="分类">
            <a-select v-model:value="groupForm.category" :options="groupCategoryOptions" :getPopupContainer="getPopupContainer" />
            <div class="field-hint">仅用于组织和建议过滤，不做强制约束：通用 = 所有主机适用的基线；应用类型 = 某类应用专属。</div>
          </a-form-item>
          <a-form-item v-if="groupForm.category === 'application'" label="适用应用" required>
            <a-select
              v-model:value="groupForm.application"
              :options="groupReadOnly ? [{ value: groupForm.application, label: groupForm.application_name }] : applicationOptions"
              :getPopupContainer="getPopupContainer"
              :virtual="false"
              show-search
              option-filter-prop="label"
              allow-clear
              placeholder="建议选择（可选）"
            />
            <div class="field-hint">关联应用（跨环境），建任务时用于建议过滤。</div>
          </a-form-item>
        </div>
        <a-form-item label="描述"><a-textarea :readonly="groupReadOnly" v-model:value="groupForm.description" :rows="2" /></a-form-item>
        <div class="check-heading">
          <span>检查参数</span>
          <a-button v-if="!groupReadOnly" size="large" @click="addParam"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加参数</a-button>
        </div>
        <div class="field-hint" style="margin-bottom:8px;">参数供检查项以 <code>${'{'}参数名${'}'}</code> 引用；任务绑定时赋值（固定值 / 引用内置变量 / 引用服务宏）。</div>
        <a-form-item v-for="(param, index) in groupForm.params" :key="index">
          <div class="form-grid">
            <a-form-item label="参数名" required class="mount-item">
              <a-input :readonly="groupReadOnly" v-model:value="param.name" placeholder="如 ORACLE_SID" />
            </a-form-item>
            <a-form-item label="说明" class="mount-item"><a-input :readonly="groupReadOnly" v-model:value="param.description" /></a-form-item>
            <a-form-item label="必填" class="mount-item">
              <a-switch v-model:checked="param.required" checked-children="必填" un-checked-children="选填" />
            </a-form-item>
            <a-form-item class="mount-item">
              <a-tooltip v-if="!groupReadOnly" title="删除" placement="top">
                <a-button class="delBtn" size="small" type="primary" danger @click="groupForm.params.splice(index, 1)">
                  <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                </a-button>
              </a-tooltip>
            </a-form-item>
          </div>
        </a-form-item>
        <EnvironmentEditor v-model:entries="groupForm.shared_env" :read-only="groupReadOnly" :allow-credential="canManageGroupCredentials" />
        <a-alert type="info" show-icon class="variable-hint">
          <template #message>
            可用变量（{{ groupTargetsHostGroup ? '主机组巡检' : '逻辑服务巡检' }}）
          </template>
          <template #description>
            <div class="variable-list">
              <div v-for="item in availableVariables" :key="item.name" class="variable-item">
                <code>{{ item.name }}</code><span>{{ item.desc }}</span>
              </div>
            </div>
            <div class="variable-note">
              {{ groupTargetsHostGroup
                ? '主机组巡检不解析应用上下文变量（如 ${APP_HOME}），填写后会保存失败。'
                : '仅逻辑服务范围可用应用上下文变量；主机组范围只能用 ${HOST_IP}、${HOST_NAME}。' }}
              变量对待校验文件路径生效；Schema 内容不做展开。
            </div>
          </template>
        </a-alert>
        <div class="task-editor-bindings group-check-layout">
          <aside class="task-binding-panel" aria-labelledby="group-check-list-title">
            <div class="check-heading group-check-heading">
              <h2 id="group-check-list-title">检查项（{{ visibleGroupChecks.length }}）</h2>
              <a-button v-if="!groupReadOnly" size="large" @click="addCheck"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加检查项</a-button>
            </div>
            <a-input v-model:value="groupCheckSearch" allow-clear class="inspection-list-search" placeholder="按检查项名称搜索" aria-label="按检查项名称搜索" />
            <div v-if="!groupReadOnly && groupForm.checks.length > 1" class="field-hint">
              {{ groupCheckSearch.trim() ? '清空搜索后可调整顺序' : '保存巡检组后，新顺序生效' }}
            </div>
            <a-menu v-if="visibleGroupChecks.length" v-model:selectedKeys="selectedGroupCheckKeys" mode="inline" aria-label="检查项列表" class="task-binding-list">
              <a-menu-item v-for="{ item, index } in visibleGroupChecks" :key="item.localKey">
                <div class="inspection-list-row">
                  <div class="inspection-list-label">
                    <strong :title="`${item.name || '未命名检查项'}(${item.enabled ? '启用' : '停用'})`">{{ index + 1 }}. {{ item.name || '未命名检查项' }}<span class="group-check-status" :class="{ 'group-check-status-enabled': item.enabled }">({{ item.enabled ? '启用' : '停用' }})</span></strong>
                    <span class="task-binding-target">{{ severityLabel(item.severity) }}</span>
                  </div>
                  <RowOrderButtons v-if="!groupReadOnly"
                    :disable-up="groupOrderLocked || index === 0"
                    :disable-down="groupOrderLocked || index === groupForm.checks.length - 1"
                    @move="(offset) => moveInspectionRow(groupForm.checks, index, offset, groupOrderLocked)" />
                </div>
              </a-menu-item>
            </a-menu>
          </aside>
          <section v-if="check" :key="check.localKey" class="check-editor group-check-detail" aria-labelledby="group-check-detail-title">
            <div class="check-editor-head">
              <strong id="group-check-detail-title">检查项 {{ activeGroupCheckIndex + 1 }}</strong>
              <a-tooltip v-if="!groupReadOnly" title="删除" placement="top">
                <a-button class="delBtn" size="small" type="primary" danger @click="confirmRemoveCheck(check, activeGroupCheckIndex)">
                  <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                </a-button>
              </a-tooltip>
            </div>
            <div class="form-grid">
              <a-form-item label="名称" required><a-input :readonly="groupReadOnly" v-model:value="check.name" /></a-form-item>
              <a-form-item label="严重级别" required>
                <a-segmented :disabled="groupReadOnly" v-model:value="check.severity" :options="severityOptions" block />
                <div class="field-hint">无论严重级别，任一检查项不通过或执行出错，主机均判为失败。</div>
              </a-form-item>
              <a-form-item label="检查项状态">
                <EnabledSwitch v-model:checked="check.enabled" :read-only="groupReadOnly" :disabled="savingGroup" :aria-label="`${check.name || '检查项'}启停状态`" />
                <div class="field-hint">保存巡检组后生效；停用的检查项不会执行。启用需要应用密码的检查项时，绑定必须已配置对应凭据。</div>
              </a-form-item>
            </div>
            <EnvironmentEditor
              v-model:entries="check.config.environment"
              :shared-entries="groupForm.shared_env"
              :read-only="groupReadOnly"
            />
            <div class="check-heading">
              <span>采集命令（{{ (check.config?.input_commands || []).length }}）</span>
              <a-button v-if="!groupReadOnly" size="small" @click="(check.config.input_commands ??= []).push({ key: '', exec: '', parse: 'raw' })">
                <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加采集命令
              </a-button>
            </div>
            <div class="field-hint" style="margin-bottom:8px;">
              每条命令的输出成为 input 的一个顶层字段，策略里用 <code>input.{{ '{' }}key{{ '}' }}</code> 引用；命令失败时整个检查项直接报错（附错误原因）。
            </div>
            <div v-for="(input, inputIndex) in (check.config?.input_commands || [])" :key="inputIndex" class="input-grid">
              <a-input :readonly="groupReadOnly" v-model:value="input.key" placeholder="key，如 es_limits" />
              <a-select v-model:value="input.parse" :options="opaParseOptions" :getPopupContainer="getPopupContainer" />
              <a-tooltip v-if="!groupReadOnly" title="删除" placement="top">
                <a-button class="delBtn" size="small" type="primary" danger @click="check.config.input_commands.splice(inputIndex, 1)">
                  <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                </a-button>
              </a-tooltip>
              <a-textarea
                v-model:value="input.exec"
                :readonly="groupReadOnly"
                aria-label="采集命令"
                placeholder="命令，如 cat /proc/1/limits"
                :auto-size="{ minRows: 2, maxRows: 8 }"
                class="input-grid-value"
              />
            </div>
            <div class="check-heading">
              <span>文件采集（{{ (check.config?.input_files || []).length }}）</span>
              <a-button v-if="!groupReadOnly" size="small" @click="(check.config.input_files ??= []).push({ key: '', path: '', parse: 'lines' })">
                <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加文件采集
              </a-button>
            </div>
            <div v-for="(input, inputIndex) in (check.config?.input_files || [])" :key="'f' + inputIndex" class="input-grid">
              <a-input :readonly="groupReadOnly" v-model:value="input.key" placeholder="key，如 sshd_config" />
              <a-select v-model:value="input.parse" :options="opaParseOptions" :getPopupContainer="getPopupContainer" />
              <a-tooltip v-if="!groupReadOnly" title="删除" placement="top">
                <a-button class="delBtn" size="small" type="primary" danger @click="check.config.input_files.splice(inputIndex, 1)">
                  <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                </a-button>
              </a-tooltip>
              <a-input :readonly="groupReadOnly" v-model:value="input.path" placeholder="路径，如 /etc/ssh/sshd_config" class="input-grid-value" />
            </div>
            <a-form-item label="Rego 策略" required>
              <a-textarea :readonly="groupReadOnly" v-model:value="check.config.policy" :rows="10" spellcheck="false" class="opa-policy-editor" />
              <div class="field-hint">
                必须以 <code>package baseline</code> 开头，产出 <code>assertions contains &lt;元素&gt; if {{ '{' }} ... {{ '}' }}</code> 全量断言清单（OPA v1 语法；pass/fail 都展示，空集即通过）。
                元素形如 {'{'}name, pass, expected, actual{'}'}，expected/actual 进报告对应列。
                策略里引用的 <code>input.key</code> 必须与上方采集 key 一致，引用了未采集的字段保存时会直接报错。
              </div>
            </a-form-item>
            <a-form-item label="运行用户">
              <a-input :readonly="groupReadOnly" v-model:value="check.config.run_user" placeholder="root" />
              <div class="field-hint">采集命令以此用户执行（su -l 登录环境）；OPA 求值本身不降权。支持 ${'{'}HOST_IP{'}'} 等变量（在命令/路径中生效）。</div>
            </a-form-item>
          </section>
          <a-empty v-else :description="groupCheckSearch.trim() ? '没有匹配的检查项' : groupForm.checks.length ? '请选择检查项' : '暂无检查项'" />
        </div>
      </a-form>
    </section>

    <a-spin v-if="hasTaskEditorRoute && !hasGroupEditorRoute && !taskEditorOpen" tip="加载巡检任务配置中…" />
    <section v-if="hasTaskEditorRoute && taskEditorOpen" v-show="!hasGroupEditorRoute" class="task-editor" aria-labelledby="task-editor-title">
      <header class="page-header">
        <div>
          <h1 id="task-editor-title">{{ taskReadOnly ? '查看巡检任务' : taskForm.id ? '编辑巡检任务' : '新增巡检任务' }}</h1>
          <p v-if="taskForm.id">{{ taskForm.name }}</p>
        </div>
        <a-space>
          <a-button :disabled="savingTask" @click="changeTab('tasks')">返回任务列表</a-button>
          <a-button v-if="!taskReadOnly" type="primary" :loading="savingTask" @click="submitTask">保存</a-button>
        </a-space>
      </header>
      <a-form layout="vertical" :disabled="taskReadOnly">
        <div class="task-editor-settings">
          <a-form-item label="任务名称" required><a-input :readonly="taskReadOnly" v-model:value="taskForm.name" /></a-form-item>
          <a-form-item label="项目" required>
            <a-select aria-label="任务项目" :value="taskForm.project_id" :options="taskProjectOptions" :getPopupContainer="getPopupContainer" :disabled="!canBrowseServiceTree" @change="(id) => changeTaskScope(id, undefined)" />
          </a-form-item>
          <a-form-item label="环境" required>
            <a-select aria-label="任务环境" :value="taskForm.environment_id" :options="taskEnvironmentOptions" :getPopupContainer="getPopupContainer"
              :disabled="!canBrowseServiceTree || !taskForm.project_id" @change="(id) => changeTaskScope(taskForm.project_id, id)" />
            <div v-if="!taskReadOnly" class="field-hint">变更项目或环境后，超出新范围的巡检对象需要重新选择，巡检组和参数不变。</div>
          </a-form-item>
          <a-form-item label="并发数"><a-input-number v-model:value="taskForm.concurrency" :min="1" :max="100" /></a-form-item>
          <a-form-item label="单目标超时（秒）"><a-input-number v-model:value="taskForm.timeout_seconds" :min="5" :max="3600" /></a-form-item>
          <a-form-item label="状态">
            <EnabledSwitch :read-only="taskReadOnly" v-model:checked="taskForm.enabled" />
            <div class="field-hint">停用后不能定时或手动运行。</div>
          </a-form-item>
        </div>
        <div class="task-editor-bindings">
          <aside class="task-binding-panel" aria-labelledby="task-binding-list-title">
            <div class="check-heading">
              <h2 id="task-binding-list-title">巡检绑定（{{ taskForm.bindings.length }}）</h2>
              <a-button v-if="!taskReadOnly" size="large" @click="addTaskBinding">
                <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;添加绑定
              </a-button>
            </div>
            <a-input v-model:value="taskBindingSearch" :disabled="false" allow-clear class="inspection-list-search"
              placeholder="按巡检组或对象搜索" aria-label="按巡检组或对象搜索" />
            <div v-if="!taskReadOnly && taskForm.bindings.length > 1" class="field-hint">
              {{ taskBindingSearch.trim() ? '清空搜索后可调整顺序' : '保存巡检任务后，新顺序生效' }}
            </div>
            <a-menu v-if="visibleTaskBindings.length" v-model:selectedKeys="selectedTaskBindingKeys" mode="inline" aria-label="巡检绑定" class="task-binding-list">
              <a-menu-item v-for="{ row, index } in visibleTaskBindings" :key="row.rowKey">
                <div class="inspection-list-row">
                  <div class="inspection-list-label">
                    <strong>{{ index + 1 }}. {{ row.groupName || '未选巡检组' }}</strong>
                    <span class="task-binding-target" :title="row.targetName">{{ row.targetName || '未选巡检对象' }}</span>
                  </div>
                  <RowOrderButtons v-if="!taskReadOnly"
                    :disable-up="bindingOrderLocked || index === 0"
                    :disable-down="bindingOrderLocked || index === taskForm.bindings.length - 1"
                    @move="(offset) => moveInspectionRow(taskForm.bindings, index, offset, bindingOrderLocked)" />
                </div>
              </a-menu-item>
            </a-menu>
            <a-empty v-else description="没有匹配的巡检绑定" />
          </aside>
          <section v-if="activeTaskBinding" :key="activeTaskBinding.rowKey" class="task-binding-panel task-binding-detail" aria-labelledby="task-binding-detail-title">
            <div class="check-editor-head">
              <h2 id="task-binding-detail-title">绑定 {{ activeTaskBindingIndex + 1 }}<template v-if="activeTaskBinding.groupName"> · {{ activeTaskBinding.groupName }}</template></h2>
              <a-space class="task-binding-actions">
                <a v-if="canView && activeTaskBinding.group_id" href="#" @click.prevent="openGroupEditor({ id: activeTaskBinding.group_id })">巡检组详情</a>
                <a-tooltip v-if="!taskReadOnly && taskForm.bindings.length !== 1" title="删除" placement="top">
                  <a-button class="delBtn" size="small" type="primary" danger @click="confirmRemoveTaskBinding(activeTaskBinding, activeTaskBindingIndex)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </div>
            <a-form-item label="巡检组" required>
              <a-select
                :value="activeTaskBinding.group_id"
                :options="taskBindingGroupOptions(activeTaskBinding)"
                :getPopupContainer="getPopupContainer"
                :virtual="false"
                show-search
                option-filter-prop="label"
                placeholder="选择巡检组"
                @change="(value) => changeTaskBindingGroup(activeTaskBinding, value)"
              />
            </a-form-item>
            <a-form-item label="巡检对象" required>
              <a-tree-select
                :value="activeTaskBinding.targetKey"
                :disabled="taskReadOnly || !canBrowseServiceTree || !taskForm.environment_id"
                :tree-data="taskBindingTreeData(activeTaskBinding)"
                :getPopupContainer="getPopupContainer"
                tree-node-label-prop="pathTitle"
                show-search
                tree-node-filter-prop="title"
                tree-default-expand-all
                :tree-line="true"
                placeholder="选择任务环境内的巡检对象"
                style="width: 100%"
                @change="(value) => changeTaskBindingTarget(activeTaskBinding, value)"
              />
              <div class="field-hint">{{ isApplicationBinding(activeTaskBinding)
                ? '在任务环境内选择业务或逻辑服务，按匹配应用的部署实例解析。'
                : '可选择整个任务环境，或进一步限定到该环境内的业务或逻辑服务。' }}</div>
            </a-form-item>
            <a-form-item v-if="isApplicationBinding(activeTaskBinding)" label="实例模式" required>
              <a-select v-model:value="activeTaskBinding.instance_mode" :options="instanceModeOptions" :getPopupContainer="getPopupContainer" />
            </a-form-item>
            <a-form-item v-if="activeTaskBinding.paramAssignments.length" label="巡检参数">
              <div v-for="param in activeTaskBinding.paramAssignments" :key="param.name" class="param-assign-row">
                <span class="param-assign-name">{{ param.name }}<template v-if="param.required"> *</template></span>
                <a-select v-if="isApplicationBinding(activeTaskBinding)" v-model:value="param.mode" style="width: 140px" :options="paramAssignModes" :getPopupContainer="getPopupContainer" />
                <a-input v-if="param.mode === 'value'" :readonly="taskReadOnly" v-model:value="param.literal" placeholder="固定值" style="flex:1" />
                <a-input v-else :readonly="taskReadOnly" v-model:value="param.refName" placeholder="变量名，如 ORACLE_SID / RUN_USER" style="flex:1" />
                <span class="field-hint">{{ param.description }}</span>
              </div>
              <div v-if="isApplicationBinding(activeTaskBinding)" class="field-hint">固定值 = 所有目标相同；引用 = 按每个部署实例的内置变量 / 服务宏展开。</div>
            </a-form-item>
            <a-form-item v-if="canAuthorizeCredentials && activeTaskBinding.binding_id" label="应用密码授权">
              <div class="field-hint">逻辑服务按绑定授权。修改已授权绑定的固定参数，保存任务即可，无需再点授权。服务宏或运行用户出现未确认的新值时，需核对范围。</div>
              <a-button :loading="credentialBusy" @click="loadBindingCredentials">查看已保存绑定的授权</a-button>
              <a-button v-if="!credentialReview || credentialReview.grant" :disabled="credentialBusy" @click="saveBindingCredentials(true)">撤销授权</a-button>
              <template v-if="credentialReview">
                <div v-if="credentialReview.grant">
                  {{ credentialGrantStatus }}（{{ credentialReview.grant.authorized_by }}）
                </div>
                <div v-else>{{ credentialReview.slots.length ? '未授权' : '绑定没有声明凭据变量' }}</div>
                <details v-if="credentialReview.slots.length">
                  <summary>查看授权范围和命令版本</summary>
                  <pre>{{ JSON.stringify({ mount: credentialReview.mount, targets: credentialReview.targets || [] }, null, 2) }}</pre>
                </details>
                <div v-for="slot in credentialReview.slots" :key="slot" class="param-assign-row">
                  <span class="param-assign-name">{{ slot }}</span>
                  <a-select v-model:value="credentialReferences[slot]" :aria-label="slot" :getPopupContainer="getPopupContainer"
                    :options="credentialOptions" :disabled="credentialBusy" show-search option-filter-prop="label" style="flex: 1"
                    placeholder="选择应用密码" />
                </div>
                <a-button v-if="credentialReview.slots.length" :disabled="credentialBusy || !credentialReferencesComplete" @click="saveBindingCredentials(false)">{{ credentialReview.mount?.mount_type === 'service' ? '授权此服务绑定' : '授权此版本' }}</a-button>
              </template>
            </a-form-item>
          </section>
        </div>
      </a-form>
    </section>



    <a-modal
      v-model:open="scheduleModalOpen"
      :title="scheduleReadOnly ? '查看定时计划' : scheduleForm.id ? '编辑定时计划' : '新增定时任务'"
      centered
      :confirm-loading="savingSchedule"
      @ok="submitSchedule"
    >
      <template v-if="scheduleReadOnly" #footer><a-button @click="scheduleModalOpen = false">关闭</a-button></template>
      <a-form layout="vertical" :disabled="scheduleReadOnly">
        <a-form-item label="巡检名称" required><a-input :readonly="scheduleReadOnly" v-model:value="scheduleForm.inspection_name" /></a-form-item>
        <a-form-item v-if="scheduleForm.id" label="关联巡检任务"><a-input :readonly="scheduleReadOnly" :value="scheduleForm.name" disabled /></a-form-item>
        <a-form-item v-else label="关联巡检任务" required>
          <a-select
            v-model:value="scheduleForm.task"
            show-search
            option-filter-prop="label"
            placeholder="请选择尚未配置计划的巡检任务"
            :getPopupContainer="getPopupContainer"
          >
            <a-select-option v-for="task in unscheduledTaskOptions" :key="task.id" :value="task.id" :label="task.name">
              {{ task.name }}
            </a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item label="定时计划" required>
          <a-input :readonly="scheduleReadOnly" v-model:value="scheduleForm.cron_expression" placeholder="例如 0 2 * * *" />
          <div class="field-hint">5 段 cron：分 时 日 月 周；保存后由调度器按分钟粒度扫描到期任务。</div>
        </a-form-item>
      </a-form>
    </a-modal>

    <section v-if="hasExecutionDetailRoute && !hasGroupEditorRoute" class="execution-detail-page" aria-labelledby="execution-detail-title">
      <header class="page-header">
        <div>
          <h1 id="execution-detail-title">巡检执行详情</h1>
          <p v-if="selectedExecution">{{ selectedExecution.task_name }} · 执行 #{{ selectedExecution.id }}</p>
        </div>
        <a-button @click="changeTab('executions')">返回执行记录</a-button>
      </header>
      <a-alert v-if="executionDetailError" class="target-results" type="error" :message="executionDetailError" show-icon />
      <a-spin v-else-if="!selectedExecution" class="target-results" tip="加载巡检执行详情中…" />
      <a-descriptions v-if="selectedExecution" class="target-results execution-summary" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="任务">{{ selectedExecution.task_name }}</a-descriptions-item>
        <a-descriptions-item label="状态">{{ statusLabel(selectedExecution.status) }}</a-descriptions-item>
        <a-descriptions-item v-if="!executionMounts.some((binding) => binding.target_name)" :label="executionTargetLabel">{{ selectedExecution.service_snapshot?.name }}</a-descriptions-item>
        <a-descriptions-item label="触发方式">{{ selectedExecution.trigger_type === 'scheduled' ? '定时' : '手动' }}</a-descriptions-item>
        <a-descriptions-item label="开始时间">{{ formatTime(selectedExecution.start_time) }}</a-descriptions-item>
        <a-descriptions-item label="结束时间">{{ formatTime(selectedExecution.end_time) }}</a-descriptions-item>
        <a-descriptions-item v-if="selectedExecution.service_snapshot?.skipped_no_agent" label="已跳过" :span="2">
          {{ selectedExecution.service_snapshot.skipped_no_agent }} 台主机未安装 Agent，未纳入本次巡检
        </a-descriptions-item>
      </a-descriptions>
      <a-descriptions v-if="executionMounts.length" title="巡检绑定" bordered size="small" :column="1" class="target-results execution-summary">
        <a-descriptions-item v-for="(binding, index) in executionMounts" :key="binding.binding_id || index" :label="binding.group_name">
          <a-space wrap>
            <span>{{ binding.target_name || mountText(binding) || '—' }}</span>
            <a-tag v-if="binding.binding_id">绑定 #{{ binding.binding_id }}</a-tag>
            <a-tag v-if="binding.skipped" color="orange">已跳过：{{ binding.skipped }}</a-tag>
          </a-space>
        </a-descriptions-item>
      </a-descriptions>
      <div v-if="selectedExecution" class="execution-results-layout target-results">
        <aside class="execution-results-panel" aria-labelledby="execution-host-list-title">
          <h2 id="execution-host-list-title">主机列表（{{ visibleExecutionTargets.length }}）</h2>
          <div class="execution-host-filters">
            <a-input v-model:value="executionHostSearch" allow-clear placeholder="搜索主机名或 IP" aria-label="搜索主机名或 IP" />
            <a-select
              v-model:value="executionHostStatus"
              aria-label="按主机状态筛选"
              :options="executionHostStatusOptions"
              :getPopupContainer="getPopupContainer"
            />
          </div>
          <a-menu
            v-if="activeExecutionTarget"
            :selectedKeys="[activeExecutionTarget.id]"
            mode="inline"
            aria-label="主机列表"
            class="execution-host-list"
            @select="({ key }) => selectedExecutionTargetId = key"
          >
            <a-menu-item v-for="target in visibleExecutionTargets" :key="target.id">
              <a-space>
                <a-badge :status="executionHostBadgeStatus(target.status)" :title="statusLabel(target.status)" />
                <span class="execution-host-name">{{ executionHostLabel(target) }}</span>
              </a-space>
            </a-menu-item>
          </a-menu>
          <a-empty v-else description="没有符合条件的主机" />
        </aside>
        <section class="execution-results-panel" aria-labelledby="execution-check-list-title">
          <h2 id="execution-check-list-title">检查项<template v-if="activeExecutionTarget"> · {{ activeExecutionTarget.target_name }}</template></h2>
          <div v-if="activeExecutionTarget" class="toolbar">
            <a-select
              v-model:value="executionGroupFilter"
              class="execution-group-filter"
              aria-label="按巡检组筛选"
              :options="executionGroupFilterOptions"
              :getPopupContainer="getPopupContainer"
            />
            <a-select
              v-model:value="activeResultStatus"
              class="filter-select"
              aria-label="按检查项结果筛选"
              :options="activeResultStatusOptions"
              :getPopupContainer="getPopupContainer"
            />
          </div>
          <a-empty v-else description="没有可查看的主机" />
          <a-alert v-if="activeTargetError" type="error" :message="activeTargetError" show-icon />
          <a-table
            v-if="activeExecutionTarget"
            :key="activeExecutionTarget.id"
            row-key="displayKey"
            size="small"
            :pagination="false"
            :columns="resultColumns"
            :scroll="{ x: 1120 }"
            :data-source="visibleExecutionChecks"
            :locale="{ ...tableLocale, emptyText: activeResultStatus === 'all' && !executionGroupFilter ? '没有检查项' : '没有符合筛选条件的检查项' }"
            :expand-row-by-click="true"
            v-model:expandedRowKeys="expandedResultKeys"
            :row-expandable="(record) => resultRowExpandable(record)"
          >
            <template #expandedRowRender="{ record }">
              <a-row v-if="record.expected_value != null || record.actual_value != null" :gutter="12" class="result-value-row">
                <a-col v-if="record.expected_value != null" :span="12">
                  <div class="result-value-card">
                    <div class="result-value-title">期望值</div>
                    <pre>{{ formatValue(record.expected_value) }}</pre>
                  </div>
                </a-col>
                <a-col v-if="record.actual_value != null" :span="12">
                  <div class="result-value-card">
                    <div class="result-value-title">实际值</div>
                    <pre>{{ formatValue(record.actual_value) }}</pre>
                  </div>
                </a-col>
              </a-row>
              <a-table
                v-if="(record.goss_details || []).length"
                row-key="detail_key"
                size="small"
                :pagination="false"
                :data-source="record.goss_details"
                :columns="[
                  { title: '检查项', key: 'detail_title' },
                  { title: '类型', key: 'detail_type', width: 80 },
                  { title: '检查点', key: 'detail_property', width: 110 },
                  { title: '结果', key: 'detail_status', width: 80 },
                  { title: '期望', key: 'detail_expected', width: 220 },
                  { title: '实际', key: 'detail_actual', width: 220 },
                ]"
              >
                <template #bodyCell="{ column, record: detail }">
                  <template v-if="column.key === 'detail_title'">
                    <span>{{ detail.title || detail.resource }}</span>
                  </template>
                  <template v-else-if="column.key === 'detail_type'">
                    {{ gossResourceTypeLabel(detail.resource) }}
                  </template>
                  <template v-else-if="column.key === 'detail_property'">
                    {{ gossPropertyLabel(detail.property) }}
                  </template>
                  <template v-else-if="column.key === 'detail_status'">
                    <a-tooltip :title="detail.message">
                      <a-tag :color="detail.successful ? 'green' : 'red'">{{ detail.successful ? 'pass' : 'failed' }}</a-tag>
                    </a-tooltip>
                  </template>
                  <template v-else-if="column.key === 'detail_expected'">
                    {{ formatGossExpectation(detail) }}
                  </template>
                  <template v-else-if="column.key === 'detail_actual'">
                    {{ formatGossActual(detail.actual, detail.property) }}
                  </template>
                </template>
              </a-table>
            </template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'name'">
                <span>{{ record.name }}</span>
                <a-tag v-if="(record.goss_details || []).length" color="blue" class="goss-detail-badge" @click.stop="toggleExpand(record)">
                  明细 {{ record.goss_details.length }} 条
                </a-tag>
                <a-tag v-else-if="resultRowExpandable(record)" class="goss-detail-badge" @click.stop="toggleExpand(record)">详情</a-tag>
              </template>
              <template v-else-if="column.key === 'group_name'">
                <router-link v-if="canView && record.group_id > 0 && executionResultGroupName(record)"
                  @click.stop
                  :to="{ path: inspectionPath, query: { ...groupEditorContext(), group: String(record.group_id), check: record.name || undefined } }">
                  {{ executionResultGroupName(record) }}
                </router-link>
                <span v-else>{{ executionResultGroupName(record) }}</span>
                <a-tag v-if="record.binding_id" :title="executionMountById.get(record.binding_id)?.target_name">绑定 #{{ record.binding_id }}</a-tag>
              </template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="record.status === 'pass' ? 'green' : record.status === 'skipped' ? 'default' : 'red'">{{ record.status }}</a-tag>
              </template>
              <template v-else-if="column.key === 'severity'">
                <a-tag :color="record.severity === 'warning' ? 'orange' : 'red'">{{ severityLabel(record.severity) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'actual_value' || column.key === 'expected_value'">
                <div class="result-cell-value">{{ resultColumnValue(record, column.key) }}</div>
              </template>
            </template>
          </a-table>
        </section>
      </div>
    </section>
  </div>
</template>

<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import EnvironmentEditor from './EnvironmentEditor.vue'
import RowOrderButtons from './RowOrderButtons.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { message, Modal } from 'ant-design-vue'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import {
  getApplicationList,
  getApplicationServiceList,
  getBusinessEnvironmentList,
  getBusinessSystemList,
  getProjectList,
} from '@/api/assets/application'
import {
  authorizeInspectionBindingCredentials,
  batchDeleteInspectionGroups,
  batchDeleteInspectionTasks,
  getInspectionExecution,
  getInspectionExecutions,
  getInspectionGroup,
  getInspectionGroups,
  getInspectionBindingCredentials,
  getInspectionTask,
  getInspectionTasks,
  runInspectionTask,
  cancelInspectionExecution,
  saveInspectionGroup,
  saveInspectionTask,
} from '@/api/inspection'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { checkPermission } from '@/directives/permission/permission'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { formatTimeWithTimezone } from '@/util/timezone'
import { buildUserTimezoneRangePresets, buildUserTimezoneShowTime, toUtcQueryISOStringByUserTimezone } from '@/util/timezoneRange'
import store from '@/store'

const inspectionPath = '/sys/inspection'
const inspectionTabs = new Set(['tasks', 'schedules', 'groups', 'executions'])
const route = useRoute()
const router = useRouter()
// Keep navigation in the URL so a cached view and a fresh load resolve the same screen.
const activeTab = computed(() => inspectionTabs.has(route.query.tab) ? route.query.tab : 'tasks')
const taskEditorRoute = computed(() => route.path === inspectionPath && activeTab.value === 'tasks' ? route.query.task : undefined)
const hasTaskEditorRoute = computed(() => taskEditorRoute.value !== undefined)
const executionDetailRoute = computed(() => route.path === inspectionPath && activeTab.value === 'executions' ? route.query.execution : undefined)
const hasExecutionDetailRoute = computed(() => executionDetailRoute.value !== undefined)
// Keep the source route active so opening a group does not reset task drafts or execution filters.
const groupEditorRoute = computed(() => route.path === inspectionPath
  && (['groups', 'tasks'].includes(activeTab.value) || hasExecutionDetailRoute.value) ? route.query.group : undefined)
const hasGroupEditorRoute = computed(() => groupEditorRoute.value !== undefined)
const executionGroupCheckRoute = computed(() => hasExecutionDetailRoute.value && hasGroupEditorRoute.value ? route.query.check : undefined)
const groupEditorBackLabel = computed(() => {
  if (hasExecutionDetailRoute.value) return '返回执行详情'
  if (hasTaskEditorRoute.value) return '返回任务配置'
  return activeTab.value === 'tasks' ? '返回任务列表' : '返回巡检组列表'
})
const groups = ref([])
const tasks = ref([])
// 列表已分页，下拉候选必须另外取全量，否则只能选到第一页的巡检组/任务。
const groupOptions = ref([])
const applicationOptions = ref([])
async function ensureApplicationOptions() {
  if (applicationOptions.value.length) return
  try {
    const records = await fetchAll(getApplicationList)
    applicationOptions.value = records.map((item) => ({ label: item.name, value: item.id }))
  } catch (error) {
    message.error(error?.message || '加载适用应用失败')
  }
}
const businessSystems = ref([])
const businessEnvironments = ref([])
const projects = ref([])
const services = ref([])
const executions = ref([])
const groupLoading = ref(false)
const taskLoading = ref(false)
const executionLoading = ref(false)
const serviceTreeLoaded = ref(false)
let serviceTreeRequest
const canBrowseServiceTree = computed(() => checkPermission('assets:applications:view') && checkPermission('assets:service-tree:view'))
const groupEditorOpen = ref(false)
const taskEditorOpen = ref(false)
const selectedTaskBindingKeys = ref([])
const taskBindingSearch = ref('')
const scheduleModalOpen = ref(false)
const executionDetailError = ref('')
const savingGroup = ref(false)
const savingTask = ref(false)
const savingSchedule = ref(false)
const selectedExecution = ref(null)
const runningTaskIds = reactive(new Set())
const togglingTaskId = ref(null)
const canView = computed(() => checkPermission('inspection:view'))
const canUpdateTask = computed(() => checkPermission('inspection:tasks:update'))
const canAuthorizeCredentials = computed(() => canView.value && canUpdateTask.value && checkPermission('inspection:credentials:authorize'))
const meetsTaskCredentialPermission = (record) => !record.requires_credential_permission || canManageGroupCredentials.value
const mayEditTask = (record) => canUpdateTask.value && meetsTaskCredentialPermission(record)
const taskReadOnly = computed(() => !!taskForm.id && !mayEditTask(taskForm))
const groupReadOnly = computed(() => !!groupForm.id && !canEditGroup(groupForm))
const scheduleReadOnly = computed(() => !!scheduleForm.id && !mayEditTask(scheduleForm))
// 任务行只有巡检组摘要；从标签进入也必须读取组详情，再按组权限选择模式。
const canUpdateGroup = computed(() => checkPermission('inspection:groups:update'))
const canManageGroupCredentials = computed(() => checkPermission('inspection:credentials:authorize'))
const canEditGroup = (group) => canUpdateGroup.value
  && (canManageGroupCredentials.value || !group.shared_env?.some((entry) => entry.credential === true))
const cancelingExecutionId = ref(null)
let executionPollTimer = null
let localKey = 0

const groupPagination = reactive(createPagination())
const taskPagination = reactive(createPagination())
const executionPagination = reactive(createPagination())
const executionFilters = reactive({ task: undefined, status: undefined, trigger_type: undefined, range: undefined })
const userTimezone = computed(() => store.state.user?.timezone || 'Asia/Shanghai')
const executionRangePresets = ref([])
const executionRangeShowTime = buildUserTimezoneShowTime(userTimezone.value)

const emptyGroupForm = () => ({
  id: null, name: '', description: '', enabled: true, category: 'general', application: undefined, params: [], shared_env: [], checks: [],
})
const emptyTaskForm = () => ({
  requires_credential_permission: false,
  bindings: [],
  id: null,
  name: '',
  project_id: undefined,
  environment_id: undefined,
  project_name: '',
  environment_name: '',
  concurrency: 20,
  timeout_seconds: 60,
  enabled: true,
})
const emptyScheduleForm = () => ({ id: null, task: undefined, name: '', inspection_name: '', cron_expression: '', requires_credential_permission: false })
const groupForm = reactive(emptyGroupForm())
const selectedGroupCheckKeys = ref([])
const groupCheckSearch = ref('')
const groupOrderLocked = computed(() => groupReadOnly.value || savingGroup.value || Boolean(groupCheckSearch.value.trim()))
const bindingOrderLocked = computed(() => taskReadOnly.value || savingTask.value || Boolean(taskBindingSearch.value.trim()))
const visibleGroupChecks = computed(() => {
  const query = groupCheckSearch.value.trim().toLowerCase()
  return groupForm.checks.map((item, index) => ({ item, index }))
    .filter(({ item }) => !query || item.name.toLowerCase().includes(query))
})
const activeGroupCheckIndex = computed(() => groupForm.checks.findIndex((item) => item.localKey === selectedGroupCheckKeys.value[0]))
const check = computed(() => groupForm.checks[activeGroupCheckIndex.value])
// Only a search change moves the selection; renaming the item being edited must not unmount its form.
watch(groupCheckSearch, () => {
  if (!visibleGroupChecks.value.some(({ item }) => item.localKey === selectedGroupCheckKeys.value[0])) {
    const first = visibleGroupChecks.value[0]?.item
    selectedGroupCheckKeys.value = first ? [first.localKey] : []
  }
}, { flush: 'sync' })
const taskForm = reactive(emptyTaskForm())
const activeTaskBindingIndex = computed(() => taskForm.bindings.findIndex((row) => row.rowKey === selectedTaskBindingKeys.value[0]))
const activeTaskBinding = computed(() => taskForm.bindings[activeTaskBindingIndex.value])
const credentialBindingKey = computed(() => `${taskForm.id}/${activeTaskBinding.value?.binding_id}`)
const credentialReview = ref(null)
const credentialReferences = ref({})
const credentialBusy = ref(false)
const credentialOptions = computed(() => (credentialReview.value?.options || []).map(({ id, name }) => ({ value: id, label: name || `#${id}` })))
const credentialReferencesComplete = computed(() => credentialReview.value?.slots.every((slot) =>
  credentialOptions.value.some(({ value }) => value === credentialReferences.value[slot])))
const credentialGrantStatus = computed(() => {
  const { grant, slots, version, uncovered_inputs } = credentialReview.value
  if (!slots.every((slot) => credentialOptions.value.some(({ value }) => value === grant.references[slot]))) return '凭据引用待配置'
  if (grant.service_id) return uncovered_inputs ? '已授权，部分外部参数待确认' : '已授权'
  return grant.version === version ? '已授权' : '版本授权待更新'
})
watch(credentialBindingKey, () => { credentialReview.value = null; credentialReferences.value = {} })

function applyCredentialReview(review) {
  credentialReview.value = review
  credentialReferences.value = Object.fromEntries(review.slots.map((slot) => [slot, review.grant?.references[slot]]))
}
async function loadBindingCredentials() {
  const bindingId = activeTaskBinding.value?.binding_id
  if (!canAuthorizeCredentials.value || !bindingId || credentialBusy.value) return
  const key = credentialBindingKey.value
  credentialBusy.value = true
  try {
    const review = responseData(await getInspectionBindingCredentials(taskForm.id, bindingId))
    if (key === credentialBindingKey.value) applyCredentialReview(review)
  } catch (error) {
    message.error(error?.message || '加载应用密码授权失败')
  } finally { credentialBusy.value = false }
}
async function saveBindingCredentials(revoke) {
  const bindingId = activeTaskBinding.value?.binding_id
  const review = credentialReview.value
  if (!canAuthorizeCredentials.value || !bindingId || credentialBusy.value || (!revoke && (!review || !credentialReferencesComplete.value))) return
  const key = credentialBindingKey.value
  credentialBusy.value = true
  try {
    const payload = revoke ? { references: {} } : {
      version: review.version,
      references: Object.fromEntries(review.slots.map((slot) => [slot, credentialReferences.value[slot]])),
    }
    const saved = responseData(await authorizeInspectionBindingCredentials(taskForm.id, bindingId, payload))
    if (key === credentialBindingKey.value) {
      if (revoke && review) applyCredentialReview({ ...review, grant: null })
      else if (!revoke) applyCredentialReview(saved)
    }
    message.success(revoke ? '已撤销应用密码授权' : '已保存应用密码授权')
  } catch (error) {
    message.error(error?.message || '保存应用密码授权失败')
  } finally { credentialBusy.value = false }
}
const visibleTaskBindings = computed(() => {
  const query = taskBindingSearch.value.trim().toLowerCase()
  return taskForm.bindings.map((row, index) => ({ row, index }))
    .filter(({ row }) => !query || [row.groupName, row.targetName].some((name) => name?.toLowerCase().includes(query)))
})
watch(taskBindingSearch, () => {
  if (!visibleTaskBindings.value.some(({ row }) => row.rowKey === selectedTaskBindingKeys.value[0])) {
    const first = visibleTaskBindings.value[0]?.row
    selectedTaskBindingKeys.value = first ? [first.rowKey] : []
  }
})
const scheduleForm = reactive(emptyScheduleForm())

const taskColumns = [
  { title: '任务名称', dataIndex: 'name', key: 'name', width: 180 },
  { title: '项目名', key: 'project_name', width: 130, customRender: ({ record }) => record.project_name || '—' },
  { title: '环境名', key: 'environment_name', width: 110, customRender: ({ record }) => record.environment_name || '—' },
  { title: '巡检绑定', key: 'bindings', width: 320 },
  { title: '并发 / 超时', key: 'limits', customRender: ({ record }) => `${record.concurrency} / ${record.timeout_seconds}s`, width: 130 },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '操作', key: 'action', fixed: 'right', width: 170 },
]
const scheduleColumns = [
  { title: '巡检名称', dataIndex: 'inspection_name', key: 'inspection_name', width: 180 },
  { title: '关联巡检任务', dataIndex: 'name', key: 'name', width: 200 },
  { title: '巡检组', dataIndex: 'group_name', key: 'group_name', width: 180 },
  { title: '目标', key: 'target', width: 260 },
  { title: '定时计划', key: 'schedule', width: 250 },
  { title: '任务状态', key: 'enabled', width: 110 },
  { title: '操作', key: 'action', fixed: 'right', width: 120 },
]
// 组导航：通用 + 各应用（应用类型组按适用应用归组）。
const groupNavSelected = ref(['all-groups'])
const groupNavSearch = ref('')
const groupListSearch = ref('')
const groupNavNode = computed(() => groupNavSelected.value?.[0] || 'all-groups')
const groupNavTreeData = computed(() => {
  const apps = new Map()
  let unassignedCount = 0
  let generalCount = 0
  for (const group of groups.value) {
    if (group.category !== 'application') generalCount++
    else if (!group.application) unassignedCount++
    else {
      const app = apps.get(group.application) || { name: group.application_name, count: 0 }
      app.count++
      apps.set(group.application, app)
    }
  }
  const applicationNodes = [...apps].map(([id, app]) => ({ key: `app-${id}`, label: app.name, title: `${app.name}（${app.count}）` }))
  if (unassignedCount) applicationNodes.push({ key: 'app-unassigned', label: '未指定应用', title: `未指定应用（${unassignedCount}）` })
  return [
    { key: 'all-groups', title: '全部组' },
    { key: 'general', label: '通用', title: `通用（${generalCount}）` },
    ...applicationNodes,
  ]
})
const visibleGroupNavNodes = computed(() => {
  const query = groupNavSearch.value.trim().toLowerCase()
  return groupNavTreeData.value.filter(({ key, label }) => key === 'all-groups' || !query || label?.toLowerCase().includes(query))
})
watch(visibleGroupNavNodes, (nodes) => {
  if (!nodes.some(({ key }) => key === groupNavNode.value)) groupNavSelected.value = ['all-groups']
})
watch([groupNavNode, groupListSearch], () => { groupPagination.current = 1 })
function groupNavIconType(key) {
  if (key === 'all-groups') return 'all'
  if (key === 'general') return 'system'
  if (key === 'app-unassigned') return 'deployment'
  return 'service'
}
function groupNavIcon(key) {
  const type = groupNavIconType(key)
  if (type === 'all') return ['fas', 'layer-group']
  if (type === 'system') return ['fas', 'folder-tree']
  if (type === 'service') return ['fas', 'cubes']
  return ['fas', 'desktop']
}
function handleGroupNodeSelect(keys, info) {
  if (!keys.length) {
    groupNavSelected.value = [info?.node?.key ?? 'all-groups']
    return
  }
  groupNavSelected.value = keys
}
const visibleGroups = computed(() => {
  const node = groupNavNode.value
  const query = groupListSearch.value.trim().toLowerCase()
  return groups.value.filter((group) => {
    if (query && !group.name.toLowerCase().includes(query)) return false
    if (node === 'all-groups') return true
    if (node === 'general') return (group.category || 'general') === 'general'
    if (node === 'app-unassigned') return group.category === 'application' && !group.application
    return group.category === 'application' && `app-${group.application}` === node
  })
})
const groupColumns = [
  { title: '巡检组', dataIndex: 'name', key: 'name', width: 180 },
  { title: '分类', key: 'category', width: 120 },
  { title: '检查项', key: 'checks', width: 420 },
  { title: '操作', key: 'action', fixed: 'right', width: 120 },
]
const executionColumns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
  { title: '任务', dataIndex: 'task_name', key: 'task_name', width: 180 },
  { title: '目标', dataIndex: 'target_name', key: 'target_name', width: 180 },
  { title: '状态', key: 'status', width: 100 },
  { title: '触发', key: 'trigger_type', width: 90 },
  { title: '结果', key: 'summary', width: 200 },
  { title: '发起人', dataIndex: 'requested_username', key: 'requested_username', width: 120 },
  { title: '创建时间', key: 'create_time', width: 180 },
  { title: '操作', key: 'action', fixed: 'right', width: 90 },
]
const resultColumns = [
  { title: '检查项', dataIndex: 'name', key: 'name', width: 220 },
  { title: '巡检组', dataIndex: 'group_name', key: 'group_name', width: 130 },
  { title: '状态', key: 'status', width: 90 },
  { title: '级别', key: 'severity', width: 80 },
  { title: '实际值', key: 'actual_value', width: 210 },
  { title: '预期值', key: 'expected_value', width: 210 },
  { title: '消息', dataIndex: 'message', key: 'message' },
]

const runningCount = computed(() => executions.value.filter((item) => ['pending', 'running'].includes(item.status)).length)
const scheduledTasks = computed(() => tasks.value.filter((task) => task.cron_expression))
const unscheduledTaskOptions = computed(() => tasks.value.filter((task) => !task.cron_expression && mayEditTask(task)))
// 巡检唯一执行器：OPA（Rego 策略执行器，采集 + 策略求值），固定在 Agent 端执行。
const severityOptions = [
  { label: '严重', value: 'critical' },
  { label: '警告', value: 'warning' },
]
const opaParseOptions = [
  { label: 'raw 原文', value: 'raw' },
  { label: 'lines 按行', value: 'lines' },
  { label: 'json 对象', value: 'json' },
]
// 变量表与后端的变量解析一一对应，修改后端解析时需同步。
const DEPLOYMENT_VARIABLES = [
  { name: '${APP_HOME}', desc: '部署模板的 App Home 目录' },
  { name: '${RUN_USER}', desc: '部署模板的运行用户' },
  { name: '${INSTANCE_NAME}', desc: '部署实例名称' },
  { name: '${APPLICATION_VERSION}', desc: '应用版本号' },
  { name: '${SERVICE_NAME}', desc: '模板服务名' },
  { name: '${HOST_IP}', desc: '实例所在主机 IP' },
]
const HOST_VARIABLES = [
  { name: '${HOST_IP}', desc: '主机 IP' },
  { name: '${HOST_NAME}', desc: '主机名称' },
]
const statusFilterOptions = [
  { label: '等待中', value: 'pending' },
  { label: '执行中', value: 'running' },
  { label: '成功', value: 'success' },
  { label: '失败', value: 'failed' },
  { label: '已取消', value: 'canceled' },
]
const triggerFilterOptions = [
  { label: '手动', value: 'manual' },
  { label: '定时', value: 'scheduled' },
]
const executionTargetLabel = computed(
  () => selectedExecution.value?.service_snapshot?.target_type === 'host_group' ? '主机组' : '逻辑服务',
)
const executionMounts = computed(() => selectedExecution.value?.service_snapshot?.mounts || [])
const executionMountById = computed(() => new Map(executionMounts.value.map((binding) => [binding.binding_id, binding])))
// undefined 表示尚未选巡检组，此时两类目标输入都不展示。
const groupTargetsHostGroup = computed(() => (groupForm.category || 'general') !== 'application')
const availableVariables = computed(() => (groupTargetsHostGroup.value ? HOST_VARIABLES : DEPLOYMENT_VARIABLES))
const responseData = (response) => response?.data?.data || {}
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const formatTime = (value) => value ? formatTimeWithTimezone(value, store.state.user?.timezone || 'Asia/Shanghai') : '-'
const groupCategoryOptions = [
  { label: '通用', value: 'general' },
  { label: '应用类型', value: 'application' },
]
const paramAssignModes = [
  { label: '引用', value: 'ref' },
  { label: '固定值', value: 'value' },
]
const instanceModeOptions = [
  { label: '全部实例', value: 'all' },
  { label: '任选一个实例（在线优先）', value: 'once' },
]
const isApplicationBinding = (binding) => binding.groupCategory === 'application'
function taskParamAssignments(group) {
  let saved = group?.param_values
  if (typeof saved === 'string') {
    try { saved = JSON.parse(saved) } catch { saved = {} }
  }
  return (group?.params || []).map((param) => {
    const assignment = saved?.[param.name]
    return {
      ...param,
      mode: assignment?.ref ? 'ref' : 'value',
      refName: assignment?.ref || param.name,
      literal: assignment?.value ?? param.default ?? '',
    }
  })
}
// 把编辑行转成后端 param_values 形态；返回 null 表示校验失败。
function buildParamValuesPayload(binding) {
  const entries = []
  for (const param of binding.paramAssignments) {
    if (param.mode === 'ref') {
      if (!param.refName?.trim()) return null
      entries.push([param.name, { ref: param.refName.trim() }])
    } else if (param.literal !== '' && param.literal != null) {
      entries.push([param.name, { value: String(param.literal) }])
    } else if (param.required) {
      return null
    }
  }
  return Object.fromEntries(entries)
}
// 列表导航止于环境；任务表单仍从完整资产树选择精确绑定。
const taskNavSelected = ref(['all'])
const taskNavExpanded = ref([])
let taskNavInitialized = false
const taskNavNode = computed(() => taskNavSelected.value?.[0] || 'all')
function taskTargetTree(appGroup, applicationId) {
  const { project_id: projectId, environment_id: environmentId } = taskForm
  if (!projectId || !environmentId) return []
  const serviceApps = new Map(services.value.map((service) => [`svc-${service.id}`, service.application]))
  const withPath = (nodes, parentPath) => nodes.filter((node) => !appGroup || String(serviceApps.get(node.key)) === String(applicationId)).map((node) => {
    const path = parentPath ? `${parentPath}->${node.title}` : node.title
    return { ...node, value: node.key, pathTitle: path }
  })
  const project = taskAssetTree.value.find((item) => item.key === `proj-${projectId}`)
  const nodes = (project?.children ?? []).flatMap((business) => {
    const environment = business.children.find((item) => item.key === `env-${business.key.slice(4)}-${environmentId}`)
    if (!environment) return []
    const pathTitle = `${project.title}->${business.title}->${environment.title}`
    const children = withPath(environment.children, pathTitle)
    return appGroup && !children.length ? [] : [{ key: environment.key, value: environment.key, title: business.title, pathTitle, children }]
  })
  const value = `project-environment-${projectId}-${environmentId}`
  const pathTitle = `${taskProjectOptions.value.find((item) => item.value === projectId)?.label} → ${taskEnvironmentOptions.value.find((item) => item.value === environmentId)?.label}`
  return appGroup ? nodes : [{ key: value, value, title: '整个任务环境', pathTitle }, ...nodes]
}
// 图标与配色对齐 ServiceTree.vue（项目/业务/环境/服务 同映射同色），保证两棵树观感一致。
// 导航节点用于预填任务范围；对象节点用于生成绑定范围。
function contextFromKey(key) {
  key = String(key)
  if (key.startsWith('project-environment-')) {
    const [, , projectID, environmentID] = key.split('-')
    return { project_id: Number(projectID), environment_id: Number(environmentID) }
  }
  if (key.startsWith('svc-')) {
    const service = services.value.find((item) => `svc-${item.id}` === key)
    if (!service) return {}
    const system = businessSystems.value.find((item) => String(item.id) === String(service.business_system))
    return { project_id: system?.project, business_system_id: service.business_system ? Number(service.business_system) : undefined, environment_id: service.environment ? Number(service.environment) : undefined, service_id: service.id }
  }
  if (key.startsWith('biz-')) {
    const system = businessSystems.value.find((item) => `biz-${item.id}` === key)
    return system ? { project_id: system.project, business_system_id: system.id } : {}
  }
  if (key.startsWith('env-')) {
    const [, businessId, environmentId] = key.split('-')
    const system = businessSystems.value.find((item) => String(item.id) === businessId)
    return { project_id: system?.project, business_system_id: Number(businessId), environment_id: Number(environmentId) }
  }
  if (key.startsWith('proj-')) {
    return { project_id: Number(key.slice(5)) }
  }
  return {}
}
const taskNavIconType = (key) => {
  if (key === 'all') return 'all'
  if (String(key).startsWith('proj-')) return 'project'
  if (String(key).startsWith('biz-')) return 'system'
  if (String(key).startsWith('env-')) return 'environment'
  if (String(key).startsWith('svc-')) return 'service'
  return 'all'
}
const taskNavIcon = (key) => {
  const type = taskNavIconType(key)
  if (type === 'project') return ['fas', 'folder-tree']
  if (type === 'system') return ['fas', 'sitemap']
  if (type === 'environment') return ['fas', 'server']
  if (type === 'service') return ['fas', 'cubes']
  if (type === 'deployment') return ['fas', 'box-archive']
  return ['fas', 'layer-group']
}
const taskAssetTree = computed(() => {
  const environmentsById = new Map(businessEnvironments.value.map((item) => [String(item.id), item]))
  const sortByName = (list) => [...list].sort((left, right) => String(left.name).localeCompare(String(right.name), 'zh-CN'))
  const environmentNodes = (businessId) => {
    const servicesByEnvironment = new Map()
    for (const service of services.value.filter((item) => String(item.business_system) === String(businessId))) {
      const key = String(service.environment ?? 'unassigned')
      if (!servicesByEnvironment.has(key)) servicesByEnvironment.set(key, [])
      servicesByEnvironment.get(key).push(service)
    }
    return [...servicesByEnvironment.entries()]
      .sort(([leftKey], [rightKey]) => (environmentsById.get(leftKey)?.order || 0) - (environmentsById.get(rightKey)?.order || 0))
      .map(([key, environmentServices]) => ({
        key: `env-${businessId}-${key}`,
        title: environmentsById.get(key)?.name || '未指定环境',
        children: sortByName(environmentServices).map((service) => ({
          key: `svc-${service.id}`,
          title: service.name,
          isLeaf: true,
        })),
      }))
  }
  const businessNode = (system) => ({
    key: `biz-${system.id}`,
    title: system.name,
    children: environmentNodes(system.id),
  })
  return sortByName(projects.value).map((project) => ({
    key: `proj-${project.id}`,
    title: project.name,
    children: sortByName(businessSystems.value.filter((system) => String(system.project) === String(project.id))).map(businessNode),
  }))
})
const taskNavTreeData = computed(() => {
  const children = taskAssetTree.value.map((project) => ({
    key: project.key,
    title: project.title,
    children: projectEnvironments(Number(project.key.slice(5))).map(({ id, name }) => ({
      key: `project-environment-${project.key.slice(5)}-${id}`, title: name, isLeaf: true,
    })),
  }))
  return [
    { key: 'all', title: '全部任务', isLeaf: !canBrowseServiceTree.value || (serviceTreeLoaded.value && !children.length), children },
  ]
})
function projectEnvironments(projectID) {
  const systems = new Set(businessSystems.value.filter((item) => Number(item.project) === projectID).map((item) => Number(item.id)))
  const ids = new Set(services.value.filter((item) => systems.has(Number(item.business_system))).map((item) => Number(item.environment)))
  for (const task of tasks.value) if (task.project_id === projectID) ids.add(task.environment_id)
  return businessEnvironments.value.filter((item) => ids.has(item.id)).sort((a, b) => (a.order || 0) - (b.order || 0))
}
function withSavedScopeOption(items, id, label) {
  const options = items.map(({ id, name }) => ({ value: id, label: name }))
  if (id && !options.some((option) => option.value === id)) options.push({ value: id, label: label || `#${id}` })
  return options
}
const taskProjectOptions = computed(() => withSavedScopeOption(projects.value, taskForm.project_id, taskForm.project_name))
const taskEnvironmentOptions = computed(() => withSavedScopeOption(projectEnvironments(taskForm.project_id), taskForm.environment_id, taskForm.environment_name))
function changeTaskScope(projectID, environmentID) {
  if (taskReadOnly.value || (taskForm.project_id === projectID && taskForm.environment_id === environmentID)) return
  Object.assign(taskForm, { project_id: projectID, environment_id: environmentID, project_name: '', environment_name: '' })
  for (const binding of taskForm.bindings) {
    if (binding.targetKey && !findTaskTarget(taskTargetTreeFor(binding), binding.targetKey)) {
      Object.assign(binding, { mount: undefined, targetKey: undefined, targetName: undefined })
    }
  }
}
const visibleTasks = computed(() => {
  if (taskNavNode.value === 'all') return tasks.value
  const node = contextFromKey(taskNavNode.value)
  return tasks.value.filter((record) => record.project_id === node.project_id
    && (!node.environment_id || record.environment_id === node.environment_id))
})
watch(() => visibleTasks.value.length, (total) => {
  taskPagination.total = total
  taskPagination.current = Math.min(taskPagination.current, Math.max(1, Math.ceil(total / taskPagination.pageSize)))
})
watch(taskNavNode, () => { taskPagination.current = 1 })
function handleTaskNodeSelect(keys, info) {
  // 再点已选中节点时 antd 会取消选中（v-model 已清空），这里回填点击节点的 key 保持选中
  if (!keys.length) {
    taskNavSelected.value = [info?.node?.key ?? 'all']
    return
  }
  taskNavSelected.value = keys
}
const mountText = (group) => {
  if (!group) return ''
  const mode = group.category === 'application' ? ` · ${group.instance_mode === 'once' ? '任选一个实例' : '全部实例'}` : ''
  if (group.target_name) {
    return group.target_name + mode
  }
  const nameOf = (list, id) => list.value.find((item) => String(item.id) === String(id))?.name || `#${id}`
  if (group.mount_type === 'project') return `项目: ${nameOf(projects, group.project_id)}`
  if (group.mount_type === 'environment') return `环境: ${nameOf(projects, group.project_id)} / ${nameOf(businessEnvironments, group.environment_id)}`
  if (group.mount_type === 'business') {
    const env = group.environment_id ? `@${nameOf(businessEnvironments, group.environment_id)}` : ''
    return `业务: ${nameOf(businessSystems, group.business_system_id)}${env}${mode}`
  }
  if (group.mount_type === 'service') {
    const service = services.value.find((item) => String(item.id) === String(group.service_id))
    if (!service) return `逻辑服务（${group.service_id ?? '标识缺失，请重新保存任务'}）${mode}`
    return `逻辑服务: ${service.name}${mode}`
  }
  return ''
}
function taskBindingBreakdown(bindings) {
  const applications = bindings.filter((binding) => binding.category === 'application').length
  return [
    bindings.length > applications ? `通用 ${bindings.length - applications}` : '',
    applications ? `应用 ${applications}` : '',
  ].filter(Boolean).join(' · ')
}
function taskBindingTargetText(record) {
  const group = record.groups?.[0]
  return (group?.target_name ? mountText(group) : record.target_name || mountText(group)) || '—'
}
function taskMountFromKey(key) {
  const context = contextFromKey(key)
  if (context.service_id) {
    return { mount_type: 'service', service_id: context.service_id }
  }
  if (context.business_system_id) {
    return { mount_type: 'business', business_system_id: context.business_system_id, environment_id: context.environment_id || undefined }
  }
  if (context.project_id && context.environment_id) return { mount_type: 'environment', project_id: context.project_id, environment_id: context.environment_id }
  return undefined
}
function savedTaskMount(group) {
  switch (group?.mount_type) {
    case 'service': return group.service_id ? { mount_type: 'service', service_id: group.service_id } : undefined
    case 'business': return group.business_system_id
      ? { mount_type: 'business', business_system_id: group.business_system_id, environment_id: group.environment_id || undefined } : undefined
    case 'environment': return group.project_id && group.environment_id
      ? { mount_type: 'environment', project_id: group.project_id, environment_id: group.environment_id } : undefined
  }
}
function savedTaskTargetKey(group) {
  if (group.service_id) return `svc-${group.service_id}`
  if (group.business_system_id) {
    return group.environment_id ? `env-${group.business_system_id}-${group.environment_id}` : `biz-${group.business_system_id}`
  }
  if (group.mount_type === 'environment') return `project-environment-${group.project_id}-${group.environment_id}`
  return undefined
}
function makeTaskBinding(group, targetName) {
  return {
    rowKey: group?.binding_id ? `saved-${group.binding_id}` : `local-${++localKey}`,
    binding_id: group?.binding_id,
    group_id: group?.id,
    groupName: group?.name,
    groupCategory: group?.category || 'general',
    groupApplicationId: group?.application_id,
    mount: savedTaskMount(group),
    targetKey: group && (savedTaskTargetKey(group) || (targetName ? 'saved-target' : undefined)),
    targetName,
    instance_mode: group?.instance_mode || 'all',
    paramAssignments: taskParamAssignments(group),
  }
}
const groupedTaskBindingOptions = computed(() => groupCategoryOptions.map(({ value, label }) => ({
  label: `${label}巡检组`,
  options: groupOptions.value.filter((group) => (group.category || 'general') === value
    && (canManageGroupCredentials.value || !group.shared_env?.some((entry) => entry.credential)))
    .map((group) => ({ value: group.id, label: group.name })),
})).filter(({ options }) => options.length))
function taskBindingGroupOptions(binding) {
  const selected = binding.group_id ? [{ value: binding.group_id, label: binding.groupName }] : []
  if (taskReadOnly.value) return selected
  return groupOptions.value.some((group) => group.id === binding.group_id)
    ? groupedTaskBindingOptions.value : [...selected, ...groupedTaskBindingOptions.value]
}
const generalTaskTargetTree = computed(() => taskTargetTree(false))
const applicationTaskTargetTrees = computed(() => new Map(
  [...new Set(taskForm.bindings.filter(isApplicationBinding).map((row) => row.groupApplicationId))]
    .map((id) => [id, taskTargetTree(true, id)]),
))
const taskTargetTreeFor = (binding) => isApplicationBinding(binding)
  ? (applicationTaskTargetTrees.value.get(binding.groupApplicationId) || []) : generalTaskTargetTree.value
function findTaskTarget(nodes, key) {
  for (const node of nodes) {
    if (node.value === key) return node
    const child = findTaskTarget(node.children || [], key)
    if (child) return child
  }
}
function taskBindingTreeData(binding) {
  const tree = taskReadOnly.value || !canBrowseServiceTree.value ? []
    : taskTargetTreeFor(binding)
  if (!binding.targetKey || findTaskTarget(tree, binding.targetKey)) return tree
  // 查看时不需要资产查询权限。若挂载点不在候选树中，仍回显已保存的目标。
  const title = binding.targetName || mountText(binding.mount) || '静态范围（存量）'
  return [...tree, { value: binding.targetKey, title, pathTitle: title, selectable: false, disabled: true }]
}
function changeTaskBindingGroup(binding, id) {
  if (taskReadOnly.value || id === binding.group_id) return
  const group = groupOptions.value.find((item) => item.id === id)
  if (!group) return
  binding.group_id = group.id
  binding.groupName = group.name
  binding.groupCategory = group.category || 'general'
  binding.groupApplicationId = group.application
  binding.instance_mode = 'all'
  binding.paramAssignments = taskParamAssignments(group)
  const selected = binding.targetKey && findTaskTarget(taskTargetTreeFor(binding), binding.targetKey)
  if (binding.targetKey && !selected && canBrowseServiceTree.value) {
    Object.assign(binding, { mount: undefined, targetKey: undefined, targetName: undefined })
  }
}
function changeTaskBindingTarget(binding, key) {
  if (taskReadOnly.value || !canBrowseServiceTree.value) return
  const tree = taskTargetTreeFor(binding)
  const node = findTaskTarget(tree, key)
  if (!node || node.disabled) return
  Object.assign(binding, { targetKey: key, mount: taskMountFromKey(key), targetName: node.pathTitle })
}
function addTaskBinding() {
  if (taskReadOnly.value) return
  const binding = makeTaskBinding()
  taskForm.bindings.push(binding)
  revealTaskBinding(binding)
}
function revealTaskBinding(binding) {
  if (!visibleTaskBindings.value.some(({ row }) => row.rowKey === binding.rowKey)) taskBindingSearch.value = ''
  selectedTaskBindingKeys.value = [binding.rowKey]
}
function confirmRemoveTaskBinding(binding, index) {
  if (taskReadOnly.value || taskForm.bindings.length < 2) return
  openDeleteConfirm({
    title: '删除巡检绑定',
    summary: '该绑定将从当前任务表单移除，保存后生效。',
    items: [`绑定 ${index + 1}：${[binding.groupName, binding.targetName].filter(Boolean).join(' · ') || '未配置'}`],
    onConfirm: async () => {
      if (taskForm.bindings.length < 2) return
      taskForm.bindings = taskForm.bindings.filter((row) => row.rowKey !== binding.rowKey)
      if (selectedTaskBindingKeys.value[0] === binding.rowKey) {
        const next = taskBindingSearch.value.trim()
          ? visibleTaskBindings.value[0]?.row
          : taskForm.bindings[Math.min(index, taskForm.bindings.length - 1)]
        selectedTaskBindingKeys.value = next ? [next.rowKey] : []
      }
    },
  })
}
const severityLabel = (severity) => severity === 'warning' ? '警告' : '严重'
const statusLabel = (status) => ({ pending: '等待中', running: '执行中', success: '成功', failed: '失败', canceled: '已取消', skipped: '已跳过' }[status] || status)
const statusColor = (status) => ({ pending: 'default', running: 'processing', success: 'green', failed: 'red', canceled: 'default', skipped: 'default' }[status] || 'default')
const formatValue = (value) => typeof value === 'object' && value !== null ? JSON.stringify(value, null, 2) : String(value ?? '-')
const rawTargetResults = (target) => (Array.isArray(target.raw_result?.checks) ? target.raw_result.checks : [])
  .filter((check) => check?.key !== 'control')
  .map((check, index) => ({
    // Agent 回传的 key 在计划级错误下可能重复，补上下标保证表格 row-key 唯一。
    check_key: `${check.key || 'check'}#${index}`,
    check_type: check.type,
    binding_id: check.binding_id,
    name: check.name,
    status: check.status,
    severity: check.severity || 'critical',
    expected_value: check.expected,
    actual_value: check.actual,
    // goss 检查项的子测试明细（含通过的），展开行逐条展示 pass/fail
    goss_details: filterGossDetails((Array.isArray(check.actual?.details) ? check.actual.details : [])).map((detail, detailIndex) => ({
      ...detail,
      detail_key: `${check.key || 'check'}-${index}-${detailIndex}`,
    })),
    message: check.message,
  }))
const targetDisplayResults = (target) => {
  const rows = target.results?.length ? target.results : rawTargetResults(target)
  return rows.map((row, index) => {
    // 后端 results[].actual_value 是 JSON 字符串（goss 的 details 在其中），统一解析后取明细
    let actual = row.actual_value
    if (typeof actual === 'string') {
      try { actual = JSON.parse(actual) } catch { /* 非法 JSON 保持原样展示 */ }
    }
    const details = Array.isArray(actual?.details) ? filterGossDetails(actual.details) : (row.goss_details || [])
    // 明细可能来自后端存档（actual.details）或本地原始回传（goss_details），两路都做 exit-status 折叠
    const normalizedDetails = details.map((detail, detailIndex) => ({ ...detail, detail_key: `${row.check_key || 'check'}-${index}-${detailIndex}` }))
    return {
      ...row,
      // 相同检查项可来自不同绑定或目标，展开键不能直接复用检查项 key。
      displayKey: `${target.id}/${row.binding_id || 0}/${row.check_key || 'check'}/${index}`,
      actual_value: actual ?? row.actual_value,
      goss_details: normalizedDetails,
    }
  })
}
const resultStatusOptions = [
  { value: 'all', label: '全部检查结果' },
  { value: 'pass', label: '成功' },
  { value: 'fail', label: '失败（不通过）' },
  { value: 'error', label: '执行错误' },
  { value: 'skipped', label: '已跳过' },
]
const executionHostStatusOptions = [
  { value: 'all', label: '全部主机状态' },
  ...statusFilterOptions,
  { value: 'skipped', label: '已跳过' },
]
const executionHostBadgeStatus = (status) => ({ success: 'success', failed: 'error', running: 'processing' }[status] || 'default')
function executionHostLabel({ target_name: name, host_ip_snapshot: ip }) {
  return name && ip && name !== ip ? `${name}(${ip})` : name || ip
}
const executionHostStatus = ref('all')
const executionHostSearch = ref('')
const resultStatusFilter = ref('all')
const successHostsOnly = computed(() => executionHostStatus.value === 'success')
const activeResultStatusOptions = computed(() => successHostsOnly.value
  ? resultStatusOptions.filter(({ value }) => value === 'pass')
  : resultStatusOptions)
const activeResultStatus = computed({
  get: () => successHostsOnly.value ? 'pass' : resultStatusFilter.value,
  set: (status) => { if (!successHostsOnly.value) resultStatusFilter.value = status },
})
watch(successHostsOnly, (enabled) => {
  if (enabled) resultStatusFilter.value = 'all'
})
const executionGroupFilter = ref('')
const executionResultGroupName = (row) => row.group_name || executionMountById.value.get(row.binding_id)?.group_name
const visibleExecutionTargets = computed(() => {
  const status = executionHostStatus.value
  const query = executionHostSearch.value.trim().toLowerCase()
  return (selectedExecution.value?.targets ?? []).filter((target) =>
    (status === 'all' || target.status === status)
    && (!query || [target.target_name, target.host_ip_snapshot].some((value) => value?.toLowerCase().includes(query))))
})
const selectedExecutionTargetId = ref(null)
const activeExecutionTarget = computed(() => visibleExecutionTargets.value.find((target) => target.id === selectedExecutionTargetId.value)
  ?? visibleExecutionTargets.value[0])
const activeExecutionChecks = computed(() => activeExecutionTarget.value ? targetDisplayResults(activeExecutionTarget.value) : [])
const executionGroupFilterOptions = computed(() => {
  const target = activeExecutionTarget.value
  const hostID = target?.host_id_snapshot ?? target?.host
  const snapshots = selectedExecution.value?.target_snapshot
  const snapshot = hostID > 0 && Array.isArray(snapshots)
    ? snapshots.find((item) => item.host_id === hostID)
    : undefined
  // Pending or offline hosts can have binding assignments without result rows.
  const bindingIDs = Array.isArray(snapshot?.binding_ids) ? snapshot.binding_ids : []
  const names = new Set([
    ...bindingIDs.map((id) => executionMountById.value.get(id)?.group_name),
    ...activeExecutionChecks.value.map(executionResultGroupName),
  ].filter(Boolean))
  return [
    { value: '', label: '全部巡检组' },
    ...Array.from(names, (name) => ({ value: name, label: name })),
  ]
})
watch(executionGroupFilterOptions, (options) => {
  if (!options.some(({ value }) => value === executionGroupFilter.value)) executionGroupFilter.value = ''
})
const visibleExecutionChecks = computed(() => {
  const status = activeResultStatus.value
  const group = executionGroupFilter.value
  return activeExecutionChecks.value.filter((row) =>
    (status === 'all' || row.status === status) && (!group || executionResultGroupName(row) === group))
})
const targetErrorMessage = (target) => target.error_message || rawTargetResults(target).find((check) => check.status === 'error')?.message || ''
const activeTargetError = computed(() => activeExecutionTarget.value ? targetErrorMessage(activeExecutionTarget.value) : '')
// 检查项行展开状态（受控）：点击"明细 N 条"标签也能展开/收起
const expandedResultKeys = ref([])
function toggleExpand(record) {
  const key = record.displayKey
  expandedResultKeys.value = expandedResultKeys.value.includes(key)
    ? expandedResultKeys.value.filter((item) => item !== key)
    : [...expandedResultKeys.value, key]
}
// 有 goss 明细或有期望/实际值的行才可展开
function resultRowExpandable(record) {
  return (record.goss_details || []).length > 0
    || (record.expected_value != null && record.expected_value !== 'null')
    || (record.actual_value != null && record.actual_value !== 'null')
}
function resultColumnValue(record, key) {
  const field = key === 'actual_value' ? 'actual' : 'expected'
  const details = record.goss_details || []
  if (details.length) {
    const lines = details.slice(0, 2).map((detail) => {
      const value = detail[field]
      const text = formatResultColumnValue(value)
      return details.length > 1 ? `${detail.title || gossPropertyLabel(detail.property) || '断言'}：${text}` : text
    })
    if (details.length > 2) lines.push(`另有 ${details.length - 2} 条，展开查看`)
    return lines.join('\n')
  }
  // OPA stores policy and collection metadata on the parent row, not assertion values.
  if (record.expected_value?.query === 'data.baseline.assertions' || Array.isArray(record.actual_value?.details)) return '—'
  return formatResultColumnValue(record[key] === 'null' ? null : record[key])
}
const formatResultColumnValue = (value) => value == null ? '—' : value === '' ? '""' : formatValue(value)
// ---- goss 明细的语义化展示（词表未覆盖时回退原文，纯显示层转换） ----
const gossResourceTypeLabels = {
  Port: '端口', Command: '命令', Process: '进程', File: '文件',
  User: '用户', Group: '用户组', Package: '软件包', Addr: '地址',
  Service: '服务', DNS: 'DNS', HTTP: 'HTTP', Interface: '网卡', KernelParam: '内核参数',
}
const gossPropertyLabels = {
  assertion: '断言',
  listening: '端口监听', 'exit-status': '退出码', stdout: '标准输出', stderr: '标准错误',
  running: '运行状态', installed: '已安装', exists: '存在', enabled: '已启用',
  reachable: '可达', mode: '权限', owner: '属主', group: '属组', contents: '内容',
  size: '大小', type: '类型', uid: 'UID', gid: 'GID', home: '主目录', shell: 'Shell',
}
function gossResourceTypeLabel(resource) {
  const type = String(resource || '').split(':')[0]
  return gossResourceTypeLabels[type] || type
}
function gossPropertyLabel(property) {
  return gossPropertyLabels[property] || property
}

// command 资源带 exit-status + stdout 等多个断言时，exit-status 只表示"命令能执行"，
// 与 stdout 断言重复展示没有信息量；只有它失败（命令本身异常）或没有其他断言可看时才展示。
function filterGossDetails(details) {
  const byResource = new Map()
  for (const detail of details) {
    const key = String(detail.resource || '')
    if (!byResource.has(key)) byResource.set(key, [])
    byResource.get(key).push(detail)
  }
  return details.filter((detail) => {
    if (detail.property !== 'exit-status') return true
    const siblings = byResource.get(String(detail.resource || '')) || []
    const hasOtherAssertions = siblings.some((item) => item !== detail && item.property !== 'exit-status')
    return !hasOtherAssertions || !detail.successful
  })
}
function formatGossExpectation(detail) {
  const value = detail.expected
  switch (detail.property) {
    case 'assertion':
      return value != null && value !== '' ? value : '—' 
    case 'listening':
      return value === true ? '端口处于监听状态' : '端口未监听'
    case 'exit-status':
      return typeof value === 'number' ? `退出码等于 ${value}` : `退出码：${formatValue(value)}`
    case 'stdout':
    case 'stderr': {
      const patterns = Array.isArray(value) ? value : [value]
      const joined = patterns.map((item) => `"${item}"`).join('、')
      return patterns.length > 1 ? `输出同时包含 ${joined}` : `输出包含 ${joined}`
    }
    case 'running':
      return value === true ? '进程运行中' : '进程未运行'
    case 'installed':
      return value === true ? '已安装' : '未安装'
    case 'exists':
      return value === true ? '存在' : '不存在'
    default:
      return formatValue(value)
  }
}
function formatGossActual(value, property) {
  // OPA 违规行：actual 是 violation.item 对象，直接展示策略回传的真实实际值
  if (property === 'violation' && value && typeof value === 'object') {
    return value.actual != null ? formatValue(value.actual) : '-'
  }
  // goss 对命令输出类实际值序列化不出来（{}）或降级为 Go 类型名（bytes.Reader），
  // 这是 goss 的已知限制——stdout 的实际值不回传，只能从失败 message 看差异。
  if (value == null || (typeof value === 'object' && Object.keys(value).length === 0)) return 'goss 不回传输出实际值'
  if (typeof value === 'string') return value.includes('bytes.Reader') ? 'goss 不回传输出实际值' : value
  return formatValue(value)
}

async function fetchAll(loader, params = {}) {
  const firstData = responseData(await loader({ ...params, page: 1, page_size: 30 }))
  const records = [...(firstData.results || [])]
  const totalPages = Number(firstData.totalPages || 1)
  if (totalPages > 1) {
    const responses = await Promise.all(
      Array.from({ length: totalPages - 1 }, (_, index) => loader({ ...params, page: index + 2, page_size: 30 })),
    )
    for (const response of responses) records.push(...(responseData(response).results || []))
  }
  return records
}

function applyPagination(pagination, data) {
  pagination.total = Number(data.count || 0)
  pagination.current = Number(data.pageNumber || pagination.current)
  pagination.pageSize = Number(data.pageSize || pagination.pageSize)
}

async function loadGroups() {
  groupLoading.value = true
  try {
    // 左侧导航的分类数量不能来自单页；同一份组列表同时用于导航和本地分页。
    groups.value = await fetchAll(getInspectionGroups)
    groupPagination.total = groups.value.length
  } finally { groupLoading.value = false }
}
async function loadTasks() {
  taskLoading.value = true
  try {
    // Share the complete list with schedules and execution filters; scope it before local pagination.
    tasks.value = await fetchAll(getInspectionTasks)
  } finally { taskLoading.value = false }
}
async function initializeTaskNavigation() {
  if (taskNavInitialized || !canBrowseServiceTree.value) return
  await loadServiceTree()
  taskNavExpanded.value = ['all', ...taskAssetTree.value.map((project) => project.key)]
  taskNavInitialized = true
}
function loadServiceTree() {
  if (serviceTreeLoaded.value) return Promise.resolve()
  // 展开导航或编辑任务才需要完整服务树；查看已保存任务只使用详情路径。
  serviceTreeRequest ??= Promise.all([
    fetchAll(getBusinessSystemList),
    fetchAll(getBusinessEnvironmentList),
    fetchAll(getApplicationServiceList),
    fetchAll(getProjectList),
  ]).then(([systems, environments, serviceRecords, projectRecords]) => {
    businessSystems.value = systems
    businessEnvironments.value = environments
    services.value = serviceRecords
    projects.value = projectRecords
    serviceTreeLoaded.value = true
  }).finally(() => { serviceTreeRequest = undefined })
  return serviceTreeRequest
}
function buildExecutionParams() {
  const params = {
    page: executionPagination.current,
    page_size: executionPagination.pageSize,
    task: executionFilters.task,
    status: executionFilters.status,
    trigger_type: executionFilters.trigger_type,
  }
  const [start, end] = executionFilters.range || []
  if (start && end) {
    params.start_time = toUtcQueryISOStringByUserTimezone(start, userTimezone.value)
    params.end_time = toUtcQueryISOStringByUserTimezone(end, userTimezone.value)
  }
  return params
}
async function loadExecutions() {
  executionLoading.value = true
  try {
    const data = responseData(await getInspectionExecutions(buildExecutionParams()))
    executions.value = data.results || []
    applyPagination(executionPagination, data)
  } finally { executionLoading.value = false }
}
function handleGroupTableChange(pagination) {
  groupPagination.current = pagination.current
  groupPagination.pageSize = pagination.pageSize
}
function handleTaskTableChange(pagination) {
  taskPagination.current = pagination.current
  taskPagination.pageSize = pagination.pageSize
}
function handleExecutionTableChange(pagination) {
  executionPagination.current = pagination.current
  executionPagination.pageSize = pagination.pageSize
  loadExecutions()
}
function handleExecutionFilterChange() {
  executionPagination.current = 1
  loadExecutions()
}
function handleExecutionRangeOpenChange(open) {
  if (open) executionRangePresets.value = buildUserTimezoneRangePresets(userTimezone.value)
}

function defaultOpaConfig() {
  return {
    environment: [],
    input_commands: [],
    input_files: [],
    run_user: '',
    policy: 'package baseline\n\n# 全量断言清单：每条断言 pass/fail 都进报告，空集即通过。\n# OPA v1 语法：assertions contains <元素> if { ... }。\nassertions contains assertion if {\n\tassertion := {"name": "示例断言", "pass": input.<采集key>.raw == "期望值",\n\t\t"expected": "期望值", "actual": input.<采集key>.raw}\n}',
  }
}
function addCheck() {
  groupForm.checks.push({
    localKey: ++localKey,
    name: '',
    config: defaultOpaConfig(),
    severity: 'critical',
    enabled: true,
    order: groupForm.checks.length,
  })
  groupCheckSearch.value = ''
  selectedGroupCheckKeys.value = [localKey]
}
function revealGroupCheck(item) {
  if (!visibleGroupChecks.value.some((entry) => entry.item.localKey === item.localKey)) groupCheckSearch.value = ''
  selectedGroupCheckKeys.value = [item.localKey]
}
function moveInspectionRow(rows, index, offset, locked) {
  const target = index + offset
  if (locked || index < 0 || index >= rows.length || target < 0 || target >= rows.length) return
  const [item] = rows.splice(index, 1)
  rows.splice(target, 0, item)
}
function confirmRemoveCheck(check, index) {
  openDeleteConfirm({
    title: '删除检查项',
    summary: '该检查项将从当前巡检组中移除。',
    items: [check.name?.trim() || `检查项 ${index + 1}`],
    onConfirm: async () => {
      const currentIndex = groupForm.checks.findIndex((item) => item.localKey === check.localKey)
      if (currentIndex < 0) return
      groupForm.checks.splice(currentIndex, 1)
      if (selectedGroupCheckKeys.value[0] === check.localKey) {
        const next = visibleGroupChecks.value.find(({ index }) => index >= currentIndex)?.item ?? visibleGroupChecks.value.at(-1)?.item
        selectedGroupCheckKeys.value = next ? [next.localKey] : []
      }
    },
  })
}
function addParam() {
  groupForm.params.push({ name: '', description: '', required: false, default: '' })
}
async function loadGroupEditor(groupKey, checkName, isCurrent) {
  const creating = groupKey === 'new'
  if (!creating && (typeof groupKey !== 'string' || !/^[1-9]\d*$/.test(groupKey))) {
    throw new Error('巡检组地址无效')
  }
  if (creating ? !checkPermission('inspection:groups:create') : !canView.value) {
    throw new Error('没有权限打开此巡检组配置')
  }
  const record = creating ? null : responseData(await getInspectionGroup(groupKey))
  if (!isCurrent()) return
  if (record && String(record.id) !== groupKey) throw new Error('巡检组不存在')
  if (!record || canEditGroup(record)) await ensureApplicationOptions()
  if (!isCurrent()) return
  Object.assign(groupForm, emptyGroupForm(), record ? JSON.parse(JSON.stringify(record)) : {})
  // 未配置的列表可能为 null，归一化成数组后供编辑器使用。
  groupForm.params = Array.isArray(groupForm.params) ? groupForm.params : []
  groupForm.shared_env = Array.isArray(groupForm.shared_env) ? groupForm.shared_env : []
  groupForm.checks = Array.isArray(groupForm.checks) ? groupForm.checks : []
  groupForm.checks = (groupForm.checks || []).map((check) => ({
    ...check,
    localKey: ++localKey,
    severity: check.severity || 'critical',
    config: {
      ...defaultOpaConfig(),
      ...(check.config || {}),
      environment: Array.isArray(check.config?.environment) ? check.config.environment : [],
      input_commands: Array.isArray(check.config?.input_commands)
        ? check.config.input_commands.map(({ key, exec, parse }) => ({ key, exec, parse }))
        : [],
      input_files: (check.config && Array.isArray(check.config.input_files)) ? check.config.input_files : [],
      policy: check.config?.policy || '',
      run_user: check.config?.run_user || '',
    },
  }))
  groupCheckSearch.value = ''
  let selected = groupForm.checks[0]
  if (!creating && checkName !== undefined) {
    selected = undefined
    if (typeof checkName === 'string') {
      selected = groupForm.checks.find((check) => check.name === checkName)
      if (!selected) {
        // Application results prefix the saved check name with the deployment instance.
        const matches = groupForm.checks.filter((check) => checkName.endsWith(` · ${check.name}`))
        if (matches.length === 1) selected = matches[0]
      }
    }
    if (!selected) message.warning('未找到对应检查项，请从列表选择')
  }
  selectedGroupCheckKeys.value = selected ? [selected.localKey] : []
  if (!groupReadOnly.value && !groupForm.checks.length) addCheck()
  groupEditorOpen.value = true
}
async function navigateInspection(query, replace = false) {
  try {
    await router[replace ? 'replace' : 'push']({ path: inspectionPath, query })
  } catch (error) {
    message.error(error?.message || '切换巡检页面失败')
  }
}
const changeTab = (tab) => navigateInspection({ tab })
function groupEditorContext() {
  if (hasExecutionDetailRoute.value) return { tab: 'executions', execution: executionDetailRoute.value }
  return activeTab.value === 'tasks'
    ? { tab: 'tasks', ...(hasTaskEditorRoute.value ? { task: taskEditorRoute.value } : {}) }
    : { tab: 'groups' }
}
function openGroupEditor(record) {
  if (record ? !canView.value || !record.id : !checkPermission('inspection:groups:create')) return
  return navigateInspection({ ...groupEditorContext(), group: record ? String(record.id) : 'new' })
}
function closeGroupEditor(replace = false) {
  return navigateInspection(groupEditorContext(), replace)
}
function openTaskEditor(record) {
  if (record ? !canView.value : !checkPermission('inspection:tasks:create')) return
  return navigateInspection({ tab: 'tasks', task: record ? String(record.id) : 'new' })
}
async function loadTaskEditor(taskKey, isCurrent) {
  const creating = taskKey === 'new'
  try {
    if (!creating && (typeof taskKey !== 'string' || !/^[1-9]\d*$/.test(taskKey))) {
      throw new Error('巡检任务地址无效')
    }
    if (creating ? !checkPermission('inspection:tasks:create') : !canView.value) {
      throw new Error('没有权限打开此巡检任务配置')
    }
    const record = creating ? null : responseData(await getInspectionTask(taskKey))
    if (!isCurrent()) return
    if (!creating && String(record.id) !== taskKey) throw new Error('巡检任务不存在')
    if (!record || mayEditTask(record)) {
      const [availableGroups] = await Promise.all([
        fetchAll(getInspectionGroups),
        canBrowseServiceTree.value ? loadServiceTree() : undefined,
      ])
      if (!isCurrent()) return
      groupOptions.value = availableGroups
    }
    const form = emptyTaskForm()
    if (record) {
      for (const field of ['id', 'name', 'concurrency', 'timeout_seconds', 'enabled', 'project_id', 'environment_id', 'project_name', 'environment_name', 'requires_credential_permission']) {
        form[field] = record[field] ?? form[field]
      }
    }
    const saved = record?.groups?.length ? record.groups : record?.group ? [{ id: record.group, name: record.group_name }] : []
    if (saved.some((group) => group.params != null && !Array.isArray(group.params))) {
      throw new Error('巡检任务的绑定参数格式无效，无法打开表单')
    }
    form.bindings = saved.length
      ? saved.map((group) => makeTaskBinding(group, group.target_name || (saved.length === 1 ? record.target_name : undefined)))
      : [makeTaskBinding()]
    if (!record) {
      const { project_id, environment_id } = contextFromKey(taskNavNode.value)
      Object.assign(form, { project_id, environment_id })
    }
    Object.assign(taskForm, form)
    taskBindingSearch.value = ''
    selectedTaskBindingKeys.value = [form.bindings[0].rowKey]
    taskEditorOpen.value = true
  } catch (error) {
    if (!isCurrent()) return
    message.error(error?.message || '加载巡检任务配置失败')
    await navigateInspection(hasGroupEditorRoute.value ? { tab: 'groups', group: groupEditorRoute.value } : { tab: 'tasks' }, true)
  }
}
async function openScheduleModal(record) {
  if (!canView.value) return
  record = responseData(await getInspectionTask(record.id))
  if (!record.cron_expression) return message.warning('该计划已移除，请刷新列表')
  Object.assign(scheduleForm, emptyScheduleForm(), {
    id: record.id,
    name: record.name,
    inspection_name: record.inspection_name,
    cron_expression: record.cron_expression || '',
    requires_credential_permission: record.requires_credential_permission === true,
  })
  scheduleModalOpen.value = true
}
async function openCreateScheduleModal() {
  if (!canUpdateTask.value) return
  await loadTasks()
  Object.assign(scheduleForm, emptyScheduleForm())
  scheduleModalOpen.value = true
}
function serializeEnvironment(entries, sharedNames) {
  const names = new Set()
  return entries.map((entry, index) => {
    const name = entry.name?.trim() || ''
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) throw new Error(`第 ${index + 1} 个变量名称无效`)
    if (names.has(name)) throw new Error(`变量名称重复：${name}`)
    names.add(name)
    if (sharedNames && entry.shared === true) {
      if (!sharedNames.has(name)) throw new Error(`未定义组共享变量：${name}`)
      return { name, shared: true }
    }
    if (!sharedNames && entry.credential === true) return { name, credential: true }
    if (typeof entry.value !== 'string' || entry.value.includes('\0')) throw new Error(`变量 ${name} 的固定值无效`)
    return { name, value: entry.value }
  })
}
async function submitGroup() {
  if (!groupEditorOpen.value || savingGroup.value || groupReadOnly.value || !checkPermission('inspection:groups:' + (groupForm.id ? 'update' : 'create'))) return
  const unnamed = groupForm.checks.find((check) => !check.name.trim())
  if (!groupForm.name.trim() || !groupForm.checks.length || unnamed) {
    if (unnamed) revealGroupCheck(unnamed)
    message.warning('请完整填写巡检组和检查项')
    return
  }
  if (groupForm.category === 'application' && !groupForm.application) {
    message.warning('应用类型巡检组必须选择适用应用')
    return
  }
  // 名称重复在本地先拦截，直接指出重复项，避免后端 400 再改一轮。
  const nameCounts = {}
  groupForm.checks.forEach((check) => {
    const name = check.name.trim()
    nameCounts[name] = (nameCounts[name] || 0) + 1
  })
  const duplicated = Object.keys(nameCounts).filter((name) => nameCounts[name] > 1)
  if (duplicated.length) {
    revealGroupCheck(groupForm.checks.find((item) => duplicated.includes(item.name.trim())))
    message.warning(`同一巡检组内检查项名称不能重复: ${duplicated.join('、')}`)
    return
  }
  const builtins = ['APP_HOME', 'RUN_USER', 'INSTANCE_NAME', 'APPLICATION_VERSION', 'SERVICE_NAME']
  const conflict = groupForm.params.find((param) => builtins.includes((param.name || '').trim()))
  if (conflict) {
    message.warning(`检查参数 ${conflict.name} 与内置变量重名，请换个名字`)
    return
  }
  const payload = JSON.parse(JSON.stringify(groupForm))
  try {
    payload.shared_env = serializeEnvironment(payload.shared_env)
  } catch (error) {
    message.warning(`组共享环境变量：${error.message}`)
    return
  }
  const sharedNames = new Set(payload.shared_env.map(({ name }) => name))
  for (const [index, check] of payload.checks.entries()) {
    delete check.localKey; delete check.id; check.order = index
    try {
      check.config.environment = serializeEnvironment(check.config.environment, sharedNames)
    } catch (error) {
      revealGroupCheck(groupForm.checks[index])
      message.warning(`检查项「${check.name}」环境变量：${error.message}`)
      return
    }
  }
  const submittedRoute = route.fullPath
  savingGroup.value = true
  try {
    await saveInspectionGroup(payload)
    message.success('巡检组已保存')
    if (route.fullPath === submittedRoute) await closeGroupEditor()
    await Promise.all([loadGroups(), loadTasks()])
  } catch (error) {
    message.error(error?.message || '巡检组保存失败')
  } finally { savingGroup.value = false }
}
async function submitTask() {
  if (!taskEditorOpen.value || savingTask.value || taskReadOnly.value || !checkPermission('inspection:tasks:' + (taskForm.id ? 'update' : 'create'))) return
  if (!taskForm.name.trim() || !taskForm.bindings.length) return message.warning('请填写任务名称和至少一项巡检绑定')
  if (!taskForm.project_id || !taskForm.environment_id) return message.warning('请选择任务所属的项目和环境')
  const bindings = []
  for (const [index, binding] of taskForm.bindings.entries()) {
    if (!binding.group_id || !binding.mount) {
      revealTaskBinding(binding)
      return message.warning(`绑定 ${index + 1}：请选择巡检组和巡检对象`)
    }
    const paramValues = buildParamValuesPayload(binding)
    if (paramValues === null) {
      revealTaskBinding(binding)
      return message.warning(`绑定 ${index + 1}：巡检参数赋值不完整`)
    }
    bindings.push({
      ...(binding.binding_id ? { binding_id: binding.binding_id } : {}),
      group_id: binding.group_id,
      ...binding.mount,
      instance_mode: isApplicationBinding(binding) ? binding.instance_mode : undefined,
      param_values: paramValues,
    })
  }
  savingTask.value = true
  const taskKey = taskEditorRoute.value
  try {
    const { id, name, concurrency, timeout_seconds, enabled, project_id, environment_id } = taskForm
    await saveInspectionTask({ ...(id ? { id } : {}), name: name.trim(), concurrency, timeout_seconds, enabled, project_id, environment_id, bindings })
    message.success('巡检任务已保存')
    if (taskKey === taskEditorRoute.value) await changeTab('tasks')
    await loadTasks()
  } catch (error) {
    message.error(error?.message || '巡检任务保存失败')
  } finally { savingTask.value = false }
}
async function submitSchedule() {
  if (!canUpdateTask.value || scheduleReadOnly.value) return
  if (!scheduleForm.id && !scheduleForm.task) {
    message.warning('请选择巡检任务')
    return
  }
  if (!scheduleForm.inspection_name.trim()) {
    message.warning('请输入巡检名称')
    return
  }
  if (!scheduleForm.cron_expression.trim()) {
    message.warning('请输入定时计划')
    return
  }
  savingSchedule.value = true
  try {
    await saveInspectionTask({
      id: scheduleForm.id || scheduleForm.task,
      inspection_name: scheduleForm.inspection_name.trim(),
      cron_expression: scheduleForm.cron_expression.trim(),
    })
    scheduleModalOpen.value = false
    message.success('定时计划已保存')
    await loadTasks()
  } catch (error) {
    message.error(error?.message || '定时计划保存失败')
  } finally { savingSchedule.value = false }
}
async function toggleTaskEnabled(record, checked) {
  if (!mayEditTask(record)) return
  togglingTaskId.value = record.id
  try {
    await saveInspectionTask({ id: record.id, enabled: checked })
    message.success(checked ? '巡检任务已启用' : '巡检任务已停用')
    await loadTasks()
  } catch (error) {
    message.error(error?.message || '状态切换失败')
    // 失败后重拉，避免开关停在与后端不一致的位置。
    await loadTasks()
  } finally { togglingTaskId.value = null }
}
async function runTask(record) {
  if (!mayRunTask(record)) return message.warning('没有运行该巡检任务的权限')
  runningTaskIds.add(record.id)
  try {
    await runInspectionTask(record.id)
    message.success('巡检任务已提交')
    executionPagination.current = 1
    await changeTab('executions')
  } catch (error) {
    message.error(error?.message || '巡检任务提交失败')
  } finally { runningTaskIds.delete(record.id) }
}
// 批量运行：逐个提交选中任务，部分失败不影响其余任务
const canRunTask = checkPermission('inspection:tasks:run')
const mayRunTask = (record) => canRunTask && meetsTaskCredentialPermission(record)
const taskSelectedRowKeys = ref([])
const batchRunningTasks = ref(false)
function confirmRunSelectedTasks() {
  const ids = [...taskSelectedRowKeys.value]
  if (!ids.length) return
  if (!ids.every((id) => tasks.value.some((record) => record.id === id && mayRunTask(record)))) {
    return message.warning('所选任务包含无权运行的巡检任务，请重新选择')
  }
  Modal.confirm({
    title: '批量运行巡检任务',
    content: `确定运行选中的 ${ids.length} 个巡检任务吗？`,
    onOk: async () => {
      batchRunningTasks.value = true
      const failed = []
      try {
        for (const id of ids) {
          try {
            await runInspectionTask(id)
          } catch (error) {
            failed.push(`#${id}: ${error?.message || '提交失败'}`)
          }
        }
        if (failed.length) {
          message.warning(`已提交 ${ids.length - failed.length}/${ids.length} 个任务，失败：${failed.join('；')}`)
        } else {
          message.success(`已提交 ${ids.length} 个巡检任务`)
        }
        taskSelectedRowKeys.value = []
        executionPagination.current = 1
        await changeTab('executions')
      } finally {
        batchRunningTasks.value = false
      }
    },
  })
}
function openExecution(record) {
  return navigateInspection({ tab: 'executions', execution: String(record.id) })
}
function cancelExecution(record) {
  Modal.confirm({
    title: '取消巡检',
    content: `确定取消执行记录 ${record.id} 吗？`,
    okText: '取消执行',
    cancelText: '返回',
    onOk: async () => {
      cancelingExecutionId.value = record.id
      try {
        await cancelInspectionExecution(record.id)
        message.success('巡检执行已取消')
        await loadExecutions()
      } catch (error) {
        message.error(error?.message || '取消执行失败')
      } finally {
        cancelingExecutionId.value = null
      }
    },
  })
}
function confirmDeleteGroup(record) {
  openDeleteConfirm({
    title: '删除巡检组',
    summary: '删除后无法恢复。',
    items: [record.name],
    onConfirm: async () => {
      try {
        await batchDeleteInspectionGroups([record.id])
        await Promise.all([loadGroups(), loadTasks()])
      } catch (error) {
        message.error(error?.message || '巡检组删除失败')
      }
    },
  })
}
function confirmDeleteTask(record) {
  openDeleteConfirm({
    title: '删除巡检任务',
    summary: '历史执行记录会保留。',
    items: [record.name],
    onConfirm: async () => {
      try {
        await batchDeleteInspectionTasks([record.id])
        await loadTasks()
      } catch (error) {
        message.error(error?.message || '巡检任务删除失败')
      }
    },
  })
}
function confirmClearSchedule(record) {
  openDeleteConfirm({
    title: '取消定时计划',
    summary: '任务将保留，之后仅可手动触发。',
    items: [record.name],
    onConfirm: async () => {
      try {
        await saveInspectionTask({ id: record.id, inspection_name: '', cron_expression: '' })
        message.success('定时计划已取消')
        await loadTasks()
      } catch (error) {
        message.error(error?.message || '定时计划取消失败')
      }
    },
  })
}
watch([groupEditorRoute, executionGroupCheckRoute], async ([groupKey, checkName], _, onCleanup) => {
  groupEditorOpen.value = false
  if (groupKey === undefined) return
  let current = true
  onCleanup(() => { current = false })
  const isCurrent = () => current && groupEditorRoute.value === groupKey && executionGroupCheckRoute.value === checkName
  try {
    await loadGroupEditor(groupKey, checkName, isCurrent)
  } catch (error) {
    if (!isCurrent()) return
    message.error(error?.message || '加载巡检组配置失败')
    await closeGroupEditor(true)
  }
}, { immediate: true })

watch(taskEditorRoute, (taskKey, _, onCleanup) => {
  taskEditorOpen.value = false
  if (taskKey === undefined) return
  let current = true
  onCleanup(() => { current = false })
  return loadTaskEditor(taskKey, () => current && taskEditorRoute.value === taskKey)
}, { immediate: true })

watch(executionDetailRoute, async (executionKey, _, onCleanup) => {
  selectedExecution.value = null
  executionDetailError.value = ''
  resultStatusFilter.value = 'all'
  executionGroupFilter.value = ''
  executionHostStatus.value = 'all'
  executionHostSearch.value = ''
  selectedExecutionTargetId.value = null
  expandedResultKeys.value = []
  if (executionKey === undefined) return

  // A cached workspace may switch records or leave the page before the detail request finishes.
  let current = true
  onCleanup(() => { current = false })
  const isCurrent = () => current && executionDetailRoute.value === executionKey
  try {
    if (typeof executionKey !== 'string' || !/^[1-9]\d*$/.test(executionKey)) {
      throw new Error('巡检执行详情地址无效')
    }
    if (!canView.value) throw new Error('没有权限查看巡检执行详情')
    const detail = responseData(await getInspectionExecution(executionKey))
    if (!isCurrent()) return
    if (String(detail.id) !== executionKey) throw new Error('巡检执行记录不存在')
    selectedExecution.value = detail
  } catch (error) {
    if (isCurrent()) executionDetailError.value = error?.message || '获取执行详情失败'
  }
}, { immediate: true })

const visibleInspectionTab = computed(() => route.path === inspectionPath && !hasTaskEditorRoute.value && !hasExecutionDetailRoute.value && !hasGroupEditorRoute.value ? activeTab.value : undefined)
watch(visibleInspectionTab, async (tab) => {
  if (tab !== 'executions') stopExecutionPolling()
  try {
    if (tab === 'tasks') await initializeTaskNavigation()
    if (tab === 'schedules') await loadTasks()
    if (tab === 'executions') {
      await Promise.all([loadTasks(), loadExecutions()])
      if (visibleInspectionTab.value === tab && executions.value.some((item) => ['pending', 'running'].includes(item.status))) {
        startExecutionPolling()
      }
    }
  } catch (error) {
    message.error(error?.message || '加载巡检列表失败')
  }
}, { immediate: true })
function startExecutionPolling() {
  if (executionPollTimer) return
  executionPollTimer = window.setInterval(async () => {
    if (visibleInspectionTab.value !== 'executions') return
    await loadExecutions()
    if (!executions.value.some((item) => ['pending', 'running'].includes(item.status))) stopExecutionPolling()
  }, 3000)
}
function stopExecutionPolling() {
  if (executionPollTimer) window.clearInterval(executionPollTimer)
  executionPollTimer = null
}

onMounted(async () => {
  executionRangePresets.value = buildUserTimezoneRangePresets(userTimezone.value)
  await Promise.all([
    loadGroups(),
    ...(['schedules', 'executions'].includes(visibleInspectionTab.value) ? [] : [loadTasks()]),
    ...(activeTab.value === 'executions' ? [] : [loadExecutions()]),
  ])
})
onBeforeUnmount(stopExecutionPolling)
// 本页被 keep-alive 缓存，切 tab 只会触发 onDeactivated；必须主动停轮询，否则会在后台一直请求。
// 切回时若还有未完成的执行记录，重新恢复轮询。
useKeepAliveRefreshLifecycle(() => {
  if (visibleInspectionTab.value === 'executions' && executions.value.some((item) => ['pending', 'running'].includes(item.status))) {
    startExecutionPolling()
  }
}, stopExecutionPolling)
</script>

<style scoped>
.target-missing :deep(input) { color: #b0b7c0; }
.param-assign-row { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; }
.param-assign-name { min-width: 120px; font-weight: 600; }
.inspection-page { min-height: 100%; padding: 24px; background: #f4f6f8; color: #17212b; }
.page-header { display: flex; align-items: flex-end; justify-content: space-between; gap: 24px; padding: 8px 4px 22px; border-bottom: 1px solid #d9e0e6; }
.page-header h1 { margin: 0 0 6px; font-family: "Noto Sans SC", "Microsoft YaHei", sans-serif; font-size: 28px; font-weight: 700; letter-spacing: 0; }
.page-header p { margin: 0; color: #66727d; }
.summary-strip { display: flex; gap: 1px; border: 1px solid #d9e0e6; background: #d9e0e6; }
.summary-strip div { min-width: 92px; padding: 10px 16px; background: #fff; text-align: center; }
.summary-strip strong, .summary-strip span { display: block; }
.summary-strip strong { color: #126e82; font-size: 20px; }
.summary-strip span { color: #66727d; font-size: 12px; }
.workspace-tabs { margin-top: 18px; padding: 0 20px 20px; background: #fff; border: 1px solid #e1e6ea; }
.toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-bottom: 16px; }
.group-nav-search { margin-bottom: 8px; }
.group-list-search { width: 240px; max-width: 100%; }

/* The click wave inserts another child, so :only-child cannot keep this icon flush. */
.task-edit-button :deep(.svg-inline--fa) {
  margin-right: 0;
}
.filter-select { width: 170px; }
.field-hint { margin-top: 4px; color: #66727d; font-size: 12px; }
.goss-spec-actions { margin-bottom: 6px; }
.scope-actions { margin-top: 8px; }
.scope-desc { margin-bottom: 12px; color: #66727d; font-size: 12px; }
.scope-summary { margin-bottom: 8px; font-weight: 600; }
.scope-search { margin-bottom: 12px; }
.scope-tree-wrap { max-height: 460px; padding: 8px; overflow: auto; border: 1px solid #e6ebf1; border-radius: 6px; }
.variable-hint { margin-bottom: 12px; }
.variable-list { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 2px 16px; }
.variable-item { display: flex; gap: 8px; font-size: 12px; }
.variable-item code { color: #126e82; }
.variable-item span { color: #66727d; }
.variable-note { margin-top: 8px; color: #66727d; font-size: 12px; }
.schedule-next { color: #66727d; font-size: 12px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
.input-grid { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 150px) auto; gap: 8px; align-items: center; margin-bottom: 12px; }
.input-grid-value { grid-column: 1 / -1; }
.check-heading, .check-editor-head { display: flex; align-items: center; justify-content: space-between; }
.check-heading { margin: 4px 0 12px; font-weight: 600; }
.check-editor { margin-bottom: 12px; padding: 14px 16px 2px; border-left: 3px solid #126e82; background: #f6f8fa; }
.task-editor-settings, .task-binding-panel { padding: 16px; border: 1px solid #e1e6ea; background: #fff; }
.group-editor-form { margin-top: 18px; padding: 16px; border: 1px solid #e1e6ea; background: #fff; }
.group-check-heading { flex-wrap: wrap; gap: 8px; }
.inspection-list-search { margin: 8px 0; }
.group-check-detail { min-width: 0; }
.task-editor-settings { display: grid; grid-template-columns: minmax(0, 2fr) repeat(3, minmax(0, 1fr)); gap: 16px; margin: 18px 0; }
.task-editor-settings :deep(.ant-form-item) { margin-bottom: 0; }
.task-editor-bindings { display: grid; grid-template-columns: minmax(280px, 1fr) minmax(0, 2fr); gap: 16px; align-items: start; }
.task-binding-panel { min-width: 0; }
.task-binding-panel h2 { margin: 0; font-size: 16px; overflow-wrap: anywhere; }
.task-binding-detail .check-editor-head { gap: 12px; margin-bottom: 16px; }
.task-binding-list { max-height: 30rem; overflow: auto; }
.task-binding-list :deep(.ant-menu-item) { height: auto; min-height: 52px; padding-block: 6px; line-height: 1.5; }
.task-binding-list :deep(.ant-menu-title-content) { min-width: 0; }
.task-binding-list strong, .task-binding-target { display: block; overflow: hidden; text-overflow: ellipsis; }
.inspection-list-row { display: flex; align-items: center; gap: 8px; }
.inspection-list-label { flex: 1; min-width: 0; }
.group-check-status {
  margin-inline-start: 4px;
  padding-inline: 4px;
  border: 1px solid currentColor;
  border-radius: 4px;
  background: #fff1f0;
  color: #a8071a;
  font-weight: 600;
  white-space: nowrap;
}
.group-check-status-enabled { background: #f6ffed; color: #135200; }
.task-binding-target { font-size: 12px; }
.target-results { margin-top: 18px; }
.execution-summary { padding: 16px; border: 1px solid #e1e6ea; background: #fff; }
.execution-results-layout { display: grid; grid-template-columns: minmax(0, 240px) minmax(0, 1fr); gap: 16px; align-items: start; }
.execution-results-panel { min-width: 0; padding: 16px; border: 1px solid #e1e6ea; background: #fff; }
.execution-results-panel h2 { margin: 0 0 12px; font-size: 16px; overflow-wrap: anywhere; }
.execution-host-filters { display: grid; gap: 8px; margin-bottom: 12px; }
.execution-group-filter { width: 260px; max-width: 100%; }
.execution-host-list { max-height: 30rem; overflow: auto; }
.execution-host-list :deep(.ant-menu-item) { height: auto; min-height: 40px; padding-block: 8px; line-height: 1.5; }
.execution-host-list :deep(.ant-menu-title-content) { white-space: normal; }
.execution-host-name { overflow-wrap: anywhere; }
.result-cell-value { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 5.5em; overflow: auto; }
pre { max-width: 240px; margin: 0; white-space: pre-wrap; word-break: break-word; font-size: 12px; }
@media (max-width: 760px) {
  .input-grid { grid-template-columns: minmax(0, 1fr); }
  .input-grid > button { justify-self: start; }
  .inspection-page { padding: 12px; }
  .execution-results-layout { grid-template-columns: minmax(0, 1fr); }
  .execution-host-list { max-height: 13rem; }
  .page-header { align-items: flex-start; flex-direction: column; }
  .summary-strip { width: 100%; }
  .summary-strip div { flex: 1; min-width: 0; padding: 8px; }
  .form-grid { grid-template-columns: 1fr; gap: 0; }
}
@media (max-width: 980px) {
  .task-editor-settings { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .task-editor-bindings { grid-template-columns: minmax(0, 1fr); }
  .task-binding-list { max-height: 13rem; }
}
.service-tree-node {
  display: flex;
  width: 100%;
  min-width: 0;
  align-items: center;
  justify-content: flex-start;
  gap: 8px;
}
.service-tree-icon {
  flex: none;
}
.service-tree-icon--all { color: #5b6472; }
.service-tree-icon--project { color: #36709b; }
.service-tree-icon--system { color: #25856d; }
.service-tree-icon--environment { color: #b56d2d; }
.service-tree-icon--service { color: #ad6800; }
.service-tree-icon--deployment { color: #8c8c8c; }
.service-tree-node-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.task-binding-summary { display: grid; grid-template-columns: minmax(0, 1fr); justify-items: start; gap: 2px; min-width: 0; }
.task-binding-summary-line { display: block; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-binding-summary-note { color: #66727d; font-size: 12px; }
.task-binding-actions { flex-shrink: 0; }
.goss-detail-badge {
  margin-left: 6px;
  cursor: pointer;
}
.result-value-row {
  margin-bottom: 8px;
}
.result-value-card {
  height: 100%;
  padding: 8px 10px;
  border: 1px solid #eef1f5;
  border-radius: 6px;
  background: #fafbfc;
}
.result-value-title {
  margin-bottom: 4px;
  color: #687386;
  font-size: 12px;
  font-weight: 600;
}
.result-value-card pre {
  max-height: 280px;
  margin: 0;
  overflow: auto;
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
