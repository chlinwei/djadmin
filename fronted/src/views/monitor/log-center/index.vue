<template>
  <ServiceTreeLayout class="log-center" navigation-id="log-center-tree-navigation" @resize="resizeCharts">
    <!-- 日志中心：把「日志查询」「日志存储水位」「逻辑服务的日志配置」三块合成一个入口——
         左侧是所有资产页共用的服务树（groupByProject 让它显示项目层级，这是组件里为该类页面预留的选项），
         右侧按 tab 分开展示。选中的节点决定右上的一切上下文，所以三块不再需要各自找服务。
         根节点只展示日志配置和存储水位；下级节点默认打开日志查询。 -->
    <template #tree>
      <ServiceTree
        :selected-scope="scope"
        :show-stats="false"
        group-by-project
        @select="selectScope"
        @search-service-ids-change="treeSearchServiceIds = $event"
      />
    </template>
    <main class="log-center-content">
      <header class="log-center-header">
        <div class="log-center-title">
          {{ scope.nodeTitle || '全部业务' }}
          <a-tag v-if="scope.businessSystemName" color="blue">{{ scope.businessSystemName }}</a-tag>
          <a-tag v-if="scope.environmentName">{{ scope.environmentName }}</a-tag>
          <a-tag v-if="scope.nodeType === 'deployment'" color="green">实例：{{ scope.nodeTitle }}</a-tag>
        </div>
      </header>

      <a-tabs v-model:active-key="activeTab" @change="syncLocation">
        <a-tab-pane v-if="showQueryTab" key="query" tab="日志查询">
          <LogQueryPanel
            ref="queryPanelRef"
            :scope="scope"
            :candidate-services="queryCandidateServices"
            :service-hidden-by-tree-search="serviceHiddenByTreeSearch"
            :dimension-names="queryDimensionNames"
            :scope-trail="queryScopeTrail"
          />
        </a-tab-pane>

        <a-tab-pane key="config" tab="日志配置" force-render>
          <div v-if="!serviceId" class="apply-bar">
            <span>{{ scope.nodeTitle || '全部业务' }}</span>
            <a-tooltip title="下发当前节点下有差异或从未下发的采集配置" placement="top">
              <a-button v-if="canApply" size="large" :loading="scopeApplyLoading" :disabled="levelLoading || applying" @click="previewScopeApply">
                <CloudUploadOutlined />
                下发差异采集配置
              </a-button>
            </a-tooltip>
          </div>
          <a-modal v-model:open="scopeApplyOpen" title="确认下发差异采集配置" ok-text="确认下发" cancel-text="取消" :confirm-loading="applying" :ok-button-props="{ disabled: !scopeApplyTargets.length }" centered @ok="applyScope">
            <p>{{ scopeApplyTitle }}：{{ scopeApplyServices.length }} 个服务，{{ scopeApplyTargets.length }} 台待下发主机。</p>
            <a-alert type="warning" show-icon message="按主机全量对账业务片段，共享主机上的其他业务变更也会生效；不改主配置，不重启 Filebeat。" />
            <ul><li v-for="item in scopeApplyServices" :key="item.id">{{ item.name }}</li></ul>
            <ul><li v-for="host in scopeApplyTargets" :key="host.target_id">{{ hostLabel(host) }}</li></ul>
            <a-alert v-if="scopeApplyUnmanaged.length" type="warning" show-icon message="以下主机未纳管，本次不会下发。" />
            <ul><li v-for="host in scopeApplyUnmanaged" :key="host.host_id">{{ hostLabel(host) }}</li></ul>
            <p v-if="!scopeApplyTargets.length">没有需要下发的配置。</p>
          </a-modal>
          <div v-if="!serviceId && applyJob" class="apply-progress">
            <a-progress :percent="applyJobPercent" :status="applyJob.is_running ? 'active' : (applyJob.failed_count ? 'exception' : 'success')" />
            <span>下发作业 #{{ applyJob.id }}：共 {{ applyJob.total_count }} 台，成功 {{ applyJob.success_count }}，失败 {{ applyJob.failed_count }}，待处理 {{ applyJob.pending_count }}。</span>
            <span>{{ applyJob.message }}</span>
            <a-alert v-if="applyFailureText" type="error" show-icon message="下发失败详情" class="apply-failure-details" :description="applyFailureText" />
          </div>
          <!-- 非服务节点：同样的层级视图，列换成日志配置视角（档位/待下发）。
               服务级区块（采集链路、下发、逐条配置表）只在服务节点出现。 -->
          <LogLevelOverview
            v-if="!serviceId"
            variant="config"
            :dimension="levelDimensionMeta"
            :rows="levelRows"
            :metrics="levelMetrics"
            :retention-tiers="levelTierRecords"
            :pending-error="levelPendingError"
            :loading="levelLoading"
            @drilldown="drillDown"
          />
          <template v-else>
            <a-alert v-if="configError" type="error" show-icon :message="configError" />
            <!-- 采集链路：查不到日志时按层回答"断在哪"。判定全部来自后端（与链路体检同源），
                 前端只呈现，不自己算阈值——两处各算一套必然出现"体检说没事、这里说有事"。 -->
            <div class="chain-bar">
              <div class="chain-head">
                <span class="chain-title">采集链路</span>
                <a-tooltip title="向承载主机各查一次 Filebeat 状态（systemctl status）后重新拉取链路。状态未知（新纳管、刚下发重启过）时会自动查，不必手动点；这个按钮用来强制再查一次。" placement="top">
                  <a-button size="small" :loading="chainRefreshing" @click="refreshChainRuntime()">
                    <ReloadOutlined />
                    <span>&nbsp;刷新运行态</span>
                  </a-button>
                </a-tooltip>
                <a-button size="small" type="text" :loading="chainLoading" @click="loadChain()">重新检查</a-button>
                <!-- 自动刷新要看得见，否则按钮自己转圈会让人以为"谁在动我的机器"。 -->
                <span v-if="chainAutoRefreshing" class="apply-muted">
                  <a-spin size="small" />
                  &nbsp;状态未知，自动查一次运行态…
                </span>
                <span v-if="chainError" class="apply-error">{{ chainError }}</span>
                <span v-else-if="chainCheckedAt" class="apply-muted">本次检查：{{ chainCheckedAt }}</span>
              </div>
              <div v-if="chainLayers.length" class="chain-layers">
                <a-tooltip v-for="layer in chainLayers" :key="layer.key" placement="top">
                  <template #title>
                    <!-- 一行一台主机：断点在哪台机器上一眼可见（tooltip 用多行渲染，不靠 \n 换行）。 -->
                    <div v-for="(line, index) in chainLayerTooltipLines(layer)" :key="index">{{ line }}</div>
                  </template>
                  <span class="chain-layer" :class="`chain-${layer.status}`">
                    <a-badge :status="CHAIN_BADGE[layer.status] || 'default'" />
                    {{ layer.name }}：{{ layer.summary }}
                  </span>
                </a-tooltip>
              </div>
              <!-- 服务停用 / 服务级采集总开关关掉是"查不到日志"最常见的原因，而且不在上面五层里。 -->
              <a-alert
                v-if="chainServiceStopReason"
                type="warning"
                show-icon
                class="apply-unmanaged"
                :message="chainServiceStopReason"
              />
            </div>
            <!-- 服务入口只对账本服务拥有的片段，不触碰同机其他服务。 -->
            <div class="apply-bar">
              <div class="apply-left">
                <!-- 服务级采集总开关：与逻辑服务编辑弹窗同一个字段、同一句提示。
                     它与下面每一行的采集开关是两层：总开关关闭时任何日志都不采集，
                     逐条开关只是配置意图（保留下次打开总开关时的选择）。 -->
                <a-tooltip :title="`关闭时停止该服务的日志采集。${pendingHint}`" placement="top">
                  <span class="apply-switch">
                    <a-switch
                      :checked="serviceCollectEnabled === true"
                      :loading="configLoading || savingServiceCollect"
                      :disabled="!canEditConfig || serviceCollectEnabled === null"
                      checked-children="采集"
                      un-checked-children="停采"
                      @change="toggleServiceCollect"
                    />
                    <span class="apply-switch-label">服务采集总开关</span>
                  </span>
                </a-tooltip>
                <span class="apply-sep">|</span>
                <div class="apply-summary">
                  <a-spin v-if="applyStateLoading" size="small" />
                  <template v-else>
                    <span v-if="applyStateError" class="apply-error">配置状态读取失败</span>
                    <span v-else-if="applySummaryText">{{ applySummaryText }}</span>
                    <span v-else class="apply-muted">该服务还没有绑定任何部署实例，没有可下发的主机</span>
                  </template>
                </div>
              </div>
              <a-space :size="8">
                <!-- 差异入口：界面上只说"待下发"、不给差异内容时，用户没法判断该不该点下发。
                     这个按钮回答"这次下发会改什么"（期望片段 vs 主机上已下发的 inputs.d）。 -->
                <a-tooltip :title="diffButtonTooltip" placement="top">
                  <a-button size="small" :disabled="!applyManagedCount" @click="openConfigDiff()">
                    查看配置差异
                  </a-button>
                </a-tooltip>
                <a-tooltip :title="applyButtonTooltip" placement="top">
                  <a-button
                    type="primary"
                    size="small"
                    :loading="applying"
                    :disabled="!applyManagedCount"
                    @click="applyService"
                    v-if="canApply"
                  >
                    下发本服务的采集配置
                  </a-button>
                </a-tooltip>
              </a-space>
            </div>
            <a-alert v-if="applyStateError" type="error" show-icon class="apply-unmanaged config-state-error" message="配置状态读取失败" :description="applyStateError" />
            <a-alert
              v-if="hasSharedPathConflict"
              type="warning"
              show-icon
              class="apply-unmanaged"
              message="同一主机上的日志项展开为相同路径会阻止配置下发；请修正路径或停用重复日志项。"
            />
            <a-alert
              v-if="serviceCollectEnabled === false"
              type="warning"
              show-icon
              class="apply-unmanaged"
              :message="applyState?.summary?.drift
                ? '服务采集总开关已关闭，逐条的采集开关不生效。停采设置待下发；下发后 Filebeat 将热加载。'
                : '服务采集总开关已关闭，逐条的采集开关不生效。'"
            />
            <a-alert v-if="applyUnmanagedText" type="warning" show-icon class="apply-unmanaged" :message="applyUnmanagedText" />
            <div v-if="applyJob" class="apply-progress">
              <a-progress
                :percent="applyJobPercent"
                size="small"
                :status="applyJob.is_running ? 'active' : (applyJob.failed_count ? 'exception' : 'success')"
              />
              <div class="field-hint">
                下发作业 #{{ applyJob.id }}：共 {{ applyJob.total_count }} 台，成功 {{ applyJob.success_count }}，
                失败 {{ applyJob.failed_count }}，待处理 {{ applyJob.pending_count }}。
                <span v-if="!applyJob.is_running">{{ applyJob.message || '作业已结束' }}</span>
                <span v-if="!applyJob.is_running && applyJob.success_count">成功主机的配置已落盘，由 Filebeat 热加载。</span>
              </div>
              <a-alert v-if="applyFailureText" type="error" show-icon message="下发失败详情" class="apply-failure-details" :description="applyFailureText" />
              <FilebeatMainConfigLink v-if="applyFailureText" />
            </div>
            <!-- 批量操作栏：勾选日志后出现。日志定义多了以后"逐行点开关/档位/过滤"是主要的体力活，
                 这里让同一件事一次作用到勾选的多行上；每一行提交的仍是它自己的完整覆盖值
                 （见 runBatchOverrides），所以批量不会把别的列带歪。 -->
            <div v-if="selectedLogKeys.length" class="batch-bar">
              <span class="batch-count">已选 {{ selectedLogKeys.length }} 条日志</span>
              <a-space :size="8" wrap>
                <a-tooltip title="把勾选的日志全部恢复为「采集」（等于清掉逐条的停止采集覆盖值）。" placement="top">
                  <a-button
                    size="small"
                    :loading="batchAction === 'collect-on'"
                    :disabled="Boolean(batchAction) && batchAction !== 'collect-on'"
                    @click="batchSetCollection(true)"
                    v-if="canEditConfig"
                  >
                    打开采集
                  </a-button>
                </a-tooltip>
                <a-tooltip title="让勾选的日志全部停止采集（逐条写覆盖值，同一模板下的其他服务不受影响）。" placement="top">
                  <a-button
                    size="small"
                    danger
                    ghost
                    :loading="batchAction === 'collect-off'"
                    :disabled="Boolean(batchAction) && batchAction !== 'collect-off'"
                    @click="batchSetCollection(false)"
                    v-if="canEditConfig"
                  >
                    停止采集
                  </a-button>
                </a-tooltip>
                <a-button v-if="canEditConfig" size="small" :disabled="Boolean(batchAction)" @click="openBatchTier">设置保留档位</a-button>
                <a-button v-if="canEditConfig" size="small" :disabled="Boolean(batchAction)" @click="openBatchFilter">设置采集过滤</a-button>
                <a-tooltip title="对勾选的每一条日志按同一次认证依据逐一认证（逐条走主机取样例，慢但真实）；没挂解析规则的日志会被跳过。" placement="top">
                  <a-button v-if="canEditConfig" size="small" :disabled="Boolean(batchAction)" @click="openBatchVerify">格式认证</a-button>
                </a-tooltip>
                <a-button size="small" type="text" @click="clearLogSelection">取消选择</a-button>
              </a-space>
            </div>
            <div class="config-filters">
              <label class="config-filter-field">
                <span>日志名称</span>
                <a-input v-model:value="configFilters.name" allow-clear placeholder="筛选日志名称" />
              </label>
              <label class="config-filter-field config-filter-path">
                <span>路径</span>
                <a-input v-model:value="configFilters.path" allow-clear placeholder="筛选路径或已展开文件" />
              </label>
              <div class="config-filter-actions">
                <a-checkbox v-model:checked="matchRealFiles">匹配真实文件</a-checkbox>
                <a-button :loading="fileSearchLoading" :disabled="!matchRealFiles || !configFilters.path.trim() || configLoading" @click="searchRealFiles">
                  <SearchOutlined />
                  搜索真实文件
                </a-button>
                <a-button v-if="fileSearchLoading" @click="cancelFileSearch"><CloseOutlined />取消</a-button>
                <span v-if="fileSearchTotal" class="field-hint">{{ fileSearchCancelled ? '已取消' : '已查询' }} {{ fileSearchDone }} / {{ fileSearchTotal }} 条</span>
                <span class="field-hint">{{ visibleLogRows.length }} / {{ logRows.length }} 条</span>
              </div>
            </div>
            <a-alert v-if="fileSearchErrors.length" type="warning" show-icon class="apply-unmanaged">
              <template #message>
                <div v-for="(error, index) in fileSearchErrors" :key="index">{{ error }}</div>
              </template>
            </a-alert>
            <a-table
              :columns="configColumns"
              :data-source="visibleLogRows"
              :loading="configLoading"
              :pagination="false"
              row-key="log_definition"
              :row-selection="configRowSelection"
              size="small"
              :locale="tableLocale"
              :scroll="{ x: 2000 }"
            >
              <template #headerCell="{ column }">
                <template v-if="column.key === 'resolved_path'">
                  路径
                  <a-tooltip :title="showResolvedPath ? '当前显示：解析后的路径（模板默认值 + 服务覆盖）。切回原始可看模板里的路径模式' : '当前显示：模板里的路径模式（原始 ${宏}）。切到解析后可看能展开的部分'" placement="top">
                    <a-switch
                      v-model:checked="showResolvedPath"
                      size="small"
                      checked-children="解析后"
                      un-checked-children="原始"
                      class="path-toggle"
                    />
                  </a-tooltip>
                </template>
                <template v-else>{{ column.title }}</template>
              </template>
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'resolved_path'">
                  <a-tooltip :title="PATH_MACRO_HINT" placement="top">
                    <code>{{ pathCellValue(record, showResolvedPath) }}</code>
                    <!-- 解析后仍留着的宏是**实例级**的（服务这一层拿不到），显式标出来、不猜值。 -->
                    <a-tag
                      v-if="showResolvedPath && unexpandedMacros(record.resolved_path).length"
                      color="orange"
                      class="path-macro-tag"
                    >
                      {{ unexpandedMacros(record.resolved_path).join(' ') }} 实例上展开
                    </a-tag>
                  </a-tooltip>
                  <!-- 含通配的路径按需展开成主机上的真实文件清单（逐台调 agent，不进首屏）。 -->
                  <LogGlobPreview
                    v-if="showResolvedPath && !unexpandedMacros(record.resolved_path).length && hasGlobMeta(record.resolved_path)"
                    :service-id="serviceId"
                    :log-definition-id="record.log_definition"
                    :cached-result="globResults[record.log_definition]"
                    :load-result="loadGlobResult"
                  />
                </template>
                <template v-else-if="column.key === 'carrying_hosts'">
                  <span v-if="applyStateLoading" class="apply-muted">正在读取主机信息…</span>
                  <a-tooltip v-else-if="!record.tier_code?.trim()" title="该日志的有效保留档位为空或未启用，请设置日志档位或补选服务默认档位" placement="top">
                    <span class="apply-error">配置状态读取失败</span>
                  </a-tooltip>
                  <a-tooltip v-else-if="carryingHostsSummary" :title="carryingHostsTooltip" placement="top">
                    <span>{{ carryingHostsSummary }}</span>
                  </a-tooltip>
                  <a-tooltip v-else-if="applyStateError" :title="applyStateError" placement="top">
                    <span class="apply-error">配置状态读取失败</span>
                  </a-tooltip>
                  <span v-else class="apply-muted">未绑定部署实例</span>
                </template>
                <template v-else-if="column.key === 'processing_rule'">
                  <span :class="{ 'log-rule-missing': !record.template_processing_rule_id }">
                    {{ record.template_processing_rule_name || '未配置（不会采集）' }}
                  </span>
                </template>
                <template v-else-if="column.key === 'collection_enabled'">
                  <!-- 默认采：只有"关"才落库（覆盖值 false），显式 true 与无覆盖等价——
                       与后端渲染的 COALESCE(collection_enabled, TRUE) 同一口径。改动只影响这条日志。 -->
                  <a-tooltip :title="`关闭表示本服务不再采集这条日志（同一模板下其他服务不受影响）。${pendingHint}`" placement="top">
                    <a-switch
                      :checked="isLogCollected(record)"
                      :disabled="!canEditConfig"
                      :loading="Boolean(savingRows[record.log_definition])"
                      checked-children="采"
                      un-checked-children="不采"
                      @change="(checked) => confirmLogCollectChange(record, checked)"
                    />
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'format_state'">
                  <a-tooltip :title="formatStateTooltip(record)" placement="top">
                    <a-tag :color="FORMAT_STATE_COLOR[record.format_state] || 'default'">
                      {{ FORMAT_STATE_LABEL[record.format_state] || '待认证' }}
                    </a-tag>
                    <span v-if="record.format_total">{{ record.format_passed }}/{{ record.format_total }} 实例</span>
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'format_action'">
                  <a-tooltip :title="formatActionTooltip(record, serviceId)" placement="top">
                    <a-button
                      v-if="canEditConfig"
                      type="link"
                      size="small"
                      :disabled="!canVerifyLogFormat(record, serviceId)"
                      @click="openVerifyDialog(record)"
                    >
                      重新认证
                    </a-button>
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'retention_tier'">
                  <!-- 档位决定写入哪个 data stream：改档位会写新流，旧流按原档位保留到期、不迁移数据。
                       tooltip 里给出**当前生效**的档位："继承"到底是多少天，不该让人自己去别处对。 -->
                  <a-tooltip :title="`改档位会写入新流（旧流停止写入、按原档位保留到期，不迁移数据）。当前生效：${effectiveTierLabel(record)}。${pendingHint}`" placement="top">
                    <a-select
                      :value="record.retention_tier ?? null"
                      :disabled="!canEditConfig"
                      :options="tierOptionsForRow(record)"
                      :loading="Boolean(savingRows[record.log_definition])"
                      :get-popup-container="getPopupContainer"
                      size="small"
                      style="min-width: 140px"
                      @update:value="(value) => confirmTierChange(record, value)"
                    />
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'filter_include'">
                  <!-- 三态：null 继承模板 / 0 不过滤 / >0 指定规则。选项按方向过滤，
                       白名单不会出现在排除槽里（反着用会只采到噪声）。 -->
                  <a-tooltip
                    :title="`只保留匹配的记录（白名单）。${pendingHint} 被滤掉的日志不会进 ES、也补不回来。`"
                    placement="top"
                  >
                    <a-select
                      :value="record.collection_filter_rule_id ?? null"
                      :disabled="!canEditConfig"
                      :options="filterOptionsForRow(record, 'include')"
                      :loading="Boolean(savingRows[record.log_definition])"
                      :get-popup-container="getPopupContainer"
                      :virtual="false"
                      size="small"
                      style="min-width: 160px"
                      @update:value="(value) => confirmFilterChange(record, 'include', value)"
                    />
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'filter_exclude'">
                  <a-tooltip
                    :title="`丢掉匹配的记录（黑名单，先保留后排除）。${pendingHint} 被滤掉的日志不会进 ES、也补不回来。`"
                    placement="top"
                  >
                    <a-select
                      :value="record.collection_exclude_filter_rule_id ?? null"
                      :disabled="!canEditConfig"
                      :options="filterOptionsForRow(record, 'exclude')"
                      :loading="Boolean(savingRows[record.log_definition])"
                      :get-popup-container="getPopupContainer"
                      :virtual="false"
                      size="small"
                      style="min-width: 160px"
                      @update:value="(value) => confirmFilterChange(record, 'exclude', value)"
                    />
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'extra_processors'">
                  <a-tooltip
                    v-if="canEditConfig"
                    title="按条件丢弃整条日志（解析入库前，仅本服务生效）。为空 = 不丢弃。"
                    placement="top"
                  >
                    <a-button
                      size="small"
                      :danger="extraProcessorsEnabled(record)"
                      @click="openExtraProcessors(record)"
                    >
                      编辑{{ extraProcessorsEnabled(record) ? '（已配置）' : '' }}
                    </a-button>
                  </a-tooltip>
                  <template v-else>
                    <ViewRecordButton @click="openExtraProcessors(record)" />
                    <span v-if="extraProcessorsEnabled(record)">（已配置）</span>
                  </template>
                </template>
                <template v-else-if="column.key === 'data_stream'"><code>{{ record.data_stream }}</code></template>
              </template>
            </a-table>
              <a-alert
              type="info"
              show-icon
              class="apply-unmanaged"
              message="这一页怎么保存、怎么生效"
            >
              <template #description>
                <div>① <b>每处改动都先确认一次，确认后即时入库</b>：采集总开关、逐条采集开关、保留档位、采集过滤都走同一套
                  （确认框里写清这一处的后果）；这一页没有"保存"按钮，改完页头的"待下发"计数会立刻变。</div>
                <div>② <b>入库 ≠ 生效</b>：还要点页头「<b>下发本服务的采集配置</b>」才写到主机上（采集侧的事，绕不过）。
                  不确定要改什么就先点旁边的「<b>查看配置差异</b>」，逐文件看这次下发会新增/修改/删除哪些片段。</div>
                <div>③ <b>只读的两列来自模板</b>：日志名称、路径、处理规则都跟着部署模板走，要改去「部署模板 → 路径与文件 → 日志」；
                  格式认证是**动作**不是配置，走每行的「发起认证」弹窗。</div>
              </template>
            </a-alert>
            <div class="field-hint">
              这里的路径与解析规则来自部署模板的日志定义（同一模板下所有服务共用同一份规则）；
              采集开关、保留档位、格式认证按 (服务 × 日志定义) 单独配置，改完立即生效于配置（**需要
              重新下发采集配置才在主机上生效**，下发入口在「日志采集」页）。每次改动只作用于这一条日志，
              不会影响同服务其他日志的覆盖值。
              <br />
              采集过滤（保留/排除）随时可改，但**改完必须重新下发采集配置才在主机上生效**；
              被过滤掉的记录在采集侧就丢掉了，ES 里查不到、也补不回来——白名单（保留）写窄之前先用
              「日志处理规则 → 采集过滤规则」里的试算确认一遍。
              <br />
              「所在主机」是该服务的承载主机（主机实例名 + IP）：路径里的宏在每台主机上各自展开，
              所以同一份日志定义在这些机器上落到各自的绝对路径；标注「未纳管」的主机还没纳管日志采集，
              配置下发不到它们（详见「日志采集」页）。
            </div>
          </template>
        </a-tab-pane>

        <a-tab-pane key="storage" :tab="serviceId ? '本服务水位' : '存储水位'">
          <template v-if="applyStateError && !storageRows.length && !storageLoading"></template>
          <!-- 顶部：集群 + 数据时间。水位是"某个集群在某个时刻的快照"，不给这两项就没法解读。 -->
          <div class="apply-bar">
            <div class="apply-summary">
              <span v-if="storageCluster">集群：<code>{{ storageCluster.index_prefix }}</code></span>
              <span v-if="storageGeneratedAt" class="apply-muted">数据时间：{{ storageGeneratedAt }}</span>
            </div>
            <a-button size="small" :loading="storageLoading" @click="loadStorage()">
              <ReloadOutlined />
              <span>&nbsp;刷新水位</span>
            </a-button>
          </div>
          <a-alert v-if="storageError" type="error" show-icon :message="storageError" />

          <!-- 统计：全局口径（不随树选中而变），所以未选服务时也有内容可看。 -->
          <a-row v-if="storageSummary" :gutter="8" style="margin-bottom: 12px">
            <a-col :span="6"><a-statistic title="data stream 数" :value="storageSummary.streams" /></a-col>
            <a-col :span="6"><a-statistic title="总文档数" :value="storageSummary.docs" /></a-col>
            <a-col :span="6">
              <a-statistic title="总占用" :value="formatBytes(storageSummary.bytes)">
                <template #suffix>
                  <span class="apply-muted" style="font-size: 12px">
                    (活跃 {{ formatBytes(storageSummary.activeBytes) }}
                    <template v-if="storageSummary.historicalStreams">
                      / 历史 {{ formatBytes(storageSummary.historicalBytes) }}
                    </template>)
                  </span>
                </template>
              </a-statistic>
            </a-col>
            <a-col :span="6">
              <a-statistic title="健康异常流" :value="storageSummary.unhealthy">
                <template #suffix>
                  <a-tooltip title="health 不是 green 的 data stream（副本未分配/节点离线等），与容量无关但会影响可用性。">
                    <span class="apply-muted" style="font-size: 12px">非 green</span>
                  </a-tooltip>
                </template>
              </a-statistic>
            </a-col>
          </a-row>

          <!-- 节点磁盘水位：集群级、与选没选服务无关。盘满了是"还能不能再写"的问题，
               比任何单条流的信息都紧急，所以放在流明细之前。 -->
          <template v-if="storageAllocation.length || storageAllocError">
            <div class="storage-section-title">Elasticsearch 节点磁盘</div>
            <a-table
              size="small"
              row-key="node"
              :columns="allocationColumns"
              :data-source="storageAllocation"
              :pagination="false"
              :locale="tableLocale"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'disk.used'">{{ formatBytes(record['disk.used']) }}</template>
                <template v-else-if="column.key === 'disk.total'">{{ formatBytes(record['disk.total']) }}</template>
                <template v-else-if="column.key === 'disk.percent'">
                  <a-tag :color="Number(record['disk.percent']) >= 85 ? 'red' : (Number(record['disk.percent']) >= 70 ? 'orange' : 'green')">
                    {{ record['disk.percent'] }}%
                  </a-tag>
                </template>
              </template>
            </a-table>
            <div v-if="storageAllocError" class="apply-error field-hint">磁盘水位获取失败：{{ storageAllocError }}</div>
            <div class="field-hint" style="margin-bottom: 12px">分片数只统计本平台前缀（<code>{{ storageCluster?.index_prefix }}</code>）下的索引。</div>
          </template>

          <!-- 服务级：状态里的"历史档位"判定依赖"本服务当前生效档位"，所以只有选中服务时才有。 -->
          <!-- 容量视角：按当前层级的下一层聚合占用（全部→项目、项目→业务系统…），
               降序 + 占比，便于回答"哪个项目/业务系统最占盘"。 -->
          <template v-if="storageGroups.length">
            <div class="storage-section-title">按{{ groupDimension.label }}统计（占用降序）</div>
            <a-row :gutter="12">
              <a-col :span="storagePieOption ? 14 : 24">
                <a-table
              size="small"
              row-key="name"
              :columns="groupColumns"
              :data-source="storageGroups"
              :pagination="false"
              :locale="tableLocale"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'name'">
                  {{ record.name }}
                  <a-tooltip v-if="!record.streams" title="这一层已配置，但没有任何 data stream（可能是还没建服务、日志定义被删，或维度已停用）。">
                    <a-tag>无日志</a-tag>
                  </a-tooltip>
                  <a-tooltip v-else-if="record.extra" title="有 data stream 用到了这个编码，但它不在启用的维度表里（维度被停用或删除后的遗留流）。">
                    <a-tag color="orange">维度已停用</a-tag>
                  </a-tooltip>
                </template>
                <template v-else-if="column.key === 'docs'">{{ Number(record.docs || 0).toLocaleString() }}</template>
                <template v-else-if="column.key === 'bytes'">{{ formatBytes(record.bytes) }}</template>
                <template v-else-if="column.key === 'historicalBytes'">
                  <span v-if="record.historicalBytes">
                    {{ formatBytes(record.historicalBytes) }}（{{ record.historicalStreams }} 条）
                  </span>
                  <span v-else class="apply-muted">-</span>
                </template>
                <template v-else-if="column.key === 'share'">
                  <a-progress :percent="record.share" size="small" style="max-width: 150px" />
                </template>
                </template>
              </a-table>
              </a-col>
              <a-col v-if="storagePieOption" :span="10">
                <StorageUsagePie ref="storagePieRef" :option="storagePieOption" />
              </a-col>
            </a-row>
          </template>

          <div v-if="serviceId" class="storage-section-title">本服务的 data stream</div>
          <div v-else class="storage-section-title">
            全部 data stream（左侧选择逻辑服务可只看该服务；选项目/业务系统/环境可只看该范围）
          </div>
          <a-alert
            type="info"
            show-icon
            class="apply-unmanaged"
            message="档位容量使用率 = 主分片占用 ÷ 档位参考容量（每天写入量 × 保留期）。这是容量规划参考，不是硬配额；超过 100% 不代表磁盘已满，也不会自动停止写入。参考容量按当前档位参数计算，历史流不计入当前流的预算；真实磁盘压力请看上方节点磁盘。"
          />
          <a-alert
            type="info"
            show-icon
            class="apply-unmanaged"
            message="非当前档位自动回收：主机配置已同步后，空流自动删除；有日志的旧流按原流的 ILM 保留策略到期后删除整个数据流及底层索引。系统每 10 分钟检查，离线、未同步或归属不明时暂缓。"
          />
          <a-input-search
            v-model:value="storageKeyword"
            class="storage-stream-search"
            placeholder="搜索 data stream / 服务 / 档位"
            allow-clear
          />
          <a-alert
            v-if="!serviceId && unrecognizedStreams.length"
            type="warning"
            show-icon
            class="apply-unmanaged"
            :message="`有 ${unrecognizedStreams.length} 条 data stream 无法按 <前缀>-<项目>-<业务系统>-<环境>-<逻辑服务>-<档位> 解析（可能为手工创建或维度已删除），它们不归属任何服务。`"
          />
          <a-table
            :columns="storageColumns"
            :data-source="visibleStorageRows"
            :loading="storageLoading"
            :pagination="storagePagination"
            row-key="name"
            size="small"
            :locale="tableLocale"
            :scroll="{ x: 1800 }"
            :expanded-row-keys="expandedRowKeys"
            :show-expand-column="false"
            @change="handleStorageTableChange"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'owner'">
                <a-tag v-if="record.shared_source_id" color="purple">共享源 #{{ record.shared_source_id }}</a-tag>
                <a-tag v-else-if="record.recognized" color="blue">{{ record.service }}</a-tag>
                <a-tag v-else color="orange">未识别</a-tag>
              </template>
              <template v-else-if="column.key === 'bytes'">{{ formatBytes(record.bytes) }}</template>
              <template v-else-if="column.key === 'primary_bytes'">
                {{ record.primary_bytes == null ? '未知' : formatBytes(record.primary_bytes) }}
              </template>
              <template v-else-if="column.key === 'tier_capacity_bytes'">
                <template v-if="record.tier_capacity_bytes != null">{{ formatBytes(record.tier_capacity_bytes) }}</template>
                <a-tooltip v-else :title="tierCapacityUnavailableReason(record)" placement="top">
                  <span class="apply-muted">无法计算</span>
                </a-tooltip>
              </template>
              <template v-else-if="column.key === 'tier_usage_percent'">
                <template v-if="record.tier_usage_percent != null">
                  <div class="tier-capacity-usage">
                    <a-progress
                      :percent="Math.min(record.tier_usage_percent, 100)"
                      :show-info="false"
                      :status="record.tier_usage_percent >= 100 ? 'exception' : 'normal'"
                      size="small"
                      style="width: 100px"
                    />
                    <span>{{ record.tier_usage_percent.toFixed(1) }}%</span>
                  </div>
                  <div v-if="record.historical" class="field-hint">历史流 · 当前参数参考</div>
                </template>
                <a-tooltip v-else :title="tierCapacityUnavailableReason(record)" placement="top">
                  <span class="apply-muted">无法计算</span>
                </a-tooltip>
              </template>
              <template v-else-if="column.key === 'docs'">{{ Number(record.docs || 0).toLocaleString() }}</template>
              <template v-else-if="column.key === 'ilm_state'">
                <a-tag :color="ilmStateColor(record.ilm_state)">{{ ilmStateLabel(record.ilm_state) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'collect_state'">
                <a-tag v-if="record.recognized && !record.tier" color="red">档位缺失</a-tag>
                <template v-else-if="isHistoricalTier(record)">
                  <a-tooltip title="该档位不在当前配置中。系统确认主机在线且配置已同步后，自动删除空流；有日志的旧流按原流 ILM 保留策略到期回收。离线、未同步、归属不明或保留策略异常时暂缓，并在后台记录原因。" placement="top">
                    <a-tag color="default">非当前档位</a-tag>
                  </a-tooltip>
                </template>
                <a-tooltip v-else-if="serviceCollectState(record)" :title="collectStateTooltip()" placement="top">
                  <a-tag color="orange">{{ serviceCollectState(record) }}</a-tag>
                </a-tooltip>
                <a-tag v-else-if="record.recognized" color="green">当前配置</a-tag>
                <span v-else>-</span>
              </template>
              <template v-else-if="column.key === 'backing'">
                <a-button type="link" size="small" @click="toggleBackingIndices(record)">
                  {{ (record.backing_indices || []).length }} 个{{ expandedStream?.name === record.name ? '（收起）' : '' }}
                </a-button>
              </template>
              <template v-else-if="column.key === 'actions'">
                <template v-if="canSwitchStreamTier(record)">
                  <a-tooltip title="把这条日志的档位改回该档位，写入会继续进入这条流（不会新建）；改完需要重新下发才在主机上生效。" placement="top">
                    <a-button type="link" size="small" @click="openSwitchTier(record)">切回该档位</a-button>
                  </a-tooltip>
                </template>
                <a-tooltip v-if="canCleanupStream(record)" :title="streamCleanupTooltip(record)" placement="top">
                  <a-button
                    type="link"
                    size="small"
                    danger
                    @click="cleanupStream(record)"
                  >
                    <!-- 文案统一成「清理数据」：历史档位流与在写的流**是同一个动作**（都按流删文档），
                         只是后果不同（在写的流删完还会继续写入）——差别放在 tooltip 里讲，
                         不给同一个动作起两个名字。 -->
                    清理数据
                  </a-button>
                </a-tooltip>
                <span v-if="!canCleanupStream(record) && !canSwitchStreamTier(record)" class="apply-muted">-</span>
              </template>
            </template>
            <!-- 后备索引直接展开在点击的那条流下面（真实磁盘占用的最细粒度，一个流由多个
                 backing index 组成）。用可展开行而不是表格下方的一块：流列表可能很长，
                 下方那块会被淹没，用户以为"点了没反应"。 -->
            <template #expandedRowRender="{ record }">
              <div class="backing-indices">
                <div class="backing-indices__title">
                  {{ record.name }} 的后备索引（真实磁盘占用的最细粒度）
                </div>
                <a-table
                  size="small"
                  row-key="index"
                  :columns="backingColumns"
                  :data-source="record.backing_indices || []"
                  :pagination="false"
                  :locale="tableLocale"
                >
                  <template #bodyCell="{ column: backingColumn, record: backingRow }">
                    <template v-if="backingColumn.key === 'bytes'">{{ formatBytes(backingRow.bytes) }}</template>
                    <template v-else-if="backingColumn.key === 'docs'">{{ Number(backingRow.docs || 0).toLocaleString() }}</template>
                    <template v-else-if="backingColumn.key === 'ilm_state'">
                      <a-tag :color="ilmStateColor(backingRow.ilm_state)">{{ ilmStateLabel(backingRow.ilm_state) }}</a-tag>
                    </template>
                  </template>
                </a-table>
              </div>
            </template>
          </a-table>

              <!-- 清理弹窗：与「日志查询」原来的清理入口合并成一个（见 LogCleanupDialog）。 -->
          <LogCleanupDialog v-model:open="cleanupOpen" :scope="cleanupScope" @cleaned="loadStorage" />

          <div class="field-hint">
            只含按新命名（<code>前缀-项目-业务系统-环境-服务-档位</code>）能识别到服务归属的流；
            未识别流标在上方提示里（它们不归属任何服务，也不受本页的按服务收窄影响）。
            <b>改档位会留下历史流</b>：旧流停止写入、按原档位保留到期（不迁移数据），所以这里可能同时
            出现当前档位与历史档位的流——历史流标为「历史档位（已停写）」，它占的磁盘仍算在本服务头上。
            水位是流级真实磁盘占用，查询对集群有成本，因此只在切到本 tab 或手动刷新时取一次。
          </div>
        </a-tab-pane>
      </a-tabs>
      <!-- 切回历史档位：要改的是"哪条日志的档位"，而一条流可能对应多条日志（同档位共享一条流），
           所以让用户勾选，逐条按行提交（每条一次请求，各自独立）。 -->
      <a-modal
        :open="switchTierOpen"
        :title="`切回档位：${switchTierTarget?.tier || ''}`"
        :width="520"
        :confirm-loading="switchTierSaving"
        ok-text="切换"
        cancel-text="取消"
        @ok="submitSwitchTier"
        @cancel="switchTierOpen = false"
      >
        <div class="field-hint">
          这条流按 <b>{{ switchTierTarget?.tier }}</b> 档位保留数据。切回该档位后，写入会继续进入这条流，
          不会新建一条空流；改完需要重新下发采集配置才在主机上生效。
        </div>
        <a-checkbox-group v-model:value="switchTierSelected" class="switch-tier-list">
          <a-checkbox v-for="row in switchTierCandidates" :key="row.log_definition" :value="row.log_definition">
            {{ row.name }}（当前档位：{{ tierNameByCode(row.tier_code) || '未知' }}）
          </a-checkbox>
        </a-checkbox-group>
        <div v-if="!switchTierCandidates.length" class="field-hint">本服务的日志已经都在这个档位上了。</div>
      </a-modal>
      <!-- 批量改档位 / 批量改采集过滤：勾的是"哪几条"（在表格里），弹窗只问"改成什么"。
           弹窗的确定按钮就是确认点，不再叠一层确认框（与「切回该档位」同一节奏）。 -->
      <a-modal
        :open="batchTierOpen"
        title="批量设置保留档位"
        :width="520"
        :confirm-loading="batchAction === 'tier'"
        :ok-text="`应用到 ${batchTargetCount} 条`"
        cancel-text="取消"
        @ok="submitBatchTier"
        @cancel="batchTierOpen = false"
      >
        <a-select
          :value="batchTierValue"
          :options="[{ label: inheritedTierLabel(), value: null }, ...retentionTierOptions]"
          :get-popup-container="getPopupContainer"
          style="width: 100%"
          @update:value="(value) => batchTierValue = value"
        />
        <div class="field-hint">
          将对勾选的 <b>{{ batchTargetCount }}</b> 条日志生效，档位改为
          <b>{{ batchTierLabel }}</b>。<br />
          改档位会写入**新的 data stream**：旧流停止写入，按原档位保留到期后由 ILM 删除，**不迁移数据**。
          数据不会立刻消失，但同一份日志会短暂出现两条流（这正是水位页里"历史档位"的来源）。
        </div>
      </a-modal>
      <a-modal
        :open="batchFilterOpen"
        title="批量设置采集过滤"
        :width="560"
        :confirm-loading="batchAction === 'filter'"
        :ok-text="`应用到 ${batchTargetCount} 条`"
        cancel-text="取消"
        @ok="submitBatchFilter"
        @cancel="batchFilterOpen = false"
      >
        <a-form layout="vertical" class="batch-filter-form">
          <a-form-item label="过滤方向">
            <a-radio-group v-model:value="batchFilterForm.direction">
              <a-radio value="include">保留（白名单）</a-radio>
              <a-radio value="exclude">排除（黑名单）</a-radio>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="规则">
            <a-select
              :value="batchFilterForm.value"
              :options="batchFilterOptions"
              :get-popup-container="getPopupContainer"
              :virtual="false"
              style="width: 100%"
              @update:value="(value) => batchFilterForm.value = value"
            />
          </a-form-item>
        </a-form>
        <div class="field-hint">
          将对勾选的 <b>{{ batchTargetCount }}</b> 条日志生效。
          {{ FILTER_DIRECTIONS[batchFilterForm.direction].effect }}——过滤在**采集侧**发生，
          被滤掉的日志不会进 ES，事后无法补回；写窄白名单前先用「日志处理规则 → 采集过滤规则」里的试算确认一遍。
        </div>
      </a-modal>
      <!-- 条件丢弃（机制名"服务级后处理"）：解析之后、仅本服务生效的整条日志丢弃（包装 pipeline，
           见 saveExtraProcessors）。结构化模式 = 「满足 [全部/任一] 条件时丢弃整条日志」的条件行；
           认不出的存量配置（手写处理器）自动落高级模式原样编辑，不丢能力。 -->
      <a-modal
        v-model:open="extraDialog.open"
        :title="`按条件丢弃日志：${extraDialog.record?.name || ''}`"
        :width="720"
        :confirm-loading="extraDialog.saving"
        ok-text="保存"
        cancel-text="取消"
        @ok="saveExtraProcessors"
      >
        <template v-if="extraDialog.mode === 'card'">
          <a-alert type="warning" show-icon class="extra-drop-warning" message="满足条件时丢弃整条日志" />
          <div class="extra-condition-bar">
            <span>满足以下</span>
            <a-select
              :disabled="!canEditConfig"
              v-model:value="extraDialog.logic"
              :options="[{ value: 'all', label: '全部' }, { value: 'any', label: '任一' }]"
              size="small"
              style="width: 90px"
              :get-popup-container="getPopupContainer"
            />
            <span>条件时丢弃（<b>不进 Elasticsearch，不可恢复</b>）：</span>
          </div>
          <div v-if="!extraDialog.rows.length" class="field-hint">
            尚未配置任何条件，不启用丢弃。<span v-if="canEditConfig">点「添加条件」开始。</span>
          </div>
          <div v-for="(row, index) in extraDialog.rows" :key="index" class="extra-condition-row">
            <a-auto-complete
              :disabled="!canEditConfig"
              v-model:value="row.field"
              :options="extraFieldOptions"
              :filter-option="(input, option) => option.value.toLowerCase().includes(input.toLowerCase())"
              placeholder="字段，如 log_level"
              size="small"
              class="extra-field-input"
            />
            <a-select
              :disabled="!canEditConfig"
              v-model:value="row.op"
              :options="extraOperatorOptions"
              size="small"
              class="extra-op-input"
              :get-popup-container="getPopupContainer"
            />
            <a-input
              v-if="row.op !== 'exists' && row.op !== 'not_exists'"
              :disabled="!canEditConfig"
              v-model:value="row.value"
              placeholder="值"
              size="small"
              class="extra-value-input"
            />
            <span v-else class="field-hint extra-value-input">（无需值）</span>
            <a-button v-if="canEditConfig" size="small" type="text" danger @click="removeExtraRow(index)">
              <DeleteOutlined />
            </a-button>
          </div>
          <a-button v-if="canEditConfig" size="small" dashed block @click="addExtraRow">
            <PlusOutlined /><span>&nbsp;添加条件</span>
          </a-button>
          <div class="extra-preview">
            <div class="field-hint">{{ canEditConfig ? '保存后将写入：' : '当前处理器：' }}</div>
            <pre class="extra-preview-json">{{ extraCompiledPreview }}</pre>
          </div>
        </template>
        <template v-else>
          <a-alert
            type="info"
            show-icon
            class="extra-drop-warning"
            message="高级模式：当前处理器 JSON 含有条件表单不能表达的配置。"
          />
          <a-textarea
            :disabled="!canEditConfig"
            v-model:value="extraDialog.advancedText"
            :rows="12"
            class="extra-processors-editor"
            spellcheck="false"
            placeholder='[{"drop": {"if": "ctx?.log_level == \u0027ERROR\u0027"}}]'
          />
        </template>
        <div class="field-hint" style="margin-top: 8px;">
          丢弃在解析规则 pipeline <b>之后</b>执行，且<b>只有本服务</b>生效（平台生成包装 pipeline
          <code>&lt;解析规则名&gt;@s&lt;服务id&gt;</code>，本服务片段的 <code>pipeline:</code> 指向它，
          其他服务不受影响）。调试可在「日志处理规则 → 在线调试」带上同样条件做串联试算。
        </div>
        <template #footer>
          <a-button
            v-if="canEditConfig && extraDialog.mode === 'card'"
            size="small"
            type="text"
            style="float: left"
            @click="switchExtraToAdvanced"
          >
            切换到 JSON 高级模式
          </a-button>
          <a-button
            v-else-if="canEditConfig"
            size="small"
            type="text"
            style="float: left"
            @click="switchExtraToCard"
          >
            返回条件模式
          </a-button>
          <a-button @click="extraDialog.open = false">{{ canEditConfig ? '取消' : '关闭' }}</a-button>
          <a-button v-if="canEditConfig" type="primary" :loading="extraDialog.saving" @click="saveExtraProcessors">保存</a-button>
        </template>
      </a-modal>
      <!-- 配置差异：期望片段 vs 主机上已下发的 inputs.d（差异内容要读主机才有，库里只落指纹）。 -->
      <LogConfigDiffDialog
        :open="configDiffOpen"
        :loading="configDiffLoading"
        :error="configDiffError"
        :diff="configDiff"
        :target-id="configDiffTargetId"
        :host-options="configDiffHostOptions"
        :service-id="serviceId"
        :host-label="configDiffHostLabel"
        @update:open="configDiffOpen = $event"
        @change-host="selectConfigDiffHost"
        @reload="loadConfigDiff(configDiffTargetId)"
      />
      <LogFormatVerifyDialog
        :open="verifyDialogVisible"
        :service-id="serviceId"
        :target="verifyTarget"
        :targets="batchVerifyTargets"
        :deployment-options="verifyDeploymentOptions"
        @update:open="verifyDialogVisible = $event"
        @verified="loadLogConfig()"
      />
    </main>
  </ServiceTreeLayout>
</template>

<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import FilebeatMainConfigLink from '@/components/FilebeatMainConfigLink.vue'
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { checkPermission } from '@/directives/permission/permission'
// 服务配置仍由资产域管理；下发是日志采集执行，两者授权不能相互代替。
const canEditConfig = computed(() => checkPermission('assets:applications:update'))
const canViewFilebeat = computed(() => checkPermission('monitor:view') && checkPermission('monitor:log_collect:view'))
const canApply = computed(() => canViewFilebeat.value && checkPermission('monitor:log_collect:execute'))
import { message } from 'ant-design-vue'
import { ReloadOutlined, SearchOutlined, CloseOutlined, CloudUploadOutlined } from '@ant-design/icons-vue'
import { PlusOutlined, DeleteOutlined } from '@ant-design/icons-vue'
import { createPagination, tableLocale } from '@/util/tableStyle'
import { previewApplicationServiceLogGlob, getApplicationServiceLogConfig, getApplicationDeploymentList, batchSaveApplicationServiceLogSettings, getApplicationServiceLogStatusSummary, getBusinessEnvironmentList, getBusinessSystemList, getProjectList, getApplicationServiceList, saveApplicationServiceLogSetting, setApplicationServiceLogCollection } from '@/api/assets/application'
import { createLogBatchJob, applyLogTargetsForService, checkLogCollectionStatus, getLogTargetConfigDiff, getElasticsearchClusterList, getLogBatchJob, getLogCollectionFilterRules, getLogRetentionTiers, getLogStorageOverview, getServiceCollectionChain, getServiceLogConfigState } from '@/api/monitor'
import ServiceTree from '@/views/assets/application/components/ServiceTree.vue'
import ServiceTreeLayout from '@/components/ServiceTreeLayout.vue'
import LogQueryPanel from './LogQueryPanel.vue'
import LogLevelOverview from './LogLevelOverview.vue'
import LogConfigDiffDialog from './LogConfigDiffDialog.vue'
import LogCleanupDialog from '@/components/LogCleanupDialog.vue'
import LogFormatVerifyDialog from '@/components/LogFormatVerifyDialog.vue'
import { FORMAT_STATE_COLOR, FORMAT_STATE_LABEL, canVerifyLogFormat, formatActionTooltip, formatStateTooltip } from '@/util/logFormatState'
import { fetchAllPages } from '@/util/fetchAllPages'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { useServiceTreeLocation } from '@/util/serviceTreeLocation'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { DROP_FIELD_SUGGESTIONS, DROP_OPERATORS, compileDropRule, parseDropRule } from '@/util/logDropRules'
import { buildStorageUsagePieOption } from '@/util/storageUsagePie'
import { PATH_MACRO_HINT, pathCellValue, unexpandedMacros, hasGlobMeta } from '@/util/logPathMacro'
import { buildLevelMetrics, buildLevelRows, levelDimension, servicesUnderScope } from '@/util/logLevelOverview'
import LogGlobPreview from '@/components/LogGlobPreview.vue'
import StorageUsagePie from './StorageUsagePie.vue'

const queryPanelRef = ref(null)
const storagePieRef = ref(null)
function resizeCharts() {
  queryPanelRef.value?.resize()
  storagePieRef.value?.resize()
}

// 列标题与取值不能各说一套窗口。

// 「路径」列显示原始模式还是解析后的路径（解析后 = 模板默认值 + 服务覆盖；实例级宏仍留占位符）。
const showResolvedPath = ref(true)

// 树的选中 scope：服务节点与部署实例节点都带 applicationServiceId，所以两者都能用同一个服务上下文。
const scope = ref({ nodeType: 'all', nodeTitle: '全部业务' })
const serviceId = computed(() => scope.value?.applicationServiceId || null)

const showQueryTab = computed(() => scope.value.nodeType !== 'all')
const requestedTab = ref('query')
// 根节点只回退展示，不把默认查询改写成显式配置；下钻后仍可默认打开查询。
const activeTab = computed({
  get: () => !showQueryTab.value && requestedTab.value === 'query' ? 'config' : requestedTab.value,
  set: (tab) => { requestedTab.value = tab },
})
const { selectScope, syncLocation } = useServiceTreeLocation(scope, requestedTab, {
  panels: ['query', 'config', 'storage'], label: '日志中心',
})
const configLoading = ref(false)
const configError = ref('')
const logRows = ref([])
const deploymentRecords = ref([])
const retentionTierRecords = ref([])
const levelTierRecords = ref([])
const selectedTierNames = ref({})
const selectedFilterNames = ref({})

// 层级视图（非服务节点：全部/项目/业务系统/环境）的数据。**页面级只加载一份**：
// 「日志查询」和「日志配置」两个 tab 看的是同一批服务的同一组数字，各拉一遍必然出现
// "查询 tab 说 3 条未认证、配置 tab 说 4 条"这种没人敢信的情况。
const levelProjects = ref([])
const levelBusinessSystems = ref([])
const levelServices = ref([])
// 服务 id → 日志状态汇总（后端 log-status-summary 的 items）。
const levelStatusByService = ref({})
// 配置态没算出来时的原因（后端 pending_error）：界面据此把该列显示成"-"。
const levelPendingError = ref('')
const levelLoading = ref(false)

const storageLoading = ref(false)
const storageError = ref('')
const storageRows = ref([])
const storagePagination = reactive(createPagination(0, 50, { pageSizeOptions: ['50', '100', '200'] }))
// 水位是"集群 + 时刻"的快照：把集群前缀与数据时间一起存下来，不展示就没法解读这些数字。
const storageCluster = ref(null)
const storageGeneratedAt = ref('')
const storageAllocation = ref([])
const storageAllocError = ref('')
const storageDims = ref({ projects: [], business_systems: [], environments: [] })
// 展开后备索引的那条流（旧页的「后备索引」按钮，真实磁盘占用的最细粒度）。
const expandedStream = ref(null)
// 可控的可展开行：只展开 expandedStream 对应的那一条（展开内容直接渲染在该行下面）。
const expandedRowKeys = computed(() => (expandedStream.value ? [expandedStream.value.name] : []))
// data stream 列表的关键字过滤（流名/服务/项目/环境/业务系统/档位，客户端过滤）。
const storageKeyword = ref('')

const verifyDialogVisible = ref(false)
const verifyTarget = ref(null)
// 批量认证的目标（勾选的那几行）。与 verifyTarget 二者只传一个：都传会让"认证几条"说不清。
const batchVerifyTargets = ref([])
// 本服务下发：聚合状态 + 批量作业进度（作业在服务端，页面只是它的视图，刷新后按 id 继续看）。
// 服务级采集总开关（来自 log-config 响应，与逐条开关是两层）。
// **三态**：null = 还没读到。初值取 false 会让"点开服务、配置还没回来"的那一瞬间按
// "总开关已关闭"渲染，闪出一条黄色警告再消失（用户看到的就是这个）。
const serviceCollectEnabled = ref(null)
// 本服务编码（响应顶层）：水位查询用它，不依赖 logs 是否为空。
const serviceCodeRef = ref('')
// 配置差异弹窗（「查看配置差异」）：期望片段 vs 主机上已下发的 inputs.d。
const configDiffOpen = ref(false)
const configDiffLoading = ref(false)
const configDiffError = ref('')
const configDiff = ref(null)
const configDiffTargetId = ref(null)
// 本服务的**默认保留档位**（响应顶层）：界面上的"继承服务默认（…）"要用它把默认写清；
// null 表示旧记录尚未补选，不能作为有效采集配置下发。
const serviceDefaultTierId = ref(null)
const savingServiceCollect = ref(false)
const applyState = ref(null)
const applyStateLoading = ref(false)
const applyStateError = ref('')
const hasSharedPathConflict = computed(() => applyStateError.value.includes('同一主机上展开成同一路径'))
const applying = ref(false)
const scopeApplyLoading = ref(false)
const scopeApplyOpen = ref(false)
const scopeApplyTitle = ref('')
const scopeApplyServices = ref([])
const scopeApplyTargets = ref([])
const scopeApplyUnmanaged = ref([])
let scopeApplyGeneration = 0
watch(scope, () => {
  scopeApplyGeneration += 1
  scopeApplyOpen.value = false
}, { deep: true, flush: 'sync' })
const applyJob = ref(null)
// 历史流的两个动作：切回该档位（逐条改档位）/ 清理数据（按流删文档）。
const switchTierOpen = ref(false)
const switchTierTarget = ref(null)
const switchTierSelected = ref([])
const switchTierSaving = ref(false)
// 清理弹窗（共享组件）的状态：scope 决定"清哪个服务的哪条流"还是"清哪条未识别流"。
const cleanupOpen = ref(false)
const cleanupScope = ref(null)
let applyJobTimer = null
let applyPollGeneration = 0
let activeApplyJobId = null
const APPLY_POLL_INTERVAL = 3000
// 按行保存中的标记：log_definition -> true（控件显示 loading 并防重复提交）。
const savingRows = reactive({})
// 批量操作：勾选的行按 log_definition 存（与表格 row-key 同一个键）。
const selectedLogKeys = ref([])
// 正在执行的批量动作（'' = 空闲）：按钮各自 loading，同一批不会被点两次。
const batchAction = ref('')
const batchTierOpen = ref(false)
const batchTierValue = ref(null)
// 打开弹窗那一刻勾选了几条：提交成功后勾选会清空，弹窗里的"应用到 N 条"不能跟着掉成 0。
const batchTargetCount = ref(0)
const batchFilterOpen = ref(false)
const batchFilterForm = reactive({ direction: 'include', value: null })
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)

const configFilters = reactive({ name: '', path: '' })
const globResults = ref({})
const matchRealFiles = ref(true)
const fileSearchCancelled = ref(false)
const fileSearchLoading = ref(false)
const fileSearchDone = ref(0)
const fileSearchTotal = ref(0)
const fileSearchErrors = ref([])
let globGeneration = 0
const globRequests = new Map()

function cancelFileSearch() {
  // 已发送到 agent 的读取无法撤回；使旧批次失效，阻止后续请求和迟到结果写回。
  globGeneration += 1
  globRequests.clear()
  fileSearchCancelled.value = fileSearchLoading.value
  fileSearchLoading.value = false
}

watch(matchRealFiles, (enabled) => {
  if (!enabled) cancelFileSearch()
}, { flush: 'sync' })

function resetGlobResults() {
  globGeneration += 1
  globResults.value = {}
  globRequests.clear()
  fileSearchCancelled.value = false
  matchRealFiles.value = true
  fileSearchLoading.value = false
  fileSearchDone.value = 0
  fileSearchTotal.value = 0
  fileSearchErrors.value = []
}

async function loadGlobResult(logDefinitionId) {
  if (globResults.value[logDefinitionId]) return globResults.value[logDefinitionId]
  if (globRequests.has(logDefinitionId)) return globRequests.get(logDefinitionId)
  const generation = globGeneration
  const currentServiceId = serviceId.value
  // 请求可能跨越服务切换或配置重载；旧结果不能写入新服务的缓存。
  const request = previewApplicationServiceLogGlob(currentServiceId, logDefinitionId).then((response) => {
    const result = response?.data?.data || {}
    if (generation === globGeneration && currentServiceId === serviceId.value) {
      globResults.value = { ...globResults.value, [logDefinitionId]: result }
      return result
    }
    return null
  }).finally(() => {
    if (generation === globGeneration) globRequests.delete(logDefinitionId)
  })
  globRequests.set(logDefinitionId, request)
  return request
}

async function searchRealFiles() {
  if (!serviceId.value || fileSearchLoading.value || !matchRealFiles.value || !configFilters.path.trim()) return
  const generation = globGeneration
  const name = configFilters.name.trim().toLowerCase()
  // 不按路径筛掉候选：模式不包含具体文件名，提前过滤会漏掉真正匹配的文件。
  const rows = logRows.value.filter((row) => String(row.name || '').toLowerCase().includes(name))
  fileSearchLoading.value = true
  fileSearchCancelled.value = false
  fileSearchDone.value = 0
  fileSearchTotal.value = rows.length
  fileSearchErrors.value = []
  for (const row of rows) {
    if (generation !== globGeneration) return
    try {
      const result = await loadGlobResult(row.log_definition)
      if (generation !== globGeneration) return
      for (const instance of result.instances || []) {
        if (instance.error) fileSearchErrors.value.push(`${row.name} · ${instance.deployment_instance_name || instance.host_instance_name || '未知实例'}：${instance.error}`)
      }
      if (!result.instances?.length) fileSearchErrors.value.push(`${row.name}：没有承载实例，无处展开`)
    } catch (error) {
      if (generation !== globGeneration) return
      fileSearchErrors.value.push(`${row.name}：${error?.response?.data?.msg || error?.message || '展开失败'}`)
    }
    fileSearchDone.value += 1
  }
  fileSearchLoading.value = false
}

const visibleLogRows = computed(() => {
  const name = configFilters.name.trim().toLowerCase()
  const path = configFilters.path.trim().toLowerCase()
  return logRows.value.filter((row) => (
    String(row.name || '').toLowerCase().includes(name)
    && [row.path_pattern, row.resolved_path, ...(matchRealFiles.value ? (globResults.value[row.log_definition]?.instances || []).flatMap((instance) => instance.matches || []) : [])]
      .some((value) => String(value || '').toLowerCase().includes(path))
  ))
})

// 筛选隐藏的行不能继续参与批量操作，避免操作目标与用户当前看到的清单不一致。
watch(visibleLogRows, (rows) => {
  const visibleKeys = new Set(rows.map((row) => row.log_definition))
  selectedLogKeys.value = selectedLogKeys.value.filter((key) => visibleKeys.has(key))
}, { flush: 'sync' })

// 勾选的行（顺序按表格顺序，提交时逐行带上它自己的覆盖值全集）。
const selectedLogRows = computed(() => {
  const keys = new Set(selectedLogKeys.value)
  return visibleLogRows.value.filter((row) => keys.has(row.log_definition))
})

// 行选择：表格这一列的键就是 log_definition，选中态只对当前服务的这批日志有效
// （换服务时清空，见 watch(serviceId)；配置重载后剔掉已经不在的行，
// 否则批量请求会带着上一条服务的日志定义）。
const configRowSelection = computed(() => ({
  selectedRowKeys: selectedLogKeys.value,
  // 勾选列固定在左侧：表格横向滚动（x: 2000）时它要一直在，否则选完得往回滚才看得见。
  fixed: true,
  onChange: (keys) => { selectedLogKeys.value = keys },
}))

function clearLogSelection() {
  selectedLogKeys.value = []
}

// 这一页所有可改列的**共同语义**（改动即时入库、点下发才在主机上生效），
// 各列 tooltip 统一引用它，避免"有的说保存后、有的说改动后"这种措辞漂移。
const pendingHint = '改动即时入库（这一页没有"保存"按钮）；点页头「下发本服务的采集配置」后才在主机上生效。'

const configColumns = [
  { title: '日志名称', dataIndex: 'name', key: 'name', width: 150 },
  { title: '路径', key: 'resolved_path', width: 260 },
  // 主机是服务级的（同一服务的全部日志都由这些主机采集），所以每行内容相同——
  // 但用户是"看着某一行问这条日志在哪台机器上"，按行给比只写在页头好找。
  { title: '所在主机', key: 'carrying_hosts', width: 220 },
  { title: '处理规则（模板）', key: 'processing_rule', width: 200 },
  { title: '采集', key: 'collection_enabled', width: 100 },
  { title: '格式校验', key: 'format_state', width: 110 },
  { title: '格式认证', key: 'format_action', width: 110 },
  { title: '保留档位', key: 'retention_tier', width: 140 },
  // 采集过滤的两个方向：随时可开可关。改完必须重新下发才在主机上生效（与采集开关同一条动线）。
  { title: '采集过滤（保留）', key: 'filter_include', width: 190 },
  { title: '采集过滤（排除）', key: 'filter_exclude', width: 190 },
  // 条件丢弃（2026-09-28，机制名"服务级后处理"）：解析之后、仅本服务生效的整条日志丢弃。
  { title: '条件丢弃', key: 'extra_processors', width: 130 },
  { title: 'Data Stream', key: 'data_stream', width: 260 },
]

const byText = (key) => (left, right) => String(left[key] || '').localeCompare(String(right[key] || ''), 'zh-CN')
const byNumber = (key) => (left, right) => Number(left[key] || 0) - Number(right[key] || 0)
const storageColumns = computed(() => [
  { title: 'Data Stream', dataIndex: 'name', key: 'name', width: 300, sorter: byText('name') },
  // 全量视图下必须能看到归属，否则一堆流分不清是谁的；选中服务时服务是已知的，不重复占位置。
  { title: '归属服务/共享源', key: 'owner', width: 150, sorter: byText('service') },
  { title: '档位', dataIndex: 'tier', key: 'tier', width: 120, sorter: byText('tier') },
  { title: '文档数', key: 'docs', width: 110, sorter: byNumber('docs') },
  { title: '索引占用（含副本）', key: 'bytes', width: 160, sorter: byNumber('bytes') },
  { title: '主分片占用', key: 'primary_bytes', width: 120, sorter: byNumber('primary_bytes') },
  { title: '档位参考容量', key: 'tier_capacity_bytes', width: 130, sorter: byNumber('tier_capacity_bytes') },
  { title: '档位容量使用率', key: 'tier_usage_percent', width: 200, sorter: byNumber('tier_usage_percent') },
  { title: 'ILM', key: 'ilm_state', width: 100, sorter: byText('ilm_state') },
  { title: '状态', key: 'collect_state', width: 150 },
  { title: '后备索引', key: 'backing', width: 100 },
  // 整列与按钮复用相同可用条件，避免只读或筛选后留下空操作列。
  ...(visibleStorageRows.value.some((row) => canCleanupStream(row) || canSwitchStreamTier(row))
    ? [{ title: '操作', key: 'actions', width: 160, fixed: 'right' }]
    : []),
])

function canCleanupStream(stream) {
  return checkPermission('monitor:logs:delete') && Boolean(streamCleanupTarget(stream))
}

function canSwitchStreamTier(stream) {
  return canEditConfig.value && Boolean(serviceId.value) && isHistoricalTier(stream) && !stream.shared_source_id
}

function tierCapacityUnavailableReason(record) {
  const reasons = {
    unrecognized: '无法识别流的档位归属，不能计算参考容量。',
    tier_missing: '未配置档位或档位已删除，无法取得参考容量。',
    invalid_budget: '档位每天写入量或保留期无效，无法计算参考容量。',
    primary_size_unavailable: '部分后备索引的主分片占用不可用，不能将缺失数据当作 0。',
  }
  return reasons[record.tier_capacity_status] || '档位容量数据不可用，请刷新水位重试。'
}

const allocationColumns = [
  { title: '节点', dataIndex: 'name', key: 'name' },
  { title: '地址', dataIndex: 'node', key: 'node' },
  { title: '分片数', dataIndex: 'shards', key: 'shards', width: 90 },
  { title: '磁盘已用', key: 'disk.used', width: 110 },
  { title: '磁盘总量', key: 'disk.total', width: 110 },
  { title: '使用率', key: 'disk.percent', width: 90 },
]

const backingColumns = [
  { title: '索引', dataIndex: 'index', key: 'index' },
  { title: '健康', dataIndex: 'health', key: 'health', width: 80 },
  { title: '占用', key: 'bytes', width: 110 },
  { title: '文档数', key: 'docs', width: 110 },
  { title: '创建时间', dataIndex: 'create_at', key: 'create_at', width: 180 },
  { title: 'ILM 状态', dataIndex: 'ilm_state', key: 'ilm_state', width: 120 },
]

// 采集开关按 (服务 × 日志定义) 生效：无覆盖行表示"采"，显式 false 才是"关"（与后端同口径）。
function isLogCollected(record) {
  return record.collection_enabled !== false
}

const retentionTierOptions = computed(() => retentionTierRecords.value.map((item) => ({ label: item.name, value: item.id })))

// 档位名按 id / code 反查（档位列显示给人看的是名字，不是 id）。
function tierNameById(tierId) {
  const found = retentionTierRecords.value.find((item) => item.id === tierId)
  return selectedTierNames.value[tierId] || found?.name || ''
}

// 单条日志仅继承必填的服务默认档位，不再猜测平台默认档位。
//
// 只写"继承服务默认"等于没说：用户没法从界面上知道这条日志实际保留多久（现场反馈
// "我怎么知道默认是什么呢"）。服务默认档位来自 log-config 响应的 log_retention_tier
//（null 表示需要补选），所以不能把缺失档位展示为有效继承。
function inheritedTierLabel() {
  const serviceDefault = serviceDefaultTierId.value
  if (serviceDefault) {
    return `继承服务默认（${tierNameById(serviceDefault) || `档位 #${serviceDefault}`}）`
  }
  return '服务默认档位缺失，请先编辑逻辑服务补选'
}

// 这一行**当前生效**的档位：有覆盖就是覆盖的档位，没覆盖就是上面那条继承链的结果
//（后端已按同一条链算进 tier_code，见 ServiceTemplateLog 的注释）。
function effectiveTierLabel(record) {
  if (record.retention_tier) {
    return tierNameById(record.retention_tier) || `档位 #${record.retention_tier}`
  }
  return tierNameByCode(record.tier_code) || inheritedTierLabel()
}

const applyManagedCount = computed(() => applyState.value?.summary?.managed || 0)
const applyUnmanagedText = computed(() => {
  const unmanaged = applyState.value?.unmanaged_hosts || []
  if (!unmanaged.length) return ''
  const names = unmanaged.map((item) => item.host_instance_name || item.host_ip || `host-${item.host_id}`)
  return `${unmanaged.length} 台承载主机还没有纳管日志采集，本服务下发不了它们：${names.join('、')}`
})
// 聚合文案：这里的计数是**本服务**在各承载主机上的配置态（后端按 (主机 × 服务) 子指纹判定，
// 共享主机上其他服务的改动不会把本服务带成待下发，见 docs §8.3）。
const applySummaryText = computed(() => {
  const summary = applyState.value?.summary
  if (!summary || !summary.hosts) return ''
  const parts = [`承载 ${summary.hosts} 台主机`]
  if (summary.synced) parts.push(`${summary.synced} 台已同步`)
  if (summary.drift) parts.push(`${summary.drift} 台待下发`)
  if (summary.never) parts.push(`${summary.never} 台从未下发`)
  if (summary.unknown) parts.push(`${summary.unknown} 台状态未知`)
  if (summary.unmanaged) parts.push(`${summary.unmanaged} 台未纳管`)
  return parts.join('，')
})
const applyButtonTooltip = computed(() => {
  if (!applyManagedCount.value) return '没有已纳管的承载主机可下发；先到「日志采集」页把主机纳管。'
  return '仅更新承载主机上属于本服务的采集片段；不改主配置、不重启 Filebeat。'
})
const applyJobPercent = computed(() => {
  const job = applyJob.value
  if (!job || !job.total_count) return 0
  return Math.round(((job.success_count + job.failed_count) / job.total_count) * 100)
})
const applyFailureText = computed(() => (applyJob.value?.items || [])
  .filter((item) => item.status === 'failed')
  .map((item) => `${item.host_name || `主机 ${item.host_id}`} ${item.host_ip ? `(${item.host_ip})` : ''}：${item.message || '下发失败，未返回具体原因'}`)
  .join('\n'))

// 日志在哪台机器上：日志定义的路径是模板级、按实例宏展开，所以"这条日志所在的主机"
// 就是"承载该服务的主机"。数据来自 service-config-state：hosts 已纳管（可下发）、
// unmanaged_hosts 只在资产里绑了实例还没纳管日志采集（下发不到，要标出来）。
// 两个列表一起显示：只说已纳管的话，用户会以为这个服务就这几台机器。
const carryingHosts = computed(() => [
  ...(applyState.value?.hosts || []),
  ...(applyState.value?.unmanaged_hosts || []),
])
function hostLabel(host) {
  const name = host?.host_instance_name || host?.host_ip || `host-${host?.host_id ?? '?'}`
  return host?.host_ip ? `${name}（${host.host_ip}）` : name
}
const carryingHostsSummary = computed(() => {
  const hosts = carryingHosts.value
  if (!hosts.length) return ''
  // 表格里每行都一样（主机是服务级的），多了撑宽列：首台完整显示，其余进 tooltip。
  return hosts.length > 1 ? `${hostLabel(hosts[0])} 等 ${hosts.length} 台` : hostLabel(hosts[0])
})
const carryingHostsTooltip = computed(() => carryingHosts.value
  .map((host) => `${hostLabel(host)}${host.managed === false ? '（未纳管，配置下发不到）' : ''}`)
  .join('、'))

// ---- 采集链路（查不到日志时按层回答"断在哪"）----
const chain = ref(null)
const chainLoading = ref(false)
const chainRefreshing = ref(false)
const chainError = ref('')
const CHAIN_BADGE = { ok: 'success', warn: 'warning', drift: 'error', error: 'error' }
const chainLayers = computed(() => chain.value?.layers || [])
const chainCheckedAt = computed(() => (chain.value?.checked_at || '').replace('T', ' ').slice(0, 19))
// 服务停用 / 服务级采集开关关闭：日志本来就不会再采，且不属于上面五层里的任何一层。
const chainServiceStopReason = computed(() => {
  const service = chain.value?.service
  if (!service) return ''
  if (service.enabled === false) return '该逻辑服务已停用：不再采集普通日志（存量数据按保留档位到期）。'
  if (service.log_collection_enabled === false) return '服务采集总开关已关闭：不采集该服务的普通日志。'
  return ''
})

// 层明细进 tooltip：主机多的时候一行放不下，而"哪台机器有问题"正是要看的。
function chainLayerTooltipLines(layer) {
  const items = layer?.items || []
  const lines = [`${layer?.name || ''}：${layer?.summary || ''}`]
  for (const item of items) {
    lines.push(`${item.name} — ${item.detail}`)
  }
  return lines
}

async function loadChain() {
  if (!serviceId.value) {
    chain.value = null
    return
  }
  chainLoading.value = true
  chainError.value = ''
  try {
    const response = await getServiceCollectionChain(serviceId.value)
    chain.value = response?.data?.data || null
    // 读完就走一遍"要不要自己查运行态"：状态未知时不该让人再点一次按钮。
    autoRefreshChainRuntime()
  } catch (error) {
    chain.value = null
    chainError.value = error?.response?.data?.msg || error?.message || '读取采集链路失败'
  } finally {
    chainLoading.value = false
  }
}

// 刷新运行态：落库的 Filebeat 状态是快照，只有查过才新鲜。逐台查（与「日志采集」页同一接口、
// 同一动作），单台失败不影响其他台，查完重拉链路——不在前端拼状态文案，判定只留后端一处。
async function refreshChainRuntime() {
  const hosts = (chain.value?.hosts?.items || [])
    .filter((host) => host.managed && host.agent_online && host.target_id)
  if (!hosts.length) {
    await loadChain()
    return
  }
  chainRefreshing.value = true
  try {
    await Promise.all(hosts.map(async (host) => {
      try {
        await checkLogCollectionStatus(host.target_id)
      } catch (error) {
        console.warn('[log_center] 查询 Filebeat 运行状态失败', host.target_id, error?.response?.data?.msg || error?.message)
      }
    }))
    await loadChain()
  } finally {
    chainRefreshing.value = false
  }
}

// 「状态未知」的主机：已纳管 + agent 在线 + 没查过状态。
//
// 未知 ≠ 已停止：前者是"不知道"（新纳管、或刚下发重启过），处置就是查一次。以前这一步要人点
// 「刷新运行态」（2026-09-19 现场："每次修改了东西都要手动刷新，麻烦"），现在自己查。
function hostsWithUnknownRuntime(items) {
  return (items || []).filter((host) => (
    host.managed && host.agent_online && host.target_id && !host.runtime_status
  ))
}

// 自动查一次的节流：同一个页面 60 秒最多自动查一次。
// 主机侧命令失败（agent 掉线等）时快照会一直是空的，没有节流就会在每次链路重拉时反复打主机。
const AUTO_RUNTIME_REFRESH_INTERVAL_MS = 60 * 1000
let lastAutoRuntimeRefreshAt = 0
const chainAutoRefreshing = ref(false)

async function autoRefreshChainRuntime() {
  if (chainRefreshing.value || !hostsWithUnknownRuntime(chain.value?.hosts?.items).length) return
  if (Date.now() - lastAutoRuntimeRefreshAt < AUTO_RUNTIME_REFRESH_INTERVAL_MS) return
  lastAutoRuntimeRefreshAt = Date.now()
  chainAutoRefreshing.value = true
  try {
    // refreshChainRuntime 结束时会把链路重拉一遍：那时状态已经有值，不会再触发自动刷新。
    await refreshChainRuntime()
  } finally {
    chainAutoRefreshing.value = false
  }
}

// 服务级采集状态的判据对全量视图与按服务视图一致：服务停用 / 未开采集时该流不会再写入新配置，
// 存量数据按档位保留到期（后端只回事实字段，结论在前端算）。
function serviceCollectState(stream) {
  if (!stream?.recognized) return null
  if (stream.service_enabled === false) return '已停用'
  if (stream.service_collection_enabled === false) return '未开启采集'
  return null
}

function collectStateTooltip() {
  return '该逻辑服务已停用或未开启采集：不会再下发新的采集配置，已写入的数据按保留档位到期，不会自动清理。'
}

function formatBytes(value) {
  const bytes = Number(value || 0)
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let index = 0
  let size = bytes
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024
    index += 1
  }
  return `${size.toFixed(index === 0 ? 0 : 1)} ${units[index]}`
}

