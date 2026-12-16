<template>
  <a-modal
    :open="open"
    :title="serviceId ? `${readOnly ? '查看' : '编辑'}逻辑服务：${form.name || '加载中'}` : copyServiceId ? '复制逻辑服务' : clusterProfileId ? '创建集群' : '新增逻辑服务'"
    :width="760"
    :confirm-loading="saving"
    :mask-closable="false"
    ok-text="保存"
    cancel-text="取消"
    @ok="submit"
    @cancel="emit('update:open', false)"
  >
    <template v-if="readOnly" #footer><a-button @click="emit('update:open', false)">关闭</a-button></template>
    <a-spin :spinning="loading">
      <a-alert
        v-if="loadError"
        type="warning"
        show-icon
        :message="loadError"
        class="dialog-load-error"
      >
        <template #action>
          <a-button size="small" type="link" @click="initialize">重试</a-button>
        </template>
      </a-alert>
      <a-form :disabled="readOnly" ref="formRef" :model="form" :rules="rules" layout="vertical">
        <a-row :gutter="16">
          <a-col :span="12"><a-form-item name="name" label="服务名称"><a-input v-model:value="form.name" /></a-form-item></a-col>
          <a-col :span="12">
            <!-- 避免输入法候选文本触发的校验覆盖最终编码的结果。 -->
            <a-form-item name="code" label="服务编码" validate-trigger="blur">
              <a-input v-model:value="form.code" placeholder="例如 订单缓存-生产" @input="formRef?.clearValidate('code')" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="business_system" label="业务系统">
              <a-select v-model:value="form.business_system" :disabled="scopeLocked || readOnly" show-search :filter-option="filterOption" :options="businessSystemOptions" :getPopupContainer="getPopupContainer" :virtual="false">
                <template v-if="!readOnly && checkPermission('assets:service-tree:manage')" #notFoundContent>
                  <div class="inline-create-empty"><span>还没有可用业务系统</span><a-button type="link" @click.stop="businessSystemDialogOpen = true"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建业务系统</a-button></div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="environment" label="环境">
              <a-select v-model:value="form.environment" :disabled="scopeLocked || readOnly" :options="environmentOptions" placeholder="请选择环境" :getPopupContainer="getPopupContainer" :virtual="false">
                <template v-if="!readOnly && canCreate" #notFoundContent>
                  <div class="inline-create-empty"><span>当前业务系统还没有环境</span><a-button type="link" @click.stop="environmentDialogOpen = true"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建环境</a-button></div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col v-if="!clusterProfileId" :span="12"><a-form-item name="topology_type" label="部署形态"><a-segmented :disabled="readOnly" v-model:value="form.topology_type" :options="topologyOptions" /></a-form-item></a-col>
          <a-col v-if="form.topology_type === 'cluster'" :span="12">
            <a-form-item name="cluster_profile" label="集群模型">
              <a-select v-model:value="form.cluster_profile" show-search :filter-option="filterOption" :options="availableProfileOptions" :getPopupContainer="getPopupContainer" :virtual="false">
                <template v-if="!readOnly && canCreate" #notFoundContent>
                  <div class="inline-create-empty"><span>还没有可用集群模型</span><a-button type="link" @click.stop="clusterProfileDialogOpen = true"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建集群模型</a-button></div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col v-if="form.topology_type === 'standalone' || !profileHasFixedApplication" :span="12">
            <a-form-item name="application" label="应用">
              <a-select v-model:value="form.application" show-search :filter-option="filterOption" :options="applicationOptions" :getPopupContainer="getPopupContainer" :virtual="false">
                <template v-if="!readOnly && canCreate" #notFoundContent>
                  <div class="inline-create-empty"><span>还没有可用应用</span><a-button type="link" @click.stop="applicationDialogOpen = true"><FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建应用</a-button></div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col v-else :span="12"><a-form-item label="应用"><a-input :value="selectedProfile?.application_name || ''" disabled /></a-form-item></a-col>
          <a-col :span="12">
            <a-form-item name="alert_group_ids" label="告警规则组">
              <a-select v-model:value="form.alert_group_ids" mode="multiple" show-search allow-clear option-filter-prop="label"
                :options="alertGroupOptions" :loading="loadingAlertGroups"
                :disabled="readOnly || !form.application || loading || loadingAlertGroups || alertGroupsFailed"
                :getPopupContainer="getPopupContainer"
                :placeholder="form.application ? '可选：选择同应用的告警规则组' : '请先选择应用'" />
              <a-alert v-if="alertGroupsFailed" type="error" message="告警规则组选项加载失败，请重新打开逻辑服务后重试" show-icon />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="application_version" label="应用版本">
              <a-select v-model:value="form.application_version" show-search :filter-option="filterOption" :options="versionOptions" :getPopupContainer="getPopupContainer" :virtual="false">
                <template v-if="!readOnly && canCreate" #notFoundContent>
                  <div class="inline-create-empty">
                    <span>{{ form.application ? '当前应用还没有可用版本' : '请先选择应用' }}</span>
                    <a-button type="link" :disabled="!form.application" @click.stop="openVersionCreator">
                      <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建应用版本
                    </a-button>
                  </div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="deployment_template" label="部署模板"
              :extra="!readOnly && isHaCluster ? 'HA 只管理 VIP 时，选择成员实际使用的控制方式（如 Systemd）。' : undefined">
              <a-select v-model:value="form.deployment_template" show-search :filter-option="filterOption" :options="templateOptions" :getPopupContainer="getPopupContainer" :virtual="false" :placeholder="form.application ? '请选择部署模板' : '请先选择应用'">
                <template v-if="!readOnly && canCreate" #notFoundContent>
                  <div class="inline-create-empty">
                    <span>{{ form.application ? '当前应用还没有可用部署模板' : '请先选择应用' }}</span>
                    <a-button type="link" :disabled="!form.application" @click.stop="openTemplateCreator">
                      <FontAwesomeIcon :icon="['fas', 'fa-plus-circle']" />&nbsp;新建部署模板
                    </a-button>
                  </div>
                </template>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col v-if="serviceMacros.length" :span="24">
            <a-form-item label="模板宏">
              <a-alert
                v-if="missingMacros.length"
                type="warning"
                show-icon
                class="service-macro-alert"
                :message="`以下模板宏当前没有有效值：${missingMacrosText}`"
                description="请填写服务覆盖值，或点击「重置为默认」恢复模板默认值；模板没有默认值时必须填写。"
              />
              <a-table
                :columns="macroTableColumns"
                :scroll="{ x: 800 }"
                :data-source="serviceMacros"
                :pagination="false"
                row-key="name"
                size="small"
                :locale="tableLocale"
                class="service-macro-table"
              >
                <template #bodyCell="{ column, record }">
                  <template v-if="column.key === 'name'"><code>{{ macroKeyLabel(record.name) }}</code></template>
                  <template v-else-if="column.key === 'value'">
                    <a-input
                      :value="displayMacro(record.name, macroValue(record), readOnly)"
                      :status="isMacroMissing(record) ? 'error' : ''"
                      :placeholder="record.value ? '' : '必填（模板未给默认值）'"
                      @update:value="setMacroValue(record.name, $event)"
                    />
                  </template>
                  <template v-else-if="column.key === 'description'">
                    <span>{{ record.description || '-' }}</span>
                    <!-- 模板没给值时不能显示"继承"——那是在骗人：根本没有可继承的东西。 -->
                    <a-tag v-if="isMacroMissing(record)" color="red">必填</a-tag>
                    <a-tag v-else-if="hasMacroOverride(record.name)" color="blue">已覆盖</a-tag>
                    <a-tag v-else color="default">继承</a-tag>
                  </template>
                  <template v-else-if="column.key === 'action'">
                    <a-button
                      type="link"
                      size="small"
                      @click="resetMacroValue(record.name)"
                    >
                      重置为默认
                    </a-button>
                  </template>
                </template>
              </a-table>
            </a-form-item>
          </a-col>
          <a-col v-if="form.topology_type !== 'standalone'" :span="12"><a-form-item name="access_address" :label="isHaCluster ? 'VIP' : form.topology_type === 'load_balancer' ? '负载均衡地址' : '入口地址'"><a-input v-model:value="form.access_address" :placeholder="isHaCluster ? '请输入 HA 集群 VIP' : form.topology_type === 'load_balancer' ? '请输入负载均衡地址' : 'IP 或入口地址'" /></a-form-item></a-col>
          <a-col :span="24">
            <a-form-item :label="isHaCluster ? '成员实例（至少 2 个）' : form.topology_type === 'load_balancer' ? '后端成员实例' : '部署实例'" required>
              <a-space wrap>
                <a-button v-if="!readOnly && canCreate" class="add-deployment-button" @click="openDeploymentDialog()">新增部署实例</a-button>
              </a-space>
            </a-form-item>
          </a-col>
          <a-col v-for="deploymentId in selectedDeploymentIds" :key="deploymentId" :span="24">
            <div class="member-row">
              <span class="member-name">{{ deploymentLabel(deploymentId) }}</span>
              <EnabledSwitch :read-only="readOnly" v-model:checked="memberEnabled[deploymentId]" />
              <a-space>
                <AssetFormAction :editable="!readOnly && (deploymentId < 0 ? canCreate : canUpdate)" @open="openDeploymentDialog(deploymentId)" />
                <a-tooltip v-if="!readOnly" title="删除"><a-button class="delBtn" danger size="small" @click="confirmDeleteDeployment(deploymentId)">移除</a-button></a-tooltip>
              </a-space>
            </div>
          </a-col>
          <a-col :span="12"><a-form-item label="启用"><EnabledSwitch :read-only="readOnly" v-model:checked="form.enabled" /></a-form-item></a-col>
          <a-col :span="24">
            <a-divider orientation="left">日志</a-divider>
          </a-col>
          <a-col :span="12">
            <a-form-item label="开启日志采集">
              <a-switch v-model:checked="form.log_collection_enabled" />
              <div class="field-hint">关闭时该服务下所有实例均不采集。</div>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="log_retention_tier" label="默认保留档位">
              <a-select
                v-model:value="form.log_retention_tier"
                placeholder="请选择保留档位"
                :options="retentionTierOptions"
                :getPopupContainer="getPopupContainer"
              />
              <div class="field-hint">
                必须选择有效档位；单条日志未覆盖时继承此档位。档位决定写入哪个 data stream 及其过期策略。改档位会写入新流（旧流停止写入、按原档位保留到期，
                不迁移数据）；改动需要重新下发采集配置后主机才会走新流。
              </div>
            </a-form-item>
          </a-col>
          <!-- 日志的逐条配置（采集开关 / 保留档位 / 采集过滤 / 格式认证）**统一在日志中心
               「日志配置」里做**：那边有勾选批量、有配置差异、有下发入口，也被更多页面复用。
               这个弹窗只保留服务级的两个日志默认值（上面：开启采集、默认保留档位），
               保存时**不提交 log_settings**——那条字段是整表替换语义，提交空集合会把已有覆盖值删掉。 -->
          <a-col :span="24">
            <a-form-item label="逐条日志配置">
              <div class="field-hint">
                日志的路径与解析规则在部署模板的日志定义里维护；<b>每条日志采不采、保留档位、采集过滤、格式认证</b>
                都在「<b>日志管理 → 日志中心 → 日志配置</b>」里按行调整（支持勾选批量改，改完在那里下发）。
                <br />
                这里保存**不会改动**任何逐条覆盖值（服务级的两个默认值除外）。
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="24"><a-form-item label="备注"><a-textarea v-model:value="form.remark" :rows="3" /></a-form-item></a-col>
        </a-row>
      </a-form>
    </a-spin>
    <DeploymentDialog
      defer-save
      :draft-value="deploymentDrafts[selectedDeploymentId]"
      :read-only="readOnly || (selectedDeploymentId > 0 ? !canUpdate : !canCreate)"
      :open="deploymentDialogOpen"
      :deployment-id="selectedDeploymentId > 0 ? selectedDeploymentId : null"
      :environment-id="form.environment"
      :instance-macros="instanceMacros"
      @update:open="deploymentDialogOpen = $event"
      @saved="handleDeploymentSaved"
    />
    <BusinessSystemDialog
      v-if="!readOnly"
      :open="businessSystemDialogOpen"
      @update:open="businessSystemDialogOpen = $event"
      @saved="handleBusinessSystemCreated"
    />
    <BusinessEnvironmentDialog
      v-if="!readOnly"
      :open="environmentDialogOpen"
      @update:open="environmentDialogOpen = $event"
      @saved="handleEnvironmentCreated"
    />
    <ClusterProfileDialog
      v-if="!readOnly"
      :open="clusterProfileDialogOpen"
      :initial-application-id="form.application"
      @update:open="clusterProfileDialogOpen = $event"
      @saved="handleClusterProfileCreated"
    />
    <Dialog
      v-if="!readOnly"
      :open="applicationDialogOpen"
      :item_id="-1"
      title="新增应用"
      appname="应用"
      @update:open="applicationDialogOpen = $event"
      @saved="handleApplicationCreated"
    />
    <VersionDialog
      v-if="!readOnly"
      :open="versionDialogOpen"
      :application="selectedApplication"
      @update:open="versionDialogOpen = $event"
      @created="handleVersionCreated"
    />
    <TemplateDialog
      v-if="!readOnly"
      :open="templateDialogOpen"
      :initial-application-id="form.application"
      @update:open="templateDialogOpen = $event"
      @saved="handleTemplateCreated"
    />
  </a-modal>
