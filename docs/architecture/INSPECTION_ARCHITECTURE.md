# 巡检中心架构（Go 后端 autoadmin）

## 巡检配置查看与编辑

巡检中心按 URL 恢复页面：`/sys/inspection?tab=tasks|schedules|groups|executions` 切换四个标签，未指定时默认任务列表。任务配置地址为 `?tab=tasks&task=new` 或 `?tab=tasks&task=<任务ID>`；刷新会按当前权限重新加载已保存的配置，不恢复未保存草稿。无效或无权访问的任务配置地址提示后回到任务列表。

巡检组配置使用独立页面 `?tab=groups&group=new` 或 `?tab=groups&group=<巡检组ID>`，新增、查看和编辑共用同一表单。任务列表或任务配置中的组详情入口在当前任务 URL 上附加 `group=<巡检组ID>`；返回时去掉该参数，保留同次页面会话中的列表状态或任务草稿。无效地址或读取失败时提示并返回来源页。

巡检组列表左侧按分类或应用名称筛选导航节点，始终保留「全部组」；选中节点不再可见时回到「全部组」。右侧按巡检组名称搜索，与左侧选中的分类或应用组合，先筛选再分页。两侧实时在本地筛选，不发送额外请求。

执行详情的检查项表格以结果中的巡检组 ID 链接当前组配置，即 `?tab=executions&execution=<执行ID>&group=<巡检组ID>&check=<执行结果中的检查项名称>`。组名仍展示执行快照中的名称；没有组 ID 的历史结果只显示文本，不按名称猜测。配置页优先按检查项名称精确定位；带部署实例前缀的应用结果按唯一的检查项名称后缀定位。找不到对应项时提示并等待用户选择，不默认打开首项。组配置沿用查看和更新权限；返回执行详情时保留当前主机和筛选条件。

执行详情按「成功」主机筛选时，结果下拉只显示「成功」并固定筛选 `pass`，清除先前的独立结果条件。离开该主机筛选后恢复「全部检查结果」。

巡检组选项仅来自当前主机的执行快照绑定和检查结果，不使用整轮绑定清单推断归属。这样离线或尚未产出结果的主机仍可看到已分配的组，缺少绑定快照的历史结果也可按已有组名筛选。同名组去重，换主机时仅保留仍适用的组筛选；巡检组筛选不反向隐藏主机。

执行详情是巡检中心内的独立页面，地址为 `/sys/inspection?tab=executions&execution=<执行ID>`，由 URL 加载对应记录，支持浏览器前进和后退。进入详情暂停执行列表轮询，返回时保留原列表筛选和分页。详情要求 `inspection:view`；地址无效、权限不足或读取失败时在详情页显示错误，并保留返回执行记录的入口。

巡检组、任务和定时计划各复用自己的配置表单：`inspection:view` 可查看，有相应更新权限才显示编辑。任务列表的「巡检绑定」列对单绑定分行显示组名和目标；多绑定只显示总数及按类型计数，点总数进入任务配置页。可从单绑定组名或配置页的「巡检组详情」打开组详情。只读表单不加载编辑候选，无法增删或保存。组详情提供已关联应用、参数和完整检查项；任务的新增、查看和编辑进入巡检中心内的独立配置页，上方是任务基本设置，左侧列出全部绑定及目标，右侧显示选中绑定的完整表单。保存校验失败时切到首条有问题的绑定；返回列表时保留原来的筛选和分页。计划用任务详情中的当前 cron，已移除的计划不能从旧列表打开。执行详情独立展示目标、断言和错误，不复用配置表单。

## 执行器

巡检检查项**唯一执行器为 `opa`（Rego 策略）**，固定在 Agent 端执行。
`executor` / `execution_location` 概念与数据列均已删除（Go 侧迁移 000009）：
`check_plan` 不携带 `executor` 字段，接口/前端均无该字段，检查项仅由 `config`
（采集 + Rego 策略）描述。

早期版本曾支持 `schema_validate` / `goss` / `shell` / `http` / `tcp` 执行器及
`controller`（djadmin 后端本机）执行位置，已全部删除：

- `autoadmin/internal/inspection/groups.go` 的 `validateCheck` 只放行 OPA
  （`opapolicy.Validate`）；（应用上下文变量按 `category` 校验：仅应用类型组可用）。
- `runtime.go` 的 `compileAgentCheck` 只编译 OPA（`resolveOpaInputs` 展开采集 exec/path
  里的 `${变量}`）；controller 执行路径已删除。
- dj-agent 的 `application_baseline.go` 只认 `opa:v1` 能力；`checkGoss` / `checkSchema`
  及对应的内嵌二进制（goss）、依赖（jsonschema/toml/ini/properties/xmlquery/xpath）已删除。