// 采集过滤规则（下拉用）：一次拉全量。规则不多，且通用规则（无应用）对所有服务都适用，
// 所以这里不按应用过滤——方向校验才是关键（白名单不能出现在排除槽里，见 filterRuleOptions）。
const filterRuleRecords = ref([])
function filterRuleOptions(direction) {
  return [
    { label: '不过滤', value: 0 },
    ...filterRuleRecords.value
      .filter((rule) => rule.enabled && (rule.rule_type || 'include') === direction)
      .map((rule) => ({ label: rule.name, value: rule.id })),
  ]
}
// 继承模板时的说明文字：模板没配就写"无"，配了就带上规则名（用户要知道自己继承了什么）。
function inheritedFilterLabel(ruleId) {
  if (!ruleId) return '继承模板（无）'
  const name = selectedFilterNames.value[ruleId] || filterRuleRecords.value.find((item) => item.id === ruleId)?.name
  return `继承模板（${name || `规则 #${ruleId}（已删除）`}）`
}

// 已选项独立于候选目录，停用的旧选择也要按名称展示。
function withSelected(options, value, label) {
  if (value != null && !options.some((item) => item.value === value)) return [...options, { value, label }]
  return options
}
function tierOptionsForRow(row) {
  return withSelected([{ label: inheritedTierLabel(), value: null }, ...(canEditConfig.value ? retentionTierOptions.value : [])],
    row.retention_tier, effectiveTierLabel(row))
}
function filterOptionsForRow(row, direction) {
  const value = direction === 'include' ? row.collection_filter_rule_id : row.collection_exclude_filter_rule_id
  return withSelected([{ label: inheritedFilterLabel(row[`template_filter_${direction}_rule_id`]), value: null },
    ...(canEditConfig.value ? filterRuleOptions(direction) : [])], value,
    value === 0 ? '不过滤' : selectedFilterNames.value[value] || `规则 #${value}（已删除）`)
}

