# djadmin + vmalert 告警规则管理方案

> 状态：最小实现已进入开发验证。当前操作以 [监控告警手册](../architecture/modules/MONITORING.md#rules) 与 [运行说明](../../autoadmin/README.md#vmalert) 为准；本文同时包含后续设计（试算、规则快照回滚和更完整的运维验收）。

## 目标与边界

- **djadmin 管规则和通知**：规则、发布版本及告警历史存入现有 MySQL/PostgreSQL。用户在前端管理告警，不手工编辑规则 YAML。
- **vmalert 做评估**：作为独立进程，拉取 djadmin 发布的规则，定时查询 Prometheus，维护 Pending、Firing 和 `for` 状态。
- **Prometheus 继续采集和查询**：保留指标查询、图表、采集目标和服务发现；不再用 Prometheus 的规则和告警接口作为 djadmin 告警页面的数据源。已有 Recording Rules 如仍被查询依赖，可继续留在 Prometheus。
- **不部署 Alertmanager、Grafana 或 Mimir**。vmalert 直接把触发和恢复事件发给 djadmin；复用告警历史、维护窗口和通知策略。
- 开发阶段直接切换告警数据源，不做旧规则导入、双源列表或兼容回退。仍需为新表编写两种数据库方言的建表迁移；不做旧数据迁移。首期不支持 Recording Rule 管理、多数据源或多副本评估。

## 架构与数据流

```mermaid
flowchart LR
    UI["djadmin 前端：规则、发布与告警"]
    API["autoadmin API：规则管理、发布、告警接收"]
    DB[("现有 MySQL / PostgreSQL")]
    VM["vmalert：规则评估"]
    PROM["现有 Prometheus：采集与查询"]
    NOTIFY["告警历史、维护抑制与通知"]

    UI <-->|"查询、增删改、发布"| API
    API <-->|"草稿、发布版本、告警历史"| DB
    VM -->|"GET 拉取已发布的 YAML"| API
    API -->|"读取已加载规则、当前告警"| VM
    VM -->|"PromQL 查询"| PROM
    VM -->|"POST 触发 / 恢复"| API
    API --> NOTIFY
    VM -.->|"可选：写入评估状态、启动时读回"| PROM
```

当前 [告警历史架构](../architecture/ALERT_HISTORY_ARCHITECTURE.md) 描述的是 Prometheus 路径。实施时须同时切换当前告警列表、维护窗口预览和事件规则快照，不只替换规则页的数据源。

## 管理、发布与加载确认

| 阶段 | 预期行为 |
|---|---|
| 保存草稿 | 规则组保存评估间隔；规则保存稳定 ID、名称、PromQL、`for`、启停状态、标签和描述。保存、停用或删除草稿不直接改变已发布配置。 |
| 发布 | 校验并渲染完整 YAML；将不可变版本保存后，原子切换供拉取的版本。校验失败保留上一版，不改变拉取结果。禁止用空 YAML 或空规则集掩盖读取失败。 |
| 加载 | 首版由托管角色通过机器认证拉取 YAML、原子更新私有规则文件，vmalert 周期检查并加载。拉取失败保留已有文件。 |
| 确认与回滚 | 用 vmalert `GET /api/v1/rules` 核对规则组与规则内容、停用和删除结果；读取健康状态与加载错误区分失败和未确认。回滚通过重新发布上一有效快照，同样要等加载确认。 |
| 展示 | 规则页区分「草稿」「已发布，待加载」「已加载」和「加载未确认/失败」；当前告警从 vmalert `GET /api/v1/alerts` 获取。评估错误不能显示为无告警。 |

发布校验覆盖 PromQL、时间参数、规则组和标签。试算只查询现有 Prometheus，显示命中对象和错误，不改变评估状态，也不发通知。第一版的加载核对须验证内容变化和删除，不能仅按名称存在、HTTP 可达或健康检查成功判断。

列表、详情、发布状态和机器规则拉取均为 GET，不带请求体；保存、发布、回滚、删除等写操作独立鉴权。列表型规则资源按仓库约定使用批量删除接口。机器规则拉取、告警接收与用户管理权限分开，使用受控凭据，且不得在前端暴露执行器凭据或重载接口。

## 安装包与进程托管

- 首版入口在「监控中心 → 告警规则」的评估器卡片。有权限的用户可上传官方 `vmutils-*.tar.gz`。只从普通文件条目提取匹配当前运行平台的 `vmalert-prod`，不解压或安装其他工具。SHA-256 用于版本标识和启动前的文件完整性检查，不验证来源；安装包不得落在公开媒体目录。
- **上传不执行程序。** 前端显示待启用版本、实际运行版本和规则加载状态；启用由独立动作权限控制并审计。激活失败时保留或恢复上一可用版本，并明确显示失败；进程就绪与规则加载确认分开。
- 托管入口为 `autoadmin vmalert` 独立角色，由部署配置显式启动，不由 API 或 scheduler 副本隐式拉起。该角色启动并监管选定版本子进程；退出时停止子进程，意外退出时退避重启。首期仅部署一个托管实例。前端调用管理 API，不直接启动或杀死进程。
- 进程的可执行文件路径、启动参数和监听地址由可信部署配置及已校验的版本记录决定。规则由 djadmin 发布，指标从现有 Prometheus 查询，事件发回 djadmin；不需要 Alertmanager。

### 开发环境手动试跑

在托管能力完成前，可使用官方包中的 `vmalert-prod` 和包含一条测试告警的 `alert.rules`。把数据源地址换成测试进程实际可达的 Prometheus：

```bash
./vmalert-prod \
  -rule=./alert.rules \
  -datasource.url=http://prometheus:9090 \
  -httpListenAddr=127.0.0.1:8880 \
  -notifier.blackhole

curl -fsS http://127.0.0.1:8880/api/v1/rules
curl -fsS http://127.0.0.1:8880/api/v1/alerts
```

`-notifier.blackhole` 只用于验证规则加载和评估，不发送告警。验证回传时改用 djadmin 的机器鉴权接收端，按所选版本验证 `-notifier.url` 的路径拼接。

## 事件、失败与重启

- vmalert 的通知协议兼容 Alertmanager v2 告警提交格式，**只复用协议，不部署 Alertmanager**。用选定版本验证 POST 路径拼接、机器鉴权、触发和恢复报文。现有接收器当前固定来源为 Prometheus 并查其 `/api/v1/rules`；改造后应标记为 `vmalert`，从 djadmin 的已发布版本解析规则快照。
- 用稳定规则 ID 和告警标签集标识实例，按告警生命周期幂等处理重复上报。发布版本用于快照关联，不应进入会改变同一告警实例身份的标签；接收滞后事件时不能拿当前草稿或最新版本替代原快照。
- 指标查询错误或 vmalert 失联不等于恢复。将「评估不可用」与「成功评估后不再命中」区分；验证停用、删除规则时已有告警实例的关闭语义，不把旧来源的失联对账直接套到 vmalert。
- 进程重启与状态恢复是两件事。不配置远端状态存储时，重启可能重置 `for`。需要恢复时，配置 `-remoteWrite.url` 和 `-remoteRead.url`，写入再读回 `ALERTS_FOR_STATE`；可选用允许接收 remote write 的现有 Prometheus。恢复取决于规则匹配、写入成功和回看窗口；停机期间没有评估，重启也不补算。

## 实施顺序与验收

1. **先验证协议闭环**：用固定版本 vmalert 和一条新规则，验证 HTTP 拉取、加载确认、PromQL 查询、触发与恢复直达 djadmin（不部署 Alertmanager）。
2. **再做管理与发布**：落地双方言建表、规则 CRUD、试算、版本发布与回滚。验证草稿修改不影响线上，合法发布能核对到新内容，无效发布保留旧版本，停用或删除后运行配置不再包含目标规则。
3. **切换告警入口**：切换规则和当前告警页面、维护窗口预览和事件来源；验证两台主机命中同一规则时各自维护 `for`，重复上报只产生一次通知，评估失败不误发恢复。
4. **验证运维边界**：做一次评估器重启、一次 Prometheus 查询失败、一次发布拉取失败。按是否配置状态存储验证 `for` 行为，确认故障不会显示为「规则已加载」或「无告警」。
5. **验证管理入口**：确认上传不启动进程、不合格安装包不能启用，正常版本切换更新实际运行版本，启动失败能回滚且不会误报规则已加载。

上游参考：[vmalert 文档](https://docs.victoriametrics.com/victoriametrics/vmalert/) · [v1.139.0 HTTP 路由](https://github.com/VictoriaMetrics/VictoriaMetrics/blob/v1.139.0/app/vmalert/web.go)。