</template>

<script setup>
import EnabledSwitch from '@/components/EnabledSwitch.vue'
import AssetFormAction from './AssetFormAction.vue'
import { canCreate, canUpdate, canView } from './assetPermissions'
import { displayMacro, formFields, isSensitiveMacro } from './assetFormValues'
import { checkPermission } from '@/directives/permission/permission'
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { tableLocale } from '@/util/tableStyle'
import { resolvePopupContainerByContext } from '@/util/popupContainer'
import { openDeleteConfirm } from '@/util/deleteConfirm'
import { fetchAllPages } from '@/util/fetchAllPages'
import DeploymentDialog from './DeploymentDialog.vue'
import BusinessEnvironmentDialog from './BusinessEnvironmentDialog.vue'
import BusinessSystemDialog from './BusinessSystemDialog.vue'
import ClusterProfileDialog from './ClusterProfileDialog.vue'
import Dialog from './Dialog.vue'
import TemplateDialog from './TemplateDialog.vue'
import VersionDialog from './VersionDialog.vue'
import {
  getApplicationDeploymentList,
  getApplicationDeploymentTemplateList,
  getApplicationDeploymentTemplate,
  getApplicationList,
  getApplicationService,
  getApplicationServiceAlertGroupOptions,
  getApplicationVersionList,
  getBusinessEnvironmentList,
  getBusinessSystemList,
  getClusterProfileList,
  getClusterProfile,
  saveApplicationService,
} from '@/api/assets/application'
import { getLogRetentionTiers } from '@/api/monitor'
import { retentionText } from '@/util/logRetention'

