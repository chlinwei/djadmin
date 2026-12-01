# autoadmin

The Go backend of djadmin (`autoadmin`). It serves the Vue frontend's existing API contract over the migrated MySQL schema; the data access layer also targets PostgreSQL as a second dialect (see [SQL_DESIGN](../docs/architecture/SQL_DESIGN.md)). The Django implementation has been fully retired and removed from the repository — historical docs live in [docs/archive/](../docs/archive/).

## Stack

- Go 1.27.0
- Gin v1.12.0
- sqlc — generation **must** use v1.30.0 (`go.mod` pins the tool at v1.31.1, which silently changes generated params; the Makefile guards the version). See SQL_DESIGN §5.1
- go-sql-driver/mysql v1.10.0 (default build)
- jackc/pgx v5 (`-tags postgres` build)
- robfig/cron v3.0.1
- RabbitMQ 4.3.5 with amqp091-go v1.14.0
- golang-migrate v4.19.1
- `log/slog` for structured logging

All builds and tests must use the Makefile. It exports `CGO_ENABLED=0`, and the command package contains a build guard that intentionally fails when CGO is enabled.

## Build and run

```bash
# ---- default build: MySQL (behaviour identical to before the dialect work) ----
make test                     # go test ./...
make vet                      # go vet ./...
make build                    # -> bin/autoadmin

# ---- PostgreSQL variant: queries use the PG artifacts, connection uses pgx ----
make build-postgres           # go build -tags postgres -> bin/autoadmin-postgres
make vet-postgres             # go vet -tags postgres ./...
go test -tags postgres ./...  # run the full suite for this variant too

# ---- SQL generation pipeline (order matters; see SQL_DESIGN §4.6) ----
make derive                   # db/queries/mysql -> db/queries/postgres (never edit the PG side)
make generate SQLC=~/go/bin/sqlc   # both sqlc artifacts; requires sqlc v1.30.0
make facade                   # rebuild the dialect facade (must run after make generate)

# ---- run (one binary, five roles) ----
./bin/autoadmin api           # HTTP :9000 + agent gRPC :9001 + 日志采集批量作业队列
./bin/autoadmin scheduler     # 数据库持久化调度 + 有界执行池直接清理，无需 RabbitMQ
./bin/autoadmin worker        # 自动化失联作业对账维护，无需 RabbitMQ
./bin/autoadmin vmalert       # 独立规则评估器托管，无需数据库或 RabbitMQ
./bin/autoadmin migrate       # applies db/migrations/<dialect> up migrations
./bin/autoadmin migrate force 34   # 迁移失败后清脏标记（只改版本表，不动 schema）
./bin/autoadmin --version     # or -v
```

迁移在真库上失败时（例如某个 `ALTER` 被外键挡住）：golang-migrate 会把版本表写成
`(version=N, dirty=1)` 并从此拒绝执行。DDL 失败那一步通常没有落库，所以处理顺序是
**改好迁移文件 → `migrate force <失败前的版本号>` → 再 `migrate`**。`force` 只改版本号，
置错会让迁移链与库内实际结构错位，不确定时先核对 `schema_migrations` 与库内结构。

RabbitMQ 仅用于 `autoadmin.logcollect.execute` 日志采集批量动作，由 **api 角色消费**，
因为 agent gRPC 会话只存在于 api 进程，并发/预算由 `LOG_BATCH_*` 控制。
定时清理与“立即执行”通过数据库记录认领，由 scheduler 直接执行，不再发布或消费
`autoadmin.job.execute`。`worker` 保留自动化失联作业对账，不再消费定时任务。
`RABBITMQ_URL` 仅为 api 必填；scheduler/worker 只需数据库连接。

持久化调度切换必须先停止旧 scheduler、暂停手动触发，等待旧 worker 完成并排空旧定时队列，
再停止旧 worker，执行迁移并部署新进程；禁止新旧调度器混跑。
调度策略、数据库迁移及验证步骤见 [定时任务架构](../docs/architecture/SCHEDULER_ARCHITECTURE.md)。

Environment: the default build reads `MYSQL_DSN`; the `-tags postgres` build reads `POSTGRES_DSN` (pgx DSN, must carry `TimeZone=UTC`). `MIGRATION_DATABASE_URL` / `MIGRATION_SOURCE_URL` are used by the `migrate` role. Configuration is not read from dotenv files — export it (`set -a; . ./config.env; set +a`) or inject it from the deployment environment.

Note: `db/migrations/postgres/` holds the PostgreSQL translation of every MySQL migration (same file names and version numbers; see SQL_DESIGN §4.7). The `migrate` role registers the driver matching the build: `!postgres` → `migrate/v4/database/mysql`, `-tags postgres` → `migrate/v4/database/pgx/v5`. **The PG variant's `MIGRATION_DATABASE_URL` must use the `pgx5://` scheme** (golang-migrate dispatches by scheme), e.g. `pgx5://user:pass@host:5432/djadmin?sslmode=disable`; `MIGRATION_SOURCE_URL` then points at `file://db/migrations/postgres`.

**Both tags must be built and tested in CI**: the PostgreSQL adapters are hand-written, so a new divergence between the two artifacts only surfaces when the `postgres` tag is compiled (see SQL_DESIGN §4.8).

## vmalert

1. 应用当前数据库迁移（含 `000075`）。API 与评估器从同一个 `autoadmin` 工作目录启动时，默认使用与 `media` 同级的
   `./vmalert`。首次上传或启动托管进程时自动创建目录，前提是服务账号能写入父目录。两个进程应使用同一非 root 服务账号。
   若工作目录不同、不可写或需要固定挂载，给两个进程配置同一个 `VMALERT_STORE_DIR` 绝对路径。不要将目录放在公开静态路径下。
   页面显示 API 实际使用的路径；已有显式配置不会被默认值覆盖。