const verifyDeploymentOptions = computed(() => deploymentRecords.value
  .filter((item) => (scope.value.deploymentId ? item.id === scope.value.deploymentId : true))
  .map((item) => ({ label: `${item.instance_name}（${item.host_name || item.host_ip || '未知主机'}）`, value: item.id })))

// 按行保存覆盖值（采集开关 / 保留档位）。
//
// 不做乐观更新：控件值由 record 派生（:checked / :value），所以请求失败时控件会自动回到原值，
// 不需要手工回滚——手工回滚最容易被忘掉，然后界面显示的和库里的不一致。
//
// **patch 里缺的那一列要带上当前值**：接口把提交体当作该行覆盖值的全集（缺 = 清成"不覆盖"），
// 只传一个字段会把另一列静默清掉。
// 按行提交的覆盖值**全集**。接口把提交体当作该行的全集（缺列 = 清成"不覆盖"），
// 所以即使只改一列也要把其他列带原值。抽成一处是因为调用点有两个（内联改值、切回档位），
// 手拼两次必然出现"新增列只改了一处 → 另一处静默清空"。
function overridePayload(record, patch = {}) {
  const pick = (key, current) => (key in patch ? patch[key] : current)
  return {
    log_definition_id: record.log_definition,
    collection_enabled: pick('collection_enabled', record.collection_enabled ?? null),
    retention_tier: pick('retention_tier', record.retention_tier ?? null),
    // 采集过滤三态原样提交：null 继承模板 / 0 不过滤 / >0 指定规则。
    collection_filter_rule: pick('collection_filter_rule', record.collection_filter_rule_id ?? null),
    collection_exclude_filter_rule: pick('collection_exclude_filter_rule', record.collection_exclude_filter_rule_id ?? null),
    // 条件丢弃（字段名沿用机制名 extra_processors）：提交全集（缺列 = 未启用）。回读行上总是数组（后端归一过）。
    extra_processors: pick('extra_processors', record.extra_processors ?? []),
  }
}