- 前端巡检中心/基线中心编辑表单为 OPA 采集 + Rego 策略，无执行器选择。

历史执行记录中旧类型（`schema_validate` / `goss` / `shell` / `http` / `tcp`）仅作展示，
不再可新建。

## OPA 执行器（最终逻辑）

命令采集条目可选 `env`（变量名到字符串的对象），仅用于非敏感固定值。切换到 `run_user` 时沿用该用户的登录环境；已经以目标用户运行时沿用当前进程环境。每条命令配置的 `env` 在登录环境就绪后覆盖同名变量，仅对此命令有效。值不会展开为宏，不写入脚本或命令参数，也不会作为 `input.vars` 交给 Rego。执行计划声明 `opa:command-env`，不支持该能力的 Agent 明确拒绝执行。不要在 `env` 中配置密码：它是可查看的检查项配置，不是凭据引用。

定位：巡检唯一执行器。覆盖配置审计、状态断言（端口/进程/文件/命令输出）、多条件组合、
违规清单与真实实际值回传等全部场景。

### 检查项配置（存在 `inspection_check.config` / `baseline_item.config`）

```json
{
  "input_commands": [{ "key": "es_pid", "exec": "pgrep -o -f '...'", "parse": "raw" }],
  "input_files":    [{ "key": "sshd_config", "path": "/etc/ssh/sshd_config", "parse": "lines" }],
  "policy": "package baseline\n\nassertions contains assertion if { ... }"
}
```

- `parse` ∈ `raw`（原文含换行）/ `lines`（按行数组，去空行）/ `json`（输出即 JSON 对象，
  解析失败保留 `raw` + `json_error`，不整体报错）；key 不得与保留字段 `host`/`vars` 冲突。
- `exec`/`path` 里 `${HOST_IP}` 等变量在**后端编译检查计划时展开**（inspection 走
  `compileAgentCheck`/`resolveOpaInputs`，baseline 走 `scan.go`/`expandOpaInputs`）；
  policy 是代码，不做变量展开。
  巡检先替换检查参数，再替换内置变量，每个阶段只扫描一次，不递归展开同阶段的替换值。

### 执行链（dj_agent `internal/executor/opa.go` `checkOpa`）

1. **采集**：`input_commands` 以 run_user（`su -l` 登录 shell）执行；
   `input_files` 直接 `os.ReadFile`。任一采集失败（非零退出/读不到）→
   检查项直接 error（带 exit_code 与 stderr），**不进入求值**——输入不完整时策略结论不可信。
   采集没有"可选"语义：所有采集都是必采，失败即报错并给出错误原因。
2. **求值**：input 信封 = 保留字段 `host`(ip/name)/`vars` + 每条采集结果一个顶层字段
   （附 `source`/`exit_code`/`exists` 元信息）；OPA 以 Go 库（`rego.New(Query, Module,
   Input).Eval`）进程内求值，不释放二进制、不受 noexec 限制、无进程开销，版本随
   go.mod 管理（`github.com/open-policy-agent/opa/v1`）。
3. **判定（唯一契约）**：策略必须产出 `data.baseline.assertions` 全量断言清单，元素
   `{name, pass, expected, actual}`——pass/fail 都进报告（完整巡检报告语义），失败项
   即违规。空集（含 undefined）= pass；求值失败（含策略编译错误）恒为 error——
   编译错误绝不能被吞成 pass。
4. **结果映射**：`actual = {violation_count, violations[], inputs, details[], run_user}`；
   `details` 走巡检明细通道：每条断言一行（property=assertion，successful=pass），
   expected/actual 进报告对应列；失败断言同时生成 violations 条目
   `{msg, item: {expected, actual}}`。

### 策略编写规则（OPA v1 语法）

- 必须以 `package baseline` 开头，断言集合必须用
  `assertions contains <元素> if { ... }`（v1 强制 `if`/`contains` 关键字）。
- 函数同样需要 `f(x) := v if { ... }` 形式。
- 命令原始输出保留换行符，比较前用 `trim_space`。
- `/proc/<pid>/limits` 这类多空格对齐文本，split 后要过滤空字段：
  `fields := [f | some f in split(line, " "); f != ""]`，值取倒数第二列（最后一列是单位）。

### 保存校验（autoadmin `internal/shared/opapolicy.Validate`）