2. 给 API 和评估器配置相同的 `VMALERT_NOTIFIER_TOKEN_FILE`。token 文件至少 32 字节，
   不提交到仓库。机器路由跨主机时使用可信的 HTTPS；vmalert 读端口仅在私网开放。
3. API 配置 `VMALERT_READ_URL`；评估器配置 `VMALERT_LISTEN_ADDR`、完整的 `VMALERT_RULE_URL` 和 `VMALERT_NOTIFIER_URL`。
   Prometheus 地址统一在「参数设置」维护（`monitor.prometheus.base_url`）。托管进程启动时通过鉴权规则源读取地址；
   修改地址后重启托管进程生效，无需重新发布。更新部署时先更新并重启 API，再更新并重启托管进程；旧的 `VMALERT_DATASOURCE_URL` 不再使用。
   通知地址以 `/monitor/vmalert` 结尾，vmalert 自动追加 `/api/v2/alerts`。参见
   [环境变量示例](config.example.env)。
4. 启动 API 和单实例 `./bin/autoadmin vmalert`。从「智能监控 → vmalert 评估器」上传官方 `vmutils` 归档并显式启用，
   等评估器运行后到「告警规则」发布已保存的规则；评估器规则接口不可用时，API 会拒绝发布且不创建新版本。
   压缩包上限为 192 MiB，解包上限为 512 MiB，单个 `vmalert-prod` 上限为 64 MiB。
   SHA-256 用于标识二进制和检查存储完整性，不验证来源。只上传从可信官方渠道取得的安装包，只向可信运维人员授予上传及启用权限。
   如果 API 前有反向代理，上传路由需允许 193 MiB 的 multipart 请求（含表单开销）。
   若提示存储配置或写入失败，检查 API 进程实际加载的 `VMALERT_STORE_DIR`、目录权限及可用空间；
   API 日志保留底层错误。
   编辑规则时的 `-dryRun` 校验通过存储目录下的私有 `validate.sock` 发送给托管角色；
   API 与托管角色需在同一主机、可访问同一个 socket（默认仅托管服务用户可访问）。此校验不执行实时指标查询。
   重载不是同步操作：托管角色轮询规则源并原子替换本地 YAML，
   vmalert 周期检查文件；刷新页面核对「运行中」和规则「已加载」，再验证当前告警和历史记录。

关闭托管角色会终止 vmalert；重启时使用持久化选择的二进制。选配兼容的 `VMALERT_REMOTE_WRITE_URL`
和 `VMALERT_REMOTE_READ_URL` 可以存取评估状态；默认不保证重启恢复 `for` 状态，也不补算停机期间的评估。
停止评估不等于告警恢复。Prometheus 仍提供指标，不需要 Alertmanager 进程。

## Version

`internal/buildinfo` 定义 `Version`（源码默认 `dev`），构建时由 Makefile 经 `-ldflags -X` 注入。`VERSION` 缺省用 `git describe --tags --always --dirty`（git 不可用则 `dev`），也可显式指定：

```bash
make build VERSION=v1.2.3
```

版本出现在 `--version` 输出及各角色启动日志中。裸 `make build` 时的取值规则与 dj-agent 一致：标签干净 → `v1.0.0`；有未提交改动追加 `-dirty`；无标签 → 短 commit。

Only the API bootstrap and infrastructure adapters are wired in the initial skeleton. Scheduler definitions, worker dispatch and migrations are intentionally enabled domain by domain after the schema baseline is generated.

## Layout

```text
cmd/autoadmin/                   process entry point and CGO guard
internal/api/                    Gin server, routing and response envelope
internal/app/                    role composition and lifecycle
internal/config/                 environment configuration
internal/modules/                Django-to-Go domain catalog
internal/platform/database/      database pool, query derivation, dialect facade and generated sqlc
  derive/                        query derivation + facade generator + drift tests (make derive / facade)
  generated/                     dialect facade (fixed path imported by app code; dialect_mysql.go /
                                 dialect_postgres.go are generated, *_adapters.go is hand-written)
  generated/mysql/               MySQL sqlc output (default build)
  generated/postgres/            PostgreSQL sqlc output (-tags postgres)
internal/messaging/rabbitmq/     durable topology, publisher and consumer
internal/scheduler/              durable database scheduling and direct cleanup execution
internal/automation/ansiblecmd/  ansible-playbook command resolution
sqlc.yaml                        sqlc config: both dialects (make generate emits both)
db/schema/<dialect>/             schema baseline consumed by sqlc, one per dialect
db/queries/mysql/                the single hand-maintained source of queries
db/queries/postgres/             derived from db/queries/mysql (do not edit by hand)
db/migrations/mysql/             post-baseline migrations (000001…000022, up/down per version)
db/migrations/postgres/          same 44 file names/versions, translated for PostgreSQL (hand-maintained)
```

The full SQL tree — which directory is hand-maintained, which is a generated artifact, and the required order of the `derive` / `generate` / `facade` steps — is in [SQL_DESIGN §4.6](../docs/architecture/SQL_DESIGN.md).

Use `config.example.env` as the local environment template and provide real credentials outside Git. The application does not load dotenv files itself.

功能与架构统一从 [文档中心](../docs/README.md) 按业务域查阅；API 契约和错误分层统一见
[开发与设计约定](../docs/architecture/CONVENTIONS.md#api-contract)，模块目录不再维护重复版本。
旧重写方案保留在 [历史归档](../docs/archive/)，不作为当前实现依据。
