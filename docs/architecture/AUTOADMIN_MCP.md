# autoadmin MCP 只读适配服务

[`autoadmin-mcp`](../../autoadmin-mcp/) 是独立的 Go 进程。它不使用数据库、`dj_agent` 或知识库。

目录按职责分为 `cmd/autoadmin-mcp/`（进程入口）、`internal/app/`（配置校验与 HTTP 服务启动）和 `internal/mcpserver/`（MCP 鉴权、工具注册及 djadmin API 适配）；对应测试与实现放在同一内部包中。

```mermaid
flowchart LR
    A["本机 MCP 客户端"] --> B["Streamable HTTP /mcp：校验 Bearer 令牌"]
    B --> C["djadmin 登录后查询资产、巡检、日志、指标或告警"]
    C --> D["只返回工具所需字段"]
```

`autoadmin_service_count` 无需参数。它使用专用非管理员账号调用 `POST /sys/login`，再以原始 JWT 调用 `GET /assets/application-services/?page=1&page_size=1`。调用需要 `assets:applications:view`。工具返回 `{"count": ...}`，包含停用的逻辑服务记录，不代表运行中或健康的服务数。不返回列表行，也不将接口错误、无效计数或缺失计数解释为零。

| 工具                                      | 参数与结果                                                                                                                                                                                                                                                                                           | djadmin 权限                                                                                  |
| ----------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| `autoadmin_service_status`              | 无参数。优先用于“哪些服务异常、停止或正在运行”等问题；读取全部项目的部署实例状态快照、项目/业务系统/环境/服务关联及脱敏诊断摘要，返回按实例去重的计数、无实例服务和未关联部署数。                                                                                                                  | `assets:applications:view`、`assets:service-tree:view`                                    |
| `autoadmin_service_topology`            | `project` 和 `environment` 必填（名称或编码）。通过 `GET /assets/service-dependencies/topology/` 返回服务节点及依赖边，保留孤立节点。边的方向为 `source_service_id → target_service_id`（源服务依赖目标服务），可用于绘制 Mermaid 图。不返回实例诊断或发起探测。                            | `assets:applications:view`                                                                  |
| `autoadmin_host_search`                 | `search` 可选（主机名或 IP，复用主机列表搜索）；省略或空白时列出全部主机。`page` 默认 1，每页最多 25 台，通过 `has_more` 分页获取后续结果；返回总数及主机 ID、名称、IP、环境，不返回登录信息。                                                                                                  | `assets:hosts:view`                                                                         |
| `autoadmin_host_snapshot`               | `host_id` 必填。读取主机信息标签的系统、硬件、CPU/内存运行快照、磁盘分区及监控配置；保留采集时间和采样窗口，不触发采集，也不返回登录信息。                                                                                                                                                         | `assets:hosts:view`                                                                         |
| `autoadmin_host_performance`            | `host_id`、`metric`、`start`、`end` 和 `step_seconds` 必填。按主机启用的 node_exporter 端口查询性能监控标签中的单项时序。                                                                                                                                                                  | `assets:hosts:view` **及** `monitor:view`                                           |
| `autoadmin_host_service_tree`           | `host_id` 必填。读取服务树归属标签中项目、业务系统、环境、服务和部署关联，并单独返回未关联服务的部署及关联异常。                                                                                                                                                                                   | `assets:hosts:view`、`assets:applications:view` **及** `assets:service-tree:view` |
| `autoadmin_deployment_hosts`            | `project`、`business_system` 必填（名称或编码），`environment` 可选（逻辑服务环境名称）。返回去重后的主机 ID、IP、关联逻辑服务名；不探测在线状态。                                                                                                                                             | `assets:service-tree:view` **及** `assets:applications:view`                        |
| `autoadmin_host_service_impact`         | 必填 `ip`、`project`、`environment`（项目和环境名称或编码）。读同一拓扑快照，返回该 IP 的部署服务、同服务的其他实例、直接依赖这些服务的上游服务及边。                                                                                                                                          | `assets:applications:view`                                                                  |
| `autoadmin_inspection_tasks`            | `search` 可选（任务名或巡检组名），`page` 默认 1。经 `GET /sys/inspection/tasks/` 分页返回总数、是否有下一页及任务 ID、名称、项目、环境、启用状态、上次和下次运行时间。不会返回巡检配置或触发任务。                                                                                            | `inspection:view`                                                                           |
| `autoadmin_inspection_executions`       | `task_id` 可选，提供时须为正整数（可先查任务列表）；省略时查询全部执行记录。`page` 默认 1，每页最多 25 条，按执行 ID 倒序返回，包含执行 ID、任务、状态、触发方式及起止时间；已删除任务的记录 `task` 为 `null`。检查项用执行详情工具查询。                                               | `inspection:view`                                                                           |
| `autoadmin_inspection_execution_detail` | `execution_id` 必填（正整数，从执行历史取 `id`，不是任务 ID）。经 `GET /sys/inspection/executions/<ID>/` 返回单次执行、目标主机快照、目标错误与逐项检查的状态、严重级别和结果说明。汇总分别统计目标总数、成功/失败目标数和失败检查项数。                                                       | `inspection:view`                                                                           |
| `autoadmin_log_search`                  | 必填 `cluster_id`、`service_id`、`log_name`、`start` 和 `end`。日期须含时区（RFC3339），查询跨度最多 30 天，与 djadmin 接口一致。按上游分页读取，返回上游报告的命中数（可能受上游统计上限影响）和最新最多 500 条的脱敏预览；分页失败不返回部分结果。                                       | `monitor:view`，另可配置日志源限制                                                          |
| `autoadmin_prometheus_query`            | 即时 PromQL 查询。`query` 必填，`time` 可选（RFC3339，缺省为当前时刻）。                                                                                                                                                                                                                         | `monitor:view`                                                                              |
| `autoadmin_prometheus_query_range`      | 范围 PromQL 查询。必填 `query`、`start`、`end`（RFC3339）和正整数 `step_seconds`；包含起点在内，不超过 1000 个评估时刻。                                                                                                                                                                     | `monitor:view`                                                                              |
| `autoadmin_host_scrape_status`          | 必填 `ip`。读取 djadmin Exporter 纳管记录与 Prometheus 活跃目标，分别返回登记/安装状态、采集健康、最近抓取时间和固定错误分类。                                                                                                                                                                     | `monitor:view`                                                                              |
| `autoadmin_current_alerts`              | 无参数。通过 `GET /monitor/current-alerts/` 读取 vmalert 实时快照，返回告警状态、实例、级别、摘要、活跃时间和当前值，以及总数、firing 数、resolved 数及上游警告。`history_id` 仅在上游关联到历史记录时有值。                                                                                     | `monitor:view`                                                                              |
| `autoadmin_alert_history`               | 通过 `GET /monitor/alert-histories/` 按告警开始时间倒序查询落库记录。可按 `state`、`severity`、`keyword`（名称或实例）、`start_time`、`end_time`（按开始时间，RFC3339）筛选；`page` 默认 1，每页最多 25 条，返回总数、是否有下一页及告警摘要、实例、级别、状态、来源、开始和恢复信息。 | `monitor:view`                                                                              |
| `autoadmin_alert_notification_chain`    | 必填 `history_id`。读取历史告警的通知链路，返回最终策略判断、出口数、最新事件状态（未生成时为 `null`）、关联维护窗口数量以及当前出口下可见的投递状态计数。                                                                                                                                       | `monitor:view`                                                                              |
| `autoadmin_automation_jobs`             | 作业历史，每页 25 条。可按 `status`、`created_after`、`created_before` 筛选；时间为 RFC3339、按创建时间闭区间统计。返回任务和作业标识、状态及起止时间。                                                                                                                                        | `automation:jobs:view`                                                                      |
| `autoadmin_automation_job_detail`       | 必填 `job_id`。返回作业状态、历史目标主机快照，以及执行器有记录时的失败数和退出码。目标主机表示计划执行的范围，不代表每台都已执行或失败。                                                                                                                                                          | `automation:jobs:view`                                                                      |