policy 含 `package baseline` 与 `assertions contains`；至少一条采集；key 非空且不撞保留字；
parse 枚举合法；**策略引用的 `input.<key>` 必须存在于采集列表**（剥离注释后静态扫描，
保留字段 `host`/`vars` 放行；引用未采集字段会在求值时 undefined、断言静默消失，
故保存时直接拒绝并列出缺失 key）。巡检组（`groups.go validateCheck`）与基线条目
（`baseline.go`）共用。dj_agent 侧 `checkOpa` 求值前做同样扫描兜底：绕过保存校验的
存量脏数据不会静默丢失断言，而是产生带缺失 key 清单的计划级 error。

## 巡检中心模式（最终语义）

巡检检查**只执行巡检中心下发的检查计划**（`check_plan`，即 OPA 策略
检查项）。早期 baseline 方案的内置检查——应用控制状态（systemd/docker/命令行）、
端口、路径、日志——已整体移除：

- dj-agent 的 `check_application_baseline` action 只解析 `check_plan` 并执行其中的
  检查项，不再执行任何内置基线检查（运行状态、端口监听等如需检查，写成 OPA 断言
  `service` / `port` / `process` / `command` 资源在巡检组里显式声明）。
- autoadmin 下发的参数只有 `check_plan`，不再携带 `control_type` / 控制配置。
- 应用控制（启停/状态查询，`control_application` action）是独立功能，不受影响。
- Django 后端（已冻结）下发的旧格式参数（含 control_type）与新 Agent 兼容：
  多余字段被忽略，只执行 check_plan。

## 检查参数化（最终逻辑）

> 迁移 `000006`：inspection_group 加 `params`（形参声明）、inspection_task_group 加
> `param_values`（实参赋值）。

**一套检查适配多个实例**：Oracle 巡检组声明检查参数 `ORACLE_SID`，检查项里写
`ora_pmon_${ORACLE_SID}`；任务绑定时赋值 `ORACLE_SID = 引用宏 ORACLE_SID`，每个
逻辑服务（macro_values 各自的值）执行时自动展开成各自的 SID。

### 三层模型

| 层 | 角色 | 存储 |
|---|---|---|
| 巡检组 | **形参声明**（name/description/required/default） | `inspection_group.params` |
| 任务绑定 | **实参赋值**：`{"value":"85"}` 固定值 或 `{"ref":"RUN_USER"}` 引用 | `inspection_task_group.param_values` |
| 逻辑服务 | **值源**：`macro_values`（按服务实例化）+ 内置变量（部署模板 run_user/app_home 等） | assets 侧已有 |

### 解析规则（`resolveCheckParams`，编译检查计划时逐实例计算）

- **字面量**：直接取值，所有目标相同；
- **引用**：先查内置变量（APP_HOME/RUN_USER/INSTANCE_NAME/APPLICATION_VERSION/
  HOST_IP/HOST_NAME/SERVICE_NAME），再查该实例 `macro_values`；都取不到 → 记入缺失；
- **缺失处理**：该目标直接失败，计划级 error 列出缺失参数（"巡检参数缺失: ..."），
  绝不拿未展开的 `${XX}` 字面量静默执行；
- 展开优先级：**检查参数 > 内置变量**（参数可覆盖同名内置，但声明时禁止与内置
  重名，双保险）；
- `required` 参数任务保存时必须赋值（`missingRequiredParams` 校验），否则拒绝保存。

### 约束

- 应用上下文变量校验按分类：general 组检查项禁用 `${APP_HOME}` 等（含参数引用语义）；
- **引用类实参仅 application 组可用**（实例上下文只有应用组挂载提供）；general 组
  参数只能固定值；
- 隐式宏展开已撤销：服务宏**只能**通过"参数声明 + 引用赋值"进入检查计划——依赖
  显式化，缺配在保存/执行两端都有明确报错；
- **服务宏 Key 归一**：`macro_values` 的键兼容两种存法——裸名（`ORACLE_SID`）与
  模板渲染形式（`${ORACLE_SID}`），`macrosFromRaw` 读取时统一剥掉 `${}` 包裹；
- **服务宏值来源（2026-09-17 修复）**：目标 `Macros` = 部署模板 `macro_definitions` 的
  `value`（默认值）+ 服务 `macro_values`（覆盖同名项），与前端服务弹窗展示、日志采集
  渲染统一。此前只读 `macro_values`，导致模板里配了默认值、弹窗看着有值，执行时却
  报宏缺失；`macrosWithTemplateDefaults` 负责合并；
- **可空 JSON 列纪律**：手写 SQL 凡涉及 `expected_value`/`actual_value` 等可空
  JSON 列，必须 `COALESCE(列,'null')`（jsontext.Value 不接受 driver NULL，
  漏写会导致详情接口 500，回归测试
  `TestListExecutionResultsSQLCoalescesNullableJSON` 钉住）。

## 组挂载点模型（最终逻辑）