const props = defineProps({
  readOnly: Boolean,
  open: { type: Boolean, required: true },
  serviceId: { type: Number, default: null },
  copyServiceId: { type: Number, default: null },
  clusterProfileId: { type: Number, default: null },
  initialBusinessSystemId: { type: Number, default: null },
  initialEnvironmentId: { type: Number, default: null },
})
const emit = defineEmits(['update:open', 'saved'])
const getPopupContainer = (triggerNode) => resolvePopupContainerByContext(triggerNode)
const formRef = ref(null)
const loading = ref(false)
const loadError = ref('')
const saving = ref(false)
const deploymentDialogOpen = ref(false)
const businessSystemDialogOpen = ref(false)
const environmentDialogOpen = ref(false)
const clusterProfileDialogOpen = ref(false)
const applicationDialogOpen = ref(false)
const versionDialogOpen = ref(false)
const templateDialogOpen = ref(false)
const selectedDeploymentId = ref(null)
const businessSystemOptions = ref([])
const applicationOptions = ref([])
const linkedAlertGroups = ref([])
const availableAlertGroups = ref([])
const loadingAlertGroups = ref(false)
const alertGroupsFailed = ref(false)
const profileRecords = ref([])
const deploymentRecords = ref([])
const versionRecords = ref([])
const templateRecords = ref([])
const selectedDeploymentIds = ref([])
const deploymentDrafts = reactive({})
let nextDraftId = -1
const memberEnabled = reactive({})
const environmentRecords = ref([])
const retentionTierRecords = ref([])
const retentionTierOptions = computed(() => retentionTierRecords.value
  .filter((item) => props.readOnly || item.enabled)
  .map((item) => ({ label: item.retention_value ? `${item.name}（${retentionText(item)}）` : item.name, value: item.id })))