服务状态工具不发起检查，只读取 API 定时保存的快照；`running` 不证明业务健康，`error` 表示检查失败，不等于已停止。启用实例的检查超过三分钟标记 `stale`；过期或已停用的 `running` 不计为确认运行。缺检查时间计入 `unknown`，原始状态仍保留。`service_tree_abnormal` 与页面一致，按保存状态统计 `stopped` 和 `error`，包括过期或无时间快照；`stale` 与其他计数重叠。无关联的部署不计入页面实例总数，单独返回数量；同一实例的多个服务关联完整返回且只计一次。诊断只返回固定词汇的脱敏摘要，完整输出仍在服务树查看。每类清单超过 250 条、分页不一致或快照不完整时返回错误，不把部分结果当成全量。该工具描述包含典型自然语言问题，便于 MCP 客户端选择；实际工具选择仍由客户端和模型决定。

告警工具不返回原始标签、注解、规则快照或通知投递明细，不提供确认、静默或修改操作。上游调用失败时返回工具错误，不解释成无告警。

通知链路只暴露汇总，不返回接收人、联系方式或 Webhook。投递统计仅覆盖当前出口下可见的记录，不代表全部历史投递；最新事件独立于当前出口。自动化工具只读 `GET /sys/automation/jobs/` 和作业详情；现有 API 不支持创建时间筛选，适配层仅在候选集不超过 250 条时完整筛选并分页，超限报错而非截断。作业工具不返回配置或日志，也不能执行或取消作业。