> 迁移 `000003`（挂载点列）、`000004`（service_id）、`000005`（**删除 scope 与
> 静态范围**）：inspection_task_group 有 `mount_type`/`project_id`/`environment_id`/
> `business_system_id`/`instance_mode`/`service_id`。

### 单路径目标解析（000005 起，scope/静态范围已删除）

`inspection_group.scope`、`inspection_task.logical_service_id`/`selected_host_ids`
与 legacy_static 绑定已整体删除（开发阶段决策，不做兼容）。目标只有一条解析路径：
**挂载点在每次执行时动态解析**（`mounts.go` 的 `resolveMounts`）。任务保存必填的 `project_id` 和
`environment_id` 作为执行边界，绑定保存具体挂载范围，不保存解析后的目标。
绑定必须显式提供 `mount_type`，且不能超出任务边界；
巡检模块不构建独立的主机组选择树，也不从旧 `scope` 值推导目标类型。

**可选挂载点和解析粒度由任务边界及组类型共同决定**：

| 挂载点 | 通用组解析为 | 应用组解析为 |
|---|---|---|
| `environment` | 任务项目×环境的实例**主机**（去重） | — |
| `business`（必填环境）+ instance_mode | 该业务在任务环境的实例**主机**（去重） | 该业务在任务环境中与组的适用应用匹配的**部署实例** |
| `service` + instance_mode | 该逻辑服务的实例**主机**（去重） | 与组的适用应用匹配的该逻辑服务的**部署实例** |

- 通用组主机级上下文（禁用应用变量，保存时校验）；应用组每实例展开 `${APP_HOME}` 等；
- `instance_mode`（all/once）仅对应用组有意义，通用组忽略；

- **按绑定去重**：通用组按主机去重，应用组按 `(逻辑服务, 部署实例)` 去重。共享同一
  部署的不同逻辑服务仍分别展开宏；同一组被多条绑定使用时，彼此也不合并。
- **执行目标 = 各挂载点主机并集**；每台主机收到一个由各绑定分片组成的检查计划。
  每个分片使用自己的实参和实例上下文；缺少引用值时记录该分片的配置错误，其他分片照常编译。
- **once（任选一个实例）模式**：先筛选适用应用，再优先取 Agent 在线的实例；
  没有在线实例时保留排序首项，由下发流程标记是否离线。按 service/deployment 稳定排序，
  不代表选中 VIP 或 HA 主节点。选中的实例记录在
  `service_snapshot.mounts[].selected_instance` 与目标快照 `services[]` 中。
- 挂载点解析为空：该绑定跳过（group_snapshot 的 `mount.skipped` 记录原因），不阻断
  其他绑定；全部为空时执行被拒绝（"巡检挂载点没有解析到任何目标"）。
- 任务表单只显示边界内的巡检对象，不改变资产服务树。同一任务可覆盖边界内不同业务；
  修改范围时清除不匹配的对象，保留巡检组和参数。只读详情从 `groups[].target_name` 展示已保存的目标路径，无需资产查询权限。
- 整个环境挂载只允许通用组；应用组挂业务/服务必须指定实例模式，精确挂载的
  逻辑服务必须与组的适用应用匹配。

### 快照

- `group_snapshot` 数组元素带 `mount`：`{mount_type, project/environment/business,
  instance_mode, selected_instance, targets, skipped}`；
- `service_snapshot.mounts` = 每条绑定的解析摘要，含 `binding_id`、`group_name`、`target_name`
  和 `skipped`（如有）。全部绑定没有目标时不建立执行；多绑定部分跳过、其他目标成功时，
  轮次标记失败，摘要分别统计跳过的主机与绑定；全部目标离线仍标记为跳过。
- `target_snapshot[].binding_ids` 和 `target_snapshot[].services[]` 记录主机覆盖的绑定及逻辑服务实例；
- `target_snapshot[].business` / `service_snapshot.project/business_system/environment`
  业务链路冗余对所有路径生效（含挂载点任务，按主机的部署归属解析）。

### 任务导航树（前端展示语义）

巡检任务操作列的纯图标编辑按钮在点击波纹出现时仍保持图标无右边距，避免按钮变宽挤动同行操作。

巡检任务页左侧导航为「全部任务 → 项目 → 环境」，默认展开到环境，手动收起状态在当前页面会话中保留。环境候选来自项目下逻辑服务所在环境与已有任务范围；环境本身是全局词表，不另建项目与环境的关联表。业务和逻辑服务只在配置绑定对象时出现。

右侧列表按任务自身的项目与环境先过滤再分页，切换节点回到第一页。新建任务从选中节点预填项目和环境，不预选绑定对象。任务、定时计划和执行记录的任务筛选共享任务集合。

