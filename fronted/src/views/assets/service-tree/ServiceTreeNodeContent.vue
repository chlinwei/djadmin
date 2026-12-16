<template>
  <section class="node-content">
    <template v-if="!abnormalOnly">
    <a-breadcrumb class="node-breadcrumb">
      <a-breadcrumb-item v-for="(item, index) in breadcrumbs" :key="index">
        <a v-if="item.scope" href="#" @click.prevent="emit('navigate', item.scope)">{{ item.title }}</a>
        <span v-else>{{ item.title }}</span>
      </a-breadcrumb-item>
    </a-breadcrumb>
    <header class="node-content-header">
      <div>
        <div class="node-content-kicker">{{ containerTarget?.typeLabel || levelLabel }}</div>
        <h2>{{ scope.nodeTitle || '全部业务' }}</h2>
      </div>
      <a-space>
        <!-- 保留 Space 子项位置，避免提示切换时复用到操作按钮。 -->
        <span v-show="runtimeRefreshError" key="runtime-feedback">
          <a-tooltip v-if="runtimeRefreshError" :title="runtimeRefreshError" placement="top">
            <a-tag color="warning">状态读取失败</a-tag>
          </a-tooltip>
        </span>
        <template v-if="scope.nodeType === 'businessSystem' && entity">
          <a-tooltip v-if="canViewBusiness() && canManageTree()" title="编辑">
            <a-button size="small" type="primary" @click="emit('edit-business-system', entity)">
              <FontAwesomeIcon :icon="['fa', 'edit']" />
            </a-button>
          </a-tooltip>
          <ViewRecordButton v-else-if="canViewBusiness()" @click="emit('edit-business-system', entity)" />
          <a-tooltip title="删除">
            <a-button v-permission="'assets:service-tree:manage'" class="delBtn" size="small" type="primary" danger @click="emit('delete-business-system', entity)">
              <FontAwesomeIcon :icon="['fas', 'trash-can']" />
            </a-button>
          </a-tooltip>
        </template>
        <template v-else-if="scope.nodeType === 'service' && entity">
          <a-tooltip v-if="canViewService() && canManageService('update')" title="编辑">
            <a-button size="small" type="primary" @click="emit('edit-service', entity)">
              <FontAwesomeIcon :icon="['fa', 'edit']" />
            </a-button>
          </a-tooltip>
          <ViewRecordButton v-else-if="canViewService()" @click="emit('edit-service', entity)" />
          <a-tooltip v-if="canViewService() && canManageService('create')" title="复制" placement="top">
            <a-button v-permission="'assets:service-tree:manage'" size="small" @click="emit('copy-service', entity)">
              <FontAwesomeIcon :icon="['fas', 'copy']" />
            </a-button>
          </a-tooltip>
          <a-tooltip v-if="canManageService('delete')" title="删除">
            <a-button v-permission="'assets:service-tree:manage'" class="delBtn" size="small" type="primary" danger @click="emit('delete-service', entity)">
              <FontAwesomeIcon :icon="['fas', 'trash-can']" />
            </a-button>
          </a-tooltip>
        </template>
        <a-tag v-if="staleCount" color="warning">状态过期（{{ staleCount }}）</a-tag>
        <a-tag v-else-if="abnormalCount === 0" :color="summaryStatus.color">{{ summaryStatus.label }}</a-tag>
      </a-space>
    </header>

    <a-spin :spinning="loading">
      <div v-if="metrics.length" class="metric-band" :class="{ 'metric-band--instance': scope.nodeType === 'deployment' }">
        <div v-for="metric in metrics" :key="metric.label" class="metric-item">
          <span class="metric-label">{{ metric.label }}</span>
          <strong :class="{ 'metric-danger': metric.danger }">
            <RouterLink v-if="metric.label === '异常实例' && metric.value > 0 && canViewAbnormalInstances()" class="abnormal-count-link" :to="buildAbnormalInstancesLocation(scope)" aria-label="查看异常实例明细">{{ metric.value }}</RouterLink>
            <template v-else>{{ metric.value }}</template>
          </strong>
        </div>
      </div>

      <a-descriptions v-if="scope.nodeType === 'businessSystem' && entity" bordered :column="{ xs: 1, sm: 2 }" size="small" class="node-summary">
        <a-descriptions-item label="系统编码">{{ entity.code || '-' }}</a-descriptions-item>
        <a-descriptions-item label="负责人">{{ entity.owner || '-' }}</a-descriptions-item>
        <a-descriptions-item label="状态"><EnabledSwitch v-model:checked="entity.enabled" :endpoint="`assets/business-systems/${entity.id}/`" permission="assets:service-tree:manage" /></a-descriptions-item>
        <a-descriptions-item label="备注">{{ entity.remark || '-' }}</a-descriptions-item>
      </a-descriptions>

      <a-descriptions v-else-if="scope.nodeType === 'service' && entity" bordered :column="{ xs: 1, sm: 2 }" size="small" class="node-summary">
        <a-descriptions-item label="业务系统">{{ entity.business_system_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="环境">{{ entity.environment_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="部署形态">{{ entity.topology_type === 'cluster' ? '集群' : entity.topology_type === 'load_balancer' ? '负载均衡' : '单机' }}</a-descriptions-item>
        <a-descriptions-item v-if="entity.topology_type === 'cluster'" label="集群模型">{{ entity.cluster_profile_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="应用">{{ entity.application_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="应用版本">{{ entity.application_version_name || '-' }}</a-descriptions-item>
        <a-descriptions-item label="部署模板">
          <a v-if="entity.deployment_template && canView" href="#" class="deployment-template-link" @click.prevent="openDeploymentTemplate">{{ entity.deployment_template_name || '查看部署模板' }}</a>
          <template v-else>{{ entity.deployment_template_name || '-' }}</template>
        </a-descriptions-item>
        <a-descriptions-item v-if="entity.topology_type !== 'standalone'" :label="entity.cluster_type === 'ha' ? 'HA VIP' : entity.topology_type === 'load_balancer' ? '负载均衡地址' : '入口地址'">{{ entity.access_address || '-' }}</a-descriptions-item>
        <a-descriptions-item label="备注">{{ entity.remark || '-' }}</a-descriptions-item>
      </a-descriptions>

      <a-descriptions v-else-if="scope.nodeType === 'deployment' && detail" bordered :column="{ xs: 1, sm: 2 }" size="small" class="node-summary">
        <a-descriptions-item label="实例名称">{{ detail.instance_name }}</a-descriptions-item>
        <template v-if="containerTarget">
          <a-descriptions-item label="控制类型">{{ containerTarget.controlLabel }}</a-descriptions-item>
          <a-descriptions-item v-if="containerTarget.compose" label="Compose 项目">{{ containerTarget.config?.project_name || '未配置' }}</a-descriptions-item>
          <a-descriptions-item :label="containerTarget.compose ? 'Compose 服务' : '容器名称'">
            {{ (containerTarget.compose ? containerTarget.config?.service_name : containerTarget.config?.container_name) || '未配置' }}
          </a-descriptions-item>
          <a-descriptions-item label="期望镜像">{{ containerTarget.config?.expected_image || '未配置' }}</a-descriptions-item>
          <a-descriptions-item label="期望 Tag">{{ containerTarget.config?.expected_image_tag || '未配置' }}</a-descriptions-item>
        </template>
        <a-descriptions-item :label="containerTarget ? '宿主机' : '主机'">{{ deploymentHostName(detail) }}（{{ detail.host_ip || '-' }}）</a-descriptions-item>
        <a-descriptions-item label="运行状态">
          <a-tooltip v-if="detail.runtime_status_output" :title="detail.runtime_status_output" placement="top">
            <a-badge :status="displayRuntimeStatus(detail).status" :text="displayRuntimeStatus(detail).label" />
          </a-tooltip>
          <a-badge v-else :status="displayRuntimeStatus(detail).status" :text="displayRuntimeStatus(detail).label" />
        </a-descriptions-item>
        <a-descriptions-item label="上次检查时间">{{ formatStatusCheckTime(detail.last_status_check_time) }}</a-descriptions-item>
        <a-descriptions-item v-if="detail.cluster_type === 'ha'" label="主备状态">{{ haRoleLabels[detail.ha_role] || '未知' }}</a-descriptions-item>
        <a-descriptions-item label="备注">{{ detail.remark || '-' }}</a-descriptions-item>
      </a-descriptions>
      <a-alert v-if="scope.nodeType === 'deployment' && deploymentTemplateError" type="warning" show-icon
        message="部署模板读取失败" :description="deploymentTemplateError" class="node-summary" />

      <section v-if="scope.nodeType === 'deployment' && detail && containerTarget" class="node-summary container-runtime">
        <div class="child-section-title"><span>容器实际信息</span></div>
        <template v-if="detail.container_runtime?.length">
          <a-descriptions v-for="container in detail.container_runtime" :key="container.id" bordered :column="{ xs: 1, sm: 2 }" size="small">
            <a-descriptions-item label="容器">{{ container.name }}（{{ container.id.slice(0, 12) }}）</a-descriptions-item>
            <a-descriptions-item label="实际镜像">{{ container.image || '-' }}</a-descriptions-item>
            <a-descriptions-item label="容器状态">{{ containerStateLabels[container.state] || container.state }}</a-descriptions-item>
            <a-descriptions-item label="健康检查">{{ container.health === null ? '未配置健康检查' : (containerHealthLabels[container.health] || '未知') }}</a-descriptions-item>
            <a-descriptions-item label="启动时间">{{ formatStatusCheckTime(container.started_at?.startsWith('0001-') ? null : container.started_at) }}</a-descriptions-item>
            <a-descriptions-item label="重启次数">{{ container.restart_count }}</a-descriptions-item>
            <a-descriptions-item label="端口映射" :span="2">{{ formatContainerPorts(container.ports) }}</a-descriptions-item>
          </a-descriptions>
        </template>
        <a-empty v-else-if="Array.isArray(detail.container_runtime)" description="未发现容器" />
        <div v-else class="host-info-missing">{{ detail.runtime_status === 'error' ? '检查失败，未取得容器信息' : '未采集容器信息' }}</div>
      </section>

      <!-- 主机基础信息：来自资产主机详情接口（agent 采集的硬件/系统/磁盘快照）。
           失败（最常见是服务树用户没有 assets:hosts:view 权限）或从未采集时降级成一行提示，
           不阻塞实例信息本身。WebSSH 直接带 host_id 跳资产页的 webssh 终端（新开标签页）。 -->
      <section v-if="scope.nodeType === 'deployment' && detail && detail.host" class="host-info-section">
        <div class="child-section-title">
          <span>{{ containerTarget ? '宿主机信息（整机）' : '主机信息' }}</span>
          <a-tooltip title="打开宿主机 WebSSH（新标签页）" placement="top">
            <a-button v-permission="'assets:hosts:execute'" size="small" aria-label="打开宿主机 WebSSH" @click="openWebSSH(detail)">
              <FontAwesomeIcon :icon="['fas', 'terminal']" />
            </a-button>
          </a-tooltip>
        </div>
        <a-descriptions v-if="hostInfo" bordered :column="{ xs: 1, sm: 2 }" size="small">
          <a-descriptions-item label="主机名">{{ formatHostValue(hostInfo.hostname) }}</a-descriptions-item>
          <a-descriptions-item label="操作系统">{{ hostOsText }}</a-descriptions-item>
          <a-descriptions-item label="CPU">{{ hostCpuText }}</a-descriptions-item>
          <a-descriptions-item label="内存">{{ hostMemoryText }}</a-descriptions-item>
          <a-descriptions-item label="磁盘总量">{{ hostDiskTotalText }}</a-descriptions-item>
          <a-descriptions-item label="磁盘使用率">
            <span v-if="hostInfo.disk_used_percent != null" :class="{ 'host-disk-danger': Number(hostInfo.disk_used_percent) > 85 }">{{ hostInfo.disk_used_percent }}%</span>
            <span v-else>-</span>
          </a-descriptions-item>
        </a-descriptions>
        <template v-if="hostInfo && visibleDisks.length">
          <div class="host-disk-title">磁盘明细（{{ hostInfo.disks.length }} 块）</div>
          <a-table size="small" row-key="device" :columns="hostDiskColumns" :data-source="visibleDisks" :pagination="false" :locale="{ emptyText: '无磁盘数据' }">
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'usage'">
                <span v-if="record.usage_percent != null" :class="{ 'host-disk-danger': Number(record.usage_percent) > 85 }">{{ record.usage_percent }}%</span>
                <span v-else>-</span>
              </template>
            </template>
          </a-table>
          <a-button v-if="hostInfo.disks.length > 8" type="link" size="small" class="host-disk-toggle" @click="showAllDisks = !showAllDisks">
            {{ showAllDisks ? '收起' : `展开全部 ${hostInfo.disks.length} 块` }}
          </a-button>
        </template>
        <div v-else-if="!hostInfoLoading" class="host-info-missing">主机信息不可见或尚未采集（需要资产查看权限且 agent 已采集过数据）</div>
      </section>

      <section v-if="scope.nodeType === 'service' && entity" class="service-ports-section">
        <div class="child-section-title"><span>监听端口</span><span>{{ entity.ports?.length || 0 }} 项</span></div>
        <a-space v-if="entity.ports?.length" direction="vertical" :size="6">
          <div v-for="port in entity.ports" :key="`${port.protocol}:${port.port}`">
            <a-tooltip :title="`模板定义：${port.port}；配置解析值，非实时监听探测`" placement="top">
              <a-tag :color="port.resolution_error && !port.instance_ports?.length ? 'orange' : undefined">
                {{ port.name || '端口' }} · {{ String(port.protocol || '').toUpperCase() }}
                {{ port.resolution_error && port.instance_ports?.length ? '按实例解析' : port.resolved_port || port.port }}
              </a-tag>
            </a-tooltip>
            <span v-if="port.resolution_error && !port.instance_ports?.length">{{ port.resolution_error }}</span>
            <div v-for="instance in port.instance_ports || []" :key="instance.deployment">
              <span>{{ instance.instance_name }}：</span>
              <a-tag :color="instance.resolution_error ? 'orange' : 'blue'">{{ instance.resolved_port || '未解析' }}</a-tag>
              <span v-if="instance.resolution_error">{{ instance.resolution_error }}</span>
            </div>
          </div>
        </a-space>
        <div v-else class="section-empty">未配置端口</div>
      </section>

      <section v-if="scope.nodeType === 'service' && entity" class="service-ports-section">
        <div class="child-section-title"><span>日志文件</span><span>{{ serviceLogs.length }} 项</span></div>
        <a-space v-if="serviceLogs.length" direction="vertical" :size="6" class="service-log-list">
          <div v-for="log in serviceLogs" :key="log.log_definition" class="service-log-item">
            <a-tag color="blue">{{ log.name }}</a-tag>
            <template v-if="log.instance_paths?.length">
              <a-tooltip :title="`模板定义：${log.path_pattern}`"><a-tag>按实例解析</a-tag></a-tooltip>
              <div class="service-instance-log-paths">
                <div v-for="instance in log.instance_paths" :key="instance.deployment">
                  <span>{{ instance.instance_name }}：</span>
                  <span class="service-log-path">{{ instance.resolved_path }}</span>
                  <a-tag v-if="instance.resolution_error" color="red">{{ instance.resolution_error }}</a-tag>
                </div>
              </div>
            </template>
            <template v-else>
              <span class="service-log-path">{{ log.resolved_path || log.path_pattern }}</span>
              <a-tag v-if="log.resolution_error" color="red">{{ log.resolution_error }}</a-tag>
              <a-tooltip v-else-if="log.pending_macros?.length" :title="`实例级宏待展开：${log.pending_macros.join('、')}`">
                <a-tag color="orange">{{ log.pending_macros.join('、') }} 待展开</a-tag>
              </a-tooltip>
            </template>
          </div>
        </a-space>
        <div v-else class="section-empty">模板未配置日志</div>
      </section>

      <template v-if="scope.nodeType !== 'deployment'">
        <div class="child-section-title"><span>{{ childSectionTitle }}</span><span>{{ rows.length }} 项</span></div>
        <div v-if="scope.nodeType === 'service'" class="section-empty">
          主机 CPU / 内存为最近采集的整机配置快照，非实例配额或实时占用；可通过主机列表更新资产采集，再刷新服务树。
        </div>
        <a-table row-key="key" :columns="columns" :data-source="rows" :pagination="false" :scroll="{ x: tableWidth }" :custom-row="getChildRowProps" size="small" :locale="tableLocale">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'child_link'">
              <a v-if="childConfigEvent" href="#" @click.prevent.stop="emit(childConfigEvent, record)">{{ childLabel(record) }}</a>
              <a class="child-navigation-link" href="#" :aria-label="`进入${childLabel(record)}`" @click.prevent.stop="navigateToChild(record)">
                <span v-if="!childConfigEvent">{{ childLabel(record) }}</span>
                <RightOutlined />
              </a>
            </template>
            <template v-else-if="column.key === 'topology_type'"><a-tag :color="record.topology_type === 'cluster' ? 'blue' : record.topology_type === 'load_balancer' ? 'green' : 'default'">{{ record.topology_type === 'cluster' ? '集群' : record.topology_type === 'load_balancer' ? '负载均衡' : '单机' }}</a-tag></template>
            <template v-else-if="column.key === 'enabled'">
              <EnabledSwitch
                v-model:checked="record.enabled"
                :endpoint="`assets/${['all', 'project'].includes(scope.nodeType) ? 'business-systems' : scope.nodeType === 'service' ? 'application-deployments' : 'application-services'}/${record.id}/`"
                :permission="['all', 'project'].includes(scope.nodeType) ? 'assets:service-tree:manage' : scope.nodeType === 'environment' ? ['assets:service-tree:manage', 'assets:applications:update'] : 'assets:applications:update'"
              />
            </template>
            <template v-else-if="column.key === 'runtime_status'">
              <a-tooltip v-if="record.runtime_status_output" :title="record.runtime_status_output" placement="top">
                <a-badge :status="displayRuntimeStatus(record).status" :text="displayRuntimeStatus(record).label" />
              </a-tooltip>
              <a-badge v-else :status="displayRuntimeStatus(record).status" :text="displayRuntimeStatus(record).label" />
            </template>
            <template v-else-if="column.key === 'ha_role'"><a-tag :color="haRoleColors[record.ha_role] || 'default'">{{ haRoleLabels[record.ha_role] || '未知' }}</a-tag></template>
            <template v-else-if="column.key === 'deployment_action'">
              <a-tooltip title="打开宿主机 WebSSH（新标签页）" placement="top">
                <a-button
                  v-permission="'assets:hosts:execute'"
                  size="small"
                  aria-label="打开宿主机 WebSSH"
                  :disabled="!record.host_id && !record.host"
                  @click.stop="openWebSSH(record)"
                >
                  <FontAwesomeIcon :icon="['fas', 'terminal']" />
                </a-button>
              </a-tooltip>
            </template>
            <template v-else-if="column.key === 'business_system_action'">
              <a-space :size="6">
                <a-tooltip v-if="canViewBusiness() && canManageTree()" title="编辑">
                  <a-button size="small" type="primary" @click.stop="emit('edit-business-system', record)">
                    <FontAwesomeIcon :icon="['fa', 'edit']" />
                  </a-button>
                </a-tooltip>
                <ViewRecordButton v-else-if="canViewBusiness()" @click.stop="emit('edit-business-system', record)" />
                <a-tooltip title="删除">
                  <a-button v-permission="'assets:service-tree:manage'" class="delBtn" size="small" type="primary" danger @click.stop="emit('delete-business-system', record)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
            <template v-else-if="column.key === 'service_action'">
              <a-space :size="6">
                <a-tooltip v-if="canViewService() && canManageService('update')" title="编辑">
                  <a-button size="small" type="primary" @click.stop="emit('edit-service', record)">
                    <FontAwesomeIcon :icon="['fa', 'edit']" />
                  </a-button>
                </a-tooltip>
                <ViewRecordButton v-else-if="canViewService()" @click.stop="emit('edit-service', record)" />
                <a-tooltip v-if="canViewService() && canManageService('create')" title="复制" placement="top">
                  <a-button v-permission="'assets:service-tree:manage'" size="small" @click.stop="emit('copy-service', record)">
                    <FontAwesomeIcon :icon="['fas', 'copy']" />
                  </a-button>
                </a-tooltip>
                <a-tooltip v-if="canManageService('delete')" title="删除">
                  <a-button v-permission="'assets:service-tree:manage'" class="delBtn" size="small" type="primary" danger @click.stop="emit('delete-service', record)">
                    <FontAwesomeIcon :icon="['fas', 'trash-can']" />
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
          </template>
        </a-table>
      </template>

      <a-empty v-if="!loading && scope.nodeType === 'deployment' && !detail" :image="simpleImage" description="实例不存在或已删除" />
    </a-spin>
    </template>
    <a-spin v-else :spinning="loading">
      <header class="node-content-header">
        <div>
          <div class="node-content-kicker">范围：{{ scope.nodeTitle || '全部业务' }}</div>
          <h2>异常实例明细（{{ abnormalCount }}）</h2>
        </div>
      </header>
      <a-alert class="abnormal-details-tip" type="info" show-icon message="异常统计包含“已停止”和“检查失败”，不等同于业务故障。以下为最近一次保存的检查结果，打开明细不会执行状态检查。" />
      <a-alert v-if="nodeLoadError" type="error" show-icon message="异常实例加载失败" :description="nodeLoadError" />
      <a-alert v-else-if="runtimeRefreshError" class="abnormal-details-tip" type="warning" show-icon message="状态读取失败" :description="runtimeRefreshError" />
      <a-table v-if="!loading && !nodeLoadError" class="abnormal-details-table" row-key="id" :columns="abnormalColumns" :data-source="abnormalRows" :pagination="{ pageSize: 10, showSizeChanger: false }" :scroll="{ x: 1600 }" size="small" :locale="{ ...tableLocale, emptyText: '当前范围暂无异常实例' }">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'instance_name'">
            <a class="abnormal-instance-link" href="#" @click.prevent="navigateToAbnormalDeployment(record, record.relatedServices[0])">{{ record.instance_name }}</a>
          </template>
          <template v-else-if="column.key === 'related_services'">
            <div v-for="service in record.relatedServices" :key="service.id">
              <a class="abnormal-service-link" href="#" @click.prevent="navigateToAbnormalDeployment(record, service)">
                {{ service.project_name }} / {{ service.business_system_name || scope.businessSystemName || '-' }} / {{ service.environment_name || '未配置环境' }} / {{ service.name }}
              </a>
            </div>
            <span v-if="!record.relatedServices.length">未找到关联服务</span>
          </template>
          <template v-else-if="column.key === 'host'">
            <div>{{ deploymentHostName(record) }}</div>
            <div>{{ record.host_ip || '-' }}</div>
          </template>
          <template v-else-if="column.key === 'runtime_status'">
            <a-badge :status="runtimeStatus[record.runtime_status].status" :text="runtimeStatus[record.runtime_status].label" />
          </template>
          <template v-else-if="column.key === 'last_status_check_time'">
            {{ formatStatusCheckTime(record.last_status_check_time) }}
          </template>
          <template v-else-if="column.key === 'runtime_status_output'">
            <pre class="abnormal-output">{{ record.runtime_status_output || '未保存诊断输出' }}</pre>
          </template>
        </template>
      </a-table>
    </a-spin>
    <TemplateDialog
      v-if="selectedTemplateId"
      v-model:open="templateDialogOpen"
      :template-id="selectedTemplateId"
      :read-only="!canUpdate"
      @saved="refresh()"
    />
  </section>
</template>

<script setup>
import ViewRecordButton from '@/components/ViewRecordButton.vue'
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import TemplateDialog from '../application/components/TemplateDialog.vue'
import { canView, canUpdate } from '../application/components/assetPermissions'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { Empty, message } from 'ant-design-vue'
import { RightOutlined } from '@ant-design/icons-vue'
import { tableLocale } from '@/util/tableStyle'
import { formatTimeWithTimezone } from '@/util/timezone'
import store from '@/store'
import { useKeepAliveRefreshLifecycle } from '@/util/keepAliveRefresh'
import {
  getApplicationService,
  getApplicationServiceLogConfig,
  getApplicationDeployment,
  getApplicationDeploymentList,
  getApplicationDeploymentTemplate,
  getApplicationServiceList,
  getBusinessSystem,
  getBusinessSystemList,
  getProjectList,
  getDeploymentRuntimeSnapshots,
  refreshApplicationDeploymentRuntimeStatus,
} from '@/api/assets/application'
import { getHostById } from '@/api/assets/host'
import { buildAbnormalInstancesLocation, buildDeploymentWebSSHRoute, buildServiceTreeBreadcrumbs } from './navigation'
import { checkPermission } from '@/directives/permission/permission'
import { canManageTree, canManageService, canViewService, canViewBusiness, canViewAbnormalInstances } from './configPermissions'

const props = defineProps({
  scope: { type: Object, required: true },
  hostSnapshots: { type: Array, default: () => [] },
  abnormalOnly: Boolean,
})
const emit = defineEmits(['navigate', 'edit-business-system', 'delete-business-system', 'edit-service', 'copy-service', 'delete-service'])
const simpleImage = Empty.PRESENTED_IMAGE_SIMPLE
const runtimeStatus = {
  unknown: { label: '未知', status: 'default' }, running: { label: '运行中', status: 'success' },
  stopped: { label: '已停止', status: 'error' }, error: { label: '检查失败', status: 'warning' },
}
const haRoleLabels = { unknown: '未知', primary: '主', standby: '备' }
const haRoleColors = { primary: 'green', standby: 'blue', unknown: 'default' }
const loading = ref(false)
const rows = ref([])
const router = useRouter()
const entity = ref(null)
const selectedTemplateId = ref(null)
const templateDialogOpen = ref(false)
const serviceLogs = ref([])
// 部署实例节点的主机基础信息（资产主机详情接口）：null = 不可见/未采集（界面降级成一行提示）。
const hostInfo = ref(null)
const deploymentTemplate = ref(null)
const deploymentTemplateError = ref('')
const containerTarget = computed(() => {
  const template = deploymentTemplate.value
  if (template?.control_type === 'docker') {
    return { typeLabel: '容器实例', controlLabel: 'Docker', config: template.docker_config }
  }
  if (template?.control_type === 'docker_compose') {
    return { typeLabel: '容器实例', controlLabel: 'Docker Compose', compose: true, config: template.compose_config }
  }
  return null
})
const containerHealthLabels = { healthy: '健康', unhealthy: '不健康', starting: '检查启动中' }
const containerStateLabels = {
  running: '运行中', created: '已创建', exited: '已退出', dead: '已失效',
  paused: '已暂停', restarting: '重启中', removing: '移除中',
}

function formatContainerPorts(ports) {
  const mappings = Object.entries(ports || {}).flatMap(([target, bindings]) => (bindings || []).map(({ HostIp, HostPort }) => {
    const host = HostIp?.includes(':') ? `[${HostIp}]` : HostIp
    return `${host ? `${host}:` : ''}${HostPort} → ${target}`
  }))
  return mappings.join('；') || '无'
}
const hostInfoLoading = ref(false)
const showAllDisks = ref(false)
const hostDiskColumns = [
  { title: '设备', dataIndex: 'device', key: 'device', width: 120 },
  { title: '挂载点', dataIndex: 'mount_point', key: 'mount_point', width: 140 },
  { title: '文件系统', dataIndex: 'filesystem', key: 'filesystem', width: 110 },
  { title: '容量 (GB)', dataIndex: 'size_gb', key: 'size_gb', width: 100, align: 'right' },
  { title: '已用 (GB)', dataIndex: 'used_gb', key: 'used_gb', width: 100, align: 'right' },
  { title: '使用率', key: 'usage', width: 90, align: 'right' },
]
const detail = ref(null)
const nodeLoadError = ref('')
const descendants = ref([])
const services = ref([])
const businessSystems = ref([])
let loadSequence = 0
let runtimeRefreshTimer = null
const runtimeRefreshError = ref('')
let runtimeSubscriptionSequence = -1
let viewActive = true
const runtimeRefreshInterval = 60000
const runtimeSnapshotMaxAge = 3 * runtimeRefreshInterval
const snapshotClock = ref(Date.now())

function openDeploymentTemplate() {
  if (!canView.value || !entity.value?.deployment_template) return
  selectedTemplateId.value = entity.value.deployment_template
  templateDialogOpen.value = true
}

const systemColumns = [
  { title: '业务系统', dataIndex: 'name', key: 'child_link', width: 220 },
  { title: '编码', dataIndex: 'code', key: 'code', width: 180 },
  { title: '负责人', dataIndex: 'owner', key: 'owner', width: 160 },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '操作', key: 'business_system_action', width: 110, fixed: 'right' },
]
const serviceColumns = [
  { title: '逻辑服务', dataIndex: 'name', key: 'child_link', width: 220 },
  { title: '环境', dataIndex: 'environment_name', key: 'environment_name', width: 140 },
  { title: '应用', dataIndex: 'application_name', key: 'application_name', width: 180 },
  { title: '版本', dataIndex: 'application_version_name', key: 'application_version_name', width: 140, customRender: ({ text }) => text || '-' },
  { title: '部署形态', key: 'topology_type', width: 110 },
  { title: '集群模型', dataIndex: 'cluster_profile_name', key: 'cluster_profile_name', width: 180 },
  { title: '部署实例', dataIndex: 'deployment_count', key: 'deployment_count', width: 110 },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '操作', key: 'service_action', width: 150, fixed: 'right' },
]
// 业务系统下先按环境分一层，跟左侧树的层级（项目/业务系统/环境/服务）保持一致，选中环境后才展开具体逻辑服务。
const environmentSummaryColumns = [
  { title: '环境', dataIndex: 'name', key: 'child_link', width: 220 },
  { title: '逻辑服务', dataIndex: 'service_count', key: 'service_count', width: 120 },
  { title: '部署实例', dataIndex: 'deployment_count', key: 'deployment_count', width: 120 },
]
const hostSnapshotById = computed(() => new Map(props.hostSnapshots.map((host) => [String(host.id), host])))
function deploymentHostName(deployment) {
  const host = hostSnapshotById.value.get(String(deployment.host_id ?? deployment.host))
  return host?.instance_name || host?.system?.hostname || '-'
}
const deploymentColumns = [
  { title: '部署实例', dataIndex: 'instance_name', key: 'child_link', width: 220 },
  { title: '主备状态', key: 'ha_role', width: 110 },
  {
    title: '主机名', key: 'host_hostname', width: 180,
    customRender: ({ record }) => hostSnapshotById.value.get(String(record.host_id ?? record.host))?.system?.hostname || '-',
  },
  { title: '地址', dataIndex: 'host_ip', key: 'host_ip', width: 150 },
  {
    title: '主机 CPU', key: 'host_cpu_cores', width: 120,
    customRender: ({ record }) => {
      const cores = hostSnapshotById.value.get(String(record.host_id ?? record.host))?.hardware?.cpu_cores
      return cores != null ? `${cores} 核` : '-'
    },
  },
  {
    title: '主机内存', key: 'host_memory_gb', width: 120,
    customRender: ({ record }) => {
      const memory = hostSnapshotById.value.get(String(record.host_id ?? record.host))?.hardware?.memory_gb
      return memory != null ? `${memory} GiB` : '-'
    },
  },
  {
    title: '操作系统', key: 'host_os_version', width: 300,
    customRender: ({ record }) => formatHostOs(hostSnapshotById.value.get(String(record.host_id ?? record.host))),
  },
  { title: '运行状态', key: 'runtime_status', width: 120 },
  { title: '操作', key: 'deployment_action', width: 90, fixed: 'right' },
]
const abnormalColumns = [
  { title: '部署实例', key: 'instance_name', width: 180 },
  { title: '项目 / 业务系统 / 环境 / 逻辑服务', key: 'related_services', width: 380 },
  { title: '主机 / 地址', key: 'host', width: 180 },
  { title: '运行状态', key: 'runtime_status', width: 110 },
  { title: '上次检查时间', key: 'last_status_check_time', width: 190 },
  { title: '诊断输出', key: 'runtime_status_output', width: 560 },
]
const childConfigEvent = computed(() => {
  if (['all', 'project'].includes(props.scope.nodeType) && canViewBusiness()) return 'edit-business-system'
  if (props.scope.nodeType === 'environment' && canViewService()) return 'edit-service'
  return null
})
const columns = computed(() => {
  const baseColumns = ({
    all: [
      { title: '项目', dataIndex: 'project_name', key: 'project_name', width: 180, customRender: ({ text }) => text || '-' },
      ...systemColumns,
    ],
    project: systemColumns,
    businessSystem: environmentSummaryColumns,
    environment: serviceColumns,
    service: deploymentColumns,
  }[props.scope.nodeType] || [])
  return baseColumns.filter((column) => {
    if (column.key === 'ha_role') return entity.value?.cluster_type === 'ha'
    if (column.key === 'deployment_action') return checkPermission('assets:hosts:execute')
    if (column.key === 'business_system_action') return canViewBusiness() || canManageTree()
    if (column.key === 'service_action') return canViewService() || canManageService('delete')
    return true
  })
})
const childSectionTitle = computed(() => ({
  all: '业务系统', project: '业务系统', businessSystem: '环境', environment: '逻辑服务', service: '部署实例',
}[props.scope.nodeType] || '请选择节点'))
const levelLabel = computed(() => ({
  all: '服务树根节点', project: '项目', businessSystem: '业务系统', environment: '环境',
  service: '逻辑服务', deployment: '部署实例',
}[props.scope.nodeType] || '服务树'))
const tableWidth = computed(() => ({ all: 990, project: 810, businessSystem: 460, environment: 1350, service: 1460 }[props.scope.nodeType] || 800))
const breadcrumbs = computed(() => buildServiceTreeBreadcrumbs(props.scope))
const abnormalDeployments = computed(() => descendants.value.filter((item) => (
  ['stopped', 'error'].includes(item.runtime_status)
)))
const abnormalCount = computed(() => abnormalDeployments.value.length)
// 明细与数字使用同一范围和异常口径；共享实例只计一行，保留其在当前范围内的全部服务关联。
const abnormalRows = computed(() => {
  const systemById = new Map(businessSystems.value.map((system) => [String(system.id), system]))
  const scopedServices = (props.scope.nodeType === 'service' ? [entity.value].filter(Boolean) : services.value)
    .map((service) => {
      const system = systemById.get(String(service.business_system))
      return {
        ...service,
        project: system?.project,
        project_name: system?.project_name || (system?.project ? `项目 #${system.project}` : system ? '未分配项目' : '项目归属未知'),
      }
    })
  const serviceById = new Map(scopedServices.map((service) => [String(service.id), service]))
  return abnormalDeployments.value.map((deployment) => ({
    ...deployment,
    relatedServices: props.scope.nodeType === 'service' ? scopedServices
      : (deployment.application_service_ids || []).map((id) => serviceById.get(String(id))).filter(Boolean),
  }))
})
const formatStatusCheckTime = (value) => value
  ? formatTimeWithTimezone(value, store.state.user?.timezone || 'Asia/Shanghai')
  : '无检查时间记录'
function isRuntimeSnapshotStale(item) {
  return item.enabled !== false && snapshotClock.value - Date.parse(item.last_status_check_time) >= runtimeSnapshotMaxAge
}
function displayRuntimeStatus(item) {
  if (isRuntimeSnapshotStale(item)) return { label: '状态过期', status: 'warning' }
  return runtimeStatus[item.runtime_status] || runtimeStatus.unknown
}
const staleCount = computed(() => (detail.value ? [detail.value] : descendants.value).filter(isRuntimeSnapshotStale).length)
const runningCount = computed(() => descendants.value.filter((item) => item.runtime_status === 'running' && !isRuntimeSnapshotStale(item)).length)
const metrics = computed(() => {
  if (props.scope.nodeType === 'all' || props.scope.nodeType === 'project') return [
    { label: '业务系统', value: rows.value.length },
    { label: '逻辑服务', value: services.value.length },
    { label: '部署实例', value: descendants.value.length },
    { label: '异常实例', value: abnormalCount.value, danger: abnormalCount.value > 0 },
  ]
  if (props.scope.nodeType === 'businessSystem' || props.scope.nodeType === 'environment') return [
    { label: '逻辑服务', value: services.value.length },
    { label: '部署实例', value: descendants.value.length },
    { label: '异常实例', value: abnormalCount.value, danger: abnormalCount.value > 0 },
  ]
  if (props.scope.nodeType === 'service') return [
    { label: '部署实例', value: rows.value.length },
    { label: '运行中', value: runningCount.value },
    { label: '停止', value: descendants.value.filter((item) => item.runtime_status === 'stopped').length },
    { label: '异常实例', value: abnormalCount.value, danger: abnormalCount.value > 0 },
  ]
  if (props.scope.nodeType === 'deployment' && detail.value) return [
    { label: '运行状态', value: displayRuntimeStatus(detail.value).label },
    ...(detail.value.cluster_type === 'ha'
      ? [{ label: '主备状态', value: haRoleLabels[detail.value.ha_role] || '未知' }]
      : []),
  ]
  return []
})
const summaryStatus = computed(() => {
  if (props.scope.nodeType === 'deployment' && detail.value) {
    if (detail.value.runtime_status === 'error' || detail.value.runtime_status === 'stopped') {
      return { label: '需要关注', color: 'error' }
    }
    if (detail.value.runtime_status === 'running') return { label: '运行正常', color: 'success' }
    return { label: '状态未知', color: 'default' }
  }
  if (abnormalCount.value > 0) return { label: `${abnormalCount.value} 个异常实例`, color: 'error' }
  if (!descendants.value.length) return { label: '暂无实例', color: 'default' }
  if (runningCount.value === descendants.value.length) return { label: '运行正常', color: 'success' }
  return { label: '状态待确认', color: 'default' }
})

function childLabel(record) {
  if (props.scope.nodeType === 'service') return record.instance_name
  return record.name
}

function buildChildScope(record) {
  if (props.scope.nodeType === 'all') {
    return {
      nodeType: 'businessSystem', businessSystemId: record.id,
      businessSystemName: record.name, nodeTitle: record.name,
      projectId: record.project, projectName: record.project_name,
    }
  }
  if (props.scope.nodeType === 'project') {
    return {
      nodeType: 'businessSystem', businessSystemId: record.id,
      businessSystemName: record.name, nodeTitle: record.name,
      projectId: props.scope.projectId, projectName: props.scope.nodeTitle,
    }
  }
  if (props.scope.nodeType === 'businessSystem') {
    // 业务系统下先跳转到环境层级，跟左侧树的层级顺序保持一致，具体逻辑服务留到选中环境后再展开。
    return {
      nodeType: 'environment',
      businessSystemId: props.scope.businessSystemId,
      businessSystemName: props.scope.businessSystemName || props.scope.nodeTitle,
      environment: record.environment,
      environmentName: record.name,
      nodeTitle: record.name,
    }
  }
  if (props.scope.nodeType === 'environment') {
    return {
      nodeType: 'service', applicationServiceId: record.id, nodeTitle: record.name,
      businessSystemId: props.scope.businessSystemId,
      businessSystemName: props.scope.businessSystemName,
      environment: record.environment,
      environmentName: record.environment_name,
    }
  }
  if (props.scope.nodeType === 'service') {
    return {
      nodeType: 'deployment', deploymentId: record.id, nodeTitle: record.instance_name,
      businessSystemId: props.scope.businessSystemId,
      businessSystemName: props.scope.businessSystemName,
      environment: props.scope.environment,
      environmentName: props.scope.environmentName,
      applicationServiceId: props.scope.applicationServiceId,
      serviceName: props.scope.serviceName || props.scope.nodeTitle,
    }
  }
  return null
}

function navigateToChild(record) {
  const childScope = buildChildScope(record)
  if (childScope) {
    emit('navigate', {
      projectId: props.scope.projectId,
      projectName: props.scope.projectName,
      ...childScope,
    })
  }
}

function navigateToAbnormalDeployment(deployment, service) {
  emit('navigate', {
    nodeType: 'deployment', deploymentId: deployment.id, nodeTitle: deployment.instance_name,
    projectId: service ? service.project : props.scope.projectId,
    projectName: service ? service.project_name : props.scope.projectName,
    businessSystemId: service?.business_system ?? props.scope.businessSystemId,
    businessSystemName: service?.business_system_name || props.scope.businessSystemName,
    environment: service?.environment ?? props.scope.environment,
    environmentName: service?.environment_name || props.scope.environmentName,
    applicationServiceId: service?.id ?? props.scope.applicationServiceId,
    serviceName: service?.name || props.scope.serviceName,
  })
}

function getChildRowProps(record) {
  if (props.scope.nodeType === 'service') return {}
  return {
    class: 'navigable-row',
    tabindex: 0,
    onClick: () => navigateToChild(record),
    onKeydown: (event) => {
      if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
        event.preventDefault()
        navigateToChild(record)
      }
    },
  }
}

async function fetchAll(loader, params = {}) {
  const firstResponse = await loader({ ...params, page: 1, page_size: 100 })
  const firstData = firstResponse?.data?.data || {}
  const records = [...(firstData.results || [])]
  const totalPages = Number(firstData.totalPages || 1)
  if (totalPages > 1) {
    const responses = await Promise.all(Array.from(
      { length: totalPages - 1 },
      (_, index) => loader({ ...params, page: index + 2, page_size: 100 }),
    ))
    for (const response of responses) records.push(...(response?.data?.data?.results || []))
  }
  return records
}

async function loadRuntimeSnapshots(checkRuntime = false) {
  snapshotClock.value = Date.now()
  if (!viewActive || loading.value) return
  const targets = props.scope.nodeType === 'deployment' ? [detail.value].filter(Boolean) : descendants.value
  const ids = [...new Set(targets.filter((item) => !checkRuntime || item.enabled).map((item) => item.id))]
  if (!ids.length) return
  const sequence = loadSequence
  if (runtimeSubscriptionSequence === sequence) return
  runtimeSubscriptionSequence = sequence
  const isCurrent = () => viewActive && sequence === loadSequence
  try {
    // Manual checks wait for Agent responses; keep each request within the server's parallel-check capacity.
    const batchSize = checkRuntime ? 8 : 200
    for (let offset = 0; offset < ids.length; offset += batchSize) {
      if (!isCurrent()) return
      const batch = ids.slice(offset, offset + batchSize)
      const response = await (checkRuntime ? refreshApplicationDeploymentRuntimeStatus(batch) : getDeploymentRuntimeSnapshots(batch))
      if (!isCurrent()) return
      const results = response?.data?.data?.results
      if (!Array.isArray(results) || results.some((item) => !item || !Object.hasOwn(runtimeStatus, item.runtime_status))) {
        throw new Error('实例状态快照格式无效')
      }
      const latest = new Map(results.map((item) => [String(item.id), item]))
      const requested = new Set(batch.map(String))
      if (checkRuntime && [...requested].some((id) => !latest.has(id))) {
        throw new Error('运行状态检查结果不完整')
      }
      const mergeStatus = (item) => {
        const id = String(item.id)
        if (!requested.has(id)) return item
        const update = latest.get(id)
        return {
          ...item,
          runtime_status: update?.runtime_status ?? 'unknown',
          runtime_status_output: update ? update.runtime_status_output : '实例已不存在，请刷新节点',
          last_status_check_time: update?.last_status_check_time ?? null,
          container_runtime: update?.container_runtime ?? null,
        }
      }
      if (props.scope.nodeType === 'service') rows.value = rows.value.map(mergeStatus)
      descendants.value = descendants.value.map(mergeStatus)
      if (detail.value) detail.value = mergeStatus(detail.value)
    }
    if (isCurrent()) runtimeRefreshError.value = ''
  } catch (error) {
    if (isCurrent()) {
      const reason = error?.response?.data?.msg || error?.message
      if (checkRuntime) message.error(reason ? `运行状态检查失败：${reason}` : '运行状态检查失败')
      else runtimeRefreshError.value = reason || '读取运行状态失败'
    }
  } finally {
    if (runtimeSubscriptionSequence === sequence) runtimeSubscriptionSequence = -1
  }
}

async function refresh({ checkRuntime = false } = {}) {
  if (!viewActive) return
  snapshotClock.value = Date.now()
  runtimeRefreshError.value = ''
  const pending = loadNode()
  const sequence = loadSequence
  if (await pending && sequence === loadSequence && checkRuntime && !props.abnormalOnly &&
      checkPermission('assets:applications:view') && checkPermission('assets:applications:update')) {
    await loadRuntimeSnapshots(true)
  }
}

function startRuntimeRefresh() {
  const resuming = !viewActive
  viewActive = true
  if (runtimeRefreshTimer) clearInterval(runtimeRefreshTimer)
  runtimeRefreshTimer = setInterval(() => { void loadRuntimeSnapshots() }, runtimeRefreshInterval)
  if (resuming) void refresh()
}

function stopRuntimeRefresh() {
  viewActive = false
  ++loadSequence
  loading.value = false
  if (runtimeRefreshTimer) clearInterval(runtimeRefreshTimer)
  runtimeRefreshTimer = null
}

function formatHostValue(value) {
  if (value == null || value === '') return '-'
  return value
}

// 磁盘明细超过 8 块默认折叠（排障高频看前几块就够，全部展开会把详情页拉得很长）。
const visibleDisks = computed(() => {
  const disks = Array.isArray(hostInfo.value?.disks) ? hostInfo.value.disks : []
  return showAllDisks.value ? disks : disks.slice(0, 8)
})
function formatHostOs(os) {
  return [os?.os_type, os?.os_version]
    .map((part) => String(part ?? '').trim())
    .filter(Boolean)
    .join(' ') || '-'
}
const hostOsText = computed(() => formatHostOs(hostInfo.value))
const hostCpuText = computed(() => {
  const info = hostInfo.value
  if (!info) return '-'
  const cores = info.cpu_cores != null ? `${info.cpu_cores} 核` : ''
  const model = formatHostValue(info.cpu_model)
  return [cores, model].filter(Boolean).join(' · ') || '-'
})
const hostMemoryText = computed(() => (hostInfo.value?.memory_gb != null ? `${hostInfo.value.memory_gb} GB` : '-'))
const hostDiskTotalText = computed(() => (hostInfo.value?.disk_total_gb != null ? `${hostInfo.value.disk_total_gb} GB` : '-'))

async function fetchHostInfo(hostId) {
  hostInfo.value = null
  if (!hostId) return
  hostInfoLoading.value = true
  try {
    // 接口失败（权限/未采集）保持 null，界面降级成提示行；不打断实例详情展示。
    const response = await getHostById(hostId)
    hostInfo.value = response?.data?.data || null
  } catch {
    hostInfo.value = null
  } finally {
    hostInfoLoading.value = false
  }
}

// WebSSH 复用资产主机页的入口：新标签页打开终端，query 语义与其保持一致
// （target_user 不传，由 webssh 页自己走默认用户/用户选择）。
function openWebSSH(deployment) {
  if (!checkPermission('assets:hosts:execute')) return
  const hostId = deployment?.host_id ?? deployment?.host
  if (!hostId) {
    message.warning('实例未关联主机，无法打开 WebSSH')
    return
  }
  const host = hostSnapshotById.value.get(String(hostId))
  const routeData = router.resolve(buildDeploymentWebSSHRoute(deployment, host))
  window.open(routeData.href, '_blank', 'noopener,noreferrer,width=1280,height=820')
}

async function loadDeploymentTemplate(deployment, sequence) {
  const serviceIds = deployment.application_service_ids || []
  const selectedService = serviceIds.find((id) => String(id) === String(props.scope.applicationServiceId))
  // 共享实例要求所有关联服务使用同一模板；优先沿当前选中的服务读取。
  const serviceId = selectedService ?? serviceIds[0]
  if (!serviceId) return
  try {
    const service = (await getApplicationService(serviceId))?.data?.data
    if (sequence !== loadSequence) return
    if (!service?.deployment_template) throw new Error('关联服务未返回部署模板')
    const template = (await getApplicationDeploymentTemplate(service.deployment_template))?.data?.data
    if (sequence !== loadSequence) return
    if (!template?.control_type) throw new Error('部署模板未返回控制类型')
    deploymentTemplate.value = template
  } catch (error) {
    if (sequence === loadSequence) {
      deploymentTemplateError.value = error?.response?.data?.msg || error?.message || '无法读取部署模板'
    }
  }
}

async function loadNode() {
  const sequence = ++loadSequence
  nodeLoadError.value = ''
  loading.value = true
  rows.value = []
  entity.value = null
  serviceLogs.value = []
  hostInfo.value = null
  deploymentTemplate.value = null
  deploymentTemplateError.value = ''
  showAllDisks.value = false
  detail.value = null
  descendants.value = []
  services.value = []
  businessSystems.value = []
  try {
    let nextRows = []
    let nextEntity = null
    let nextDetail = null
    let nextDescendants = []
    let nextServices = []
    let nextBusinessSystems = []
    let nextServiceLogs = []
    if (props.scope.nodeType === 'all') {
      const [systemsResult, projectsResult, servicesResult, deploymentsResult] = await Promise.all([
        fetchAll(getBusinessSystemList),
        fetchAll(getProjectList),
        fetchAll(getApplicationServiceList),
        fetchAll(getApplicationDeploymentList),
      ])
      const projectIds = new Set((props.scope.projectIds || []).map((id) => String(id)))
      const projectSystemIds = projectIds.size
        ? new Set(projectsResult
          .filter((project) => projectIds.has(String(project.id)))
          .flatMap((project) => project.business_systems || [])
          .map((id) => String(id)))
        : null
      const environmentIds = new Set(props.scope.environmentIds || [])
      nextServices = servicesResult.filter((service) => (
        (!projectSystemIds || projectSystemIds.has(String(service.business_system)))
        && (!environmentIds.size || environmentIds.has(service.environment))
      ))
      const serviceIds = new Set(nextServices.map((service) => service.id))
      nextDescendants = deploymentsResult.filter((deployment) => (
        (deployment.application_service_ids || []).some((serviceId) => serviceIds.has(serviceId))
      ))
      const visibleSystemIds = new Set(nextServices.map((service) => service.business_system))
      nextBusinessSystems = systemsResult
      nextRows = systemsResult
        .filter((system) => !projectSystemIds && !environmentIds.size ? true : visibleSystemIds.has(system.id))
        .map((item) => ({ ...item, key: item.id }))
    } else if (props.scope.nodeType === 'project') {
      // 服务树勾了 groupByProject 才会出现这一层：项目下没有直接过滤参数，只能先查该项目的业务系统，
      // 再用全量服务/实例数据按业务系统 ID 收敛，跟“全部业务”根节点算总量的方式保持一致。
      const [systemsResult, servicesResult, deploymentsResult] = await Promise.all([
        fetchAll(getBusinessSystemList, { project: props.scope.projectId }),
        fetchAll(getApplicationServiceList),
        fetchAll(getApplicationDeploymentList),
      ])
      const systemIds = new Set(systemsResult.map((system) => system.id))
      nextServices = servicesResult.filter((service) => systemIds.has(service.business_system))
      const serviceIds = new Set(nextServices.map((service) => service.id))
      nextDescendants = deploymentsResult.filter((deployment) => (
        (deployment.application_service_ids || []).some((serviceId) => serviceIds.has(serviceId))
      ))
      nextRows = systemsResult.map((item) => ({ ...item, key: item.id }))
      nextBusinessSystems = systemsResult
    } else if (props.scope.nodeType === 'businessSystem') {
      const [entityResponse, servicesResult, deploymentsResult] = await Promise.all([
        getBusinessSystem(props.scope.businessSystemId),
        fetchAll(getApplicationServiceList, { business_system: props.scope.businessSystemId }),
        fetchAll(getApplicationDeploymentList, { application_service__business_system: props.scope.businessSystemId }),
      ])
      nextEntity = entityResponse?.data?.data || null
      nextBusinessSystems = nextEntity ? [nextEntity] : []
      nextServices = servicesResult
      nextDescendants = deploymentsResult
      // 业务系统下先按环境分组展示，跟左侧树的层级保持一致；具体服务留到选中某个环境后再展开。
      const environmentGroups = new Map()
      const environmentOrder = []
      servicesResult.forEach((service) => {
        const envKey = service.environment ?? 'unassigned'
        if (!environmentGroups.has(envKey)) {
          environmentGroups.set(envKey, {
            key: `environment:${envKey}`,
            environment: service.environment ?? null,
            name: service.environment_name || '未配置环境',
            serviceIds: new Set(),
          })
          environmentOrder.push(envKey)
        }
        environmentGroups.get(envKey).serviceIds.add(service.id)
      })
      nextRows = environmentOrder.map((envKey) => {
        const group = environmentGroups.get(envKey)
        const deploymentCount = deploymentsResult.filter((deployment) => (
          (deployment.application_service_ids || []).some((serviceId) => group.serviceIds.has(serviceId))
        )).length
        return {
          key: group.key,
          environment: group.environment,
          name: group.name,
          service_count: group.serviceIds.size,
          deployment_count: deploymentCount,
        }
      })
    } else if (props.scope.nodeType === 'environment') {
      // 未配置环境的分组 scope.environment 是 null，后端过滤参数不方便传 null，改成整业务系统拉回来再按值比对。
      const [servicesResult, deploymentsResult, systemResponse] = await Promise.all([
        fetchAll(getApplicationServiceList, { business_system: props.scope.businessSystemId }),
        fetchAll(getApplicationDeploymentList, { application_service__business_system: props.scope.businessSystemId }),
        getBusinessSystem(props.scope.businessSystemId),
      ])
      nextBusinessSystems = systemResponse?.data?.data ? [systemResponse.data.data] : []
      const matchesEnvironment = (value) => (value ?? null) === (props.scope.environment ?? null)
      nextServices = servicesResult.filter((service) => matchesEnvironment(service.environment))
      const serviceIds = new Set(nextServices.map((service) => service.id))
      nextDescendants = deploymentsResult.filter((deployment) => (
        (deployment.application_service_ids || []).some((id) => serviceIds.has(id))
      ))
      nextRows = nextServices.map((item) => ({ ...item, key: item.id }))
    } else if (props.scope.nodeType === 'service') {
      const [entityResponse, deploymentsResult, logConfigResponse] = await Promise.all([
        getApplicationService(props.scope.applicationServiceId),
        fetchAll(getApplicationDeploymentList, { application_service: props.scope.applicationServiceId }),
        props.abnormalOnly ? null : getApplicationServiceLogConfig(props.scope.applicationServiceId).catch(() => null),
      ])
      nextEntity = entityResponse?.data?.data || null
      if (nextEntity?.business_system) {
        const systemResponse = await getBusinessSystem(nextEntity.business_system)
        nextBusinessSystems = systemResponse?.data?.data ? [systemResponse.data.data] : []
      }
      // 模板日志定义用于「日志文件」一节；接口失败时留空，不阻塞节点其他信息。
      nextServiceLogs = logConfigResponse?.data?.data?.logs || []
      const rolesByDeployment = new Map(
        (nextEntity?.member_instances || []).map((item) => [item.deployment, item.ha_role]),
      )
      nextDescendants = deploymentsResult.map((item) => ({
        ...item,
        ha_role: rolesByDeployment.get(item.id) || item.ha_role,
      }))
      nextRows = deploymentsResult.map((item) => ({ ...item, key: item.id }))
    } else if (props.scope.nodeType === 'deployment') {
      const detailResponse = await getApplicationDeployment(props.scope.deploymentId)
      if (sequence !== loadSequence) return
      nextDetail = detailResponse?.data?.data || null
      if (nextDetail && !props.abnormalOnly) void loadDeploymentTemplate(nextDetail, sequence)
      // 主机基础信息不阻塞实例详情：序列校验内并行拉取（失败/无权限 → null 降级提示）。
      void fetchHostInfo(nextDetail?.host)
    }
    if (sequence !== loadSequence) return
    rows.value = nextRows
    entity.value = nextEntity
    serviceLogs.value = nextServiceLogs
    detail.value = nextDetail
    descendants.value = nextDescendants
    services.value = nextServices
    businessSystems.value = nextBusinessSystems
    return true
  } catch (error) {
    if (sequence === loadSequence) {
      const reason = error?.response?.data?.msg || error?.message || '节点信息加载失败'
      if (props.abnormalOnly) nodeLoadError.value = reason
      else message.error(reason)
    }
  } finally {
    if (sequence === loadSequence) loading.value = false
  }
}

watch(() => props.scope, () => {
  templateDialogOpen.value = false
  void refresh()
}, { deep: true, immediate: true })

onBeforeUnmount(stopRuntimeRefresh)
// 这个组件嵌在被 keep-alive 缓存的页面里，切 tab 只会触发 onDeactivated，不会真正 unmount，
// 必须用共享的 keep-alive 生命周期处理失活时停轮询；onActivated 首次挂载也会触发一次，不用再单独 onMounted。
useKeepAliveRefreshLifecycle(startRuntimeRefresh, stopRuntimeRefresh)

defineExpose({ refresh })
</script>

<style scoped>
.node-content { min-width: 0; }
.node-breadcrumb { margin-bottom: 12px; }
.node-content-header {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 18px;
  padding-bottom: 14px;
  border-bottom: 1px solid #e5e7eb;
}
.node-content-header h2 { margin: 3px 0 0; color: #172033; font-size: 20px; }
.node-content-kicker { color: #7b8494; font-size: 12px; }
.metric-band {
  display: grid;
  grid-template-columns: repeat(4, minmax(110px, 1fr));
  margin-bottom: 18px;
  border-block: 1px solid #e5e7eb;
  background: #fafbfc;
}
.metric-item {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 5px;
  padding: 14px 18px;
  border-right: 1px solid #e5e7eb;
}
.metric-item:last-child { border-right: 0; }
.metric-band--instance {
  display: inline-flex;
  max-width: 100%;
  flex-wrap: wrap;
}
.metric-band--instance .metric-item {
  min-width: 140px;
  box-sizing: border-box;
}
.metric-label { color: #687386; font-size: 12px; }
.metric-item strong { color: #172033; font-size: 22px; font-weight: 600; }
.metric-item strong.metric-danger { color: #cf1322; }
.abnormal-count-link { color: inherit; text-decoration: underline; }
.abnormal-details-tip { margin-bottom: 12px; }
.abnormal-output {
  margin: 0;
  max-height: 180px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.node-summary { margin-bottom: 20px; }
.container-runtime .ant-descriptions + .ant-descriptions { margin-top: 8px; }
.child-section-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 18px 0 10px;
  color: #172033;
  font-size: 14px;
  font-weight: 600;
}
.child-section-title span:last-child { color: #8c95a5; font-size: 12px; font-weight: 400; }
.child-navigation-link {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: #1677ff;
  font-weight: 500;
}
.child-navigation-link:hover { color: #0958d9; text-decoration: underline; }
.child-navigation-link :deep(.anticon) { font-size: 11px; }
.node-content :deep(.navigable-row) { cursor: pointer; }
.node-content :deep(.navigable-row:hover > td),
.node-content :deep(.navigable-row:focus > td) { background: #f0f5ff; }
.node-content :deep(.navigable-row:focus) { outline: 2px solid #91caff; outline-offset: -2px; }
.deployment-sections { display: grid; gap: 8px; }
.service-log-item { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.service-instance-log-paths { flex-basis: 100%; }
.service-log-path {
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 12px;
  color: #172033;
  word-break: break-all;
}
.service-log-list { width: 100%; }
.host-info-section { margin-bottom: 4px; }
.host-info-section .ant-descriptions { margin-bottom: 12px; }
.host-disk-title {
  margin: 0 0 8px;
  color: #687386;
  font-size: 12px;
}
.host-disk-toggle { padding: 0; }
.host-disk-danger { color: #cf1322; font-weight: 600; }
.host-info-missing { color: #8c95a5; font-size: 12px; line-height: 20px; }
/* 空态用一行灰色文字而不是 a-empty：默认 empty 会撑出约 80px 高度，把「监听端口」与
   「日志文件」两节推得很远、白占空间（2026-09-21 现场）。 */
.section-empty {
  padding: 2px 0 6px;
  color: #8c95a5;
  font-size: 12px;
  line-height: 18px;
}
/* 服务详情两节（监听端口/日志文件）用小标题间距，避免连续两个空态把版面拉长。 */
.service-ports-section .child-section-title { margin: 12px 0 6px; }
@media (max-width: 760px) {
  .metric-band { grid-template-columns: repeat(2, minmax(100px, 1fr)); }
  .metric-item:nth-child(2) { border-right: 0; }
  .metric-item:nth-child(-n + 2) { border-bottom: 1px solid #e5e7eb; }
  .metric-band--instance .metric-item { border-bottom: 0; }
}
</style>
