package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/api"
	"autoadmin/internal/api/router"
	"autoadmin/internal/automation"
	"autoadmin/internal/buildinfo"
	"autoadmin/internal/config"
	"autoadmin/internal/identity"
	"autoadmin/internal/messaging/rabbitmq"
	"autoadmin/internal/platform/database"
	"autoadmin/internal/platform/migration"
	"autoadmin/internal/scheduler"
	"autoadmin/internal/vmalert"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

var supportedCommands = map[string]struct{}{
	"api":       {},
	"migrate":   {},
	"scheduler": {},
	"worker":    {},
	"vmalert":   {},
}

// Run dispatches independently deployable process roles from one binary.
func Run(args []string) error {
	// migrate 子命令分别处理 schema 脏标记修复与显式头像数据导入。
	forced := false
	importAvatars := false
	var forceVersion int64
	switch {
	case len(args) == 1:
	case len(args) == 2 && args[0] == "migrate" && args[1] == "avatars":
		importAvatars = true
	case len(args) == 3 && args[0] == "migrate" && args[1] == "force":
		parsed, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil || parsed < 0 {
			return fmt.Errorf("migrate force 需要一个非负整数版本号，收到 %q", args[2])
		}
		forced, forceVersion = true, parsed
	default:
		return fmt.Errorf("usage: autoadmin <api|scheduler|worker|vmalert|migrate> 或 autoadmin migrate force <version> 或 autoadmin migrate avatars")
	}
	if _, ok := supportedCommands[args[0]]; !ok {
		return fmt.Errorf("unknown command %q", args[0])
	}
	slog.Info("autoadmin starting", "version", buildinfo.Version, "role", args[0])
	configuration, err := config.Load()
	if err != nil {
		return err
	}
	validationCommand := args[0]
	if importAvatars {
		// 头像数据导入使用正常业务连接；不依赖 schema 迁移专用 URL 或 API/RabbitMQ 配置。
		validationCommand = "avatar-import"
	}
	if err := configuration.Validate(validationCommand); err != nil {
		return err
	}

	switch args[0] {
	case "vmalert":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return vmalert.Run(ctx)
	case "api":
		return runAPI(configuration)
	case "migrate":
		if importAvatars {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			pool, err := openDatabase(ctx, configuration)
			if err != nil {
				return err
			}
			defer pool.Close()
			return identity.ImportDiskAvatars(ctx, pool, "media")
		}
		if forced {
			return migration.Force(configuration.MigrationSource, configuration.MigrationDBURL, forceVersion)
		}
		return migration.Up(configuration.MigrationSource, configuration.MigrationDBURL)
	case "scheduler":
		return runScheduler(configuration)
	case "worker":
		return runWorker(configuration)
	default:
		return fmt.Errorf("command %q is scaffolded but not implemented", args[0])
	}
}

// openDatabase 按构建期方言打开数据库（默认 MySQL；-tags postgres 走 PostgreSQL）。
func openDatabase(ctx context.Context, configuration config.Config) (*sql.DB, error) {
	return database.Open(ctx, database.Configuration{
		MySQLDSN: configuration.MySQLDSN, PostgresDSN: configuration.PostgresDSN,
		MaxOpenConns: configuration.MySQLMaxOpen,
		MaxIdleConns: configuration.MySQLMaxIdle, ConnMaxLifetime: configuration.MySQLMaxLife,
	})
}