列表和详情返回任务级 `project_id`、`environment_id`、`project_name`、`environment_name`，表格展示任务自身的项目名与环境名，不从 `groups[]` 聚合；`groups[]` 仍保留绑定级名称。读取这些名称沿用巡检查看权限，不需要额外请求资产接口。

## 巡检组分类与多组组合（最终逻辑）

> 迁移 `db/migrations/000002_inspection_multigroup`（需执行 `autoadmin migrate`）：
> inspection_group 加 `category`/`application_id`，新增 `inspection_task_group` 关联表
> （存量任务的 group_id 已迁入），inspection_result 加 `group_id`/`group_name`。

### 巡检组分类

- `category`: `general`（通用基线）/ `application`（应用类型）。应用类型组必须选择
  适用应用（`application_id` → `assets_application`），未指定应用的组不派发检查。
- 巡检组定义**怎么查**，不绑定业务或环境，可跨业务复用；业务范围、服务和实参属于任务绑定。

### 任务绑定与执行归属

- 任务配置页的绑定列表在本地按巡检组名称或巡检对象路径模糊筛选，查看和编辑均可使用。筛选不改动草稿、绑定次序或保存范围；新增绑定或保存校验定位到隐藏绑定时清除筛选并显示该绑定。

- 一项任务包含一条或多条 `bindings`。允许同组绑定不同范围或不同参数，禁止组、范围、
  实例模式和参数均相同的重复绑定。一次手动或定时触发只创建一轮执行，共用任务的调度、
  并发和单主机超时。
- 按提交顺序保存绑定。名称在**首条绑定的巡检组**内唯一；现有任务顶层 `group` /
  `group_name` 仍表示首组，列表搜索覆盖所有绑定的组。`groups[]` 按保存顺序返回；同序以绑定 ID 排列。
  每条绑定的 `params` 为 JSON 数组，`param_values` 为 JSON 对象；读取时解析数据库聚合
  中的 JSON 字符串，格式无效则返回错误，不以空参数打开可保存的表单。
- 提交 `bindings` 时任务配置与所有绑定同一事务校验并提交；修改项目或环境必须同时提交全部绑定。不修改范围且不提交绑定的编辑（如定时计划）不重建绑定。
  仍被任一任务引用的组（含非首组）不能删除。
- 检查项逐项独立执行，结果随组信息及 `binding_id` 写入；历史结果没有 `binding_id`，
  仍按组读取。执行快照保留当时的绑定及目标，不依赖之后修改的任务绑定。
- MySQL 和 PostgreSQL 的 `000090` 迁移保留现有任务与结果，移除同任务同组唯一索引并
  增加可空结果绑定 ID。降回旧版本前需先处理多绑定任务；若同任务重复使用同组，降级脚本
  会拒绝恢复唯一约束，不会自动删除配置。降级会移除结果的绑定归属列。
- MySQL 和 PostgreSQL 的 `000091` 只在任务所有绑定都能解析到同一个具体项目和环境时回填范围。无绑定、仅挂项目、业务未指定环境、归属引用失效或跨项目/环境的任务会阻止迁移，不自动缩小目标，也不改写历史执行。上线前在备份或隔离库演练；按报错中的任务 ID 在旧版本明确调整绑定或拆分任务，再重试。MySQL 每次报首个不合格 ID；若迁移被标记为 dirty，先核对迁移记录及实际表结构，确认 `000091` 未写入永久结构后才按迁移恢复流程定位回 `000090`，不要直接强制标记为已应用。

### 业务链路快照（汇总报表地基）

`createExecution` 时把项目/业务系统/环境链路冗余进快照（查询失败不阻断执行）：

- 逻辑服务任务：`service_snapshot` 增 `project`/`business_system`/`environment`
  （service → business_system → project，environment 取自 service），每个
  target_snapshot 同样带 `business` 字段；
- 主机组任务：按目标主机经 deployment → service 链路解析每台主机的业务归属，
  写入对应 target_snapshot 的 `business`（一台主机多服务时取任一）；该查询按主机
  **集合**一次取回（可变长 `IN (sqlc.slice(host_ids))`，PG 侧派生为 `= ANY($1::bigint[])`）。
  这条查询曾有一个只在 PostgreSQL 上暴露的缺陷：`sqlc.slice` 的 PG 产物占位符个数与
  参数不符、调用点又忽略了错误，表现为"快照里的业务链路静默为空"——2026-09-16 已修，并在
  真库冒烟里用多个（含不存在的）host_id 覆盖（见 SQL_DESIGN §4.2 与计划 P4-7）；
- 各层级 ID 为空时该层级省略，owner 字段一并冗余（`project.owner`/`business_system.owner`）。