// 服务档位必填，单条日志可继承它，不再继承平台默认档。
// 解析规则名的展示：优先用后端随行返回的名字（保存过的服务），没带就用规则列表按 id 反查
// （新建/换模板时只有 id）。

// 当前选中的部署模板：宏定义与 app_home 都从它取（路径预览要用，见 rowResolvedPath）。
const topologyOptions = [{ label: '单机', value: 'standalone' }, { label: '集群', value: 'cluster' }, { label: '负载均衡', value: 'load_balancer' }]
const initialForm = () => ({
  id: null, business_system: null, application: null, application_version: null, deployment_template: null, cluster_profile: null,
  name: '', code: '', environment: null, topology_type: 'standalone',
  alert_group_ids: [],
  macro_values: {},
  access_address: '',
  log_collection_enabled: false, log_retention_tier: null,
  enabled: true, remark: '',
})
const form = reactive(initialForm())
const alertGroupOptions = computed(() => {
  const options = new Map(availableAlertGroups.value.map(({ id, name }) => [id, name]))
  const linkedNames = new Map(linkedAlertGroups.value.map(({ id, name }) => [id, name]))
  for (const id of form.alert_group_ids) {
    if (!options.has(id)) options.set(id, linkedNames.get(id) || id)
  }
  return [...options].map(([value, label]) => ({ value, label }))
})
// 环境属于业务系统；锁定环境时一并锁定业务系统，避免联动修改绕过服务的固定归属。
const scopeLocked = computed(() => Boolean(props.serviceId || props.initialEnvironmentId))
const environmentOptions = computed(() => environmentRecords.value
  .filter((item) => props.readOnly || item.enabled)
  .map((item) => ({ label: item.name, value: item.id })))
const selectedApplication = computed(() => {
  const option = applicationOptions.value.find((item) => item.value === form.application)
  return option ? { id: option.value, name: option.label } : null
})
const selectedProfile = computed(() => profileRecords.value.find((item) => item.id === form.cluster_profile))
const profileHasFixedApplication = computed(() => Boolean(selectedProfile.value?.application))
const isHaCluster = computed(() => selectedProfile.value?.cluster_type === 'ha')
const rules = computed(() => ({
  name: [{ required: true, message: '请输入服务名称' }],
  code: [
    { required: true, message: '请输入服务编码' },
    { pattern: /^[\p{Script=Han}A-Za-z0-9][\p{Script=Han}A-Za-z0-9_-]*$/u, message: '编码仅支持中文、大小写字母、数字、下划线和连字符' },
  ],
  business_system: [{ required: true, message: '请选择业务系统' }],
  application: form.topology_type === 'standalone' || !profileHasFixedApplication.value ? [{ required: true, message: '请选择应用' }] : [],
  application_version: [{ required: true, message: '请选择应用版本' }],
  deployment_template: [{ required: true, message: '请选择部署模板' }],
  environment: [{ required: true, message: '请选择环境' }],
  log_retention_tier: [{ required: true, type: 'number', min: 1, message: '请选择默认保留档位' }],
  topology_type: [{ required: true, message: '请选择部署形态' }],
  cluster_profile: form.topology_type === 'cluster' ? [{ required: true, message: '请选择集群模型' }] : [],
  access_address: ['cluster', 'load_balancer'].includes(form.topology_type) && (isHaCluster.value || form.topology_type === 'load_balancer')
    ? [{ required: true, message: isHaCluster.value ? '请输入 VIP' : '请输入负载均衡地址' }]
    : [],
}))
const availableProfileOptions = computed(() => profileRecords.value
  .filter((item) => props.readOnly || item.enabled)
  .map((item) => ({ label: item.name, value: item.id })))
const versionOptions = computed(() => versionRecords.value
  .filter((item) => item.application === form.application)
  .map((item) => ({ label: item.version, value: item.id })))
const templateOptions = computed(() => templateRecords.value
  .filter((item) => item.application === form.application && (props.readOnly || item.enabled))
  // HA 可以只接管 VIP，成员进程仍按部署模板独立管理。
  .filter((item) => props.readOnly || isHaCluster.value || item.control_type !== 'external_ha')
  .map((item) => ({ label: item.name, value: item.id })))