巡检详情的目标数按执行目标记录计，不按 IP 去重。`failed_target_count` 只计状态为 `failed` 的目标；`failed_check_count` 计所有 `fail` 或 `error` 检查项，不计跳过项。目标可能因派发失败而没有检查项；取消、等待或运行中的目标不计失败。不返回原始输出、预期/实际值载荷或任务配置快照，也不触发巡检。详情不存在、返回结构无效或上游响应过大时会报错，不返回部分明细。

Prometheus 工具仅调用 [Explore 的查询接口](MONITOR_PROMETHEUS_PROXY.md#入口)，不开放原生代理或指标发现。返回结果类型、样本及指标标签，有上游警告时一并返回。查询向上游指定 4 秒超时；单次结果数组超过 128 KiB 时明确拒绝，不截断。共享 MCP 令牌的调用者使用同一 djadmin 账号权限，不提供逐用户或逐指标隔离。

主机快照保留原始采集时间，并非实时探测；CPU、内存和磁盘为整机数据，不表示某项业务独占量。磁盘速率 `disk_io` 按设备返回数组，设备映射与上游数据一致。性能工具每次只查一项，指标口径与主机详情性能图表一致：`cpu`、`memory`、`load`、`swap`、`disk`、`inode`、`disk_throughput`、`disk_iops`、`disk_latency`、`network_throughput`、`network_errors`、`tcp_connections`、`file_descriptor`、`processes`、`context_switches`、`interrupts`、`time_offset`。时间使用 RFC3339，采样点上限为 1000，缺少指标返回空序列而非零；查询错误及上游告警不隐藏。主机未启用 node_exporter 时显式报错。

服务树归属按主机 ID 匹配部署，再按服务和业务系统还原层级；主机与服务环境不一致、关联服务或业务系统不存在时返回异常，不伪造归属。它与页面一样读取全量部署、服务和业务系统列表，任一列表超过 250 项或分页不一致时显式报错，不返回不完整结果。

例如，即时工具可传 `{"query":"count(up == 1)"}`；范围工具可传 `{"query":"count(up == 1)","start":"2026-12-10T06:00:00Z","end":"2026-12-10T06:30:00Z","step_seconds":30}`。Prometheus 样本值保留字符串表示（包括 `"NaN"` 等特殊值）。

部署工具先唯一定位项目内的业务系统，再查逻辑服务与部署实例。业务系统和环境必须同时匹配同一条关联服务；部署接口的环境预筛选不能代替这项检查。分组按主机 ID 去重，不会因一台服务器承载多个实例而重复返回。上游分页不一致、单类扫描超出 250 行，或缺少权限时明确报错，不返回部分清单。

拓扑查询以项目和环境名称或编码各唯一匹配一条记录；模糊搜索只用于缩小候选，不会自动选中同名或近似名称。无依赖时仍返回范围内的服务节点，不能把服务归属关系当成依赖边。

主机影响面只覆盖指定项目和环境；不探测服务状态，不推断根因、跨范围影响或可用副本。`source_service_id → target_service_id` 表示源依赖目标，只有边的目标在所查主机上时才计入直接依赖方。监控采集状态将纳管记录与活跃抓取分开；若未匹配到活跃目标，不代表采集值为零，也不排除未以 IP 标识的目标。活跃目标按实例地址或抓取 URL 主机部分匹配，不返回抓取 URL 或原始错误。任一上游失败时返回工具错误。

默认启用日志查询：未设置 `log_sources`（或设为 `null`）时，不额外限制 djadmin 账号可查询的日志源。需要收窄时，在私有配置的 `log_sources` 数组中加入精确的 `{ "cluster_id": 3, "service_id": 8, "log_name": "tomcat" }` 形式条目；设为 `[]` 则禁用所有来源。修改后需重启，未匹配允许项不会发起查询。查询范围包含 djadmin 为该服务纳入检索的同名共享日志源。预览仅保留固定的英文诊断词，其余词遮盖；仅返回时间、级别和预览，不返回任意字段、原文、路径或账号信息。不提供 Lucene、任意 ES 查询或实时跟踪。完整日志请在 djadmin 按原权限查看。

## 本机验证

```bash
cd autoadmin-mcp
make             # 依次运行 vet、test 和 build
make run         # 前台启动，默认监听 127.0.0.1:19100
```

`make build` 将二进制写入 `bin/autoadmin-mcp`；可用 `GOOS`、`GOARCH` 和 `BIN` 覆盖构建目标。`make vet` 和 `make test` 可单独执行。`make run ARGS="-host 0.0.0.0"` 将参数传给服务；也可直接运行构建后的二进制，或从模块目录使用 `go run ./cmd/autoadmin-mcp`。所有 Makefile 目标禁用 CGO。

服务默认读取用户配置目录中的 `autoadmin-mcp/config.json`（Linux 通常为 `~/.config/autoadmin-mcp/config.json`）；也可通过 `-config /path/to/config.json` 指定。配置文件不应放在仓库内，并且不得允许组或其他用户访问（`chmod 600`）。格式如下：

```json
{
  "api_url": "http://127.0.0.1:9000",
  "username": "dedicated-reader",
  "password": "<本机填写>",
  "mcp_token": "<用 openssl rand -hex 32 生成>"
}
```

API 地址使用 HTTPS；只有回环地址允许 HTTP。`mcp_token` 是独立的 MCP 访问凭证，不是 djadmin 密码或 JWT。MCP 端缺少令牌或令牌不匹配时返回 HTTP 401，不调用 djadmin。Copilot 会话使用 [Copilot 原生 MCP 配置](https://code.visualstudio.com/docs/agents/reference/mcp-configuration)，不支持转发 VS Code 的密码输入提示。以下示例使用运行 Copilot 的环境中提供的 `AUTOADMIN_MCP_TOKEN`：

```json
{
  "mcpServers": {
    "autoadmin-mcp": {
      "type": "http",
      "url": "http://127.0.0.1:19100/mcp",
      "headers": {
        "Authorization": "Bearer ${AUTOADMIN_MCP_TOKEN}"
      },
      "tools": ["*"]
    }
  }
}
```

调用后应得到与 djadmin 逻辑服务列表一致的总数。默认监听 `127.0.0.1:19100`；可用 `-port` 指定其他端口，或用 `-host 0.0.0.0` 显式监听所有 IPv4 网卡。监听非回环地址时会记录警告：HTTP 会在网络中明文传输 MCP 令牌，令牌持有者可使用该 djadmin 账号的权限。只有能接受此风险的网络环境才应直接开放 HTTP；团队接入应使用 HTTPS 和有调用者鉴权、授权的入口。不要把真实令牌写入共享配置或聊天。
