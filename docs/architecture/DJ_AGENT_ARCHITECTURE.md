# dj-agent 通信架构文档

## 源文件实时跟踪协议

`AgentChannel.Session` 复用专用 `TailRequest/TailEvent`，不启动 shell、
不借用终端或自动化执行器。普通文件下载仍是一次性请求，不充当订阅。
API 启用条件、授权与浏览器入口见[日志管理](modules/LOGGING.md#源文件实时跟踪实验首版)。

- `prepare(request_id,path)` 在 Linux 上先解析逻辑路径的目录/文件软链接，
  支持绝对及相对链接（例如 `run → release/run`、`log → ../common/log`）。
  再从根目录逐层以固定目录描述符 `openat(O_NOFOLLOW)` 打开解析后的路径，
  防止解析之后的链接替换重定向打开过程；最终文件额外 `O_NONBLOCK` 并校验普通文件。
  循环链接、权限错误、非普通文件均明确失败，不移除 `O_NOFOLLOW`，不启动 shell。
  返回 `ready(identity=dev:inode)`，暂不读正文。API 配额放行后发送 `start(identity)`；
  五秒无确认或身份不匹配即关闭。非 Linux 返回不支持。
- `renew` 更新四十五秒租约，`stop` 幂等取消；每任务最长三十分钟。
  活跃任务回复 `lease`，已结束任务的续租回复错误；API 四十五秒未收到 ready/lease 确认即结束，
  因而数据队列拥塞即使丢掉最后一个错误事件，也不能留下永久占位的空订阅。
  Session 结束/替换、取消、租约超时均关闭文件和读取循环。
- 首次最多读取末尾 256 KiB 并取最后二百行；快照与跟随共用文件描述符和游标，
  保留最多三个未完成 UTF-8 字节。不接受含 NUL、非法 UTF-8 或常见压缩后缀的内容。
  超长行按字节读取，不在 Agent 积攒整行。
- 每 125ms 最多读 32 KiB，整主机共享 1 MiB/s；任务最多二十个、路径最多十个。
  连续三秒无法获得主机共享预算时停止并报告拥塞，不让初始快照无限等待。
  共享输出队列八帧，非阻塞入队，拥塞终止相应任务；文件读取不在共享 gRPC Recv 回调等待浏览器。
- 检测文件缩短时回传 `changed` 并从零继续。文件改名后先有界读完旧描述符，
  重新安全打开原路径；新身份回传 `ready`，经 API 再次放行才读新文件。
  旧文件轮转后持续写入超过五秒仍未追平，或落后超过 1 MiB，报可能缺口后停止。
  每次重新打开均重新解析原始逻辑路径，目录或文件链接切换到新物理文件时同样按轮转处理，
  不因使用软链接绕过新身份的配额与 `start` 确认。
  初次打开断链直接失败；跟踪中原路径或链接目标暂时不存在发 `waiting`，最多等六十秒；
  循环链接、无权限或非普通文件直接失败。
  无新增内容是正常等待，不依赖日志更新续租。
- Agent/API 的尾随收发队列均有界，网关满队列关闭该观看连接，
  不在 gRPC Recv 分发里阻塞。命令固定到最初 Session，不跨重连续读。
  gRPC 物理传输与其他 Agent 操作仍然共享，流量限制不等于已验证性能隔离，
  生产启用前必须压测满载时普通操作的延迟与超时率。

轮转、copytruncate、快速删除/重建存在不可避免的观察竞态，不扫描归档文件补齐，
不承诺无损采集。原文件停止写入且没有大小下降证据的快速 copytruncate 可能无法被轮询检测。
此功能无数据库表/迁移，协议 Go 代码必须同时生成到两个模块的 `pb/`。

## Linux 主机审计

Linux 审计复用 `custom` 通道，但只注册专用的探查、应用、撤销、事件查询动作。
Agent 对审计 key、目标路径、权限组合和时间进行独立校验，使用固定命令与参数，不使用 shell。
应用及撤销串行，检查动作的绝对截止时间；控制端及 Agent 应保持 UTC 时钟同步。
成功回执包含内核运行态和 `runtime_only`。首次下发时，已存在的普通文件和可信父路径才写入独占 `.rules` 片段；
非可信父路径或尚未创建的文件只写不被 `augenrules` 加载的隐藏归属文件。待创建路径要求父目录已存在，
内核监控精确文件路径，不退回目录监控，也避免开机时同名目录被当成目录规则。下发前后验证文件及父目录的设备号和
inode；待创建目标验证文件仍缺失及父目录身份未变。
这不能消除 `auditctl` 重新打开路径时的竞争；发现变化会明确失败并保留归属记录供对账。
重试不自动把运行态规则转为持久化；若持久化目标的父路径变为不可信，先撤销再下发。
下发和撤销不按发行版或版本筛选，而是核验正在运行的 auditd、规则加载方式、内核审计状态及规则归属。
加载方式从 `systemctl show` 的服务属性快照核验，不依赖旧版 systemd 是否定义了可选钩子属性；
只要快照报告了额外的启动前命令或启动条件，就拒绝下发和撤销。
配置、日志及 `augenrules` 路径仍执行严格校验。既有规则、全局 audit 设置和
auditd 服务不由平台重载或修改。首次下发在任何远端写入尝试前失败并收到明确回执时，
仅保留失败任务，不保留主机分配；否则保留分配及错误供对账。

目录树 Agent 动作使用 `rule_type: directory`，在既有应用/撤销动作中编译为固定的 `dir`、`perm` 和审计 key 过滤条件，不接受任意系统调用或审计命令。普通目录树规则只在运行态生效，不按目录属主或写权限拒绝目标或上层，例如可审计 `/tmp/a`。权限预设使用目录树时仍要求目标及各级父目录归 root 所有且组和其他用户不可写。目录路径必须存在且不能包含符号链接；目标限 ext 系列或 XFS，预检拒绝目标下已有的独立挂载点及无法安全判定的规则重叠。应用前后检查目录设备号与 inode，但不持续监测后续挂载或目录替换；目录替换后须按需重新下发。
所有规则类型的冲突检查只比较使用 djadmin 保留 key（`dj` 加 24 位小写十六进制字符）的运行规则和开机规则；无 key 或使用其他 key 的外部规则不参与冲突判定、不修改、不重排。命中保留 key 仅用于冲突检测，不证明归属；应用或撤销仍核验归属文件及精确运行规则。主机级审计开关、挂载指令和配置可核验性检查仍有效。外部规则仍可能影响内核实际产生日志；运行态核验只确认已加载。
目录规则只进入运行态，隐藏归属文件不参与开机加载，以免启动时未经挂载检查就重新生效。Agent 用探查回执中的 `directory_supported: true` 声明支持目录规则；API 在记录任务或分配前检查该能力。目录规则仍需手动下发并通过主机预检，升级 Agent 不会自动加载规则。
撤销只删除匹配的目录规则并核验其消失，再按版本 key 清理本机归档；目标目录消失不等于已撤销。带目录规则的归档配置与规则变更共用锁；Agent 只接纳仍有运行态规则及匹配归属记录的目录 key。若其中一条已撤销或不在运行态，该路由不发布，其他经核验的目录路由及文件路由仍按同一请求同步，但整体回执报告未完全应用。
权限规则的 `account_config` 预设复用同一锁、归属文件、路径预检和撤销清理。固定目标中的文件使用 `wa` 文件规则，`/etc/sudoers.d` 使用 `wa` 目录树规则；整个版本共用一个 key，只下发运行态。全部目标通过预检后才写入记录完整规则集的归属文件，全部内核规则匹配后才确认下发或发布归档。部分应用失败时只尝试删除本次新增且重新核验的规则；保留归属记录供重试，过期或无法核验时保留未确认状态。撤销只移除该集合中仍存在的规则，确认全部消失后才清理归档。
`file_ownership` 复用规则归属、撤销及权限归档链路；只支持 x86-64 / AArch64 原生 ABI。`mode` 监控该 ABI 的 `chmod`、`fchmod`、`fchmodat`、`fchmodat2`，`owner` 监控 `chown`、`lchown`、`fchown`、`fchownat`；AArch64 不包含 `chmod`、`chown`、`lchown`，`both` 取两组并集。默认沿用可信目录预检并使用 `dir=`；`target_type: "file"` 用 `path=`，要求目标是已存在的普通单硬链接文件，路径无符号链接，允许可写上层目录。下发、归属核验、归档路由核验和撤销使用同一作用域；不接受通用 `-w` 替代。两个范围均仅运行态，目标消失后仍可按归属撤销；不覆盖兼容 ABI、ACL、capabilities 或未被内核匹配到目标的操作。单文件要求 Agent 在检查回执声明 `ownership_file_supported`。

本机日志读取调用目标机 `ausearch`，以 UTC 传入时间范围，最多保留其前 128 KiB 原始标准输出。
超限时在原超时预算内读完命令输出以检查退出状态，只投影上限内能确认完整的事件，舍弃截断处可能不完整的最后一组记录，并在回执标记 `truncated`。
文件及目录原文视图只返回 `SYSCALL`、`PATH`、`CWD`、`EOE`；发现程序执行记录的事件不进入该视图。
工具不存在、日志不可读、查询期间检测到轮转、读取超时及诊断输出超限均为失败。用户操作和环境要求见
[Linux 审计](modules/SECURITY.md#linux-audit)。
执行监视命中的执行事件及自定义 syscall 事件在本机查询与归档中共享受限字段投影：
保留 `SYSCALL` 中的 `auid` 和 `euid` 以区分登录与执行身份，不转发命令参数。
本机 `linux_audit_search` 分别用 `exec_watch: true` 和 `syscall_projection: true` 选择这两种投影；
两者互斥，也不与命令查询混用。Agent 独立校验查询参数和 UTC 时间范围。
路径重叠检查只比较绝对路径；自定义 syscall 规则没有监控路径，仍按审计键和已有平台规则是否可能拦截所选调用来判定冲突。
仅选 `mount` 时，已存在的 `-w <绝对路径> -p <权限>` 监控不构成 syscall 冲突，因为内核不会把 `mount`
匹配到文件监控的 `r/w/x/a` 权限类别；相同审计键、显式 `mount` 过滤及其他无法确认不重叠的规则仍会阻止下发。
命令规则复用同一套托管、核验和撤销流程。Agent 只在 x86-64 / AArch64 支持固定的 `privileged_exec` 预设：仅运行态，原生 ABI 上的 `execve` 与 `execveat`，有效 UID 为 0 且登录 UID 已设置。下发前检查可能拦截程序执行的已有平台规则，不接管外部规则。
内部分支 `linux_audit_search` 携带 `rule_type: command` 时，Agent 按同一范围和精确 key 从内存中的 `SYSCALL` 记录生成结构化回执，其中 `auid` 和 `euid` 分别表示登录和执行身份；不附加原文、`EXECVE`、`PROCTITLE`、命令参数或 PATH 记录。命令事件不进入现有原文归档。
Agent 的命令归档组装复用同一字段投影：命令事件的检查点和 NDJSON 只保存 `command_event` 及路由元数据，不写 `message`。命令规则可能先于归档路由生效，因此无论是否存在命令路由，未读到 `SYSCALL` 的 `PATH`/`CWD` 只在当前批次保留，跨检查点丢弃并报告；文件或目录事件可能因此缺少早到的路径。命令路由与目录路由一样在规则变更锁内核验运行态及归属；只采集路由生效后的事件，不补录。命令和原文路由不得共用流；命令流由 Elasticsearch 的 `-command-parse` final pipeline 校验，不在 Filebeat input 指定 pipeline。

归档队列由 Agent 定期按大小和片段数轮转，删除仅限专用目录中已发布的最旧 `.ndjson`；
文件及目录归档在写检查点前使用同一记录类型白名单；`EXECVE` 只用于识别并阻止整个事件进入原文流，参数不入队。读入旧检查点时清理尚未组装完成的参数记录，已经生成的缓存片段和历史归档不重写。
不依赖 Filebeat/Elasticsearch 入库回执，因此容量回收可能丢弃未入库的片段。

## 日志实际文件检查与配置应用

每次下发都执行 `apply_filebeat_config`，不因后端数据库指纹一致而跳过。
Agent 自动创建缺失的 `/etc/filebeat/inputs.d`，补齐或修复主配置与托管片段、清理多余片段；
实际内容一致时不改写文件、不重启 Filebeat。创建、写入、校验或重启失败均明确返回失败。

`check_filebeat_paths` 为只读内置动作，接收完整托管 `files` 片段列表；
解析每个 filestream input 的单一路径，按段展开 `*`、`?`、`[]`，
通过 `os.Stat` / `os.SameFile` 检查跨 input 的物理文件身份重复，包括文件及目录软链接和硬链接。
路径必须绝对且规范化，不允许未展开宏或 `**` 递归通配。
软链接按保守策略跟随检查；同一 input 的多个别名不视为跨 input 冲突。
动作不读日志正文、不写配置、不修改日志文件或进程状态。

每个 input 的 `prospector.scanner.exclude_files` 按 RE2 正则数组解析，规则仅在该 input 生效。
其中同时包含平台展开后的目录排除规则及原样下发的文件排除正则；文件表达式匹配完整路径，
不需要 glob 的前置 `*`。目录判断统一追加 `/`，避免文件结尾正则错误跳过同名目录内的正常文件。
遍历前按逻辑路径跳过匹配目录及其文件，不进入物理身份重叠检查；无效正则明确失败。
后端把模板日志的固定/单层通配排除目录和宏统一转换为此字段，预检、写盘前复检与 Filebeat
使用同一规则。全部文件被排除时按零匹配回执处理，不把未采集文件算作重复归属。

返回 `data.path_check`：`version=1`、`checked=true`、`files_digest=SHA256(JSON(files))`、
`inputs_checked`、`matched_files` 和 `unmatched_patterns`。
未产生的文件/零匹配明确列在回执中，不视为扫描失败；无权限、损坏链接、非普通文件、
取消或超限则返回失败，不截断后报告成功。
上限为 2000 个 input、5000 个匹配路径、2000 次通配目录读取、100000 个目录项、
64 层路径和 8 MiB 配置内容；后端预检等待和动作超时均为 30 秒。

`apply_filebeat_config` 必须同时接收 `files`、`output`（URL、用户名、密码、TLS 验证开关）。
在与撤销共用的 `filebeatConfigMu` 内先复检实际文件并预检全部撤销归属，
通过后才写主配置和片段、清理旧片段，再按 `restart` 及文件变化执行 Filebeat 校验/重启。
检查失败不会写配置、删除 input 或重启；成功应用也返回同配置的检查回执。
空 `files` 允许清空旧采集片段并保留输出配置。单独写 output 的旧内置动作不再提供，
后端/Agent 必须配套升级，不提供绕过文件检查的旧链路。

此检查仅证明检查当时的文件状态，配置锁不能阻止其他进程新增文件、轮转日志或修改链接。
后端保存仍支持离线；实际预检/复检只在下发执行。文件检查通过后的写盘、Filebeat 配置校验
或重启失败会报告下发错误，不承诺磁盘事务回滚，后端不得据此记录同步成功。
完整入口与失败语义见[日志采集架构](LOG_COLLECTION_ARCHITECTURE.md#下发前的实际文件重叠检查)。

## 逻辑服务日志撤销

内置 `revoke_service_logs` 接收正整数 `service_id` 及非空
`project/business_system/environment/service` 四维身份。撤销先预检全部片段，只有托管文件名的
服务编码、服务 ID 与 YAML `fields` 身份同时匹配才允许移除。含 `fields.service_id` 的片段
必须同时匹配该不可变 ID 与四维编码；同编码的新服务 ID 不受旧撤销标记影响。
无 ID 的既有片段继续按四维身份拦截，不放行延迟旧下发。文件名与内容不一致、混合归属或损坏文件
均明确失败，预检失败不移除任何片段。通过后将撤销标记持久化并 fsync，再移除目标片段。
标记放在 inputs.d 的隐藏子目录，不属于 Filebeat 输入清单。

撤销与 `apply_filebeat_config` 共用进程级互斥锁。后者每次重新读取持久化撤销标记，
即使后端旧任务延迟到达或 agent 重启，也拒绝恢复该身份的 input；
过滤旧下发同样要求文件名 ID 与内容归属一致，不能仅按内容过滤其他服务片段。损坏标记失败关闭下发。
撤销不调用 systemctl，不启停应用/Filebeat、不删除源日志；Filebeat inputs 动态重载关闭对应
harvester。ES 的持久化 final-pipeline 写入屏障负责阻止缓冲与离线事件重新入库，完整删除、
失败与重试语义见 [日志采集架构](LOG_COLLECTION_ARCHITECTURE.md#逻辑服务删除与日志撤销)。

## 1. 整体架构

```
dj-agent (Go)
  └── gRPC 双向长连接 → autoadmin gRPC 网关 :9001
      ├── 在线状态
      ├── 自动化任务与结果
      ├── 主机信息采集
      ├── WebSSH 终端
      └── 文件管理与传输
```

Agent 自身不区分"注册/数据"两条通道：文件传输、WebSSH、任务执行复用同一条
`AgentChannel.Session` 双向流（见 `proto/agent_channel.proto`）。

协议源文件统一维护在 `proto/agent_channel.proto`；Go 生成代码分别位于
`dj_agent/internal/grpcfile/pb/` 与 `autoadmin/internal/agent/pb/`，由各自 Go 模块编译。
生成时应指定模块内输出目录，不在仓库根目录保留按导入路径展开的副本。
Agent 构建元数据只通过 `buildinfo.Version` 注入，并在会话握手时上报版本。

---

## 2. 主机身份：实例名（instance_name）

**主机只有一个标识：`assets_host.instance_name`（实例名）。** 历史上曾用独立的
`assets_host.agent_id` 承载 agent 身份，该字段已彻底删除（迁移
`000020_drop_host_agent_id`），不再存在"agent_id 与实例名两份标识"。

契约：

- **唯一性**：实例名与 IP 都要求全局唯一且非空，作为主机的双重标识——
  实例名是业务标识（agent 侧来源 `DJ_AGENT_INSTANCE_NAME`），IP 是寻址标识。
  校验在服务层完成（`assets.checkInstanceNameUnique` / `checkHostIPUnique`），
  不依赖 DB 唯一约束，以便存量重复数据平滑收敛。
- **agent 侧**：`DJ_AGENT_INSTANCE_NAME` **必填无默认值**，缺失即启动失败
  （`dj_agent/internal/config`），避免静默用一个无意义的标识。安装时由平台渲染
  playbook 变量 `dj_agent_instance_name` 写入 `/etc/dj-agent/config.env`。
- **网关会话 key**：握手 `Hello.instance_name` 即网关会话的路由 key，
  `Gateway.IsOnline(instanceName)` / `Gateway.Execute(ctx, instanceName, …)`
  以及所有下发路径（应用控制、WebSSH、文件传输、监控/日志下发、巡检、基线扫描、
  自动化）都按该值定位 agent。协议字段号保持为 1（仅改名，未改号），
  因此新旧 agent 在二进制协议上互通。
- **落库匹配**：握手回调按 `instance_name` 匹配 `assets_host` 行；实例名未匹配到
  主机时跳过并记日志，不阻断会话。
- **快照列**：`security_scan_target.instance_name_snapshot`、
  `inspection_target_execution.instance_name_snapshot` 记录执行当时的主机实例名
  （列名曾为 `agent_id` / `agent_id_snapshot`，同一次迁移改名并回填）。

---

## 3. gRPC 通道

dj-agent 主动连接系统参数 `sys.assets.agent.grpc_advertise_addr` 指向的地址。远程
Agent 使用该参数原值，本机 Agent 使用 `127.0.0.1` 和相同端口。autoadmin 不需要
主动访问目标主机。

同一条双向流按 `request_id` 多路复用。autoadmin 通过网关下发命令，
Agent 在同一连接返回响应、输出和数据块。连接中断后 Agent 自动重连。

**keepalive 协商**：Agent 客户端每 30s 发送 keepalive ping（`PermitWithoutStream=true`，
`grpcfile/client.go`）。autoadmin 的 gRPC server 必须放宽 `EnforcementPolicy`（`MinTime=15s`、
`PermitWithoutStream=true`）并配置服务端 `KeepaliveParams`（`app.go`）；否则默认
`MinTime=5m` 会把高频 ping 判为 `too_many_pings` 并发 GOAWAY，表现为 agent 每约 90s
被断开重连一次——两端看起来时而在线时而不在线，基线/巡检下发恰好撞在断开窗口就会误报离线。

会话建立时 Agent 发送的第一帧 `Hello` 携带 `instance_name`（= `DJ_AGENT_INSTANCE_NAME`）、
`token`（共享密钥校验）与 `version`（构建期注入的 `buildinfo.Version`）。
校验通过后 autoadmin 回 `HelloAck`；校验失败直接关闭流，避免未授权 client 冒充 agent。

### 3.1 文件通道与通配路径解析

文件管理与传输走 `StatFile` / `ReadFileChunk`（`grpcfile/client.go`；backend 侧封装在
`autoadmin/internal/agent/file.go`）。`StatFile` 只按**精确路径** `os.Stat`，不展开通配——
文件管理器对普通路径（含字面 `*` / `?` / `[` 的文件名）的行为保持简单确定。

日志采集的 `path_pattern` 允许写通配（如 `/var/log/*.log`、`/var/log/*/*/*.log`），但通配的
在界面预览及抽样认证场景，展开**不在 agent 侧做**：backend 用既有的 `ListFiles`（`grpcfile/client.go` 的
`handleList`，返回目录项的名称/大小/是否目录/mtime）逐层列目录、按路径段 `filepath.Match`，
拼出全部匹配的普通文件（`autoadmin/internal/logcollect/log_glob_remote.go` 的
`resolveRemoteGlob`）。
这条展示/抽样链路不承担下发安全检查；实际下发使用上面的 Agent 内置检查动作，
不复用可截断或忽略目录读取错误的预览展开结果。

- **为什么放 backend**：这样**不需要升级已部署的 agent**，实例抽样认证与界面「解析后」列的
  展开都能在现有 agent 上生效。代价是要多次列目录 RPC，但日志目录层级浅、又是按需/单条触发，
  可以接受。
- **语义**：每个路径段内的 `*` / `?` / `[]` 在单层内匹配，段间 `/` 是字面量；
  **不支持 `**`**（现场约定不会出现）。
- **两道上限**：单次展开最多列 200 个目录、最多返回 500 个文件，防止误写通配踩进超大目录树。
- 目录列不出来（不存在/无权限）视为该分支没命中；整棵树的匹配为空则报
  `路径未匹配到任何日志文件: <pattern>`。

---

## 4. 在线状态与版本上报

Go 版网关（`autoadmin/internal/agent/gateway.go`）是在线状态的唯一依据，
握手成功即回调 `newAgentHelloRecorder`（`autoadmin/internal/app/app.go`）落库：

- 更新 `assets_host.agent_online=True` 和 `agent_online_time`（按 `instance_name` 匹配主机行）。
- `Hello.version` 非空时同步更新 `assets_hostsystem.agent_version`（仅更新 `update_time`，
  不动 `collected_at`，因为 OS 信息并未重新采集）。
- `instance_name` 未匹配到主机或主机尚无 hostsystem 行时跳过并记日志；回调失败只记日志，不阻断会话。
- 不按历史时间戳做心跳超时，避免覆盖仍然存活的 gRPC Session。

因此 agent 安装/更新重启后，主机列表的 Agent 版本即随握手自动刷新，
无需等待按需 `get_host_info` 采集（采集仅用于补全 OS 等完整主机信息）。
握手直接写入内嵌版本号；资产采集在持久化和计算静态资产指纹前剥离
`get_host_info` 返回的 `dj_agent:` 前缀。主机列表、详情和版本分布统计均使用同一份原始版本号；
数据库迁移将存量带前缀的版本一次性归一化，不触发 Agent 更新或重启。

---

## 5. 任务执行身份

Agent 进程以 root 运行，执行任务时才降权到目标用户。

涉及 `run_user` 的场景（应用控制命令、用户级 systemd）统一走
`applicationRunUserCommand`（`internal/executor/application_control.go`）：

- 命令固定以 `/bin/bash -lc` 启动，login shell 会加载目标用户 profile，`JAVA_HOME`
  等用户级环境变量照常生效。
- root 场景通过 `SysProcAttr.Credential`（uid/gid + 附加组）直接 setuid/setgid，
  **不经过 `sudo`**。多数发行版 sudoers 带 `Defaults requiretty`，Agent 无 tty 会被
  拒绝（`sudo: sorry, you must have a tty to run sudo`）。
- Agent 以非 root 运行时，只允许 `run_user` 等于自身，否则直接报错，禁止静默以错误
  身份执行。
- 自动化任务的 `run_as_user` / `run_as_group` 同样是 setuid/setgid 降权，不使用
  ansible become。

---

## 6. 构建约束

dj-agent 必须编译为纯静态二进制，否则会动态链接构建机的 glibc，跨发行版分发失败。

- 唯一认可的入口是 `dj_agent/Makefile`（已 `export CGO_ENABLED := 0`）：
  `make build` / `make test` / `make vet` / `make all`。
- 禁止裸跑 `go build` / `go test` / `go vet`。
- `cmd/agent/cgo_guard.go` 是 `//go:build cgo` 构建守卫：`CGO_ENABLED=1` 时直接编译
  失败，禁止删除或绕过。
- 交叉编译只调 `GOOS` / `GOARCH`，例如 `make build GOARCH=arm64`。

---

## 7. 后端进程说明

| 进程 | 启动命令 | 职责 |
|---|---|---|
| api | `./bin/autoadmin api` | REST API、WebSocket、Agent gRPC Server；消费日志采集批量动作 |
| scheduler | `./bin/autoadmin scheduler` | 数据库持久化定时清理与直接执行 |
| worker | `./bin/autoadmin worker` | 自动化失联作业对账 |
| migrate | `./bin/autoadmin migrate` | 数据库迁移，执行完成退出 |

RabbitMQ 保留日志采集批量动作路由 `autoadmin.logcollect.execute`，由持有会话的 api 消费；
不参与 dj-agent 通信，也不再承载定时清理。调度的持久化与故障恢复见 [定时清理架构](SCHEDULER_ARCHITECTURE.md)。

**部署边界**：当前只支持单 API 实例，新旧 API 不能重叠运行。会话表在 API 进程内，
巡检、基线启动对账以旧执行器已退出为前提；数据库或普通负载均衡不会共享活跃连接。
API 停机时停止巡检、基线的任务和目标领取，保留 Agent gRPC 给在途目标使用；
最多等待 `SHUTDOWN_TIMEOUT` 后取消等待并关闭连接，未确认状态留给下次启动对账。
其他角色不接管 Agent 会话。参见[部署说明](../../autoadmin/deploy/README.md#api-instance-and-restart-boundary)。


<a id="agent-install-update"></a>

## Agent 安装与更新

本文档描述 Agent 安装（SSH 引导）与更新（gRPC 在线自更新）的**最终逻辑**。后端唯一实现为 Go 版 autoadmin；Django 后端已废弃、源码已移出版本库，不再维护对齐说明。

### 唯一配置源：Agent 安装专用模板

- 配置源是 **`automation_playbook_template` 表中 `category='agent'` 的模板**（name 固定 `agent_install`，内容即 agent_install playbook）。
- 种子数据：golang-migrate 迁移 `autoadmin/db/migrations/{mysql,postgres}/000001_agent_playbook_template.up.sql`（幂等，`category='agent'` 不存在时插入；`.down.sql` 支持回滚）。迁移入口：
  `autoadmin migrate`（读取 `MIGRATION_SOURCE_URL`/`MIGRATION_DATABASE_URL` 配置）
- 通过前端"自动化 → Playbook模板"页面筛选"Agent 安装专用"分类，即可**编辑 / 上传覆盖 / 下载**，与普通 playbook 模板一致；修改后下一次安装/更新请求立即生效，无需重启。
- 定位只按 `category='agent'`（不按 name），约定该分类仅一条模板；Go 侧取该分类最新一条（`ORDER BY id DESC`）。

#### 保护规则（autoadmin internal/automation/handler.go + 前端）

- **禁止手动新建** agent 分类模板（Create 拦截，种子 SQL 是唯一落库通道）。
- **禁止删除**（Delete 拦截 + 前端隐藏删除按钮）。
- **禁止改回其他分类**（Update 拦截 + 前端分类下拉锁定）；名称/描述/内容/上传覆盖不受限。
- 内容可随意编辑，但改坏后安装/更新会报错——这是无兜底设计的刻意语义。

#### 校验语义（入口一次性完成，任一步失败返回 400，不创建任务）

1. 读模板：查不到/内容为空 → `未找到 Agent 安装专用模板`。
2. YAML 解析失败 → 报错。
3. 提取 `dest: /etc/dj-agent/config.env` 与 `dest: /usr/lib/systemd/system/dj-agent.service` 两个 copy 任务的 content 模板，缺失任一 → 报错。

### 入口

`POST /api/agent/install`（`internal/assets/agent_update.go` 的 `AgentInstall`），权限 `assets:hosts:update`。

请求：`{host_ids, operation, credential_id}`；`operation` 缺省为 `install`。

- `operation=install`：必须带有效的 `credential_id`（`assets_credential` 中存在）；不要求主机已绑定/在线 Agent。
- `operation=update`：不要求 `credential_id`；要求每台主机已绑定 Agent 且当前在线。
- 两种操作共用同一拦截：目标主机存在活跃（queued/running 且 30 秒内 `update_time` 有更新）的 `install_agent` 任务时拒绝；超时 30 秒无更新的旧任务先标记失败。
  - 取消联动：在运行记录中心「取消」自动化作业（`CancelJob`）时，会一并把该作业下 `assets_agent_job`（action=install_agent）与 `automation_execution_host_log` 的 queued/running 置为 failed，否则 agent job 仍算活跃，下次安装/更新会被这条拦截误挡（agent job 与 automation job 是两套状态）。
  - 说明：Agent 在线判定权威是活跃的 gRPC 会话，保活由 gRPC 内建 keepalive（30s ping / 10s 超时）承担；任务失联判定依据是任务行 `update_time` 的更新间隔。时钟探测仅用于展示和诊断，不改变在线判定。
  - 声明支持时钟探测的 Agent，在握手完成后立即探测，此后每分钟经同一认证连接采样。网关用发送与接收的时间中点估算 Agent 相对 API 节点的偏移。往返超过 1 秒或测量期间服务端时钟跳变时不接受样本。样本仅保留在当前会话，最长 150 秒；断线、重连、未支持或无有效样本时不报告正常。
  - 时差绝对值达到 5 秒标为预警；快 20 秒或慢 30 秒起标为严重。严重阈值为 25 秒变更预算及 Agent 对未来截止时间的 60 秒上界留出余量，仅用于提示，不改变任何任务校验。
  - 死会话清理：`Gateway.Execute` 向会话发送帧失败（底层传输已断，典型报错 `transport is closing`）时，网关立即把该会话从 sessions 摘除（`dropSession`，同 ID 新连接顶替时不误删）并关闭其全部 pending 管道——等待方立刻得到 `agent offline` 语义，`IsOnline` 不再对死连接误报在线；agent 侧随后自动重连重建会话。

前置校验全部通过后：

1. 加载 Agent 二进制（见下节"二进制来源选择"）：激活包优先，回退构建产物；无论哪种来源都做双标记校验（拒绝旧 RabbitMQ 构建产物、要求含 `DJ_AGENT_GRPC_FILE_ADDR`）。
2. 加载 Agent 安装专用模板并完成上述校验。
3. 读取系统参数 `sys.assets.agent.grpc_advertise_addr`（缺失报错）。
4. 创建 `automation_execution_job`（running）+ 每主机 `assets_agent_job`（queued，action=install_agent）+ `automation_execution_host_log`；前端跳转 `/sys/automation/logs?job_id=<automation_job_id>` 看进度。
   - install：`job_type=ansible`，params 含 credential_id；用于部署后回连的 `dj_agent_instance_name` 渲染变量取主机的 `assets_host.instance_name`（前端创建主机时必填，见 [主机身份](DJ_AGENT_ARCHITECTURE.md#2-主机身份实例名instance_name)），不再用 `host-<id>` 之类的占位标识。
   - update：`job_type=grpc`。

响应 `data` 携带 `agent_package` 字段，供前端展示本次使用的包来源：

```json
{
  "automation_job_id": 123,
  "jobs": [{"job_id": "...", "host_id": 1}],
  "agent_package": {"source": "uploaded", "sha256": "<64位hex>"}
}
```

`source` 取值 `uploaded`（已上传激活包）或 `build`（本机构建产物）。

agent 二进制自身内嵌版本元数据（`dj_agent/internal/buildinfo`，源码默认 `dev`/`none`，Makefile 构建时经 `-ldflags -X` 注入 `git describe` 结果），出现在 agent 启动日志、运行时状态接口及 `dj-agent --version`（`-v`）输出中。gRPC `Hello` 握手帧携带 `version`，autoadmin 网关校验通过后写入 `assets_hostsystem.agent_version`，因此安装/更新重启后主机列表版本即自动刷新；上传包管理已删除版本号概念，该内嵌版本不参与包管理与服务端来源判定。

### 二进制来源选择（`loadAgentBinary`，agent_update.go）

1. 优先查 `agent_package` 表中 `is_active=1` 的记录，从 mediaRoot + `file` 读取二进制并校验 sha256 与记录一致；激活包存在但文件缺失 / sha256 不匹配 / 标记校验失败时**直接报错，不静默回退**——操作者显式激活的包损坏应暴露问题。
2. 无激活包记录时回退历史行为：读取 `../dj_agent/bin/dj-agent` 并做双标记校验。

### dj-agent 安装包管理（`agent_package` 表 + agent_package.go）

- 存储：文件落盘 `<mediaRoot>/agent_packages/default/dj-agent`（mediaRoot 解析与 monitor 软件包相同，默认 autoadmin 工作目录下的 `media/` 取绝对路径；Django 后端废弃后媒体根已从 Django MEDIA_ROOT 迁出）；单槽位"当前包"语义，存储目录与 DB `version` 列固定 `default`（历史遗留列，不对外暴露）；记录含 `file`（相对 mediaRoot 路径）/`sha256`/`size_bytes`/`is_active`/`create_time`（迁移 `000013_agent_package`）。
- API（均挂 `Authenticate + RequirePermission("assets:hosts:update")`，与 `/api/agent/install` 相同中间件链）：
  - `GET /api/agent/packages/`：查询当前包，响应直接是包对象 `{id,file,sha256,size_bytes,is_active,create_time}`，无包时为空对象（非列表）。
  - `GET /api/agent/packages/download/`：下载当前包二进制（`Content-Disposition: attachment; filename="dj-agent"`）；未上传或文件缺失返回 404 业务错误；路径限制在 mediaRoot 内防目录穿越。
  - `POST /api/agent/packages/upload/`：multipart 上传，字段仅 `file`（二进制）。校验 ≤200MiB 与双字节标记；`sha256` 服务端计算；重复上传覆盖文件并更新记录；上传成功即在事务内独占激活。
  - `POST /api/agent/packages/batch-delete/`：body `{"ids":[...]}`，响应 `{"count":n,"results":[{"id","code","ok","message"}]}`；存在失败时顶层业务码非 200（删除当前包传 `ids:[id]`）；删除记录时同步删除磁盘文件（路径限制在 mediaRoot 内，防目录穿越）。
  - `POST /api/agent/packages/:id/activate/`：历史保留接口；单包语义下上传即激活，前端不再使用。
- 上传/激活包的校验标记与构建产物完全一致（`validateAgentBinary` 共用）。

### 前端交互（fronted）

- **API 层**：`fronted/src/api/assets/agentPackage.js` 封装 `listAgentPackages()`、`uploadAgentPackage(file)`（FormData，走 `requestUtil.fileUpload`）、`downloadAgentPackage()`（blob，走 `requestUtil.download`）、`batchDeleteAgentPackages(ids)`（唯一批删接口，单删传 `ids:[id]`，遵循项目删除约定）。
- **主机列表"批量管理 Agent"弹窗**（`fronted/src/views/assets/host/index.vue`）：顶部展示当前包状态（sha256 前 12 位 / 大小 / 上传时间）；列表接口拉取失败不阻塞安装/更新流程。无包时显示警示：将回退使用服务端构建产物 `dj_agent/bin/dj-agent`（路径依赖部署目录，不可靠）。
- **"Agent 包管理"弹窗**：两个入口——主机列表工具栏"Agent 包"按钮（**无需选择主机**，纯包管理场景）与"批量管理 Agent"弹窗内的"Agent 包管理"链接，打开同一弹窗。单包语义：无表格列表，直接用 descriptions 展示当前包（状态/sha256/大小/上传时间），三个操作——上传（有包时文案"重新上传（覆盖）"，点击后由隐藏的 `<input type="file">` 直接唤起系统文件选择，选中即上传覆盖，不再弹出二次上传弹窗）、下载（blob 按统一鉴权拉取，落盘文件名 `dj-agent`）、删除（`openDeleteConfirm` 二次确认，按 sha256 标识，走批删接口）。
- **提交反馈**：`POST /api/agent/install` 响应携带 `agent_package` 时，成功提示追加来源——`uploaded` 显示"（包：uploaded，sha256 xxx）"，`build` 显示"（包：构建产物）"；响应无该字段时（旧后端）保持原提示不变。

### install 链路（SSH + Ansible 引导，`agent_install.go`）

多主机并发执行（每主机一个 goroutine），单台流程：

1. 取主机 `instance_name` 作为 agent 身份；实例名为空直接判该主机失败（提示在主机列表补填实例名），不再有占位或 IP 派生兜底。按主机 IP 与对外地址计算 gRPC 地址（同机走 `127.0.0.1`）。
2. 建临时目录，写 inventory（JSON 格式）：
   - 密码凭证：解密后写入 `ansible_password`；SSH Key 凭证：解密后写私钥文件（0600）+ `ansible_ssh_private_key_file`。
   - 每个 host 变量都写 `ansible_ssh_common_args=-o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=<临时目录>/known_hosts`。**仅 install 链路需要**：密码认证走 sshpass 无法交互确认未知主机指纹，否则报 "Using a SSH password instead of a key is not possible because Host Key checking is enabled"；update 走 gRPC，不经过 ansible/SSH。
   - 非 root 用户自动加 sudo become（含 become_password）。凭证解密失败/为空 → 该主机失败。
3. 写入二进制副本（0755）与模板内容 playbook，执行 `ansible-playbook -i inventory --timeout 10 -e dj_agent_binary_source/... -e dj_agent_instance_name=<instance_name>`，超时 300 秒（进程组 SIGKILL）。命令统一由 `internal/automation/ansiblecmd.CommandContext` 构造（见下）。
4. stdout 每秒流式回写 `assets_agent_job.stdout` 与 host log。
5. 结束判定：exit code ≠ 0 或 recap 的 failed/unreachable > 0 → 失败；成功后按实例名轮询 `gateway.IsOnline(instance_name)` 最多 10 秒确认 agent 回连 gRPC，未回连仍判失败。
6. 不回填任何主机标识：主机身份只有实例名，安装流程不改写 `assets_host`（实例名由创建主机时保证）。
7. 超时：状态 `timeout`、exit 124。全部主机结束后汇总更新 automation job 的 status/result_summary。

#### Ansible 运行方式（构建开关，2026-09-17）

`ansible-playbook` 的执行统一走 `internal/automation/ansiblecmd`，按构建标签分两个变体：

| 变体 | 构建 | 运行时依赖 | 产物 |
|---|---|---|---|
| 宿主 | `make build ANSIBLE_EMBED=` | 部署机自带 Python + `ansible-playbook`（PATH 查找） | 约 30MB |
| 内嵌（默认） | `make ansible-embed && make build` | 无（自带 CPython + ansible-core） | 约 74MB |

内嵌变体（`-tags embedansible`）：把 CPython 3.11 与 `requirements.txt` 钉的 `ansible-core==2.16.14`（及依赖）经 `go:embed` 打进二进制，首次运行解压到临时目录（约 1s，之后走内容哈希缓存）。ansible 路径通过嵌入 Python 的 `.pth` 注入，**不设 `PYTHONHOME/PYTHONPATH`**，避免被 Ansible 的 local 连接继承而污染目标端 Python；同时用自带的空 `ansible.cfg` 屏蔽部署机的 `/etc/ansible/ansible.cfg`。

为什么钉 2.16：ansible-core **2.17 起要求目标机 Python ≥3.7**，老目标机（如 CentOS 7 的 Python 3.6）会因 `module_utils/basic.py` 的 `from __future__ import annotations` 报 SyntaxError；2.16 是最后支持目标机 3.6 的版本。嵌入数据由 `make ansible-embed` 生成（不入库，见 `.gitignore`），改用 `requirements.txt` 里的版本后需重跑。

> ⚠️ `ansible-core` 是 **GPL-3.0-or-later**，随二进制分发（尤其内嵌变体）需评估许可证义务。

### update 链路（gRPC 在线自更新，`agent_update.go`）

多主机顺序执行，单台流程：

1. 经 gRPC 文件通道把新二进制推到主机 `/var/lib/dj-agent/update/dj-agent.new`。
2. 下发 `apply_agent_update` 动作，参数为两个**文件内容**（非 playbook 本身）：
   - `env_content`：模板中 `config.env` 的 copy content 渲染 `{{ dj_agent_instance_name }}` / `{{ dj_agent_grpc_addr }}` 后的结果（实例名取主机 `instance_name`）。
   - `unit_content`：模板中 `dj-agent.service` 的 copy content。
3. agent 侧自替换二进制、重写配置与 unit 并重启；服务端轮询重连最多 15 秒作为最终结论。
4. 全部主机结束后汇总更新 automation job。

### 失败语义（两条链路一致）

- 任何步骤失败都落库（job/host log 状态 failed + error_message），不静默假成功。
- 模板缺失、解析失败或缺少 config.env / dj-agent.service 的 copy 任务：入口直接 400，任务不会创建。
- update 不自动回退到 install（避免两条链路交叉导致状态难排查）。