// ── 条件丢弃（机制名"服务级后处理"，2026-09-28） ─────────────────────────────
// 解析规则的 pipeline 按规则共享，drop 写在规则里会影响所有引用该规则的服务；
// 这里配置的条件丢弃只对**本服务**生效：平台自动生成包装 pipeline（先跑解析规则、再执行
// drop），本服务的 Filebeat 片段改指包装，其他服务不变。机制见 LOG_COLLECTION_ARCHITECTURE.md
// §6.2「服务级后处理（条件丢弃）」。存储仍是 extra_processors 处理器数组，条件行经
// util/logDropRules 双向转换。
const extraDialog = reactive({
  open: false,
  record: null,
  mode: 'card', // card = 条件行结构化；advanced = 处理器 JSON 原样编辑（含认不出的存量配置）
  logic: 'all',
  rows: [],
  advancedText: '',
  saving: false,
})

// 字段候选：ES 阶段真实存在的字段（可自由输入其它标识符点路径）。
const extraFieldOptions = DROP_FIELD_SUGGESTIONS.map((field) => ({ value: field }))
const extraOperatorOptions = DROP_OPERATORS.map(({ value, label }) => ({ value, label }))

function extraProcessorsEnabled(record) {
  return Array.isArray(record.extra_processors) && record.extra_processors.length > 0
}

