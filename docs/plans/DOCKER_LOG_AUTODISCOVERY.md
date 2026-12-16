# Docker 容器日志自动发现方案

> 状态：方案记录，尚未实现、部署或完成生产验证。
> 目标是比较 Filebeat 自带 autodiscover 和 dj-agent 自动发现，不代表已选定实现方式。

## 目标与现状

日志中心希望按容器名选择 Docker 容器，只采集匹配容器的 stdout/stderr，
并复用现有服务字段、数据流和日志处理规则。容器重建后 ID 会改变，需要自动发现新路径。
普通应用日志已有 `inputs.d` 热加载能力：业务片段下发不改 Filebeat 主配置、不重启 Filebeat；
主配置有变化时才需要重启。当前平台没有本文所述的 Docker 自动发现及容器日志配置生成能力。

以下示例假设目标为 `aoserver`、Filebeat 8.13、Docker `json-file` 驱动。
只能在隔离测试环境评估，不可直接放进平台纳管目录或覆盖现有主配置。
日志目录、容器名、服务字段、数据流和已发布 pipeline 都须替换为实际值。
目标主机的 Filebeat 版本、Docker 驱动和日志路径必须先核实，不能假定都是 `/var/lib/docker`。

**重要限制**：Docker 官方说明 `json-file` 文件由 daemon 专用，外部工具访问可能干扰日志系统。
以下两种读取文件的方案均存在此支持边界，正式上线前须先与运维确认并评估受支持的转发方案。
如果应用将日志写入容器内文件而不是 stdout/stderr，应优先通过挂载暴露到宿主机，
复用现有应用文件采集；以下示例不能采到仅存在于容器内的文件。
`local`、`journald` 或远程日志驱动也不能套用这些 JSON 文件路径。

## 方案 A：Filebeat 自带 autodiscover

在 Filebeat **主配置**中配置 Docker provider。Filebeat 启动时发现已有容器，
随后监听容器生命周期；匹配容器名后，用该容器 ID 生成独立 input，只读取其日志。

```yaml
filebeat.autodiscover:
  providers:
    - type: docker
      host: unix:///var/run/docker.sock
      templates:
        - condition:
            equals:
              docker.container.name: aoserver
          config:
            - type: filestream
              id: 'docker-aoserver-${data.docker.container.id}'
              paths:
                - '/var/lib/docker/containers/${data.docker.container.id}/*-json.log'
              parsers:
                - container:
                    format: docker
                    stream: all
              fields_under_root: true
              fields:
                service: '<实际服务编码>'
                service_id: '<实际服务ID>'
                instance: '<实际实例名>'
                application: '<实际应用编码>'
                log_name: '<日志定义名称>'
                business_system: '<业务系统>'
                project: '<项目>'
                environment: '<环境>'
                host_ip: '<宿主机IP>'
              processors:
                - copy_fields:
                    fields:
                      - from: 'log.file.path'
                        to: 'log_path'
                    fail_on_error: false
                    ignore_missing: true
              index: '<平台生成的数据流名称>'
              pipeline: '<平台发布的实际服务包装 pipeline ID>'
```

这是主配置中的片段，不包含 Elasticsearch 输出配置。`instance` 只能填写与该容器对应的实例；
不能把多个容器错误映射成同一个静态实例。处理规则如需多行合并，应在 `container` parser
之后按实际规则配置 multiline；事件的应用日志内容还须与处理规则的输入格式一致。
`index` 和 `pipeline` 从平台实际生成配置取得，不能直接使用界面显示名称。

- 优点：Filebeat 原生处理容器发现；容器重启或重建本身不需要重启 Filebeat。
- 限制：匹配条件、字段或 pipeline 等写在主配置中时，修改主配置需要重启 Filebeat。
  autodiscover 不属于 `inputs.d` 外部 input 列表，不能简单移入该目录实现热更新。
- 平台影响：现有 Agent 会核对主配置是否为平台期望内容，不能自行编辑主配置绕过纳管。
  若采用此方案，需先设计平台生成、下发及升级主配置的方式，并评估重启影响。

## 方案 B：dj-agent 发现容器，生成 inputs.d

目标是在不修改 Filebeat 主配置的前提下，让 dj-agent 根据平台配置匹配容器，
把精确的容器日志路径转换为现有 Filebeat 外部 input 片段。Filebeat 继续按既有机制热加载。
这是**由 dj-agent 实现的自动发现**，不是把 Filebeat 的 autodiscover 写入 `inputs.d`。

```text
平台下发容器选择条件及服务采集配置
  → dj-agent 获取当前容器并监听 Docker 事件
  → 匹配容器，检查日志驱动和实际路径
  → 生成并对账该服务的 inputs.d 片段
  → Filebeat 热加载 → 服务包装 pipeline → 数据流
```

例如解析出以下 ID 后，生成的 input 可以是：