const selectedTemplate = computed(() => templateRecords.value.find((item) => item.id === form.deployment_template) || null)
const templateMacros = computed(() => selectedTemplate.value?.macro_definitions || [])
const serviceMacros = computed(() => templateMacros.value.filter(macro => macro.per_instance !== true))
const macroTableColumns = computed(() => [
  { title: '宏 Key', key: 'name', width: 220 },
  { title: '值', key: 'value', width: 280 },
  { title: '说明', key: 'description' },
  ...(props.readOnly ? [] : [{ title: '操作', key: 'action', width: 110, fixed: 'right' }]),
])
const macroKeyLabel = (name) => `\${${name}}`
// 取服务级覆盖值。**用"取值是否 undefined"判断有没有覆盖，不要用 hasOwnProperty**：
// Vue 3.5 里 hasOwnProperty 建立的依赖在"新增键"时不失效（取值依赖会失效），用它会让
// "模板宏必填"的红标在用户填好值之后一直不消失（computed 缓存着旧结论，表单却已经能保存了）。
const macroOverride = (name) => (form.macro_values || {})[name]
const macroValue = (macro) => {
  const override = macroOverride(macro.name)
  return override === undefined ? (macro.value || '') : override
}
const hasMacroOverride = (name) => macroOverride(name) !== undefined
const instanceMacros = computed(() => templateMacros.value.filter(macro => macro.per_instance === true)
  .map(macro => ({ ...macro, inherited: macroValue(macro) })))
function instanceMacroValue(deploymentId, macro) {
  const deployment = deploymentDrafts[deploymentId] ?? deploymentRecords.value.find(item => item.id === deploymentId)
  return String(deployment?.runtime_variables?.[macro.name] ?? macro.inherited ?? '').trim()
}
const missingMacros = computed(() => serviceMacros.value
  .filter((macro) => !String(macroValue(macro) ?? '').trim()))
const isMacroMissing = (macro) => missingMacros.value.some((item) => item.name === macro.name)
const missingMacrosText = computed(() => missingMacros.value.map((macro) => macroKeyLabel(macro.name)).join('、'))
function setMacroValue(name, value) {
  if (props.readOnly) return
  // 清空只是编辑中的空覆盖，只有显式重置才删除覆盖并恢复继承。
  form.macro_values[name] = value ?? ''
}
function resetMacroValue(name) {
  if (props.readOnly) return
  delete form.macro_values[name]
}
const deploymentOptionLabel = (item) => `${item.instance_name} (${item.host_name || item.host_ip || '-'})`
const filterOption = (input, option) => String(option?.label || '').toLowerCase().includes(String(input || '').toLowerCase())

// 已关联实例要按全量记录取名，按当前应用过滤会让跨应用实例回退成「实例 ID」。
function deploymentLabel(deploymentId) {
  const deployment = deploymentDrafts[deploymentId] ?? deploymentRecords.value.find((item) => item.id === deploymentId)
  return deployment ? deploymentOptionLabel(deployment) : `实例 ${deploymentId}`
}

function openVersionCreator() {
  if (props.readOnly || !canCreate.value) return
  if (!form.application) {
    message.warning('请先选择应用')
    return
  }
  versionDialogOpen.value = true
}

function handleBusinessSystemCreated(system) {
  if (props.readOnly || !system?.id) return
  businessSystemOptions.value = [
    ...businessSystemOptions.value.filter((item) => item.value !== system.id),
    { label: system.project_name ? `${system.project_name} / ${system.name}` : system.name, value: system.id },
  ]
  form.business_system = system.id
  businessSystemDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('business_system'))
}

function handleEnvironmentCreated(environment) {
  if (props.readOnly || !environment?.id) return
  environmentRecords.value = [...environmentRecords.value.filter((item) => item.id !== environment.id), environment]
  form.environment = environment.id
  environmentDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('environment'))
}

function handleApplicationCreated(application) {
  if (props.readOnly || !application?.id) return
  applicationOptions.value = [...applicationOptions.value.filter((item) => item.value !== application.id), { label: application.name, value: application.id }]
  form.application = application.id
  applicationDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('application'))
}

function handleClusterProfileCreated(profile) {
  if (props.readOnly || !profile?.id) return
  profileRecords.value = [...profileRecords.value.filter((item) => item.id !== profile.id), profile]
  form.cluster_profile = profile.id
  if (profile.application) form.application = profile.application
  clusterProfileDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('cluster_profile'))
}

function openTemplateCreator() {
  if (props.readOnly || !canCreate.value) return
  if (!form.application) {
    message.warning('请先选择应用')
    return
  }
  templateDialogOpen.value = true
}

function handleVersionCreated(version) {
  if (props.readOnly || !version?.id) return
  versionRecords.value = [...versionRecords.value.filter((item) => item.id !== version.id), version]
  form.application_version = version.id
  versionDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('application_version'))
}

function handleTemplateCreated(template) {
  if (props.readOnly || !template?.id) return
  templateRecords.value = [...templateRecords.value.filter((item) => item.id !== template.id), template]
  form.deployment_template = template.id
  templateDialogOpen.value = false
  nextTick(() => formRef.value?.clearValidate('deployment_template'))
}