function openExtraProcessors(record) {
  extraDialog.record = record
  const items = Array.isArray(record.extra_processors) ? record.extra_processors : []
  const parsed = parseDropRule(items)
  if (parsed) {
    extraDialog.mode = 'card'
    extraDialog.logic = parsed.logic
    extraDialog.rows = parsed.rows.map((row) => ({ ...row }))
    extraDialog.advancedText = ''
  } else {
    // 存量配置里有结构化模式表达不了的形状（手写的 convert/script 等）：原样进高级模式。
    extraDialog.mode = 'advanced'
    extraDialog.rows = []
    extraDialog.advancedText = JSON.stringify(items, null, 2)
  }
  extraDialog.open = true
}

function addExtraRow() {
  extraDialog.rows.push({ field: '', op: 'eq', value: '' })
}

function removeExtraRow(index) {
  extraDialog.rows.splice(index, 1)
}

// 结构化模式的编译预览：保存前就能看到落库的处理器 JSON。编译失败（缺值/怪字段名）时
// 显示错误文案而不是硬拦——保存时仍会再校验一次。
const extraCompiledPreview = computed(() => {
  try {
    return JSON.stringify(compileDropRule({ logic: extraDialog.logic, rows: extraDialog.rows }), null, 2)
  } catch (error) {
    return error.message
  }
})

function switchExtraToAdvanced() {
  const items = extraDialog.mode === 'card'
    ? compileDropRule({ logic: extraDialog.logic, rows: extraDialog.rows })
    : []
  extraDialog.advancedText = JSON.stringify(items, null, 2)
  extraDialog.mode = 'advanced'
}

function switchExtraToCard() {
  let items
  try {
    items = JSON.parse(extraDialog.advancedText || '[]')
  } catch (error) {
    message.error(`JSON 格式错误：${error.message}`)
    return
  }
  const parsed = parseDropRule(Array.isArray(items) ? items : [])
  if (!parsed) {
    message.error('当前内容包含结构化模式表达不了的处理器，只能继续用高级模式保存')
    return
  }
  extraDialog.logic = parsed.logic
  extraDialog.rows = parsed.rows.map((row) => ({ ...row }))
  extraDialog.mode = 'card'
}

async function saveExtraProcessors() {
  if (!canEditConfig.value) return
  const record = extraDialog.record
  if (!record) return
  let processors
  if (extraDialog.mode === 'card') {
    try {
      processors = compileDropRule({ logic: extraDialog.logic, rows: extraDialog.rows })
    } catch (error) {
      message.error(error.message)
      return
    }
  } else {
    try {
      processors = JSON.parse(extraDialog.advancedText || '[]')
    } catch (error) {
      message.error(`JSON 格式错误：${error.message}`)
      return
    }
    if (!Array.isArray(processors)) {
      message.error('必须是 JSON 数组（元素为 ES 处理器对象），清空配置请保存 []')
      return
    }
  }
  extraDialog.saving = true
  try {
    await confirmConfigChange({
      title: '确认修改条件丢弃？',
      summary: `日志「${record.name}」的丢弃条件将按这里的配置重建（仅本服务生效）。`,
      consequences: [
        '丢弃发生在解析入库前（ES 侧），与「采集过滤」（采集端行过滤）是两层：这里的条件可以用解析产出的字段，采集过滤省的是采集端带宽。',
        processors.length
          ? '命中条件的**整条日志**会被丢弃，不进 ES、事后无法补回。'
          : '配置为空 = 不启用丢弃，恢复为只走解析规则。',
        '保存后需要点「下发本服务的采集配置」，把片段里的 pipeline 指向写到主机上。',
      ],
      apply: () => saveOverride(record, { extra_processors: processors }),
    })
    extraDialog.open = false
  } finally {
    extraDialog.saving = false
  }
}

// 这一页**所有**可写改动都先确认一次，再即时入库——统一节奏，不搞"有的弹有的不弹"。
//
// 为什么统一成"都弹"：这一页的每次改动都是"入了库但还没生效"（要再点下发），且后果各不相同
// （关采集、换档位=写新流、过滤=可能永久丢数据）。给每处一句"会怎样 + 能不能回头 + 什么时候生效"，
// 比让人靠记忆判断哪些是要紧的改动可靠。
// 逐条日志配置只有这一处入口（2026-09-20 起逻辑服务编辑弹窗不再编辑它们），所以"都弹"的节奏
// 不会在别处出现另一套语义。
async function confirmConfigChange({ title, summary, consequences, apply }) {
  const confirmed = await openDeleteConfirm({
    title,
    okText: '确认修改',
    summary,
    items: [...consequences, '改动即时入库（这一页没有"保存"按钮）；点页头「下发本服务的采集配置」后才在主机上生效。'],
  })
  if (!confirmed) return false
  await apply()
  return true
}

const FILTER_DIRECTIONS = {
  include: { label: '保留（白名单）', effect: '改完之后**只有**匹配该规则正则的记录会被采集' },
  exclude: { label: '排除（黑名单）', effect: '改完之后匹配该规则正则的记录会被**丢掉**' },
}

// 逐条采集开关：默认采，只有"关"才落库；关闭=这条日志不再采集（同模板其他服务不受影响）。
async function confirmLogCollectChange(record, checked) {
  if (!canEditConfig.value) return
  if (checked) {
    // 打开就是回到默认（不落覆盖行），无需确认——它不会让任何东西停止采集。
    await saveOverride(record, { collection_enabled: null })
    return
  }
  await confirmConfigChange({
    title: '确认停止采集这条日志？',
    summary: `日志「${record.name}」将不再被采集。`,
    consequences: [
      '只影响本服务：同一模板下的其他服务不受影响。',
      '已写入的数据按保留档位到期，**不会被删除**；重新打开这个开关即恢复采集。',
    ],
    apply: () => saveOverride(record, { collection_enabled: false }),
  })
}

// 保留档位：改档位会写入**新**流，旧流停止写入并按原档位保留到期（不迁移数据）。
async function confirmTierChange(record, value) {
  if (!canEditConfig.value) return
  // "继承"要写清继承到哪一档，否则确认框等于没说。
  const name = value === null
    ? inheritedTierLabel()
    : (retentionTierOptions.value.find((item) => item.value === value)?.label || `档位 #${value}`)
  await confirmConfigChange({
    title: '确认修改保留档位？',
    summary: `日志「${record.name}」的保留档位将改为：${name}。`,
    consequences: [
      '改档位会写入**新的 data stream**；旧流停止写入，按原档位保留到期后由 ILM 删除，**不迁移数据**。',
      '数据不会立刻消失，但同一份日志会短暂出现两条流（这正是水位页里"历史档位"的来源）。',
    ],
    apply: () => saveOverride(record, { retention_tier: value ?? null }),
  })
}