## 执行流程（最终逻辑）

### 检查项环境变量与应用密码授权

任一绑定组声明 `credential: true` 即视为用密任务，即使当前没有启用的检查项引用该变量。任务列表和详情以 `requires_credential_permission` 标识，不返回变量值。创建、修改用密任务（包括移除用密绑定、启停及调整定时计划）以及手动运行，均在原动作权限之外要求 `inspection:credentials:authorize`。手动批量运行逐任务鉴权；定时触发沿用已保存计划，不需要在线用户，仍执行下发校验。

巡检组的 `shared_env` 是共享变量声明数组，每项填写 `name` 和 `value`，或填写 `name` 与 `credential: true`。检查项 `config.environment` 只填写 `name` 与 `value`，或填写 `name` 与 `shared: true` 引用组内同名变量。两级名称均不可重复，引用必须存在，空字符串是有效的字面量。组内变量不自动继承；每项配置仅应用到其所有采集命令，不传给采集文件、其他检查项或 Agent 全局环境。组配置不保存凭据 ID 或明文，凭据引用仅在任务绑定选择并授权。

- `GET /sys/inspection/tasks/{id}/bindings/{bindingId}/credentials/` 读取已保存的挂载范围、启用且引用凭据的检查项、命令版本、授权状态及可选应用密码的 ID/名称。
- `POST` 同一地址提交 `{"version":"…","references":{"变量名":123}}` 授权，`references` 为空对象时撤销。两个入口均要求 `inspection:view`、`inspection:tasks:update` 和 `inspection:credentials:authorize`，不自动授予现有角色。POST 不提供查询能力。
- 授权按任务绑定保存，不存密码明文。逻辑服务绑定新授权记录服务 ID，以及实际参与命令、文件路径和运行用户展开的外部输入摘要。执行时按当前服务成员与当前检查配置匹配计划，不比较整份配置版本。仅新增主机、切换在线实例或由具备凭据权限的维护者修改命令，不会撤销授权。若某项使用了未批准的外部输入组合，只有该项被拒，审阅该绑定可更新范围。新增凭据变量仍须明确选取凭据。
- 非逻辑服务绑定和未明确转换的历史授权仍按版本校验，避免升级时自动扩大原授权。对逻辑服务点击「授权此服务绑定」即可转换。任务表单提交现有行的 `binding_id`；在原任务项目、环境、巡检组和挂载对象内修改参数、实例模式或调整行顺序，保留绑定 ID 及凭据引用。其他行增删互不影响。更换组或对象、跨任务范围会创建新绑定，不复制旧授权。提交重复或不属于该任务的 ID 会拒绝整次保存。迁移 `000094` 增加 `binding_order`，历史行默认同序，保留原 ID 顺序；回滚后恢复按 ID 排列。
- 不需要额外环境开关。API 在下发前按同一数据库快照重核授权、目标和展开配置，再解密应用密码；按目标实例名选取当前就绪的 Agent 会话并固定会话代号，不向替换会话重试。来源 IP 不参与路由，NAT 不影响下发。Agent 网关沿用现有接入模式，明文通道仅适用于可信网络。
- 下发范围不匹配时，检查结果展示绑定 ID 和具体原因。旧版本授权提示相应的授权入口；服务不符提示核对巡检对象；执行快照与当前计划不符时提示重新运行，而不是要求重新授权；未确认的外部输入提示审阅对应绑定，不展示变量值。
- 具备巡检查看、任务编辑和应用密码授权权限的维护者在原逻辑服务绑定上修改已有固定参数时，保存事务同时批准对应的新值，例如 Redis 端口从 `7001` 改为 `7002`，无需再点授权。只从已批准的输入组合继承，未批准的宏值或运行用户变化不随同放行，已撤销的授权不会重建。
- 密码只写入临时请求中对应命令的 `env`，沿用 Agent 的逐命令注入；不写回检查配置、执行快照或普通参数。落库前替换 Agent 结果中出现的密码原文；授权者仍须审阅命令本身，不得让命令以变形或编码等方式输出密码。授权失效或没有可用会话时，只将凭据检查标为 `error`，其他检查继续执行。
- 两库 `000093` 将旧命令变量迁为检查项级；旧凭据变量名变为共享声明并由原检查项引用。若同一旧检查项的命令环境不一致则迁移拒绝继续，需先拆分检查项，不自动扩大注入范围。升级前备份并停止旧版本写入；升级后旧授权须重新审阅一次。已有新环境配置时降级脚本拒绝删列，应按备份恢复方案处理，不强制降级。

### API 调用链（手动触发）