async function openDeploymentDialog(deploymentId = null) {
  if (deploymentId == null ? props.readOnly || !canCreate.value : !canView.value) return
  // 已有成员的本地编辑不必先完成父表单校验。
  if (deploymentId != null) {
    selectedDeploymentId.value = deploymentId
    deploymentDialogOpen.value = true
    return
  }
  const current = loadGeneration
  try {
    await formRef.value.validate(['environment', 'application_version', 'deployment_template'])
  } catch {
    // 校验失败由表单显示字段提示，不让正常的校验拒绝冒到按钮事件层。
    return
  }
  if (current !== loadGeneration || props.readOnly || !canCreate.value) return
  selectedDeploymentId.value = deploymentId
  deploymentDialogOpen.value = true
}

function handleDeploymentSaved(deployment) {
  if (props.readOnly || !deployment) return
  const existingKey = selectedDeploymentId.value
  if (existingKey > 0 ? !canUpdate.value : !canCreate.value) return
  const key = existingKey ?? nextDraftId--
  deploymentDrafts[key] = deployment
  if (existingKey == null) {
    selectedDeploymentIds.value = [...selectedDeploymentIds.value, key]
    memberEnabled[key] = deployment.enabled !== false
  }
}

function confirmDeleteDeployment(deploymentId) {
  if (props.readOnly) return
  openDeleteConfirm({
    title: '移除部署成员',
    summary: '保存逻辑服务后才生效，不会删除已登记的部署实例。',
    items: [deploymentLabel(deploymentId)],
    onConfirm: async () => {
      if (props.readOnly) return
      selectedDeploymentIds.value = selectedDeploymentIds.value.filter((id) => id !== deploymentId)
      delete memberEnabled[deploymentId]
      delete deploymentDrafts[deploymentId]
    },
  })
}

async function loadEditOptions(current) {
  const loaders = [
    ['业务系统', () => fetchAllPages(getBusinessSystemList, { enabled: true })],
    ['环境', () => fetchAllPages(getBusinessEnvironmentList, { enabled: true })],
    ['应用', () => fetchAllPages(getApplicationList, { enabled: true })],
    ['应用版本', () => fetchAllPages(getApplicationVersionList, { enabled: true })],
    ['部署模板', () => fetchAllPages(getApplicationDeploymentTemplateList, { enabled: true })],
    ['集群模型', () => fetchAllPages(getClusterProfileList, { enabled: true })],
    ['部署实例', () => fetchAllPages(getApplicationDeploymentList)],
    // 保留档位：服务级"默认保留档位"下拉的选项（逐条档位在日志中心改）。
    ['保留档位', () => fetchAllPages(getLogRetentionTiers, { enabled: true })],
  ]
  const results = await Promise.all(loaders.map(async ([label, loader]) => {
    try {
      return { label, records: await loader() }
    } catch (error) {
      return { label, error }
    }
  }))
  if (current !== loadGeneration) return
  const failedLabels = results.filter((result) => result.error).map((result) => result.label)
  if (failedLabels.length) loadError.value = `${failedLabels.join('、')}加载失败，请点击重试`
  const records = Object.fromEntries(results.map((result) => [result.label, result.records || []]))
  const systems = records['业务系统']
  const environments = records['环境']
  const applications = records['应用']
  const versions = records['应用版本']
  const templates = records['部署模板']
  const profiles = records['集群模型']
  const deployments = records['部署实例']
  businessSystemOptions.value = systems.map((item) => ({ label: item.name, value: item.id }))
  environmentRecords.value = environments
  applicationOptions.value = applications.map((item) => ({ label: item.name, value: item.id }))
  versionRecords.value = versions
  templateRecords.value = templates
  profileRecords.value = profiles
  deploymentRecords.value = deployments
  retentionTierRecords.value = records['保留档位']
}

// 查看只查询已选模板、模型及本服务的成员，不要求主机、监控等模块的候选列表权限。
async function loadSelectedOptions(data, current) {
  const [template, profile, members] = await Promise.all([
    data.deployment_template && getApplicationDeploymentTemplate(data.deployment_template),
    data.cluster_profile && getClusterProfile(data.cluster_profile),
    data.member_instances?.length ? fetchAllPages(getApplicationDeploymentList, { application_service: data.id }) : [],
  ])
  if (current !== loadGeneration) return
  businessSystemOptions.value = [{ value: data.business_system, label: data.business_system_name }]
  applicationOptions.value = [{ value: data.application, label: data.application_name }]
  environmentRecords.value = [{ id: data.environment, name: data.environment_name, enabled: true }]
  versionRecords.value = [{ id: data.application_version, version: data.application_version_name, application: data.application }]
  templateRecords.value = template ? [template.data.data] : []
  profileRecords.value = profile ? [profile.data.data] : []
  deploymentRecords.value = members
  retentionTierRecords.value = data.log_retention_tier ? [{ id: data.log_retention_tier, name: data.log_retention_tier_name || `档位 ${data.log_retention_tier}`, enabled: true }] : []
}