async function confirmFilterChange(record, direction, value) {
  if (!canEditConfig.value) return
  const meta = FILTER_DIRECTIONS[direction] || FILTER_DIRECTIONS.include
  const ruleName = value > 0 ? (filterRuleRecords.value.find((item) => item.id === value)?.name || `规则 #${value}`) : ''
  const target = value === null
    ? inheritedFilterLabel(record[direction === 'include' ? 'template_filter_include_rule_id' : 'template_filter_exclude_rule_id'])
    : value === 0
      ? '不过滤（显式关闭这个方向）'
      : `规则「${ruleName}」`
  await confirmConfigChange({
    title: `确认修改采集过滤：${meta.label}`,
    summary: `日志「${record.name}」的采集过滤（${meta.label}）将改为：${target}。`,
    consequences: [
      meta.effect + '（在**采集侧**过滤，被滤掉的日志不会进 ES，事后无法补回）。',
    ],
    apply: () => saveOverride(record, direction === 'include'
      ? { collection_filter_rule: value ?? null }
      : { collection_exclude_filter_rule: value ?? null }),
  })
}

async function saveOverride(record, patch) {
  if (!canEditConfig.value) return
  const key = record.log_definition
  savingRows[key] = true
  try {
    const response = await saveApplicationServiceLogSetting(serviceId.value, overridePayload(record, patch))
    const updated = response?.data?.data
    if (updated) Object.assign(record, updated)
    // 任何一处覆盖值改完，期望配置都变了（指纹变）→ 承载主机变"待下发"。
    // **必须回读**：否则用户改完开关/档位看不到任何反馈（页头待下发数不变），会以为"没保存成功"。
    // 这也正是这一页的语义：**改动即时入库，点「下发本服务的采集配置」才到主机上**。
    //
    // 链路也一起重拉：**期望配置变了，链路的「主机配置」层结论就变了**（一致 → 待下发）。
    // 少这一步的话，改完过滤/档位后链路还停在旧结论上，用户只能去点「刷新运行态」——
    // 而那个按钮只是顺带重拉了链路，看起来像"运行态需要刷新"（2026-09-19 现场）。
    await Promise.all([loadApplyState(), loadChain()])
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '保存失败')
  } finally {
    delete savingRows[key]
  }
}

// ── 批量操作（勾选多行一起改） ────────────────────────────────────────────────
//
// 与逐行改动**同一套按行语义**，区别只在一次提交多行：每行提交的仍是它自己的覆盖值**全集**
// （overridePayload 从服务端回读的 record 出发拼），所以批量改档位不会顺手把过滤列清掉。
// 提交走批量接口（一次事务写完），失败逐条汇报——不做"全成功/全失败"的假原子性，
// 但也不像"前端循环发 N 个请求"那样留下改了一半的中间态。
//
// 成功后必须重拉配置与下发态：覆盖值改了，页头"待下发"计数与链路的「主机配置」层结论都变了
// （与 saveOverride 同一个理由，见那里的注释）。
async function runBatchOverrides(patch, action) {
  if (!canEditConfig.value) return
  const rows = selectedLogRows.value
  if (!rows.length) {
    message.warning('请先勾选要调整的日志')
    return false
  }
  batchAction.value = action
  try {
    let response
    try {
      response = await batchSaveApplicationServiceLogSettings(
        serviceId.value,
        rows.map((row) => overridePayload(row, patch)),
      )
    } catch (error) {
      // 部分行可能已经提交；只有包含逐项结果时才继续对账，其他错误仍向外层报告。
      if (!Array.isArray(error?.response?.data?.data?.results)) throw error
      response = error.response
    }
    const data = response?.data?.data || {}
    // 逐条结果带回的是日志定义 id：对回日志名，用户才知道是哪一条没改成功。
    const nameOf = (id) => rows.find((row) => row.log_definition === id)?.name || `日志 #${id}`
    const failed = (data.results || []).filter((item) => !item.ok)
    if (failed.length) {
      message.error(`有 ${failed.length} 条未改成功：${failed.map((item) => `${nameOf(item.id)}（${item.message || '保存失败'}）`).join('；')}`)
    }
    const count = Number(data.count || 0)
    if (count) message.success(`已调整 ${count} 条日志（重新下发本服务的采集配置后才在主机上生效）`)
    clearLogSelection()
    await loadLogConfig()
    await Promise.all([loadApplyState(), loadChain()])
    return failed.length === 0
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '批量保存失败')
    return false
  } finally {
    batchAction.value = ''
  }
}

// 批量采集开关：与逐条同一口径——打开 = 回到默认（清掉覆盖值，不会让任何东西停止采集），
// 所以不确认；停止采集是"有后果的改动"，先确认一次。
async function batchSetCollection(checked) {
  if (!canEditConfig.value) return
  const rows = selectedLogRows.value
  if (!rows.length) {
    message.warning('请先勾选要调整的日志')
    return
  }
  if (checked) {
    await runBatchOverrides({ collection_enabled: null }, 'collect-on')
    return
  }
  await confirmConfigChange({
    title: `确认停止采集这 ${rows.length} 条日志？`,
    summary: `日志：${rows.map((row) => row.name).join('、')}`,
    consequences: [
      '只影响本服务：同一模板下的其他服务不受影响。',
      '已写入的数据按保留档位到期，**不会被删除**；重新打开这些日志的开关即恢复采集。',
    ],
    apply: () => runBatchOverrides({ collection_enabled: false }, 'collect-off'),
  })
}

const batchTierLabel = computed(() => (batchTierValue.value === null
  ? inheritedTierLabel()
  : (retentionTierOptions.value.find((item) => item.value === batchTierValue.value)?.label || `档位 #${batchTierValue.value}`)))

function openBatchTier() {
  if (!canEditConfig.value) return
  if (!selectedLogRows.value.length) {
    message.warning('请先勾选要调整的日志')
    return
  }
  batchTargetCount.value = selectedLogRows.value.length
  batchTierValue.value = null
  batchTierOpen.value = true
}

async function submitBatchTier() {
  if (!canEditConfig.value) return
  if (await runBatchOverrides({ retention_tier: batchTierValue.value ?? null }, 'tier')) batchTierOpen.value = false
}

// 批量过滤的候选项：**"继承模板"不给具体规则名**——模板默认值挂在模板日志定义上，
// 同一批勾选的日志可能各自继承不同的规则，写一个规则名会让另外几条读错。
const batchFilterOptions = computed(() => [
  { label: '继承模板默认（每条日志各自继承）', value: null },
  ...filterRuleOptions(batchFilterForm.direction),
])

function openBatchFilter() {
  if (!canEditConfig.value) return
  if (!selectedLogRows.value.length) {
    message.warning('请先勾选要调整的日志')
    return
  }
  batchTargetCount.value = selectedLogRows.value.length
  batchFilterForm.direction = 'include'
  batchFilterForm.value = null
  batchFilterOpen.value = true
}

async function submitBatchFilter() {
  if (!canEditConfig.value) return
  const value = batchFilterForm.value ?? null
  const patch = batchFilterForm.direction === 'include'
    ? { collection_filter_rule: value }
    : { collection_exclude_filter_rule: value }
  if (await runBatchOverrides(patch, 'filter')) batchFilterOpen.value = false
}

// 认证弹窗的实例候选：认证按库里的绑定取实例，与表单编辑态无关，所以选中服务时拉一次。
async function loadVerifyDeployments() {
  if (!canEditConfig.value || !serviceId.value) {
    deploymentRecords.value = []
    return
  }
  try {
    deploymentRecords.value = await fetchAllPages(getApplicationDeploymentList, { application_service: serviceId.value })
  } catch {
    deploymentRecords.value = []
  }
}

// 档位编码 → 档位名/ID：流的档位是编码，配置里用的是档位 id。
function tierNameByCode(code) {
  const found = retentionTierRecords.value.find((item) => item.code === code)
  return found ? found.name : ''
}

function tierIdByCode(code) {
  const found = retentionTierRecords.value.find((item) => item.code === code)
  return found ? found.id : null
}

// 候选 = 当前生效档位不等于目标档位的日志（只有这些改了才有意义）。
const switchTierCandidates = computed(() => {
  const target = switchTierTarget.value?.tier
  if (!target) return []
  return logRows.value.filter((row) => row.tier_code !== target)
})

function openSwitchTier(stream) {
  if (!canEditConfig.value) return
  switchTierTarget.value = stream
  switchTierSelected.value = switchTierCandidates.value.map((row) => row.log_definition)
  switchTierOpen.value = true
}

// 逐条按行提交：每条是独立的覆盖值改动（不同日志的档位本就互不相干），失败逐条累计汇报，
// 不做"全成功/全失败"的假原子性。
async function submitSwitchTier() {
  if (!canEditConfig.value) return
  const target = switchTierTarget.value?.tier
  const tierId = tierIdByCode(target)
  if (!target || !tierId) {
    message.error('找不到该档位，请刷新后重试')
    return
  }
  const selected = switchTierCandidates.value.filter((row) => switchTierSelected.value.includes(row.log_definition))
  if (!selected.length) {
    message.warning('请至少选择一条日志')
    return
  }
  switchTierSaving.value = true
  let ok = 0
  const failures = []
  for (const row of selected) {
    try {
      await saveApplicationServiceLogSetting(serviceId.value, overridePayload(row, { retention_tier: tierId }))
      ok += 1
    } catch (error) {
      failures.push(`${row.name}：${error?.response?.data?.msg || error?.message || '保存失败'}`)
    }
  }
  switchTierSaving.value = false
  switchTierOpen.value = false
  if (ok) message.success(`已切换 ${ok} 条日志的档位；重新下发采集配置后主机才会走这条流`)
  if (failures.length) message.error(`有 ${failures.length} 条未切换：${failures.join('；')}`)
  await loadLogConfig()
  await loadStorage()
  // 与按行保存同一条口径：改了覆盖值就要重拉链路（「主机配置」层结论变了），
  // 不能让用户靠"点一下刷新运行态"来顺带刷新它。
  await Promise.all([loadApplyState(), loadChain()])
}

// 列表单条清理必须精确使用流名，不能因档位为空或服务编码重复而扩大删除范围。
function streamCleanupTarget(stream) {
  if (!stream?.name) return null
  return { kind: 'stream', stream: stream.name }
}

// 清理按钮的悬停说明：历史档位流、活跃流、未识别流的后果各不相同，先说清再点。
function streamCleanupTooltip(stream) {
  if (stream.shared_source_id) return '共享源数据：清理会影响所有关联服务，且不可恢复；不会解除关联或停止采集。'
  if (isHistoricalTier(stream)) {
    return '仅清理这条流中符合所选时间范围的文档。不可恢复；流对象保留，磁盘空间不会立即释放。'
  }
  if (!stream.recognized) {
    return '仅清理这条未识别流中符合所选时间范围的文档。不可恢复；不会停止采集，磁盘空间不会立即释放。'
  }
  return '仅清理这条流中符合所选时间范围的文档。不可恢复；不会停止采集，磁盘空间不会立即释放。'
}

// 清理：打开共享清理弹窗（与「日志查询」原来那个是**同一个**：范围可选保留 N 小时/N 天/全部清空）。
// 弹窗展示和提交同一个完整流名，包含档位缺失的异常流。
function cleanupStream(stream) {
  if (!checkPermission('monitor:logs:delete')) return
  const target = streamCleanupTarget(stream)
  if (!target) return
  const sharedImpact = stream.shared_source_id ? '；共享源数据，清理影响所有关联服务' : ''
  cleanupScope.value = { ...target, label: `${stream.name}（${formatBytes(stream.bytes)}${sharedImpact}）` }
  cleanupOpen.value = true
}

async function loadApplyState() {
  if (!serviceId.value) {
    applyState.value = null
    return
  }
  applyStateLoading.value = true
  applyStateError.value = ''
  try {
    applyState.value = (await getServiceLogConfigState(serviceId.value))?.data?.data || null
    // 主机归属不依赖配置渲染；保留清单供有效日志显示，整体错误仍阻止误报已同步。
    applyStateError.value = applyState.value?.config_error || ''
  } catch (error) {
    applyState.value = null
    applyStateError.value = error?.response?.data?.msg || error?.message || '读取下发状态失败'
  } finally {
    applyStateLoading.value = false
  }
}

// 切换服务级总开关。不做乐观更新：值来自后端（serviceCollectEnabled），失败就保持原样。
async function toggleServiceCollect(checked) {
  if (!canEditConfig.value) return
  // 先把开关弹回原位（控件值由 serviceCollectEnabled 派生），确认后才真的写——
  // 否则用户取消时开关会停在"已改"的状态上，界面与库不一致。
  const confirmed = await confirmConfigChange({
    title: checked ? '确认开启服务采集？' : '确认关闭服务采集？',
    summary: `服务「${scope.value.nodeTitle || serviceId.value}」的采集总开关将${checked ? '打开' : '关闭'}。`,
    consequences: checked
      ? ['打开后该服务下的日志按逐条开关采集（逐条开关为"不采"的仍不采）。']
      : ['关闭后该服务下**所有**日志都不再采集（逐条开关随之不生效，配置保留，重新打开即恢复）。',
        '已写入的数据按保留档位到期，**不会被删除**。'],
    apply: async () => {
      savingServiceCollect.value = true
      try {
        const response = await setApplicationServiceLogCollection(serviceId.value, checked)
        serviceCollectEnabled.value = response?.data?.data?.log_collection_enabled === true
        // 总开关会改变渲染内容（该服务的片段整体出现/消失）→ 主机配置态与链路随之变化。
        await Promise.all([loadApplyState(), loadChain()])
      } catch (error) {
        message.error(error?.response?.data?.msg || error?.message || '保存采集开关失败')
      } finally {
        savingServiceCollect.value = false
      }
    },
  })
  if (!confirmed) {
    // 取消时把开关显示回真实状态（它本来就是派生值，重新读一次最稳）。
    await loadLogConfig()
  }
}

async function applyService() {
  if (!canApply.value || applying.value || !serviceId.value) return
  const id = serviceId.value
  const hosts = applyState.value?.hosts || []
  applying.value = true
  try {
    const confirmed = await openDeleteConfirm({
      title: '确认下发本服务的采集配置？',
      okText: '确认下发',
      summary: serviceCollectEnabled.value === false
        ? `${hosts.length} 台纳管主机将清理本服务的采集片段，不会重启 Filebeat。`
        : `${hosts.length} 台纳管主机将对账本服务的采集片段，不会重启 Filebeat。`,
      items: hosts.map(hostLabel),
    })
    if (!confirmed || serviceId.value !== id || !canApply.value) return
    const response = await applyLogTargetsForService(id)
    const data = response?.data?.data || {}
    const jobId = data.job?.id || data.job?.job_id
    message.success(`已创建下发作业，共 ${data.target_total ?? 0} 台主机`)
    await loadApplyState()
    if (jobId) startApplyPolling(jobId)
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '下发失败')
  } finally {
    applying.value = false
  }
}

async function previewScopeApply() {
  if (!canApply.value) return
  if (scopeApplyLoading.value || applying.value) return
  scopeApplyLoading.value = true
  const selectedScope = { ...scope.value }
  const generation = ++scopeApplyGeneration
  scopeApplyTitle.value = selectedScope.nodeTitle || '全部业务'
  scopeApplyTargets.value = []
  scopeApplyServices.value = []
  scopeApplyUnmanaged.value = []
  try {
    const targets = new Map()
    const unmanaged = new Map()
    const services = []
    // 顺序读取以限制接口并发；任一读取失败都中止，不能把未知状态当作已同步。
    for (const service of servicesUnderScope(selectedScope, levelServices.value, levelBusinessSystems.value)) {
      const state = (await getServiceLogConfigState(service.id))?.data?.data
      if (generation !== scopeApplyGeneration) return
      if (!state || !Array.isArray(state.hosts) || state.summary?.unknown || state.hosts.some((host) => !['synced', 'drift', 'never'].includes(host.config_state))) throw new Error('部分服务配置状态未知，请刷新后重试')
      const pending = state.hosts.filter((host) => ['drift', 'never'].includes(host.config_state) && host.target_id > 0)
      if (pending.length) services.push({ id: service.id, name: service.name || service.code || String(service.id) })
      for (const host of pending) targets.set(host.target_id, host)
      for (const host of state.unmanaged_hosts || []) unmanaged.set(host.host_id, host)
    }
    scopeApplyTargets.value = [...targets.values()]
    scopeApplyServices.value = services
    scopeApplyUnmanaged.value = [...unmanaged.values()]
    scopeApplyOpen.value = true
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '读取范围内配置状态失败')
  } finally {
    scopeApplyLoading.value = false
  }
}

async function applyScope() {
  if (!canApply.value) return
  // 空 ids 在批量接口代表全局待下发，必须在页面显式拦截空清单。
  if (applying.value || !scopeApplyTargets.value.length) return
  applying.value = true
  try {
    const data = (await createLogBatchJob('apply', scopeApplyTargets.value.map((host) => host.target_id)))?.data?.data || {}
    scopeApplyOpen.value = false
    message.success(`已创建下发作业，共 ${scopeApplyTargets.value.length} 台主机`)
    const jobId = data.job?.id || data.job?.job_id || data.id || data.job_id
    if (jobId) startApplyPolling(jobId)
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '下发失败')
  } finally {
    applying.value = false
  }
}

// 轮询作业进度：作业在服务端跑，页面只是它的视图；结束后停表。
function startApplyPolling(jobId) {
  stopApplyPolling()
  activeApplyJobId = jobId
  const generation = applyPollGeneration
  const poll = async () => {
    try {
      const job = (await getLogBatchJob(jobId))?.data?.data
      if (generation !== applyPollGeneration) return
      applyJob.value = job
      if (!job?.is_running) {
        activeApplyJobId = null
        if (!serviceId.value) {
          await loadLevelStatus()
          return
        }
        // 作业结束后配置态会变（原来待下发的变成已同步），刷一次聚合；链路里的"主机配置"
        // 与"数据写入"两层也都跟着变，一起刷掉，免得留在旧结论上。
        await Promise.all([loadApplyState(), loadChain()])
        return
      }
    } catch {
      return
    }
    if (generation === applyPollGeneration) applyJobTimer = setTimeout(poll, APPLY_POLL_INTERVAL)
  }
  poll()
}