func openRabbit(configuration config.Config) (*rabbitmq.Client, error) {
	client, err := rabbitmq.Dial(configuration.RabbitMQURL)
	if err != nil {
		return nil, err
	}
	if err := client.DeclareTopology(); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func runAPI(configuration config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	databaseConnection, err := openDatabase(ctx, configuration)
	if err != nil {
		return err
	}
	defer databaseConnection.Close()
	rabbitClient, err := openRabbit(configuration)
	if err != nil {
		return err
	}
	defer rabbitClient.Close()

	tokens := identity.NewTokenManager(configuration.JWTSecret, configuration.JWTExpiration)
	// 过渡期默认放行 agent 连接（AGENT_GRPC_AUTH_MODE=open），后续切换 mTLS 时这个口整体移除；
	// token 模式保留 sys_agent_token 校验能力，便于灰度回切。
	var agentValidator func(string, string) bool
	if configuration.AgentGRPCAuthMode == "token" {
		agentValidator = newAgentTokenValidator(databaseConnection)
	}
	agentGateway := agent.NewGateway(agentValidator, newAgentHelloRecorder(databaseConnection))
	server, err := api.NewServerWithGateway(configuration.HTTPAddress, databaseConnection, tokens, configuration.CORSOrigins, rabbitClient, configuration.AssetsCredentialEncryptionKey, configuration.JWTSecret, agentGateway, router.LogBatchOptions{
		InstallConcurrency: configuration.LogBatchInstallConcurrency,
		ApplyConcurrency:   configuration.LogBatchApplyConcurrency,
		Prefetch:           configuration.LogBatchPrefetch,
		Budget:             configuration.LogBatchBudget,
	})
	if err != nil {
		return err
	}
	var grpcListener net.Listener
	if configuration.AgentGRPCAddress != "" {
		grpcListener, err = net.Listen("tcp", configuration.AgentGRPCAddress)
		if err != nil {
			return fmt.Errorf("listen Agent gRPC: %w", err)
		}
		defer grpcListener.Close()
	}
	errChannel := make(chan error, 3) // Each listener and the queue consumer can report once.
	if err := server.StartAgentJobs(ctx); err != nil {
		return err
	}
	go func() { errChannel <- server.Run() }()
	// 日志采集批量动作的队列由 api 角色消费：这些作业要通过 agent gRPC 会话在主机上执行，
	// 而会话表在本进程（见 rabbitmq.LogCollectRoute）。定时清理不走队列。
	//
	// 只在"非停机期间的失败"上报错：停机（ctx 已取消）时消费者的返回是正常收工，
	// 报上去会让一次干净的 SIGTERM 变成失败退出（systemd 的 Restart=on-failure 会因此重启服务）。
	go func() {
		consumeErr := server.ConsumeQueues(ctx, rabbitClient)
		if consumeErr == nil || ctx.Err() != nil {
			return
		}
		errChannel <- fmt.Errorf("consume job queues: %w", consumeErr)
	}()
	var grpcServer *grpc.Server
	if grpcListener != nil {
		// Agent 客户端每 30s 发一次 keepalive ping（PermitWithoutStream），gRPC 服务端默认
		// EnforcementPolicy 的 MinTime=5m 会把这种高频 ping 判为 too_many_pings 并 GOAWAY，
		// 表现为 agent 每约 90s 被断开重连一次（基线/巡检恰好撞在断开窗口就误报离线）。
		// 放宽到接受 15s 以上的 ping，并允许无活跃 stream 时 ping；同时由服务端每 60s 探测死连接。
		grpcServer = grpc.NewServer(
			grpc.KeepaliveParams(keepalive.ServerParameters{
				Time:    60 * time.Second,
				Timeout: 20 * time.Second,
			}),
			grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
				MinTime:             15 * time.Second,
				PermitWithoutStream: true,
			}),
		)
		agentGateway.Register(grpcServer)
		go func() {
			if serveErr := grpcServer.Serve(grpcListener); serveErr != nil {
				errChannel <- fmt.Errorf("serve Agent gRPC: %w", serveErr)
			}
		}()
	}

	var runErr error
	select {
	case runErr = <-errChannel:
	case <-ctx.Done():
	}
	stop()
	shutdownContext, cancel := context.WithTimeout(context.Background(), configuration.ShutdownTimeout)
	defer cancel()

	httpDone := make(chan error, 1)
	go func() { httpDone <- server.Shutdown(shutdownContext) }()
	// Keep the Agent transport available during the shared shutdown budget.
	if err := server.ShutdownAgentJobs(shutdownContext); err != nil {
		slog.Warn("Agent job drain interrupted; recover unfinished work on restart", "error", err)
	}
	if grpcServer != nil {
		// Agent streams reconnect automatically; GracefulStop would wait for all streams.
		grpcServer.Stop()
	}
	return errors.Join(runErr, <-httpDone)
}

func newAgentTokenValidator(databaseConnection *sql.DB) func(string, string) bool {
	return func(agentID, token string) bool {
		if strings.TrimSpace(agentID) == "" || strings.TrimSpace(token) == "" {
			return false
		}
		rows, err := databaseConnection.Query(`
			SELECT token_hash
			FROM sys_agent_token
			WHERE bind_mode = 'agent'
			  AND api_id = 'global'
			  AND is_active = TRUE
			  AND (expires_at IS NULL OR expires_at > UTC_TIMESTAMP(6))`)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var encoded string
			if rows.Scan(&encoded) == nil && identity.VerifyPassword(encoded, token) {
				return true
			}
		}
		return false
	}
}

// newAgentHelloRecorder 在 agent 握手成功时把版本与在线状态落库：Hello.version 为
// 构建期注入的版本号，agent 安装/更新重启后即刷新，无需等待按需 get_host_info 采集。
// 仅更新已有记录；instance_name 未匹配到主机时跳过，失败只记日志，不阻断会话。
//
// dj-agent 上报 instance_name（= DJ_AGENT_INSTANCE_NAME = assets_host.instance_name）
// 作为 gRPC 会话标识，backend 按该列匹配主机行；主机没有独立的 agent_id 列。
func newAgentHelloRecorder(databaseConnection *sql.DB) func(instanceName, version string) {
	return func(instanceName, version string) {
		if strings.TrimSpace(instanceName) == "" {
			return
		}
		result, err := databaseConnection.Exec(`
			UPDATE assets_host
			SET agent_online = TRUE, agent_online_time = UTC_TIMESTAMP(6), update_time = UTC_TIMESTAMP(6)
			WHERE instance_name = ?`, instanceName)
		if err != nil {
			slog.Warn("agent hello: update host online failed", "instance_name", instanceName, "err", err)
			return
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			slog.Warn("agent hello: no host bound to instance_name", "instance_name", instanceName)
			return
		}
		if strings.TrimSpace(version) == "" {
			return
		}
		if _, err = databaseConnection.Exec(`
			UPDATE assets_hostsystem hs
			JOIN assets_host h ON h.id = hs.host_id
			SET hs.agent_version = ?, hs.update_time = UTC_TIMESTAMP(6)
			WHERE h.instance_name = ?`, version, instanceName); err != nil {
			slog.Warn("agent hello: update agent_version failed", "instance_name", instanceName, "version", version, "err", err)
		}
	}
}

func runScheduler(configuration config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	databaseConnection, err := openDatabase(ctx, configuration)
	if err != nil {
		return err
	}
	defer databaseConnection.Close()
	repository := scheduler.NewRepository(databaseConnection)
	manager := scheduler.NewManager(repository)
	runErr := manager.Run(ctx)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), configuration.ShutdownTimeout)
	defer cancel()
	return errors.Join(runErr, manager.Shutdown(shutdownCtx))
}

func runWorker(configuration config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	databaseConnection, err := openDatabase(ctx, configuration)
	if err != nil {
		return err
	}
	defer databaseConnection.Close()
	// Retain the maintenance role: removing scheduled-task MQ consumption must not
	// remove automation's stale-job reconciliation.
	automation.StartStaleJobReaper(ctx, databaseConnection)
	<-ctx.Done()
	return nil
}