// 同一个弹窗可先查看 A 再编辑 B；旧详情或候选不得覆盖新表单。
let loadGeneration = 0
async function initialize() {
  const current = ++loadGeneration
  Object.assign(form, initialForm())
  linkedAlertGroups.value = []
  loadError.value = ''
  loading.value = true
  try {
    if (!props.readOnly) await loadEditOptions(current)
    if (current !== loadGeneration) return
    if (props.copyServiceId && !props.serviceId) {
      const response = await getApplicationService(props.copyServiceId)
      if (current !== loadGeneration) return
      const data = response?.data?.data
      if (!data?.id) throw new Error('无法读取待复制的逻辑服务')
      // 只复制配置白名单，禁止带入源服务身份、成员、采集认证和运行状态。
      for (const key of Object.keys(initialForm())) {
        if (!['id', 'name', 'code', 'log_collection_enabled', 'macro_values'].includes(key) && Object.hasOwn(data, key)) {
          form[key] = data[key]
        }
        form.alert_group_ids = [...(data.alert_group_ids || [])]
        linkedAlertGroups.value = data.alert_groups || []
      }
      form.name = `${data.name}-copy`
      form.code = `${data.code}-copy`
      form.macro_values = Object.fromEntries(Object.entries(data.macro_values || {}).filter(([name]) => !isSensitiveMacro(name)))
      selectedDeploymentIds.value = []
      for (const key of Object.keys(memberEnabled)) delete memberEnabled[key]
    } else if (props.serviceId) {
      const response = await getApplicationService(props.serviceId)
      if (current !== loadGeneration) return
      const data = response?.data?.data || {}
      if (props.readOnly) await loadSelectedOptions(data, current)
      if (current !== loadGeneration) return
      Object.assign(form, formFields(initialForm(), data))
      form.alert_group_ids = [...(data.alert_group_ids || [])]
      linkedAlertGroups.value = data.alert_groups || []
      form.macro_values = { ...(data.macro_values || {}) }
      // 后端 member_instances 为部署 ID 数组（无覆盖记录时无 enabled 信息，默认启用）
      selectedDeploymentIds.value = (data.member_instances || [])
        .map((item) => (item && typeof item === 'object' ? item.deployment : item))
        .filter((id) => id !== undefined && id !== null)
      for (const item of data.member_instances || []) {
        if (item && typeof item === 'object') {
          memberEnabled[item.deployment] = item.enabled !== false
        } else {
          memberEnabled[item] = true
        }
      }
    } else if (props.clusterProfileId) {
      form.topology_type = 'cluster'
      form.cluster_profile = props.clusterProfileId
      form.application = selectedProfile.value?.application || null
    } else {
      // 纯新增且调用方已经带了左侧树选中的业务系统/环境时直接预填，避免重复选一遍。
      if (props.initialBusinessSystemId && businessSystemOptions.value.some((item) => item.value === props.initialBusinessSystemId)) {
        form.business_system = props.initialBusinessSystemId
      }
      if (props.initialEnvironmentId && environmentOptions.value.some((item) => item.value === props.initialEnvironmentId)) {
        form.environment = props.initialEnvironmentId
      }
    }
    await nextTick()
    formRef.value?.clearValidate()
  } catch (error) {
    if (current === loadGeneration) loadError.value = error?.response?.data?.msg || error?.message || '加载逻辑服务失败'
  } finally {
    if (current === loadGeneration) loading.value = false
  }
}

async function submit() {
  if (props.readOnly || loading.value || saving.value || deploymentDialogOpen.value) return
  const current = loadGeneration
  // 校验失败是正常交互（红字提示补字段），catch 住避免未处理的 Promise 拒绝刷控制台
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  if (current !== loadGeneration || props.readOnly || saving.value || deploymentDialogOpen.value) return
  const minimumMemberCount = isHaCluster.value ? 2 : 1
  if (selectedDeploymentIds.value.length < minimumMemberCount) {
    message.error(isHaCluster.value ? 'HA 集群至少需要两个成员实例' : form.topology_type === 'standalone' ? '请选择部署实例' : '请选择至少一个后端成员实例')
    return
  }
  // 模板没给默认值的宏必须在本服务填：空着下发时路径展不开（跳过主机或拼出坏路径），
  // 这是"采集静默为空"的常见原因，所以在保存这一步拦住（表格里也用红框与"必填"标出来了）。
  if (missingMacros.value.length) {
    message.error(`模板宏值不能为空：${missingMacrosText.value}（请填写值，或重置为模板默认值）`)
    return
  }
  for (const deploymentId of selectedDeploymentIds.value) {
    const missing = instanceMacros.value.find(macro => !instanceMacroValue(deploymentId, macro))
    if (missing) {
      message.error(`${deploymentLabel(deploymentId)} 缺少 ${macroKeyLabel(missing.name)}`)
      return
    }
  }
  saving.value = true
  try {
    const payload = { ...form }
    if (payload.topology_type === 'standalone') {
      payload.cluster_profile = null
    }
    if (payload.topology_type === 'load_balancer') {
      payload.cluster_profile = null
    }
    payload.member_configs = selectedDeploymentIds.value.map((key) => {
      const member = { enabled: memberEnabled[key] !== false }
      if (key > 0) member.deployment = key
      const draft = deploymentDrafts[key]
      if (draft) {
        const { host, instance_name, enabled, remark, runtime_variables } = draft
        member.deployment_config = { host, instance_name, enabled, remark, runtime_variables }
      }
      return member
    })
    // **不提交 log_settings**（逐条日志的覆盖值）：这个弹窗不再编辑它们（统一在日志中心
    // 「日志配置」里改），而那个字段是**整表替换**语义——提交空集合会把该服务已有的
    // 采集开关/档位/过滤覆盖值全部删掉。字段缺省（null）= 后端整块跳过，一行都不动。
    await saveApplicationService(payload)
    message.success('保存成功')
    emit('update:open', false)
    emit('saved')
  } catch (error) {
    message.error(error?.response?.data?.msg || error?.message || '保存逻辑服务失败')
  } finally {
    saving.value = false
  }
}