function stopApplyPolling() {
  applyPollGeneration += 1
  if (applyJobTimer) {
    clearTimeout(applyJobTimer)
    applyJobTimer = null
  }
}

onUnmounted(stopApplyPolling)
useKeepAliveRefreshLifecycle(() => {
  if (activeApplyJobId) startApplyPolling(activeApplyJobId)
}, stopApplyPolling)

let formatRefreshTimer = null
let formatRefreshGeneration = 0

function stopFormatRefresh() {
  formatRefreshGeneration += 1
  if (formatRefreshTimer) clearTimeout(formatRefreshTimer)
  formatRefreshTimer = null
}

function startFormatRefresh() {
  stopFormatRefresh()
  const generation = formatRefreshGeneration
  const poll = async () => {
    const selectedService = serviceId.value
    if (selectedService && activeTab.value === 'config' && !configLoading.value) {
      try {
        const response = await getApplicationServiceLogConfig(selectedService)
        if (generation !== formatRefreshGeneration || selectedService !== serviceId.value) return
        const states = new Map((response?.data?.data?.logs || []).map((row) => [row.log_definition, row]))
        // Only merge verification fields: background refresh must not overwrite inline configuration edits.
        logRows.value = logRows.value.map((row) => {
          const current = states.get(row.log_definition)
          if (!current) return row
          const format = Object.fromEntries(Object.entries(current).filter(([key]) => key.startsWith('format_')))
          return { ...row, ...format }
        })
        if (verifyTarget.value) {
          verifyTarget.value = logRows.value.find((row) => row.log_definition === verifyTarget.value.log_definition) || verifyTarget.value
        }
      } catch {
        // Keep the last readable result; the next active-page refresh can recover without erasing configuration.
      }
    }
    if (generation === formatRefreshGeneration) formatRefreshTimer = setTimeout(poll, 10000)
  }
  formatRefreshTimer = setTimeout(poll, 10000)
}

onUnmounted(stopFormatRefresh)
useKeepAliveRefreshLifecycle(startFormatRefresh, stopFormatRefresh)

function openVerifyDialog(record) {
  if (!canEditConfig.value) return
  // 单条认证：清掉批量目标，否则弹窗优先按 targets 渲染，会把这一条当成上一批的一部分。
  batchVerifyTargets.value = []
  verifyTarget.value = record
  verifyDialogVisible.value = true
}

// 批量格式认证：只把**能认证**的（已挂解析规则的）行交给弹窗，其余明确跳过并说清为什么——
// 静默少认证几条比拒绝更糟：用户以为都验过了。
function openBatchVerify() {
  if (!canEditConfig.value) return
  const rows = selectedLogRows.value
  if (!rows.length) {
    message.warning('请先勾选要认证的日志')
    return
  }
  const eligible = rows.filter((row) => canVerifyLogFormat(row, serviceId.value))
  if (!eligible.length) {
    message.warning('勾选的日志都没有关联解析规则（不会被采集），无法认证格式：先到部署模板里给它们挂规则。')
    return
  }
  if (eligible.length < rows.length) {
    message.info(`已跳过 ${rows.length - eligible.length} 条还没挂解析规则的日志`)
  }
  verifyTarget.value = null
  batchVerifyTargets.value = eligible.map((row) => ({ log_definition: row.log_definition, name: row.name }))
  verifyDialogVisible.value = true
}

// ── 层级视图：非服务节点下的"下一层清单 + 指标条" ──────────────────────────────
//
// 日志配置在非服务节点显示下一层的清单和指标条，点行下钻一级，直到进入服务级界面。
//
// 折叠口径全部在 util/logLevelOverview（纯函数，可直测）：上层行的数字 = 它下面那些服务行之和，
// 指标条 = 清单之和 —— 上下层数字必须同源，否则"指标条说 3、点进去是 4"就没人信了。

const levelDimensionMeta = computed(() => levelDimension(scope.value?.nodeType) || { key: 'project', label: '项目' })

const levelView = computed(() => (serviceId.value ? { dimension: null, rows: [] } : buildLevelRows({
  scope: scope.value,
  projects: levelProjects.value,
  businessSystems: levelBusinessSystems.value,
  services: levelServices.value,
  statusByService: levelStatusByService.value,
})))

const levelRows = computed(() => levelView.value.rows)
const levelMetrics = computed(() => buildLevelMetrics(levelRows.value))

// 日志查询取选中范围和树搜索结果的交集，不改变配置和存储页签的节点范围。
const treeSearchServiceIds = ref(null)
const serviceHiddenByTreeSearch = computed(() => Boolean(
  serviceId.value && treeSearchServiceIds.value && !treeSearchServiceIds.value.has(serviceId.value),
))
const queryCandidateServices = computed(() => {
  if (!showQueryTab.value || serviceId.value) return []
  const services = servicesUnderScope(scope.value, levelServices.value, levelBusinessSystems.value)
  const matchedIds = treeSearchServiceIds.value
  return matchedIds ? services.filter((service) => matchedIds.has(service.id)) : services
})

// 跨服务查询头部的层级路径（如 yilake / aos）：scope 里只带节点自己的名字，
// 上级名由层级视图的名单反推。
const queryScopeTrail = computed(() => {
  if (serviceId.value) return []
  const current = scope.value
  const system = current?.businessSystemId != null
    ? levelBusinessSystems.value.find((item) => item.id === current.businessSystemId)
    : null
  const projectName = system ? levelProjects.value.find((project) => project.id === system.project)?.name : null
  if (current?.nodeType === 'project') return [current.nodeTitle]
  if (current?.nodeType === 'businessSystem') return [projectName, current.nodeTitle].filter(Boolean)
  if (current?.nodeType === 'environment') {
    return [projectName, current.businessSystemName || system?.name, current.environmentName].filter(Boolean)
  }
  return []
})

// 跨服务查询的维度列名称映射（编码 → 名称）：项目/业务系统来自层级视图已拉的两份名单，
// 环境单独拉一次全量（环境不挂在业务系统下，编码全局唯一，一份映射全局可用）。
const queryDimensionNames = computed(() => {
  const projects = {}
  for (const project of levelProjects.value) projects[project.code] = project.name
  const businessSystems = {}
  for (const system of levelBusinessSystems.value) businessSystems[system.code] = system.name
  return { projects, businessSystems, environments: queryEnvironmentNames.value }
})
const queryEnvironmentNames = ref({})

async function loadQueryEnvironmentNames() {
  if (Object.keys(queryEnvironmentNames.value).length) return
  try {
    const rows = await fetchAllPages(getBusinessEnvironmentList, { enabled: true })
    queryEnvironmentNames.value = Object.fromEntries(rows.map((row) => [row.code, row.name]))
  } catch (error) {
    // 名称映射只是显示优化：取不到就显示编码，不阻塞查询。
    console.warn('[log_center] 读取环境名单失败', error?.response?.data?.msg || error?.message)
  }
}

// 下钻 = 换 scope：左树的选中态本来就是按回传的 scope 反推的（ServiceTree 的 scopeKey），
// 所以这里只要把 scope 指过去，树的高亮会自动跟上，不需要另外通知树。
function drillDown(target) {
  if (!target?.nodeType) return
  selectScope(target)
}

// 加载层级视图的成员名单与日志状态汇总。选中服务时清空（那些数据只有层级视图用得上）。
async function loadLevelView() {
  if (serviceId.value) {
    levelProjects.value = []
    levelBusinessSystems.value = []
    levelServices.value = []
    levelStatusByService.value = {}
    levelPendingError.value = ''
    return
  }
  levelLoading.value = true
  levelPendingError.value = ''
  try {
    const [projects, businessSystems, services] = await Promise.all([
      fetchAllPages(getProjectList, { enabled: true }),
      fetchAllPages(getBusinessSystemList, { enabled: true }),
      fetchAllPages(getApplicationServiceList),
    ])
    levelProjects.value = projects
    levelBusinessSystems.value = businessSystems
    levelServices.value = services
    await loadQueryEnvironmentNames()
    await loadLevelStatus()
  } catch (error) {
    // 不静默：清单空着与"这个范围没有服务"在界面上都是空表格。
    levelServices.value = []
    levelStatusByService.value = {}
    message.error(error?.response?.data?.msg || error?.message || '加载层级日志视图失败')
  } finally {
    levelLoading.value = false
  }
}

// 日志状态汇总：只问**这一层实际列出的那些服务**（范围内的），因为接口一次最多 200 个服务，
// 而"下辖服务"正是清单本身要显示的东西。
async function loadLevelStatus() {
  const ids = [...new Set(levelRows.value.flatMap((row) => row.serviceIds))]
  if (!ids.length) {
    levelStatusByService.value = {}
    return
  }
  const response = await getApplicationServiceLogStatusSummary(ids)
  const data = response?.data?.data || {}
  levelTierRecords.value = Object.entries(data.tier_names || {}).map(([id, name]) => ({ id: Number(id), name }))
  levelStatusByService.value = Object.fromEntries((data.items || []).map((item) => [item.service_id, item]))
  // 配置态算不出来时后端给 pending_error（且每项的 pending 为 null）——界面显示"-"而不是 0。
  levelPendingError.value = data.pending_error || ''
}

// ── 配置差异（「查看配置差异」） ─────────────────────────────────────────────
//
// 回答"这次下发会改什么"：后端把期望片段（与下发同一条渲染路径）与主机上**已下发**的
// inputs.d 片段逐文件比对后返回，行级 diff 在弹窗里算。
// 入口默认落在**待下发的那台**主机上（用户就是想看"为什么它待下发"）；没有待下发的就用第一台。
// 配置态的展示文案（与「日志采集」页的筛选项同一套说法）。
const CONFIG_STATE_LABEL = { synced: '已同步', drift: '待下发', never: '从未下发', unknown: '状态未知' }

const configDiffHostOptions = computed(() => carryingHosts.value
  .filter((host) => host.managed && host.target_id)
  .map((host) => ({
    label: `${hostLabel(host)}${host.config_state && host.config_state !== 'synced' ? `（${CONFIG_STATE_LABEL[host.config_state] || host.config_state}）` : ''}`,
    value: host.target_id,
  })))

const configDiffHostLabel = computed(() => {
  const host = carryingHosts.value.find((item) => item.target_id === configDiffTargetId.value)
  return host ? hostLabel(host) : ''
})

const diffButtonTooltip = '看这次下发会改动主机上的哪些采集片段（逐文件给出"新增/修改/删除"与行级差异）。'
  + '差异内容要读主机上的 inputs.d 才有——库里只落指纹。只读，不会下发、不会改主机上的文件。'

function openConfigDiff() {
  const hosts = carryingHosts.value.filter((host) => host.managed && host.target_id)
  if (!hosts.length) {
    message.warning('该服务没有已纳管的承载主机，没有可下发/可对比的配置')
    return
  }
  // 默认挑一台**待下发**的（drift/never/unknown）：那才是用户点开这个弹窗要问的问题。
  const pending = hosts.find((host) => host.config_state && host.config_state !== 'synced')
  configDiffOpen.value = true
  loadConfigDiff((pending || hosts[0]).target_id)
}

function selectConfigDiffHost(targetId) {
  loadConfigDiff(targetId)
}

async function loadConfigDiff(targetId) {
  if (!targetId) return
  configDiffTargetId.value = targetId
  configDiffLoading.value = true
  configDiffError.value = ''
  try {
    const response = await getLogTargetConfigDiff(targetId, serviceId.value ? { application_service_id: serviceId.value } : undefined)
    configDiff.value = response?.data?.data || null
  } catch (error) {
    configDiff.value = null
    configDiffError.value = error?.response?.data?.msg || error?.message || '读取配置差异失败'
  } finally {
    configDiffLoading.value = false
  }
}

async function loadLogConfig() {
  resetGlobResults()
  if (!serviceId.value) {
    logRows.value = []
    return
  }
  configLoading.value = true
  configError.value = ''
  // 先清掉上一个服务的数据：留着会让表格在新响应到达前显示**别的服务的日志**（串台），
  // 总开关也会短暂沿用上一个服务的值。
  logRows.value = []
  serviceCollectEnabled.value = null
  serviceCodeRef.value = ''
  serviceDefaultTierId.value = null
  try {
    const response = await getApplicationServiceLogConfig(serviceId.value)
    const data = response?.data?.data || {}
    selectedTierNames.value = data.tier_names || {}
    selectedFilterNames.value = data.filter_names || {}
    logRows.value = data.logs || []
    // 重载后剔掉已经不在的行（模板改了日志定义、别的标签页删了）：勾选里留着不存在的 id 会让
    // 批量提交带上无效项（后端逐条拒绝），界面上却看不出哪一条出了问题。
    const existing = new Set(logRows.value.map((row) => row.log_definition))
    selectedLogKeys.value = selectedLogKeys.value.filter((key) => existing.has(key))
    serviceCollectEnabled.value = data.log_collection_enabled === true
    serviceCodeRef.value = data.service_code || ''
    // 旧记录缺失服务档位时明确提示补选，不自动使用平台默认档。
    serviceDefaultTierId.value = data.log_retention_tier ?? null
  } catch (error) {
    // 不静默：加载失败与"确实没有日志定义"在界面上都是空表格（2026-09-19 现场教训）。
    logRows.value = []
    configError.value = error?.response?.data?.msg || error?.message || '加载日志配置失败'
  } finally {
    configLoading.value = false
  }
}

async function loadStorage() {
  // 选中服务：按服务收窄（后端把 ES 查询缩到该服务的索引）。
  // 未选中（全部/项目/业务系统/环境）：取全量，再按树的 scope 在本地过滤——水位是集群级快照，
  // 与"看哪一层"无关，所以顶层数据一次取回，切层级不再打 ES。
  const serviceCode = serviceId.value ? serviceCodeRef.value : ''
  if (serviceId.value && !serviceCode) {
    storageRows.value = []
    return
  }
  storageLoading.value = true
  storageError.value = ''
  expandedStream.value = null
  try {
    const clusters = await getElasticsearchClusterList({ page_size: 1 })
    const clusterId = clusters?.data?.data?.results?.[0]?.id
    if (!clusterId) {
      storageError.value = '还没有可用的 Elasticsearch 集群，请先到「日志存储」页添加'
      storageRows.value = []
      return
    }
    const response = await getLogStorageOverview(clusterId, serviceId.value ? { application_service_id: serviceId.value } : undefined)
    const data = response?.data?.data || {}
    storageCluster.value = data.cluster || null
    storageGeneratedAt.value = data.generated_at || ''
    storageAllocation.value = data.allocation || []
    storageAllocError.value = data.alloc_error || ''
    storageDims.value = data.dims || { projects: [], business_systems: [], environments: [] }
    storageRows.value = (data.data_streams || [])
      // 同一服务可能有多个档位/多条日志，按流名排序让表格稳定。
      .slice()
      .sort((left, right) => String(left.name).localeCompare(String(right.name), 'zh-CN'))
  } catch (error) {
    storageRows.value = []
    storageError.value = error?.response?.data?.msg || error?.message || '读取水位失败'
  } finally {
    storageLoading.value = false
  }
}

// 树 scope → 维度编码过滤。scope 里给的是 id，水位数据的流名里是 code，
// 所以用响应里的 dims 做映射；映射不到就不过滤（宁可多显示，也不要显示成"空"让人以为没数据）。
function scopeCodes(scope) {
  const dims = storageDims.value || {}
  const codes = { project: [], environment: [], businessSystem: [] }
  // 环境树节点不携带 projectId，必须从所属业务系统解析，不能放宽为跨项目查询。
  const businessSystem = (dims.business_systems || []).find((item) => String(item.id) === String(scope?.businessSystemId))
  const projectId = scope?.projectId ?? businessSystem?.project_id
  // 业务系统节点也要带项目维度：业务系统 code 只在**项目内**唯一，不同项目可以有同 code 的
  // 业务系统（现场：yilake/aos 与另一个项目同名 aos）。只按 code 过滤会把别的项目的流混进来，
  // 表现为"按环境统计里多出不该有的环境"。
  const projectIds = scope?.nodeType === 'project'
    ? [scope.projectId]
    : (['businessSystem', 'environment'].includes(scope?.nodeType) && projectId != null ? [projectId] : (scope?.projectIds || []))
  const environmentIds = scope?.nodeType === 'environment' ? [scope.environment] : (scope?.environmentIds || [])
  const businessSystemId = scope?.businessSystemId
  codes.project = (dims.projects || []).filter((item) => projectIds.includes(item.id)).map((item) => item.code)
  codes.environment = (dims.environments || []).filter((item) => environmentIds.includes(item.id)).map((item) => item.code)
  codes.businessSystem = businessSystemId
    ? (dims.business_systems || []).filter((item) => item.id === businessSystemId).map((item) => item.code)
    : []
  return codes
}

// 未识别流无法证明属于选中分支，只在未限定范围的全局视图展示。
const visibleStorageRows = computed(() => {
  const codes = scopeCodes(scope.value)
  const filtered = storageRows.value.filter((row) => {
    if (!row.recognized && (serviceId.value || scope.value?.nodeType !== 'all'
      || scope.value?.projectIds?.length || scope.value?.environmentIds?.length)) return false
    // 选中服务时不再按树层级过滤（数据本身就是该服务的）；未选中时按 scope 的维度码过滤。
    if (!serviceId.value) {
      if (row.recognized) {
        if (codes.project.length && !codes.project.includes(row.project)) return false
        if (codes.environment.length && !codes.environment.includes(row.environment)) return false
        if (codes.businessSystem.length && !codes.businessSystem.includes(row.business_system)) return false
      }
    }
    return storageKeywordMatch(row)
  })
  // 未识别流排最后：它们需要人看一眼，但不是这个页面的主角。
  // （recognized=true 是 1，降序才是"已识别的在前"；写成升序会把未识别顶到最前面。）
  return filtered.slice().sort((left, right) => Number(right.recognized) - Number(left.recognized)
    || String(left.name).localeCompare(String(right.name), 'zh-CN'))
})