```
POST /sys/inspection/tasks/{id}/run/          （inspection:tasks:run 权限）
  → router.go: inspectionHandler.RunTask
    → startRun(ctx, taskID, "manual", userID, username)   [runtime.go]
      1. prepareRunTask   在同一个可重复读快照中校验全部绑定仍在任务边界内，
                          装载启用检查项并动态解析目标；越界则整轮拒绝，不下发
      2. createExecution  事务写执行记录 + 快照（含任务范围）+ 逐目标 pending 行，刷新 last_run_time
      3. enqueueExecution 异步执行，接口立即返回 {execution_id, status:"pending"}
```

查询链：

```
GET  /sys/inspection/executions/               分页列表（status/trigger_type/时间过滤）
GET  /sys/inspection/executions/{id}/          详情：单查询取全部 targets，一次 JOIN 查询
                                               取回该 execution 全部结果按 target 分组
                                               （listExecutionResults，无 N+1）
POST /sys/inspection/executions/{id}/cancel/   事务置 canceled 并 markCanceled(id) 写入
                                               内存取消标记，Agent 迟到响应直接丢弃
```

### 定时调度（最终逻辑）

- API 角色启动时先对账未完成的执行，再留出 30 秒供 Agent 重连并恢复执行，
  然后启动定时巡检循环。当前部署仅支持一个托管 Agent 会话的 API 实例，发布不能重叠运行。
- 每 30s 扫描一次：`SELECT ... FROM inspection_task WHERE enabled=TRUE AND
  cron_expression<>'' AND next_run_time<=UTC_TIMESTAMP(6)`。
- **原子触发**：仅当任务仍启用且 `next_run_time` 等于读到的触发时刻时推进计划；
  计划推进、执行记录、目标和下发快照在同一事务提交。并发或重复领取同一时刻只允许一次；
  创建失败时回滚，下一轮检查仍可处理该时刻。cron 计算使用 UTC。
- 手动与定时共用相同的执行链。调度被业务拒绝（例如没有目标）时记录原因，计划不会被静默推进。
- **重启恢复**：按提交时保存的快照只继续 `pending` 目标，已完成结果保留；
  `running` 目标可能已收到请求，标记失败并说明「结果未确认」，不自动重发。没有下发快照的
  旧未完成执行不能恢复，未完成目标同样标记失败。不将执行中断当成检查不符合。
- **停机行为**：定时触发和保留期清理随 API 生命周期停止，不再领取新的作业或目标；
  在途目标可在 `SHUTDOWN_TIMEOUT` 内回报。未领取目标维持 `pending`，由下一实例恢复，
  不因停机提前计作失败。

### 并发与取消（最终逻辑）

- 任务级并发：`execute` 按 `concurrency`（1~100）信号量并发执行目标（`runtime.go`）。
- **全局并发**：所有 execution 共享一个 200 槽信号量（`maxGlobalConcurrentTargets`），
  多个大任务同时运行时总扇出被钳制，不再放大 DB/gRPC 压力。
- **取消**：`CancelExecution` 事务落库 canceled 后调用 `markCanceled(id)` 写入内存
  `sync.Map`；`executeTarget` 各阶段只查内存标记（原每目标两次 `SELECT status` 热点行
  查询已删除），迟到响应被丢弃。

### 单目标执行（最终逻辑）

1. `executeTarget` 先查内存取消标记，置目标 `running`；
2. 全部检查项编译为 Agent 检查计划（`check_plan`），通过 gRPC
   `check_application_baseline` 下发，超时 = 任务超时 + 45s；
3. **Agent 离线/未注册 → 目标置 `skipped`（"未执行"而非"检查失败"）**，不产生检查结果，
   error_message 记 "Agent 离线，未执行巡检"；下发瞬间会话断开的竞态（`gateway.Execute`
   返回 `ErrAgentOffline`）同样按 skipped 处理，不误报为检查失败；全部目标 skipped 时
   execution 状态为 `skipped`（不算失败），summary 单独计 `skipped` 数；
4. 结果按 `inspection:{execution}:{index}` 关联回快照中的检查项取得 severity；
5. **结果批量落库**：`insertResults` 以 100 行/批 multi-value INSERT 写
   `inspection_result`（原逐行 INSERT 是大规模执行的尾延迟瓶颈）；批量写入失败时目标
   置 failed，error_message 追加写入失败原因；
6. 判定：仅当检查结果非空且全部为 `pass` 或 `skipped` 时目标才成功，不按严重级别豁免。
   警告级 `fail` 仍计入警告汇总，同时使目标失败。已保存的历史状态不重算。全部目标
   完成后聚合 execution 状态：failed>0 → failed；success=0 且有 canceled → canceled；
   success=0 且有 skipped → skipped；success=0 → failed。