```yaml
- type: filestream
  id: 'docker-aoserver-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef'
  paths:
    - '/var/lib/docker/containers/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef-json.log'
  parsers:
    - container:
        format: docker
        stream: all
  fields_under_root: true
  fields:
    service: '<实际服务编码>'
    service_id: '<实际服务ID>'
    instance: '<实际实例名>'
    application: '<实际应用编码>'
    log_name: '<日志定义名称>'
    business_system: '<业务系统>'
    project: '<项目>'
    environment: '<环境>'
    host_ip: '<宿主机IP>'
  processors:
    - copy_fields:
        fields:
          - from: 'log.file.path'
            to: 'log_path'
        fail_on_error: false
        ignore_missing: true
  index: '<平台生成的数据流名称>'
  pipeline: '<平台发布的实际服务包装 pipeline ID>'
```

上面是生成结果示例，不是按容器名动态解析的 Filebeat 配置。容器重建后，
旧路径不会自动变成新路径；须由 Agent 发现新 ID 并重新对账片段。
固定实例字段仅适用于容器与该实例的映射明确且唯一。

### 实现时必须解决

1. **发现与恢复**：按主机共享 Docker 事件监听；启动、断线重连、Docker 重启及平台配置变更时
   重新获取容器快照，并用事件及定期对账修正状态。须处理快照与订阅之间的竞态，
   不能假定事件永久保留或每条都能收到。
2. **映射与权限**：明确容器名或标签到服务、实例、日志定义的唯一归属；
   无匹配、多重匹配或驱动不支持时明确显示状态，不能猜测归属。
   Docker socket 权限很高，应评估 Agent 权限、授权边界和禁用方式。
3. **配置所有权**：与现有服务级及整机对账、删除、路径重叠检查、写入锁和配置指纹协同；
   不让后续常规下发清掉新片段，也不能绕过现有归属或文件冲突检查。
   停采和删除仍需遵循现有日志配置、数据生命周期及权限规则。
4. **可靠性**：处理容器快速退出、重建、旧文件未读完、轮转和已删除文件；
   定义旧 input 的保留及清理边界。事件延迟、Filebeat 热加载及 registry 行为可能导致重复或漏采，
   不承诺无损；失败、离线、不可读和持续不同步必须可见。
5. **日志规则**：复用服务包装 pipeline、数据流及所有必需字段，保持
   `container` 解包在 multiline 之前；格式认证必须针对实际容器日志语义设计，不能仅凭 YAML 有效判定采集成功。

当前 Filebeat 输入片段通常按约 10 秒周期检查变化；事件检测和写入也需要时间，
因此不能承诺容器重建后即时生效。

## 对比与待确认

| 维度                          | A：Filebeat autodiscover  | B：dj-agent + inputs.d       |
| ----------------------------- | ------------------------- | ---------------------------- |
| 容器发现                      | Filebeat 原生             | Agent 需开发监听与对账       |
| 只读取匹配容器                | 按容器 ID 定向读取        | 按实际路径定向读取           |
| 修改匹配条件或服务配置        | 修改主配置需重启 Filebeat | 目标为更新片段并热加载       |
| 容器重建                      | Filebeat 重新发现         | Agent 重新发现并更新片段     |
| 与现有平台集成                | 需扩展主配置管理          | 需扩展 Agent、片段归属及对账 |
| Docker 日志文件与 socket 风险 | 均需评估                  | 均需评估                     |

倾向 B 是因为符合“修改业务配置不重启 Filebeat”的目标，但不等于已批准实施或生产可用。
实施前需确认受支持的日志来源、Docker socket 授权、容器匹配方式、实例映射、
重建及轮转时的丢重容忍度、旧日志清理策略和异常告警。
方案不采用“先读取所有容器日志再过滤容器名”：这会增加读取和处理开销，元数据缺失还可能丢弃目标日志。

## 验证要求

- 在隔离环境核实 Filebeat 版本、`docker inspect` 返回的驱动和真实路径；
  校验配置并确认 Filebeat 启动及动态 input 实际加载，单独通过 `test config` 不能证明采集成功。
- 使用唯一日志标记验证目标容器入库、其他容器不采集，并检查服务字段、实际 `log_path`、
  时间戳、处理结果、目标数据流和 pipeline。
- 覆盖新增/修改/停采、容器重建、快速退出、日志轮转、Agent 或 Docker 断线重连、
  无权限、驱动不支持、重复路径和元数据归属冲突；核查丢失、重复及状态提示。
- 方案 B 验证正常变更不重启 Filebeat，且既有业务片段不会被覆盖或误删；
  测试时避免与其他 input 或实例重复采集同一文件。

## 参考

- [当前日志管理与下发边界](../architecture/modules/LOGGING.md)
- [Filebeat 8.13 autodiscover](https://www.elastic.co/guide/en/beats/filebeat/8.13/configuration-autodiscover.html)
- [Filebeat 8.13 动态配置重载](https://www.elastic.co/guide/en/beats/filebeat/8.13/_live_reloading.html)
- [Docker json-file 驱动及文件访问警告](https://docs.docker.com/engine/logging/drivers/json-file/)