// 分页仅影响流明细的渲染；汇总、排行和排序仍使用当前范围的全部匹配流。
watch(visibleStorageRows, (rows) => {
  storagePagination.total = rows.length
  const lastPage = Math.max(1, Math.ceil(rows.length / storagePagination.pageSize))
  storagePagination.current = Math.min(storagePagination.current, lastPage)
  expandedStream.value = null
}, { immediate: true })

watch([scope, storageKeyword], () => {
  storagePagination.current = 1
  expandedStream.value = null
}, { deep: true })

function handleStorageTableChange(pager, _filters, _sorter, extra) {
  const sizeChanged = pager.pageSize !== storagePagination.pageSize
  storagePagination.pageSize = pager.pageSize
  storagePagination.current = sizeChanged || extra?.action === 'sort' ? 1 : pager.current
  expandedStream.value = null
}

function storageKeywordMatch(row) {
  const keyword = String(storageKeyword.value || '').trim().toLowerCase()
  if (!keyword) return true
  const haystack = [
    row.name, row.service, row.project, row.environment, row.business_system, row.tier,
  ].map((value) => String(value || '').toLowerCase()).join(' ')
  return haystack.includes(keyword)
}

const unrecognizedStreams = computed(() => visibleStorageRows.value.filter((row) => !row.recognized))

function toggleBackingIndices(record) {
  expandedStream.value = expandedStream.value?.name === record.name ? null : record
}

// 历史流（改档位后留下的旧流，已停止写入）由**后端**判定并随每条流返回 `historical`：
// 只有后端知道"该服务当前生效的档位集合"（覆盖档位 → 必填服务默认档位），
// 而且这个判定在全局视图里同样成立（前端推不出全局视图的生效档位）。
// 字段缺失（旧构建）时一律按"不是历史流"处理——宁可少标，也不要把正在写的流错标成停写。
function isHistoricalTier(stream) {
  return Boolean(stream?.historical)
}

function ilmStateLabel(state) {
  return { unmanaged: '未托管', partial_unmanaged: '部分未托管', multiple_phases: '多阶段', query_failed: '查询失败', unknown: '未知', ERROR: '执行错误' }[state] || state || '未知'
}

function ilmStateColor(state) {
  if (['query_failed', 'ERROR'].includes(state)) return 'red'
  if (!state || ['unmanaged', 'partial_unmanaged', 'unknown'].includes(state)) return 'orange'
  return 'blue'
}

// 按树选中的层级决定聚合维度：全部 → 按项目；项目 → 按业务系统；业务系统 → 按环境；
// 环境 → 按逻辑服务。选中具体服务时不聚合（直接看它的流）。
const groupDimension = computed(() => {
  switch (scope.value?.nodeType) {
    case 'all': return { key: 'project', label: '项目' }
    case 'project': return { key: 'business_system', label: '业务系统' }
    case 'businessSystem': return { key: 'environment', label: '环境' }
    case 'environment': return { key: 'service', label: '逻辑服务' }
    default: return null
  }
})

function environmentCodeById(environmentId) {
  const found = (storageDims.value.environments || []).find((item) => item.id === environmentId)
  return found ? found.code : ''
}

function environmentNameByCode(code) {
  const found = (storageDims.value.environments || []).find((item) => item.code === code)
  return found ? found.name : code
}

// 该层的**全部**成员（含一条日志都没有的），数据源是 dims 而不是流——否则"某个项目一条日志
// 都没有"这件事就看不见了，而那正是要看的（漏配/维度已删/服务没建）。
const groupEntries = computed(() => {
  const dimension = groupDimension.value
  if (!dimension || serviceId.value) return []
  const dims = storageDims.value || {}
  const current = scope.value || {}
  if (dimension.key === 'project') {
    return (dims.projects || []).map((item) => ({ code: item.code, name: item.name }))
  }
  if (dimension.key === 'business_system') {
    return (dims.business_systems || [])
      .filter((item) => item.project_id === current.projectId)
      .map((item) => ({ code: item.code, name: item.name }))
  }
  if (dimension.key === 'environment') {
    // 环境是**服务上的属性**（assets_business_environment 不挂在业务系统下），所以"该业务系统下的
    // 环境"只能由它名下服务反推：这样即使一条流都没有，配置过的环境也能列出来。
    // 收窄必须用 (project_id, code) 双码：业务系统 code 只在项目内唯一，只按 code 会把别的项目里
    // 同 code 业务系统的环境也反推进来（现场：yilake/aos 多出了 test）。
    const businessSystem = (dims.business_systems || []).find((item) => item.id === current.businessSystemId)
    const businessSystemCode = businessSystem?.code
    const projectId = current.projectId ?? businessSystem?.project_id ?? null
    const codes = [...new Set((dims.services || [])
      .filter((item) => !businessSystemCode || item.business_system === businessSystemCode)
      // 老后端/旧缓存可能没带 project_id：缺列时无法区分，放行（退回旧行为）而不是清空。
      .filter((item) => projectId == null || item.project_id == null || String(item.project_id) === String(projectId))
      .map((item) => item.environment)
      .filter(Boolean))]
    return codes.map((code) => ({ code, name: environmentNameByCode(code) }))
  }
  if (dimension.key === 'service') {
    const environmentCode = environmentCodeById(current.environment)
    const businessSystem = (dims.business_systems || []).find((item) => item.id === current.businessSystemId)
    const projectId = current.projectId ?? businessSystem?.project_id
    // 环境码全局复用，必须同时限定项目和业务系统，避免混入其他服务树分支。
    return (dims.services || [])
      .filter((item) => !environmentCode || item.environment === environmentCode)
      .filter((item) => item.business_system === businessSystem?.code)
      .filter((item) => String(item.project_id) === String(projectId))
      .map((item) => ({ code: item.code, name: item.name }))
  }
  return []
})

// 容量视角：按维度聚合占用，降序 + 占比。未识别流没有维度信息，不进聚合（另有提示）。
//
// 分组以 groupEntries（维度表的全部成员）为准，再补上"流里有、维度表里没有"的编码
// （维度被停用/删除后的遗留流）——两个方向都不能漏：漏了前者看不到空分组，
// 漏了后者会让这些流从统计里消失（它们在明细表里还在，数字却对不上）。
const storageGroups = computed(() => {
  const dimension = groupDimension.value
  if (!dimension || serviceId.value) return []
  const buckets = new Map()
  const ensure = (code, name, extra = false) => {
    const key = code || '(未设置)'
    if (!buckets.has(key)) {
      buckets.set(key, {
        name: name || key, extra,
        streams: 0, docs: 0, bytes: 0, historicalBytes: 0, historicalStreams: 0, unhealthy: 0,
      })
    }
    return buckets.get(key)
  }
  for (const entry of groupEntries.value) ensure(entry.code, entry.name)

  for (const row of visibleStorageRows.value) {
    if (!row.recognized) continue
    const code = row[dimension.key] || ''
    const bucket = ensure(code, code, !groupEntries.value.some((entry) => entry.code === code))
    bucket.streams += 1
    bucket.docs += Number(row.docs || 0)
    bucket.bytes += Number(row.bytes || 0)
    if (row.historical) {
      bucket.historicalBytes += Number(row.bytes || 0)
      bucket.historicalStreams += 1
    }
    if (row.health && row.health !== 'green') bucket.unhealthy += 1
  }
  // 零占用的分组按名字排序放在后面（有占用的按占用降序）。
  const list = [...buckets.values()].sort((left, right) => right.bytes - left.bytes
    || String(left.name).localeCompare(String(right.name), 'zh-CN'))
  const total = list.reduce((sum, item) => sum + item.bytes, 0)
  return list.map((item) => ({ ...item, share: total ? Math.round((item.bytes / total) * 1000) / 10 : 0 }))
})

// 饼图只画有占用的分组（占比对 0 没有意义），前 8 项 + 其他。
const storagePieOption = computed(() => buildStorageUsagePieOption(storageGroups.value, {
  title: `${groupDimension.value?.label || ''}占用占比`,
  formatBytes,
}))

const groupColumns = computed(() => [
  { title: groupDimension.value?.label || '分组', dataIndex: 'name', key: 'name' },
  { title: 'data stream', dataIndex: 'streams', key: 'streams', width: 110 },
  { title: '文档数', key: 'docs', width: 130 },
  { title: '磁盘占用', key: 'bytes', width: 120 },
  { title: '其中历史', key: 'historicalBytes', width: 120 },
  { title: '占比', key: 'share', width: 180 },
  { title: '健康异常', dataIndex: 'unhealthy', key: 'unhealthy', width: 100 },
])

// 统计口径 = 当前**显示中**的流（全量视图会按树的层级过滤），否则数字和表格对不上。
const storageSummary = computed(() => {
  if (!visibleStorageRows.value.length) return null
  // 活跃/历史分开算：两者语义不同——前者是当前成本，后者是"还占着盘、但已不再写入"的沉淀。
  // 合成一个数看不出问题，也没法判断"该不该清理"。
  return visibleStorageRows.value.reduce((acc, row) => {
    const historical = isHistoricalTier(row)
    return {
      streams: acc.streams + 1,
      docs: acc.docs + Number(row.docs || 0),
      bytes: acc.bytes + Number(row.bytes || 0),
      historicalStreams: acc.historicalStreams + (historical ? 1 : 0),
      activeBytes: acc.activeBytes + (historical ? 0 : Number(row.bytes || 0)),
      historicalBytes: acc.historicalBytes + (historical ? Number(row.bytes || 0) : 0),
      unhealthy: acc.unhealthy + (row.health && row.health !== 'green' ? 1 : 0),
    }
  }, { streams: 0, docs: 0, bytes: 0, historicalStreams: 0, activeBytes: 0, historicalBytes: 0, unhealthy: 0 })
})

// 切服务：日志配置立刻读（页面主体），水位留到切到那个 tab 再读（一次 ES 调用）。
watch(serviceId, async () => {
  resetGlobResults()
  verifyDialogVisible.value = false
  configFilters.name = ''
  configFilters.path = ''
  // 勾选的日志是**上一条服务**的日志定义，换服务必须清掉：留着的话批量请求会带着
  // 别的服务的行，被后端逐条拒绝（ok=false），看起来像"批量保存坏了"。
  clearLogSelection()
  batchVerifyTargets.value = []
  storageRows.value = []
  storageError.value = ''
  expandedStream.value = null
  stopApplyPolling()
  applyJob.value = null
  applyState.value = null
  applyStateError.value = ''
  deploymentRecords.value = []
  // 一开始就置 loading：否则从"清空"到 loadApplyState 真正发出请求之间，汇总区会显示
  // "该服务还没有绑定任何部署实例"——又是一句一闪而过的错话。
  applyStateLoading.value = Boolean(serviceId.value)
  // 三个读操作互不依赖，并发发出去（原先串行，把闪烁窗口拉长到三次往返）。
  await Promise.all([loadLogConfig(), loadApplyState(), loadVerifyDeployments()])
  // 采集链路只读库 + 两次 ES 查询（pipeline 存在性、窗口内写入量），跟着服务一起刷。
  // 有意不在这里自动查 Filebeat 运行态：那是逐台给主机发命令，服务下主机多时会让选服务变慢；
  // 状态是快照，链路里会明确写"状态未知，需刷新"，用户点一下按钮即可（见 refreshChainRuntime）。
  loadChain()
  // 水位依赖 log-config 里的服务编码，必须等它回来再读；未选中服务时也要读（全量视图）。
  if (activeTab.value === 'storage') await loadStorage()
  // 层级视图：选中服务时它会清空（那些数据只有非服务节点用得上）。
  loadLevelView()
}, { immediate: true })

// 树选到项目/业务系统/环境时，数据不用重取（全量已在本页），只按维度过滤即可；
// 但若还没取过全量（例如一直停在配置 tab），切到水位 tab 时会补一次。
watch(() => [scope.value?.nodeType, scope.value?.projectId, scope.value?.businessSystemId, scope.value?.environment],
  () => {
    if (expandedStream.value) expandedStream.value = null
    if (activeTab.value === 'storage' && !serviceId.value && !storageRows.value.length && !storageLoading.value) {
      loadStorage()
    }
    // 在同为"非服务节点"的两层之间下钻（项目→业务系统→环境）时时 serviceId 没变，
    // 所以层级视图要在这里跟着重算（否则点行下钻后清单还停在上一层）。
    if (!serviceId.value) loadLevelView()
  })

watch(activeTab, async (tab) => {
  // 选中服务时受"必须知道服务编码"约束；未选中时任何层级都可以读全量。
  const canLoad = serviceId.value ? Boolean(serviceCodeRef.value) : true
  if (tab === 'storage' && canLoad && !storageRows.value.length && !storageError.value) {
    await loadStorage()
  }
})

// 查看只使用 log-config 自带的已选名称，不为回显请求写入候选。
watch(canEditConfig, (allowed) => {
  if (!allowed) return
  getLogCollectionFilterRules({ page_size: 200 })
    .then((response) => { filterRuleRecords.value = response?.data?.data?.results || [] })
    .catch(() => { filterRuleRecords.value = [] })
  getLogRetentionTiers({ page_size: 100 })
    .then((response) => { retentionTierRecords.value = response?.data?.data?.results || [] })
    .catch(() => { retentionTierRecords.value = [] })
}, { immediate: true })
</script>

<style scoped>
.tier-capacity-usage {
  display: flex;
  align-items: center;
  gap: 8px;
}

/* 长日志列表随页面滚动，服务树保持可见；仅覆盖本页，避免影响其他资产页。 */
.log-center :deep(.tree-panel) {
  position: sticky;
  top: 12px;
}
.log-center :deep(.service-tree) {
  height: calc(100dvh - 56px);
  min-height: 0;
  overscroll-behavior-y: contain;
}
@media (max-width: 900px) {
  .log-center :deep(.tree-panel) { position: static; }
  .log-center :deep(.service-tree) { height: auto; max-height: 320px; }
}
.log-center-content {
  min-width: 0;
  padding: 12px;
  background: #fff;
  border-radius: 6px;
}
.log-center-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
}
.log-center-title {
  font-size: 14px;
  font-weight: 500;
}
.config-filters {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr));
  gap: 12px;
  margin-bottom: 12px;
}
.config-filter-field {
  display: grid;
  gap: 6px;
  min-width: 0;
}
.config-filter-field :deep(.ant-input-affix-wrapper) {
  width: 100%;
  min-width: 0;
}
.config-filter-actions {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.apply-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
}
.apply-left {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.apply-switch {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  gap: 6px;
}
.apply-switch-label {
  font-size: 13px;
  white-space: nowrap;
}
.config-state-error { overflow-wrap: anywhere;
}
.apply-sep {
  color: rgba(0, 0, 0, 0.15);
}
.apply-summary {
  font-size: 13px;
}
.apply-muted {
  color: rgba(0, 0, 0, 0.45);
}
.apply-error {
  color: #d4380d;
}
.apply-unmanaged {
  margin-bottom: 8px;
}
.apply-progress {
  margin-bottom: 8px;
}
.apply-failure-details {
  margin-top: 8px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
/* 批量操作栏：只在勾选后出现，靠近表格（勾选与动作在同一视野里，不用往回滚找按钮）。 */
.batch-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 6px 12px;
  margin-bottom: 8px;
  background: #e6f4ff;
  border: 1px solid #91caff;
  border-radius: 6px;
}
.batch-count {
  font-size: 13px;
  font-weight: 500;
  white-space: nowrap;
}
.batch-filter-form :deep(.ant-form-item) {
  margin-bottom: 12px;
}
.storage-section-title {
  margin: 4px 0 8px;
  font-size: 13px;
  font-weight: 500;
}
.storage-stream-search {
  display: block;
  max-width: 340px;
  margin-bottom: 8px;
}
/* 展开行里的后备索引：给个小标题 + 内层表格，和主表区分开。 */
.backing-indices {
  padding: 8px 12px 12px;
  background: #fafafa;
  border-radius: 6px;
}
.backing-indices__title {
  margin-bottom: 8px;
  color: #425066;
  font-size: 13px;
  font-weight: 500;
}
/* 采集链路：一行放不下就换行；异常层用颜色标出来（层名本身也是结论，不只是装饰）。 */
.chain-bar {
  padding: 8px 12px;
  margin-bottom: 8px;
  background: #fafafa;
  border-radius: 6px;
}
.chain-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}
.chain-title {
  font-size: 13px;
  font-weight: 500;
}
.chain-layers {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 16px;
}
.chain-layer {
  font-size: 12px;
  white-space: nowrap;
  cursor: default;
}
.path-toggle {
  margin-left: 6px;
}
.path-macro-tag {
  margin-left: 6px;
  font-size: 11px;
}
.chain-layer.chain-warn {
  color: #d48806;
}
.chain-layer.chain-drift,
.chain-layer.chain-error {
  color: #cf1322;
}
.switch-tier-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 8px;
}
.field-hint {
  margin-top: 4px;
  color: rgba(0, 0, 0, 0.45);
  font-size: 12px;
}
.log-rule-missing {
  color: #d4380d;
}
.extra-processors-editor {
  font-family: "JetBrains Mono", "Cascadia Code", monospace;
  font-size: 13px;
  line-height: 1.55;
  tab-size: 2;
}
.extra-drop-warning {
  margin-bottom: 12px;
}
.extra-condition-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.extra-condition-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.extra-field-input {
  flex: 0 0 200px;
}
.extra-op-input {
  flex: 0 0 120px;
}
.extra-value-input {
  flex: 1;
}
.extra-preview {
  margin-top: 12px;
}
.extra-preview-json {
  margin: 4px 0 0;
  padding: 8px;
  background: #f7f8fa;
  border: 1px solid #e5e7eb;
  border-radius: 4px;
  font-family: "JetBrains Mono", "Cascadia Code", monospace;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