### 历史数据保留（最终逻辑）

- 调度器循环内每 24h 执行一次保留期清理：删除 `end_time` 早于保留期且状态非
  pending/running 的 execution 及其 target_execution、inspection_result（先删子表，
  仅 `inspection_result` 有物理外键）。语句形状是 `DELETE … WHERE … IN (子查询)`
  （迁移前是 MySQL 的多表 `DELETE r FROM … JOIN …`，PG 不认）。
- 保留天数读 `sys_config` 的 `inspection.results.retention_days`，缺省 180 天；配置
  缺失或非法时用缺省值，不会中断清理。

> **设计决策：巡检不做告警联动。** 巡检是低频核对（内容基本不变，偶尔跑一次确认），
> 持续性异常发现是监控告警（monitor，Prometheus → alertmanager webhook）的职责，
> 两者不混用。巡检结果只在执行记录页查看，失败不外发通知。

### 失败语义

- Agent 返回计划级 error（版本不支持 / 能力不支持 / 结果格式无效）会让该目标失败；
  同语义；结果批量落库失败同样置目标 failed（error_message 带原因）。

## 与 Django 双实现的差异（重要）

Django 后端（历史实现，源码已移出版本库）仍保留 `shell` / `http` /
`tcp` 执行器与 `controller` 执行位置，**两者语义不再对齐**：

- Go 后端：`opa`，仅 Agent 执行；Agent 端能力 `opa:v1`；`executor` /
  `execution_location` 列已物理删除（迁移 000009）。
- Django 后端：四种旧执行器 + 双执行位置，表结构仍保留历史列（恒写默认值）；其下发的
  `shell` / `http` / `tcp` 检查计划会被新版 dj-agent 以"不支持的能力/执行器"拒绝。
- 历史脏数据（旧执行器）在 Go 侧保存时被校验拒绝，执行时表现为计划级 error。

## 数据访问层（sqlc，2026-09-16）

巡检域的**内联 SQL 已清零**：全部语句定义在 `autoadmin/db/queries/mysql/inspection.sql`
（调度与保留期清理、组与检查项、任务与绑定、执行与目标、检查结果、挂载点解析与命名查询），
Go 侧只调 `internal/platform/database/generated`（方言门面，默认 MySQL、`-tags postgres` 走 PG）。
选 sqlc 还是内联、方言可移植规则见 [SQL_DESIGN.md](SQL_DESIGN.md)，这里只记本域的最终逻辑与取舍：

- **时间由应用层传入**：调度判定（`next_run_time <= ?`）、各表的 `create_time`/`update_time`、
  目标与执行的 start/end_time 都是参数。`NOW()`/`UTC_TIMESTAMP(6)` 已全部去掉（方言函数，
  且 PG 的 `now()` 返回 timestamptz，落到 timestamp 列会按会话时区换算）。
- **组的部分更新在应用层合并**：`GetInspectionGroupForUpdate` 先 `FOR UPDATE` 读回
  name/description/enabled/category/application_id/params，合并后再整行写（`UpdateInspectionGroup`）。
  不用 `COALESCE(?, col)`：可空布尔与 JSON 参数在两方言的推导不同，会把签名分歧带进门面。
- **取消执行**：`FOR UPDATE` 读回 `summary` 后由应用层合并 `canceled=true` 再写回
  （迁移前是 MySQL 的 `JSON_SET(COALESCE(summary,JSON_OBJECT()),'$.canceled',TRUE)`）。
- **结果落库逐条写**：检查结果从"100 行/批的多行 INSERT"改为逐条 sqlc INSERT。
  原因同 baseline 的 `flushResults`：占位符个数随入参变化、且用 `?` 占位符，PG 变体跑不通。
  结果条数由检查项数量决定，摊在"每主机一次远端检查"的耗时里可以忽略。
- **执行统计**：目标结果用 `COUNT(CASE WHEN status='…' THEN 1 END)`（迁移前是 `SUM(status='…')`，
  MySQL 把布尔当 0/1、PG 不接受；且零行时 `SUM` 返回 NULL 会让 Scan 报错，现在稳定为 0）。
- **`requested_user_id`**：定时/匿名触发仍写 0（列可空，但保持迁移前的值语义）。
- **验证**：`internal/inspection/smoke_test.go`（`INSPECTION_SMOKE_DSN`）在真 MySQL 与真 PG 上
  跑一遍建组→建任务→建执行→目标状态流转→结果落库→取消→保留期清理→级联删除的写路径，
  并覆盖多值 IN、零行聚合、可空 json 列等只有真库能验的东西。保留期清理这类全局语句
  只在回滚事务里验证（避免误删共享库上他人的历史记录）。