watch([() => props.open, () => props.serviceId, () => props.copyServiceId, () => props.readOnly], ([visible]) => {
  loadGeneration++
  for (const dialog of [deploymentDialogOpen, businessSystemDialogOpen, environmentDialogOpen, clusterProfileDialogOpen,
    applicationDialogOpen, versionDialogOpen, templateDialogOpen]) dialog.value = false
  selectedDeploymentId.value = null
  for (const key of Object.keys(deploymentDrafts)) delete deploymentDrafts[key]
  if (visible) {
    selectedDeploymentIds.value = []
    for (const key of Object.keys(memberEnabled)) delete memberEnabled[key]
    initialize()
  }
}, { immediate: true })
// 初始化保留详情的关联；手动选应用或由集群模型切换应用时，立即清除旧应用的关联。
watch(() => form.application, () => {
  if (!props.readOnly && !loading.value) {
    form.alert_group_ids = []
    linkedAlertGroups.value = []
  }
})
watch([() => props.open, () => props.readOnly, loading, () => form.application], async ([open, readOnly, initializing, applicationId], _, onCleanup) => {
  availableAlertGroups.value = []
  loadingAlertGroups.value = false
  alertGroupsFailed.value = false
  if (!open || readOnly || initializing || !applicationId) return

  // 切换应用或重新打开弹窗后，旧请求不得覆盖新应用的候选。
  let stale = false
  onCleanup(() => { stale = true })
  loadingAlertGroups.value = true
  try {
    const response = await getApplicationServiceAlertGroupOptions(applicationId)
    if (stale) return
    const results = response?.data?.data?.results
    if (Array.isArray(results)) availableAlertGroups.value = results
    else alertGroupsFailed.value = true
  } catch {
    if (!stale) alertGroupsFailed.value = true
  } finally {
    if (!stale) loadingAlertGroups.value = false
  }
})
// 改应用 / 改集群模型时只清理不再适用的版本与模板。
// **不要**顺手过滤 selectedDeploymentIds：成员属于这个逻辑服务，且可能同时挂在别的应用下的服务上，
// 按 application_id 过滤会把已绑定的实例静默剔除出成员列表（2026-09-18 yilake nginx 现场：
// 库里关联还在，编辑弹窗里成员却是空的，保存时又把空成员写回去）。
// 移除成员只走成员行的删除按钮（confirmDeleteDeployment），那是显式动作。
watch(() => form.application, () => {
  if (props.readOnly) return
  if (form.application_version && !versionOptions.value.some((item) => item.value === form.application_version)) {
    form.application_version = null
  }
  if (form.deployment_template && !templateOptions.value.some((item) => item.value === form.deployment_template)) {
    form.deployment_template = null
  }
})
watch(() => form.deployment_template, (templateId) => {
  if (props.readOnly) return
  // 初始化时保留详情中的宏覆盖值，列表记录不包含完整宏定义。
  if (loading.value) return
  const definitions = templateRecords.value.find((item) => item.id === templateId)?.macro_definitions || []
  const values = {}
  for (const definition of definitions) {
    if (Object.prototype.hasOwnProperty.call(form.macro_values || {}, definition.name)) values[definition.name] = form.macro_values[definition.name]
  }
  form.macro_values = values
})
watch(() => form.topology_type, (topology) => {
  if (props.readOnly) return
  if (topology === 'standalone') {
    form.cluster_profile = null
    form.access_address = ''
  } else if (topology === 'load_balancer') {
    form.cluster_profile = null
  } else if (selectedProfile.value?.application) {
    form.application = selectedProfile.value.application
  }
  if (form.deployment_template && !templateOptions.value.some((item) => item.value === form.deployment_template)) {
    form.deployment_template = null
  }
})
watch(() => form.cluster_profile, () => {
  if (props.readOnly) return
  if (form.topology_type === 'cluster' && selectedProfile.value?.application) {
    form.application = selectedProfile.value.application
  }
  if (!loading.value && form.deployment_template && !templateOptions.value.some((item) => item.value === form.deployment_template)) {
    form.deployment_template = null
  }
})
</script>

<style scoped>
.path-toggle {
  margin-left: 6px;
}
.path-macro-tag {
  margin-left: 6px;
  font-size: 11px;
}
/* 模板宏缺值时提示与表格贴在一起，别让"保存不了"变成只闪一下的 toast。 */
.service-macro-alert {
  margin-bottom: 8px;
}
.field-hint {
  margin-top: 4px;
  color: rgba(0, 0, 0, 0.45);
  font-size: 12px;
}
/* 模板没给这条日志挂解析规则时提示：不会采集，且服务侧改不了。 */
.log-rule-missing {
  color: #d4380d;
}
/* 日志配置加载失败（接口报错）与"确实没有日志定义"必须能区分开。 */
.log-config-error {
  margin-bottom: 8px;
}
.inline-create-empty {
  display: flex;
  min-height: 72px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  color: rgba(0, 0, 0, 0.45);
}
.member-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 180px auto;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  border: 1px solid #e5e7eb;
  border-radius: 6px;
  background: #fafafa;
}
.member-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
