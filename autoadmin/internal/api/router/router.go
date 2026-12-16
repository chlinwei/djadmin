package router

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/assets"
	"autoadmin/internal/audit"
	"autoadmin/internal/automation"
	"autoadmin/internal/baseline"
	"autoadmin/internal/home"
	"autoadmin/internal/identity"
	"autoadmin/internal/inspection"
	"autoadmin/internal/job"
	"autoadmin/internal/linuxaudit"
	"autoadmin/internal/logcollect"
	"autoadmin/internal/messaging/rabbitmq"
	"autoadmin/internal/monitor"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/rbac"
	"autoadmin/internal/scheduler"
	"autoadmin/internal/sysconfig"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

// LogBatchPublisher 是日志采集批量作业需要的投递能力：只用到"向采集队列投递一条消息"。
// 用窄接口而不是具体客户端类型，装配方给不出投递能力时（如未接队列的进程）批量执行器
// 依然能构造，只是批量接口会明确报错。
type LogBatchPublisher interface {
	PublishLogCollect(ctx context.Context, message job.Message) error
}

// LogBatchOptions 是日志采集批量动作的执行规模，由角色装配方（app）从配置注入。
// 放在这里而不是直接读环境变量：并发上限属于部署参数，配置集中在 internal/config。
type LogBatchOptions struct {
	InstallConcurrency int
	ApplyConcurrency   int
	Prefetch           int
	Budget             time.Duration
}

// New 只返回 HTTP 引擎（历史签名，供不消费队列的调用方使用）。
func New(database *sql.DB, tokens *identity.TokenManager, allowedOrigins []string, batchPublisher LogBatchPublisher, credentialEncryptionKey, djangoSecret string) (*gin.Engine, error) {
	engine, _, _, err := NewWithGateway(database, tokens, allowedOrigins, batchPublisher, credentialEncryptionKey, djangoSecret, nil, LogBatchOptions{})
	return engine, err
}

// NewWithGateway 装配 HTTP 路由，并返回本进程需要消费的队列消费者。
//
// 第二个返回值是「日志采集批量作业」的消费者：这类作业要通过 agent gRPC 会话执行，
// 会话只存在于跑 api 角色的进程里，所以必须由 api 角色消费（见 rabbitmq.LogCollectRoute）。
// batchOptions 的零值字段用 logcollect 的缺省规模（0 视为未配置）。
func NewWithGateway(database *sql.DB, tokens *identity.TokenManager, allowedOrigins []string, batchPublisher LogBatchPublisher, credentialEncryptionKey, djangoSecret string, gateway *agent.Gateway, batchOptions LogBatchOptions) (*gin.Engine, rabbitmq.Consumer, *AgentJobs, error) {
	engine := gin.New()
	// Ant Design uploads add X-Requested-With automatically; allow it in preflight without changing origins or permissions.
	engine.Use(cors.New(cors.Config{
		AllowOrigins:  allowedOrigins,
		AllowMethods:  []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowHeaders:  []string{"Authorization", "Content-Type", "Accept", "Range", "X-Requested-With"},
		ExposeHeaders: []string{"Content-Disposition", "Content-Length", "Content-Range", "Accept-Ranges"},
		MaxAge:        12 * time.Hour,
	}), gin.LoggerWithConfig(gin.LoggerConfig{SkipQueryString: true}))
	auditRepository := audit.NewRepository(database)
	// Audit wraps Recovery so authenticated panics are persisted as completed 500 operations.
	engine.Use(audit.Capture(auditRepository), gin.Recovery())

	engine.GET("/health/live", func(context *gin.Context) {
		response.Success(context, gin.H{"status": "ok"})
	})
	engine.GET("/health/ready", readiness(database))

	mediaRoot, err := filepath.Abs("media")
	if err != nil {
		return nil, nil, nil, err
	}
	identityRepository := identity.NewRepository(database)
	identityHandler := identity.NewHandler(identity.NewService(identityRepository, tokens))
	// 头像保留公共图片 URL 但只读数据库；其他 media 文件仍由原目录提供，避免影响软件包下载。
	engine.GET("/media/*filepath", identityHandler.ServeMedia(mediaRoot))
	engine.HEAD("/media/*filepath", identityHandler.ServeMedia(mediaRoot))
	apiTokenHandler := identity.NewAPITokenHandler(db.New(database))
	engine.POST("/sys/login", identityHandler.Login)
	engine.GET("/sys/users/current/", middleware.Authenticate(tokens), identityHandler.Current)
	engine.GET("/sys/home/overview/", middleware.Authenticate(tokens), home.NewHandler(db.New(database)).Overview)
	engine.GET(
		"/sys/users/",
		middleware.Authenticate(tokens),
		middleware.RequirePermission("system:users:view"),
		identityHandler.ListUsers,
	)
	engine.POST("/user/changeAvatar", middleware.Authenticate(tokens), identityHandler.ChangeAvatar)
	apiTokens := engine.Group("/sys/usercenter", middleware.Authenticate(tokens))
	// 自助资料修改只依赖登录身份；handler 只写当前用户的手机号和时区，管理员接口仍独立鉴权。
	apiTokens.POST("/updateUserInfo/", identityHandler.UpdateUserInfo)
	apiTokens.POST("/updateUserPassword/", identityHandler.UpdateUserPassword)
	apiTokens.GET("/alertMediaBindings/", identityHandler.AlertMediaBindings)
	apiTokens.POST("/updateAlertMediaBindings/", identityHandler.UpdateAlertMediaBindings)
	apiTokens.PATCH("/alertMediaBindings/:id/", identityHandler.UpdateOwnAlertMediaBindingEnabled)
	apiTokens.GET("/apiTokens/", middleware.RequirePermission("system:api_token:view"), apiTokenHandler.List)
	apiTokens.POST("/createApiToken/", middleware.RequirePermission("system:api_token:create"), apiTokenHandler.Create)
	apiTokens.POST("/rotateApiToken/", middleware.RequirePermission("system:api_token:rotate"), apiTokenHandler.Rotate)
	apiTokens.POST("/disableApiToken/", middleware.RequirePermission("system:api_token:disable"), apiTokenHandler.Disable)
	apiTokens.POST("/deleteApiToken/", middleware.RequirePermission("system:api_token:delete"), apiTokenHandler.Delete)
	// Shell 类模板校验依赖 shellcheck：平台上传的二进制落在 <media>/shellcheck（离线内网就绪通道），
	// 服务器 PATH 安装的作为兜底（解析顺序见 automation.shellcheckBinaryPath）。
	playbookHandler := automation.NewHandler(database, gateway, filepath.Join(mediaRoot, "shellcheck"))
	playbooks := engine.Group("/sys/automation/playbooks", middleware.Authenticate(tokens))
	playbooks.GET("/", middleware.RequirePermission("automation:playbooks:view"), playbookHandler.List)
	playbooks.POST("/validate/", middleware.RequirePermission("automation:playbooks:view"), playbookHandler.Validate)
	// Inventory 范围查看也需要这些纯查询数据，不得要求用户拥有作业执行权限。
	playbooks.GET("/host-options/", middleware.RequirePermission("automation:inventory:view"), playbookHandler.HostOptions)
	playbooks.GET("/group-tree/", middleware.RequirePermission("automation:inventory:view"), playbookHandler.GroupTree)
	// shellcheck 组件管理：上传/状态/删除，权限沿用模板管理（能建模板的人就能维护该组件）。
	shellcheck := engine.Group("/sys/automation/shellcheck", middleware.Authenticate(tokens))
	shellcheck.GET("/binary/", middleware.RequirePermission("automation:playbooks:view"), playbookHandler.ShellcheckStatus)
	shellcheck.POST("/binary/", middleware.RequirePermission("automation:playbooks:update"), playbookHandler.UploadShellcheckBinary)
	shellcheck.DELETE("/binary/", middleware.RequirePermission("automation:playbooks:update"), playbookHandler.DeleteShellcheckBinary)
	playbooks.GET("/:id/", middleware.RequirePermission("automation:playbooks:view"), playbookHandler.Get)
	playbooks.POST("/", middleware.RequirePermission("automation:playbooks:create"), playbookHandler.Create)
	playbooks.PATCH("/:id/", middleware.RequirePermission("automation:playbooks:update"), playbookHandler.Update)
	playbooks.PUT("/:id/", middleware.RequirePermission("automation:playbooks:update"), playbookHandler.Update)
	playbooks.POST("/:id/upload/", middleware.RequirePermission("automation:playbooks:update"), playbookHandler.UploadFile)
	playbooks.GET("/:id/download/", middleware.RequirePermission("automation:playbooks:view"), playbookHandler.DownloadFile)
	playbooks.POST("/batch-delete/", middleware.RequirePermission("automation:playbooks:delete"), playbookHandler.BatchDeletePlaybooks)
	automationInventories := engine.Group("/sys/automation/inventories", middleware.Authenticate(tokens))
	automationInventories.GET("/", middleware.RequirePermission("automation:inventory:view"), playbookHandler.ListInventories)
	automationInventories.POST("/", middleware.RequirePermission("automation:inventory:create"), playbookHandler.CreateInventory)
	automationInventories.GET("/:id/", middleware.RequirePermission("automation:inventory:view"), playbookHandler.GetInventory)
	automationInventories.PATCH("/:id/", middleware.RequirePermission("automation:inventory:update"), playbookHandler.UpdateInventory)
	automationInventories.PUT("/:id/", middleware.RequirePermission("automation:inventory:update"), playbookHandler.UpdateInventory)
	automationInventories.POST("/batch-delete/", middleware.RequirePermission("automation:inventory:delete"), playbookHandler.BatchDeleteInventories)
	automationInventories.GET("/:id/precheck-limit/", middleware.RequirePermission("automation:inventory:view"), playbookHandler.PrecheckInventoryLimit)
	automationTasks := engine.Group("/sys/automation/tasks", middleware.Authenticate(tokens))
	automationTasks.GET("/", middleware.RequirePermission("automation:tasks:view"), playbookHandler.ListTasks)
	automationTasks.POST("/", middleware.RequirePermission("automation:tasks:create"), playbookHandler.CreateTask)
	automationTasks.GET("/:id/", middleware.RequirePermission("automation:tasks:view"), playbookHandler.GetTask)
	automationTasks.PATCH("/:id/", middleware.RequirePermission("automation:tasks:update"), playbookHandler.UpdateTask)
	automationTasks.PUT("/:id/", middleware.RequirePermission("automation:tasks:update"), playbookHandler.UpdateTask)
	automationTasks.POST("/batch-delete/", middleware.RequirePermission("automation:tasks:delete"), playbookHandler.BatchDeleteTasks)
	automationTasks.GET("/:id/precheck/", middleware.RequirePermission("automation:jobs:create"), playbookHandler.PrecheckTask)
	automationTasks.POST("/:id/run_now/", middleware.RequirePermission("automation:jobs:create"), playbookHandler.RunTaskNow)
	automationJobs := engine.Group("/sys/automation/jobs", middleware.Authenticate(tokens))
	automationJobs.GET("/", middleware.RequirePermission("automation:jobs:view"), playbookHandler.ListJobs)
	automationJobs.GET("/:id/", middleware.RequirePermission("automation:jobs:view"), playbookHandler.GetJob)
	automationJobs.GET("/:id/log/", middleware.RequirePermission("automation:jobs:view"), playbookHandler.JobLog)
	automationJobs.GET("/:id/events/", middleware.RequirePermission("automation:jobs:view"), playbookHandler.JobEvents)
	automationJobs.GET("/:id/status-summary/", middleware.RequirePermission("automation:jobs:view"), playbookHandler.JobStatusSummary)
	automationJobs.POST("/:id/cancel/", middleware.RequirePermission("automation:jobs:create"), playbookHandler.CancelJob)
	schedulerHandler := scheduler.NewHandler(scheduler.NewService(scheduler.NewRepository(database)))
	// 查看权限不隐含管理或执行能力；每个入口在进入 handler 前完成动作授权。
	schedulerTasks := engine.Group("/sys/scheduler/tasks", middleware.Authenticate(tokens))
	schedulerTasks.GET("/", middleware.RequirePermission("system:scheduler:view"), schedulerHandler.List)
	schedulerTasks.GET("/:id/", middleware.RequirePermission("system:scheduler:view"), schedulerHandler.Get)
	schedulerTasks.PATCH("/:id/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.Update)
	schedulerTasks.POST("/:id/toggle_enabled/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.Toggle)
	schedulerTasks.POST("/:id/enable/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.Enable)
	schedulerTasks.POST("/:id/disable/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.Disable)
	schedulerTasks.POST("/:id/run_now/", middleware.RequirePermission("system:scheduler:execute"), schedulerHandler.RunNow)
	schedulerTasks.GET("/:id/status/", middleware.RequirePermission("system:scheduler:view"), schedulerHandler.Status)
	schedulerTasks.POST("/start_scheduler/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.StartScheduler)
	schedulerTasks.POST("/stop_scheduler/", middleware.RequirePermission("system:scheduler:update"), schedulerHandler.StopScheduler)
	schedulerLogs := engine.Group("/sys/scheduler/task-logs", middleware.Authenticate(tokens), middleware.RequirePermission("system:scheduler:view"))
	schedulerLogs.GET("/", schedulerHandler.ListLogs)
	schedulerLogs.GET("/:id/", schedulerHandler.GetLog)
	users := engine.Group("/sys/users", middleware.Authenticate(tokens))
	users.GET("/:id/", middleware.RequirePermission("system:users:view"), identityHandler.UserDetail)
	users.POST("/", middleware.RequirePermission("system:users:create"), identityHandler.CreateUser)
	users.PATCH("/:id/", middleware.RequirePermission("system:users:update"), identityHandler.UpdateUser)
	users.GET("/checkUserName/", middleware.RequirePermission("system:users:view"), identityHandler.CheckUsername)
	users.POST("/batch-delete/", middleware.RequirePermission("system:users:delete"), identityHandler.BatchDeleteUsers)
	users.POST("/resetUserPwd/", middleware.RequirePermission("system:users:update"), identityHandler.ResetPassword)
	users.POST("/assginUserRoles/", middleware.RequirePermission("system:users:update"), identityHandler.AssignRoles)
	users.POST("/changeUserStatus/", middleware.RequirePermission("system:users:update"), identityHandler.ChangeUserStatus)
	users.GET("/getUserRolesById/", middleware.RequirePermission("system:users:view"), identityHandler.GetUserRoles)

	userGroups := engine.Group("/sys/user-groups", middleware.Authenticate(tokens))
	userGroups.GET("/", middleware.RequirePermission("system:usergroups:view"), identityHandler.ListUserGroups)
	userGroups.POST("/create/", middleware.RequirePermission("system:usergroups:create"), identityHandler.CreateUserGroup)
	userGroups.POST("/update/", middleware.RequirePermission("system:usergroups:update"), identityHandler.UpdateUserGroup)
	userGroups.POST("/batch-delete/", middleware.RequirePermission("system:usergroups:delete"), identityHandler.BatchDeleteUserGroups)

	rbacRepository := rbac.NewRepository(database)
	rbacHandler := rbac.NewHandler(rbac.NewService(rbacRepository))
	roles := engine.Group("/sys/roles", middleware.Authenticate(tokens))
	roles.GET("/", middleware.RequirePermission("system:roles:view"), rbacHandler.List)
	roles.GET("/:id/", middleware.RequirePermission("system:roles:view"), rbacHandler.Get)
	roles.POST("/", middleware.RequirePermission("system:roles:create"), rbacHandler.Create)
	roles.PATCH("/:id/", middleware.RequirePermission("system:roles:update"), rbacHandler.Update)
	roles.POST("/batch-delete/", middleware.RequirePermission("system:roles:delete"), rbacHandler.DeleteMany)
	roles.GET("/getCurrentUserRoleList/", rbacHandler.Current)

	menus := engine.Group("/sys/menus", middleware.Authenticate(tokens))
	menus.GET("/getMenuTree/", middleware.RequirePermission("system:menu:list"), rbacHandler.MenuTree)
	menus.GET("/:id/", middleware.RequirePermission("system:menu:list"), rbacHandler.GetMenu)
	menus.POST("/", middleware.RequirePermission("system:menus:create"), rbacHandler.CreateMenu)
	menus.PATCH("/:id/", middleware.RequirePermission("system:menus:update"), rbacHandler.UpdateMenu)
	menus.GET("/getMenuListByRoleId/", middleware.RequirePermission("system:roles:view"), rbacHandler.MenuIDsByRole)
	menus.POST("/grantMenu/", middleware.RequirePermission("system:roles:update"), rbacHandler.GrantMenus)
	menus.DELETE("/deleteMenuById/", middleware.RequirePermission("system:menus:delete"), rbacHandler.DeleteMenu)

	configRepository := sysconfig.NewRepository(database)
	configHandler := sysconfig.NewHandler(sysconfig.NewService(configRepository))
	configs := engine.Group("/sys/configs", middleware.Authenticate(tokens))
	configs.GET("/", middleware.RequirePermission("sys:config:list"), configHandler.List)
	configs.GET("/:id/", middleware.RequirePermission("sys:config:list"), configHandler.Get)
	configs.PATCH("/:id/", middleware.RequirePermission("sys:config:update"), configHandler.Update)
	configs.POST("/:id/reset-default/", middleware.RequirePermission("sys:config:update"), configHandler.Reset)
	configs.GET("/by-key/:key/", middleware.RequirePermission("sys:config:list"), configHandler.GetByKey)
	configs.PATCH("/update-by-key/:key/", middleware.RequirePermission("sys:config:update"), configHandler.UpdateByKey)

	auditHandler := audit.NewHandler(auditRepository)
	engine.GET(
		"/sys/audit/operation-logs/",
		middleware.Authenticate(tokens),
		middleware.RequirePermission("audit:operation_logs:view"),
		auditHandler.List,
	)
	engine.GET("/sys/audit/login-logs/", middleware.Authenticate(tokens), middleware.RequirePermission("audit:login_logs:view"), auditHandler.ListLoginLogs)
	websshAudit := engine.Group("/sys/audit/webssh-sessions", middleware.Authenticate(tokens), middleware.RequirePermission("audit:webssh_sessions:view"))
	websshAudit.GET("/", auditHandler.ListWebSSHSessions)
	websshAudit.GET("/:id/content/", auditHandler.WebSSHContent)
	websshAudit.GET("/:id/download/", auditHandler.DownloadWebSSH)
	websshAudit.GET("/download-all/", auditHandler.DownloadWebSSHMany)

	assetsService, err := assets.NewService(assets.NewRepository(database), credentialEncryptionKey, djangoSecret)
	if err != nil {
		return nil, nil, nil, err
	}
	assetsHandler := assets.NewHandler(assetsService, gateway, "")
	assets.SetDeploymentGateway(gateway)
	// 与 /api/agent/install 相同的中间件链：安装包管理直接影响主机上的 Agent 二进制，权限口径一致。
	agentPackages := engine.Group("/api/agent/packages", middleware.Authenticate(tokens), middleware.RequirePermission("assets:hosts:update"))
	agentPackages.GET("/", assetsHandler.ListAgentPackages)
	agentPackages.GET("/download/", assetsHandler.DownloadAgentPackage)
	agentPackages.POST("/upload/", assetsHandler.UploadAgentPackage)
	agentPackages.POST("/:id/activate/", assetsHandler.ActivateAgentPackage)
	agentPackages.POST("/batch-delete/", assetsHandler.BatchDeleteAgentPackages)
	engine.POST("/api/agent/install", middleware.Authenticate(tokens), middleware.RequirePermission("assets:hosts:update"), assetsHandler.AgentInstall)
	projects := engine.Group("/assets/projects", middleware.Authenticate(tokens))
	projects.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListProjects)
	projects.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetProject)
	projects.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateProject)
	projects.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateProject)
	projects.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateProject)
	projects.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteProjects)

	businessSystems := engine.Group("/assets/business-systems", middleware.Authenticate(tokens))
	businessSystems.GET("/", middleware.RequirePermission("assets:service-tree:view"), assetsHandler.ListBusinessSystems)
	businessSystems.GET("/:id/", middleware.RequirePermission("assets:service-tree:view"), assetsHandler.GetBusinessSystem)
	businessSystems.POST("/", middleware.RequirePermission("assets:service-tree:manage"), assetsHandler.CreateBusinessSystem)
	businessSystems.PUT("/:id/", middleware.RequirePermission("assets:service-tree:manage"), assetsHandler.UpdateBusinessSystem)
	businessSystems.PATCH("/:id/", middleware.RequirePermission("assets:service-tree:manage"), assetsHandler.UpdateBusinessSystem)
	businessSystems.POST("/batch-delete/", middleware.RequirePermission("assets:service-tree:manage"), assetsHandler.BatchDeleteBusinessSystems)

	environments := engine.Group("/assets/business-environments", middleware.Authenticate(tokens))
	environments.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListEnvironments)
	environments.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetEnvironment)
	environments.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateEnvironment)
	environments.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateEnvironment)
	environments.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateEnvironment)
	environments.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteEnvironments)

	credentials := engine.Group("/assets/credentials", middleware.Authenticate(tokens))
	credentials.GET("/", middleware.RequirePermission("assets:credentials:view"), assetsHandler.ListCredentials)
	credentials.POST("/batch-create/", middleware.RequirePermission("assets:credentials:create"), assetsHandler.BatchCreateCredentials)
	credentials.POST("/batch-delete/", middleware.RequirePermission("assets:credentials:delete"), assetsHandler.DeleteCredentials)
	credentials.GET("/:id/", middleware.RequirePermission("assets:credentials:view"), assetsHandler.GetCredential)
	credentials.POST("/", middleware.RequirePermission("assets:credentials:create"), assetsHandler.CreateCredential)
	credentials.PUT("/:id/", middleware.RequirePermission("assets:credentials:update"), assetsHandler.UpdateCredential)
	credentials.PATCH("/:id/", middleware.RequirePermission("assets:credentials:update"), assetsHandler.UpdateCredential)

	hostGroups := engine.Group("/assets/host-groups", middleware.Authenticate(tokens))
	hostGroups.GET("/", middleware.RequirePermission("assets:hostgroups:view"), assetsHandler.ListHostGroups)
	hostGroups.GET("/tree/", middleware.RequirePermission("assets:hostgroups:view"), assetsHandler.HostGroupTree)
	hostGroups.GET("/:id/", middleware.RequirePermission("assets:hostgroups:view"), assetsHandler.GetHostGroup)
	hostGroups.POST("/", middleware.RequirePermission("assets:hostgroups:create"), assetsHandler.CreateHostGroup)
	hostGroups.PUT("/:id/", middleware.RequirePermission("assets:hostgroups:update"), assetsHandler.UpdateHostGroup)
	hostGroups.PATCH("/:id/", middleware.RequirePermission("assets:hostgroups:update"), assetsHandler.UpdateHostGroup)
	hostGroups.POST("/batch-delete/", middleware.RequirePermission("assets:hostgroups:delete"), assetsHandler.BatchDeleteHostGroups)

	hosts := engine.Group("/assets/hosts", middleware.Authenticate(tokens))
	hosts.GET("/:id/webssh/", middleware.RequirePermission("assets:hosts:execute"), assetsHandler.WebSSH)
	hosts.GET("/:id/webssh-active-count/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.GetHostWebSSHActiveCount)
	hosts.GET("/:id/webssh-active-sessions/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.GetHostWebSSHActiveSessions)
	hosts.GET("/:id/files/list/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.ListWebSSHFiles)
	hosts.GET("/:id/files/download/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.DownloadWebSSHFile)
	hosts.POST("/:id/files/upload/chunk/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.UploadWebSSHFile)
	hosts.POST("/:id/files/rename/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.RenameWebSSHFile)
	hosts.DELETE("/:id/files/delete/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.DeleteWebSSHFile)
	hosts.POST("/:id/files/create-dir/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.CreateWebSSHDirectory)
	// 刷新只读取 Agent 上的当前主机事实并保存观察结果，供详情和列表展示，不是修改主机配置。
	hosts.GET("/:id/refresh-info/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.RefreshHostInfo)
	hosts.GET("/statistics/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.HostStatistics)
	hosts.GET("/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.ListHosts)
	hosts.GET("/refresh-info/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.BatchRefreshHostInfo)
	hosts.GET("/delete-references/", middleware.RequirePermission("assets:hosts:delete"), assetsHandler.HostDeleteReferences)
	hosts.GET("/retirements/", middleware.RequirePermission("assets:hosts:delete"), assetsHandler.HostRetirements)
	hosts.POST("/batch-delete/", middleware.RequirePermission("assets:hosts:delete"), assetsHandler.StartHostRetirement)
	hosts.GET("/:id/", middleware.RequirePermission("assets:hosts:view"), assetsHandler.GetHost)
	hosts.POST("/", middleware.RequirePermission("assets:hosts:create"), assetsHandler.CreateHost)
	hosts.PUT("/:id/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.UpdateHost)
	hosts.PATCH("/:id/", middleware.RequirePermission("assets:hosts:update"), assetsHandler.UpdateHost)

	engine.GET("/ws/assets/hosts/:id/webssh/", middleware.Authenticate(tokens), middleware.RequirePermission("assets:hosts:execute"), assetsHandler.WebSSH)
	engine.GET("/ws/automation/jobs/:id/logs/", middleware.Authenticate(tokens), middleware.RequirePermission("automation:jobs:view"), playbookHandler.JobLogStream)

	applications := engine.Group("/assets/applications", middleware.Authenticate(tokens))
	applications.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListApplications)
	applications.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetApplication)
	applications.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateApplication)
	applications.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateApplication)
	applications.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateApplication)
	applications.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.DeleteApplications)
	versions := engine.Group("/assets/application-versions", middleware.Authenticate(tokens))
	versions.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListVersions)
	versions.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetVersion)
	versions.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateVersion)
	versions.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateVersion)
	versions.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateVersion)
	versions.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteVersions)
	profiles := engine.Group("/assets/cluster-profiles", middleware.Authenticate(tokens))
	profiles.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListProfiles)
	profiles.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetProfile)
	profiles.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateProfile)
	profiles.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateProfile)
	profiles.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateProfile)
	profiles.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteProfiles)

	agentScope := job.NewAgentScope()
	baselineHandler := baseline.NewHandler(database, gateway, agentScope)
	baselineGroup := engine.Group("/sys/security/baseline", middleware.Authenticate(tokens))
	baselineGroup.GET("/", middleware.RequirePermission("baseline:view"), baselineHandler.ListBaselines)
	baselineGroup.GET("/:id/", middleware.RequirePermission("baseline:view"), baselineHandler.GetBaseline)
	baselineGroup.POST("/", middleware.RequirePermission("baseline:manage"), baselineHandler.SaveBaseline)
	baselineGroup.PATCH("/:id/", middleware.RequirePermission("baseline:manage"), baselineHandler.SaveBaseline)
	baselineGroup.DELETE("/:id/", middleware.RequirePermission("baseline:manage"), baselineHandler.DeleteBaseline)
	baselineGroup.POST("/:id/scan/", middleware.RequirePermission("baseline:scan"), baselineHandler.StartScan)
	baselineGroup.GET("/scan-hosts/", middleware.RequirePermission("baseline:scan"), baselineHandler.ScanHosts)
	baselineGroup.POST("/:id/categories/", middleware.RequirePermission("baseline:manage"), baselineHandler.CreateBaselineCategory)
	// 类目子资源挂在基线下（避免与 /:id/ 通配符同级冲突）。
	baselineGroup.PATCH("/:id/categories/:categoryId/", middleware.RequirePermission("baseline:manage"), baselineHandler.UpdateBaselineCategory)
	baselineGroup.DELETE("/:id/categories/:categoryId/", middleware.RequirePermission("baseline:manage"), baselineHandler.DeleteBaselineCategory)
	// 策略单条 CRUD：弹窗确认即落库。
	baselineGroup.POST("/:id/items/", middleware.RequirePermission("baseline:manage"), baselineHandler.AddBaselineItem)
	baselineGroup.PATCH("/:id/items/:itemId/", middleware.RequirePermission("baseline:manage"), baselineHandler.UpdateBaselineItem)
	baselineGroup.DELETE("/:id/items/:itemId/", middleware.RequirePermission("baseline:manage"), baselineHandler.DeleteBaselineItem)
	securityScans := engine.Group("/sys/security/scans", middleware.Authenticate(tokens))
	securityScans.GET("/", middleware.RequirePermission("baseline:view"), baselineHandler.ListScans)
	securityScans.GET("/:id/", middleware.RequirePermission("baseline:view"), baselineHandler.GetScan)
	securityScans.POST("/:id/cancel/", middleware.RequirePermission("baseline:scan"), baselineHandler.CancelScan)
	// 台账是独立的只读能力；基线查看权限不自动获得跨扫描安全问题访问权。
	securityIssues := engine.Group("/sys/security/issues", middleware.Authenticate(tokens), middleware.RequirePermission("security:issues:view"))
	securityIssues.GET("/", baselineHandler.ListIssues)
	securityIssues.GET("/groups/", baselineHandler.ListIssueGroups)
	securityIssues.GET("/:id/", baselineHandler.GetIssue)
	securityIssues.GET("/:id/history/", baselineHandler.ListIssueHistory)

	linuxAuditHandler := linuxaudit.NewHandler(database, gateway)
	linuxAudit := engine.Group("/sys/security/linux-audit", middleware.Authenticate(tokens), middleware.RequirePermission("security:linux-audit:view"))
	linuxAudit.GET("/rules/", linuxAuditHandler.List)
	linuxAudit.GET("/rules/:id/", linuxAuditHandler.Get)
	linuxAudit.POST("/rules/", middleware.RequirePermission("security:linux-audit:create"), linuxAuditHandler.Create)
	linuxAudit.PUT("/rules/:id/archive-tier/", middleware.RequirePermission("assets:hosts:view"),
		middleware.RequirePermission("security:linux-audit:archive"), middleware.RequirePermission("security:linux-audit:update"),
		linuxAuditHandler.UpdateArchiveTier)
	// Any request reaching an Agent also requires asset visibility; changing a watch additionally requires deploy permission.
	linuxAudit.POST("/rules/:id/apply/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:deploy"), linuxAuditHandler.Apply)
	linuxAudit.POST("/rules/:id/revoke/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:deploy"), linuxAuditHandler.Revoke)
	linuxAudit.GET("/hosts/:hostId/inspect/", middleware.RequirePermission("assets:hosts:view"), linuxAuditHandler.Inspect)
	linuxAudit.GET("/hosts/:hostId/events/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:events"), linuxAuditHandler.Events)

	templates := engine.Group("/assets/application-deployment-templates", middleware.Authenticate(tokens))
	templates.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListDeploymentTemplates)
	templates.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetDeploymentTemplate)
	// 模板的承载服务清单（日志处理规则页「影响服务数」弹窗，只读）。
	templates.GET("/:id/services/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListTemplateServices)
	templates.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateDeploymentTemplate)
	templates.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateDeploymentTemplate)
	templates.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateDeploymentTemplate)
	templates.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteDeploymentTemplates)

	services := engine.Group("/assets/application-services", middleware.Authenticate(tokens))
	services.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListApplicationServices)
	services.GET("/alert-group-options/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ApplicationServiceAlertGroupOptions)
	services.GET("/:id/log-config/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetApplicationServiceLogConfig)
	// 路径通配按需展开（只读展示）：把含 * 的日志路径在承载实例上展开成真实文件清单。
	services.GET("/:id/log-config/glob/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetApplicationServiceLogGlob)
	// 日志格式认证（架构文档 §4.8）：对一条 (逻辑服务 × 日志定义) 抽样校验一次格式。
	// 用 update 权限：认证要写回 format_verified_*（含人工豁免），属于改服务配置。
	services.POST("/:id/log-config/verify/", middleware.RequirePermission("assets:applications:update"), assetsHandler.VerifyApplicationServiceLogFormat)
	// 按行保存日志覆盖值（采集开关 / 保留档位），日志中心页的内联操作用。
	services.POST("/:id/log-config/settings/", middleware.RequirePermission("assets:applications:update"), assetsHandler.SaveApplicationServiceLogSetting)
	// 批量按行保存覆盖值：日志中心页勾选多行后一起改「采集开关 / 保留档位 / 采集过滤」。
	// 与单条同一套按行语义（每项都是该行覆盖值的全集），一次事务写完，逐条返回 ok/message。
	services.POST("/:id/log-config/settings/batch/", middleware.RequirePermission("assets:applications:update"), assetsHandler.BatchSaveApplicationServiceLogSettings)
	// 一批逻辑服务的日志状态汇总（日志中心层级视图用：全部/项目/业务系统/环境节点下的清单）。
	// 只读查询，服务 id 以逗号分隔的查询参数传递。
	services.GET("/log-status-summary/", middleware.RequirePermission("assets:applications:view"), assetsHandler.LogStatusSummary)
	// 服务级日志采集总开关（关掉后该服务下所有日志都不采集，逐条开关不生效）。
	services.POST("/:id/log-collection/", middleware.RequirePermission("assets:applications:update"), assetsHandler.SetApplicationServiceLogCollection)
	services.GET("/:id/refresh-runtime-status/", middleware.RequirePermission("assets:applications:update"), assetsHandler.RefreshApplicationServiceRuntimeStatus)
	services.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetApplicationService)
	services.POST("/", middleware.RequirePermission("assets:applications:create"), assets.AuthorizeServiceMemberWrites, assetsHandler.CreateApplicationService)
	services.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assets.AuthorizeServiceMemberWrites, assetsHandler.UpdateApplicationService)
	services.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteApplicationServices)
	// Dependency configuration uses the same asset permissions as the service tree.
	dependencies := engine.Group("/assets/service-dependencies", middleware.Authenticate(tokens))
	dependencies.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListServiceDependencies)
	dependencies.GET("/topology/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetServiceDependencyTopology)
	dependencies.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetServiceDependency)
	dependencies.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateServiceDependency)
	dependencies.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateServiceDependency)
	dependencies.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteServiceDependencies)
	dependencyTypes := engine.Group("/assets/service-dependency-types", middleware.Authenticate(tokens))
	dependencyTypes.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListServiceDependencyTypes)
	dependencyTypes.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetServiceDependencyType)
	dependencyTypes.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateServiceDependencyType)
	dependencyTypes.PUT("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateServiceDependencyType)
	dependencyTypes.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateServiceDependencyType)
	dependencyTypes.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteServiceDependencyTypes)
	deployments := engine.Group("/assets/application-deployments", middleware.Authenticate(tokens))
	deployments.GET("/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListApplicationDeployments)
	// Status observation executes on hosts and persists results; viewing assets alone is insufficient.
	deployments.GET("/refresh-runtime-status/", middleware.RequirePermission("assets:applications:update"), assetsHandler.RefreshApplicationDeploymentRuntimeStatus)
	deployments.GET("/runtime-status/", middleware.RequirePermission("assets:applications:view"), assetsHandler.ListDeploymentRuntimeSnapshots)
	deployments.GET("/:id/", middleware.RequirePermission("assets:applications:view"), assetsHandler.GetApplicationDeployment)
	deployments.POST("/:id/control/", middleware.RequirePermission("assets:applications:update"), assetsHandler.ControlApplicationDeployment)
	deployments.POST("/", middleware.RequirePermission("assets:applications:create"), assetsHandler.CreateApplicationDeployment)
	deployments.PATCH("/:id/", middleware.RequirePermission("assets:applications:update"), assetsHandler.UpdateApplicationDeployment)
	deployments.POST("/batch-delete/", middleware.RequirePermission("assets:applications:delete"), assetsHandler.BatchDeleteApplicationDeployments)

	// 巡检、监控和日志采集共用凭据加解密器，避免各自初始化不同的密钥。
	secretEncryptor, err := assets.NewSecretEncryptor(credentialEncryptionKey, djangoSecret)
	if err != nil {
		return nil, nil, nil, err
	}
	inspectionHandler := inspection.NewHandler(database, gateway, agentScope, secretEncryptor)
	// Cron-configured inspection tasks are dispatched from the API process because
	// executions go through the in-process Agent gateway.
	inspectionGroups := engine.Group("/sys/inspection/groups", middleware.Authenticate(tokens))
	inspectionGroups.GET("/", middleware.RequirePermission("inspection:view"), inspectionHandler.ListGroups)
	inspectionGroups.GET("/:id/", middleware.RequirePermission("inspection:view"), inspectionHandler.GetGroup)
	inspectionGroups.POST("/", middleware.RequirePermission("inspection:groups:create"), inspectionHandler.SaveGroup)
	inspectionGroups.PATCH("/:id/", middleware.RequirePermission("inspection:groups:update"), inspectionHandler.SaveGroup)
	inspectionGroups.POST("/batch-delete/", middleware.RequirePermission("inspection:groups:delete"), inspectionHandler.BatchDeleteGroups)
	inspectionTasks := engine.Group("/sys/inspection/tasks", middleware.Authenticate(tokens))
	inspectionTasks.GET("/", middleware.RequirePermission("inspection:view"), inspectionHandler.ListTasks)
	inspectionTasks.GET("/:id/", middleware.RequirePermission("inspection:view"), inspectionHandler.GetTask)
	inspectionTasks.POST("/", middleware.RequirePermission("inspection:tasks:create"), inspectionHandler.SaveTask)
	inspectionTasks.PATCH("/:id/", middleware.RequirePermission("inspection:tasks:update"), inspectionHandler.SaveTask)
	inspectionTasks.POST("/batch-delete/", middleware.RequirePermission("inspection:tasks:delete"), inspectionHandler.BatchDeleteTasks)
	inspectionTasks.POST("/:id/run/", middleware.RequirePermission("inspection:tasks:run"), inspectionHandler.RunTask)
	inspectionTasks.GET("/:id/bindings/:bindingId/credentials/", middleware.RequirePermission("inspection:view"),
		middleware.RequirePermission("inspection:tasks:update"), middleware.RequirePermission(inspection.CredentialAuthorizePermission), inspectionHandler.GetBindingCredentials)
	inspectionTasks.POST("/:id/bindings/:bindingId/credentials/", middleware.RequirePermission("inspection:view"),
		middleware.RequirePermission("inspection:tasks:update"), middleware.RequirePermission(inspection.CredentialAuthorizePermission), inspectionHandler.AuthorizeBindingCredentials)
	inspectionExecutions := engine.Group("/sys/inspection/executions", middleware.Authenticate(tokens))
	inspectionExecutions.GET("/", middleware.RequirePermission("inspection:view"), inspectionHandler.ListExecutions)
	inspectionExecutions.GET("/:id/", middleware.RequirePermission("inspection:view"), inspectionHandler.GetExecution)
	inspectionExecutions.POST("/:id/cancel/", middleware.RequirePermission("inspection:executions:cancel"), inspectionHandler.CancelExecution)

	// 监控与日志采集共用 autoadmin 的软件包根目录（media）。
	packageRoot, err := filepath.Abs("media")
	if err != nil {
		return nil, nil, nil, err
	}
	monitorHandler := monitor.NewHandler(database, gateway, playbookHandler, secretEncryptor, packageRoot)
	// 目标安装选包缺少主机架构时，允许 monitor 主动调 assets 补采一次资产信息。
	monitorHandler.SetHostInfoRefresher(assetsHandler.RefreshHostInfoByID)
	// 日志采集域（Filebeat 纳管目标、采集配置下发、链路体检、数据流清理、ES 集群与检索）
	// 与监控域挂在同一个 /monitor 路由组下，共用组级鉴权；两者的依赖由上面统一构造。
	logcollectHandler := logcollect.NewHandler(database, gateway, playbookHandler, secretEncryptor, packageRoot)
	linuxAudit.GET("/archive/tiers/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:archive"), logcollectHandler.AuditArchiveTiers)
	linuxAudit.POST("/rules/:id/sync-archive/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:archive"), logcollectHandler.SyncRuleAuditArchive)
	linuxAudit.POST("/rules/batch-delete/", middleware.RequirePermission("assets:hosts:view"),
		middleware.RequirePermission("security:linux-audit:delete"), middleware.RequirePermission("security:linux-audit:archive"),
		linuxAuditHandler.BatchDelete(logcollectHandler.PurgeRuleAuditArchive))
	linuxAudit.GET("/hosts/:hostId/archive/events/", middleware.RequirePermission("assets:hosts:view"), middleware.RequirePermission("security:linux-audit:events"), logcollectHandler.AuditArchiveEvents)
	linuxLogin := engine.Group("/sys/security/linux-login", middleware.Authenticate(tokens),
		middleware.RequirePermission("security:linux-login:view"), middleware.RequirePermission("assets:hosts:view"))
	linuxLogin.GET("/events/", logcollectHandler.SSHLoginEvents)
	linuxLogin.GET("/statistics/", logcollectHandler.SSHLoginStatistics)
	linuxLogin.GET("/current-sessions/", logcollectHandler.SSHLoginCurrentSessions)
	linuxLogin.GET("/hosts/", logcollectHandler.SSHLoginHistoryHosts)
	linuxLogin.GET("/hosts/:hostId/settings/", logcollectHandler.SSHLoginSettings)
	linuxLogin.PUT("/hosts/:hostId/settings/", middleware.RequirePermission("security:linux-login:configure"), logcollectHandler.SetSSHLoginSettings)
	linuxLogin.POST("/hosts/:hostId/enable/", middleware.RequirePermission("security:linux-login:configure"), logcollectHandler.EnableSSHLoginIfNotEnabled)
	logcollectHandler.ConfigureLiveTail(tokens, allowedOrigins)
	engine.GET("/ws/monitor/log-tail/", logcollectHandler.LiveTail)
	// Filebeat 选包同样可能在架构缺失时补采一次资产信息。
	logcollectHandler.SetHostInfoRefresher(assetsHandler.RefreshHostInfoByID)
	// 日志格式认证（架构文档 §4.8）：编排与写回在 assets 侧，取样例 + 跑 ES 在日志采集域
	// （只有它持有 agent 文件通道与 ES 客户端）→ 反向注入，避免 assets 反向依赖 logcollect 成环。
	assetsService.SetLogFormatVerifier(logcollectHandler)
	// 日志路径通配的按需展开（界面「解析后」列）：实现同样在日志采集域（持有 agent 文件通道）。
	assetsService.SetLogGlobPreviewer(logcollectHandler)
	// 一批服务的配置态（待下发）评估：日志中心的层级视图一次要问多个服务，
	// 而渲染采集配置属于日志采集域 → 同样是反向注入（见 logcollect/log_service_status.go）。
	assetsService.SetServiceLogPendingEvaluator(logcollectHandler)
	// 服务级后处理（2026-09-28）：保存覆盖值后由 logcollect 对账包装 pipeline
	//（只有日志采集域持有 ES 客户端与集群配置），反向注入，先例同上。
	assetsService.SetServiceLogPipelineSyncer(logcollectHandler)
	assetsService.SetServiceLogDeleter(logcollectHandler)
	// 影响最终主机采集配置的写入（服务、模板、部署实例、服务采集开关/覆盖）
	// 在其数据库事务提交前统一渲染校验；发现硬问题则回滚，避免问题拖到下发阶段才表现为跳过。
	// 渲染与宏展开实现属于日志采集域，因此反向注入校验器。
	assetsService.SetLogConfigConsistencyChecker(logcollectHandler)
	// 主机列表要显示采集配置的"配置状态"，但渲染采集配置属于日志采集域 → 反向注入。
	monitorHandler.SetLogConfigStateEvaluator(logcollectHandler.EvaluateLogConfigStates)
	// 批量动作执行器：入队 + 有界并发 + 进度可查（见 logcollect/log_batch_job.go）。
	// 仅注入采集队列发布能力，定时清理直接由数据库驱动，不依赖 RabbitMQ；
	// 拿不到投递能力（如测试或未接队列的进程）时 runner 仍会建起来，只是批量作业接口会
	// 明确报"执行器未装配"，而不是静默地同步跑几千台。
	resolvedBatchOptions := logcollect.DefaultLogBatchOptions()
	if batchOptions.InstallConcurrency > 0 {
		resolvedBatchOptions.InstallConcurrency = batchOptions.InstallConcurrency
	}
	if batchOptions.ApplyConcurrency > 0 {
		resolvedBatchOptions.ApplyConcurrency = batchOptions.ApplyConcurrency
	}
	if batchOptions.Prefetch > 0 {
		resolvedBatchOptions.Prefetch = batchOptions.Prefetch
	}
	if batchOptions.Budget > 0 {
		resolvedBatchOptions.Budget = batchOptions.Budget
	}
	batchRunner := logcollect.NewLogBatchRunner(logcollectHandler, batchPublisher, resolvedBatchOptions)
	batchRunner.SetFormatReconciler(assetsService.StartLogFormatReconciler)
	if batchPublisher != nil {
		batchRunner.SetHostRetirer(assetsHandler.RunHostRetirement)
		assetsHandler.ConfigureHostRetirement(batchRunner.ScheduleHostRetirement, monitorHandler.RetireHostExporters, logcollectHandler.RetireHostFilebeat)
	}
	logcollectHandler.SetLogBatchRunner(batchRunner)
	monitorRoutes := engine.Group("/monitor", middleware.Authenticate(tokens), middleware.RequirePermission("monitor:view"))
	monitorRoutes.GET("/log-tail/status/", logcollectHandler.LiveTailStatus)
	monitorRoutes.GET("/summary/", monitorHandler.Summary)
	monitorRoutes.GET("/packages/", monitorHandler.ListPackages)
	monitorRoutes.POST("/packages/", middleware.RequirePermission("monitor:create"), monitorHandler.CreateSoftwarePackage)
	monitorRoutes.GET("/packages/:id/", monitorHandler.GetSoftwarePackage)
	monitorRoutes.PATCH("/packages/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateSoftwarePackage)
	monitorRoutes.PUT("/packages/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateSoftwarePackage)
	monitorRoutes.POST("/packages/:id/upload/", middleware.RequirePermission("monitor:update"), monitorHandler.UploadSoftwarePackage)
	monitorRoutes.POST("/packages/:id/sync-official/", middleware.RequirePermission("monitor:update"), monitorHandler.SyncSoftwarePackageFromOfficial)
	monitorRoutes.POST("/packages/batch-delete/", middleware.RequirePermission("monitor:delete"), monitorHandler.BatchDeleteSoftwarePackages)
	monitorRoutes.GET("/targets/", monitorHandler.ListTargets)
	monitorRoutes.GET("/targets/host-group-tree/", monitorHandler.HostGroupTree)
	monitorRoutes.GET("/targets/exporter-options/", monitorHandler.ExporterOptions)
	monitorRoutes.GET("/targets/host-overview/", monitorHandler.HostOverview)
	// 创建/删除目标可能安装或卸载远端服务，因此同时要求资源动作与执行权限。
	monitorRoutes.POST("/targets/batch-create/", middleware.RequirePermission("monitor:create"), middleware.RequirePermission("monitor:execute"), monitorHandler.BatchCreateTargets)
	monitorRoutes.POST("/targets/batch-delete/", middleware.RequirePermission("monitor:delete"), middleware.RequirePermission("monitor:execute"), monitorHandler.BatchDeleteTargets)
	monitorRoutes.POST("/targets/batch-start-service/", middleware.RequirePermission("monitor:execute"), monitorHandler.BatchStartTargetService)
	monitorRoutes.POST("/targets/batch-stop-service/", middleware.RequirePermission("monitor:execute"), monitorHandler.BatchStopTargetService)
	monitorRoutes.POST("/targets/batch-uninstall/", middleware.RequirePermission("monitor:update"), middleware.RequirePermission("monitor:execute"), monitorHandler.BatchUninstallTargets)
	monitorRoutes.GET("/targets/:id/", monitorHandler.GetTarget)
	monitorRoutes.PATCH("/targets/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateTarget)
	monitorRoutes.PUT("/targets/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateTarget)
	monitorRoutes.POST("/targets/:id/retry/", middleware.RequirePermission("monitor:execute"), monitorHandler.RetryTarget)
	monitorRoutes.POST("/targets/:id/cancel/", middleware.RequirePermission("monitor:execute"), monitorHandler.CancelTarget)
	monitorRoutes.GET("/targets/:id/check-service-status/", monitorHandler.CheckTargetService)
	monitorRoutes.POST("/targets/:id/start-service/", middleware.RequirePermission("monitor:execute"), monitorHandler.StartTargetService)
	monitorRoutes.POST("/targets/:id/stop-service/", middleware.RequirePermission("monitor:execute"), monitorHandler.StopTargetService)
	monitorRoutes.GET("/install-histories/", monitorHandler.ListInstallHistories)
	monitorRoutes.GET("/install-histories/:id/", monitorHandler.GetInstallHistory)
	monitorRoutes.POST("/install-histories/:id/cancel/", middleware.RequirePermission("monitor:execute"), monitorHandler.CancelInstallHistory)
	// 日志采集查看与配置下发独立授权，不能因获得菜单查看权限就允许改变主机。
	logTargets := monitorRoutes.Group("/log-targets", middleware.RequirePermission("monitor:log_collect:view"))
	logTargets.POST("/batch-create/", middleware.RequirePermission("monitor:log_collect:create"), middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.BatchCreateLogTargets)
	logTargets.POST("/batch-start-service/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.BatchStartLogTargets)
	logTargets.POST("/batch-stop-service/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.BatchStopLogTargets)
	// 批量动作（下发配置 / 安装重试）不再在请求里跑完：建作业 + 入队，前端轮询作业进度。
	// 这两个动作原本分别是 /batch-apply/ 与 /batch-retry/（同步、逐台串行，1000 台必超时）。
	logTargets.POST("/batch-jobs/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.CreateLogBatchJob)
	// 服务维度的下发：对"承载该服务的全部已纳管主机"逐个全量重下发（一次批量作业，进度可查）。
	// 仍然逐台下发，原因见 logcollect/log_apply_service.go 的说明——agent 侧 apply 是全量替换，
	// 只推一个服务的片段会删掉同主机其他服务的配置。
	logTargets.GET("/service-config-state/", logcollectHandler.GetServiceLogConfigState)
	// 服务维度的"采集链路"诊断：查不到日志时按层回答断在哪（agent / Filebeat / 配置 / 规则 / 写入）。
	// 判定复用链路体检的同名函数，见 logcollect/log_service_chain.go。
	logTargets.GET("/service-collection-chain/", logcollectHandler.GetServiceCollectionChain)
	logTargets.POST("/service-apply/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.ApplyLogTargetsForService)
	logTargets.GET("/batch-jobs/active/", logcollectHandler.GetActiveLogBatchJob)
	logTargets.GET("/batch-jobs/:id/", logcollectHandler.GetLogBatchJob)
	// 全量"待下发"口径（列表的 config_state 筛选是逐页/全量二选一，这里是单独特意的一次数统计）。
	logTargets.GET("/pending-summary/", logcollectHandler.PendingConfigSummary)
	logTargets.GET("/config-audit/", logcollectHandler.AuditLogConfigs)
	logTargets.POST("/:id/retry/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.RetryLogTarget)
	logTargets.POST("/:id/cancel/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.CancelLogTarget)
	logTargets.POST("/batch-delete/", middleware.RequirePermission("monitor:log_collect:delete"), middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.BatchDeleteLogTargets)
	logTargets.GET("/:id/check-status/", logcollectHandler.CheckLogTargetService)
	logTargets.POST("/:id/start-service/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.StartLogTargetService)
	logTargets.POST("/:id/stop-service/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.StopLogTargetService)
	logTargets.POST("/:id/apply/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.ApplyLogTargetConfig)
	logTargets.GET("/:id/main-config-diff/", logcollectHandler.GetLogTargetMainConfigDiff)
	logTargets.POST("/:id/apply-main-config/", middleware.RequirePermission("monitor:log_collect:execute"), logcollectHandler.ApplyLogTargetMainConfig)
	monitorRoutes.POST("/log-datastreams/cleanup/", middleware.RequirePermission("monitor:logs:delete"), logcollectHandler.CleanupLogDataStream)
	// 按数据流名清理：只收**未识别流**（有服务归属的必须走服务维度那条路，见 handler 注释）。
	monitorRoutes.POST("/log-datastreams/cleanup-stream/", middleware.RequirePermission("monitor:logs:delete"), logcollectHandler.CleanupLogDataStreamByStream)
	monitorRoutes.GET("/alert-histories/", monitorHandler.ListAlertHistories)
	monitorRoutes.GET("/alert-histories/:id/", monitorHandler.GetAlertHistory)
	monitorRoutes.GET("/alert-histories/:id/notification-status/", monitorHandler.AlertNotificationStatus)
	monitorRoutes.GET("/alert-notification/user-chain/", monitorHandler.UserAlertChain)
	monitorRoutes.GET("/alert-notification/chain/:historyId/", monitorHandler.AlertChainEvaluation)
	monitorRoutes.GET("/media/", monitorHandler.ListAlertMedia)
	monitorRoutes.POST("/media/", middleware.RequirePermission("monitor:create"), monitorHandler.CreateAlertMedia)
	// Pure sample rendering: no persisted media lookup, SMTP, or mutation.
	monitorRoutes.POST("/media/template-preview/", monitorHandler.PreviewAlertMediaTemplate)
	monitorRoutes.GET("/media/:id/", monitorHandler.GetAlertMedia)
	monitorRoutes.PATCH("/media/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateAlertMedia)
	monitorRoutes.PUT("/media/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateAlertMedia)
	monitorRoutes.POST("/media/:id/test/", middleware.RequirePermission("monitor:execute"), monitorHandler.TestAlertMedia)
	monitorRoutes.POST("/media/batch-delete/", middleware.RequirePermission("monitor:delete"), monitorHandler.BatchDeleteAlertMedia)
	monitorRoutes.GET("/notification-policies/", monitorHandler.ListNotificationPolicies)
	// 维护窗口可以静音生产告警；操作权限不能从监控查看权推断。
	windows := monitorRoutes.Group("/maintenance-windows", middleware.RequirePermission("monitor:maintenance:view"))
	windows.GET("/", monitorHandler.ListMaintenanceWindows)
	windows.GET("/detail/", monitorHandler.DetailMaintenanceWindow)
	windows.GET("/preview/", monitorHandler.PreviewMaintenanceWindow)
	windows.POST("/create/", middleware.RequirePermission("monitor:maintenance:create"), monitorHandler.CreateMaintenanceWindow)
	windows.POST("/update/", middleware.RequirePermission("monitor:maintenance:update"), monitorHandler.UpdateMaintenanceWindow)
	windows.POST("/cancel/", middleware.RequirePermission("monitor:maintenance:cancel"), monitorHandler.CancelMaintenanceWindow)
	windows.POST("/end/", middleware.RequirePermission("monitor:maintenance:end"), monitorHandler.EndMaintenanceWindow)
	windows.POST("/batch-delete/", middleware.RequirePermission("monitor:maintenance:delete"), monitorHandler.BatchDeleteMaintenanceWindows)
	monitorRoutes.POST("/notification-policies/create/", middleware.RequirePermission("monitor:create"), monitorHandler.CreateNotificationPolicy)
	monitorRoutes.POST("/notification-policies/update/", middleware.RequirePermission("monitor:update"), monitorHandler.UpdateNotificationPolicy)
	monitorRoutes.POST("/notification-policies/batch-delete/", middleware.RequirePermission("monitor:delete"), monitorHandler.BatchDeleteNotificationPolicies)
	monitorRoutes.GET("/log-retention-tiers/", logcollectHandler.ListRetentionTiers)
	monitorRoutes.POST("/log-retention-tiers/", middleware.RequirePermission("monitor:create"), logcollectHandler.CreateRetentionTier)
	monitorRoutes.GET("/log-retention-tiers/:id/", logcollectHandler.GetRetentionTier)
	monitorRoutes.PATCH("/log-retention-tiers/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateRetentionTier)
	monitorRoutes.PUT("/log-retention-tiers/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateRetentionTier)
	monitorRoutes.POST("/log-retention-tiers/batch-delete/", middleware.RequirePermission("monitor:delete"), logcollectHandler.BatchDeleteRetentionTiers)
	monitorRoutes.GET("/log-processing-rules/", logcollectHandler.ListProcessingRules)
	monitorRoutes.POST("/log-processing-rules/", middleware.RequirePermission("monitor:create"), logcollectHandler.CreateProcessingRule)
	// 注意必须注册在 `:id/` 之前语义才清晰——gin 的静态段优先于参数段，这里顺序只是可读性。
	monitorRoutes.GET("/log-processing-rules/usage/", logcollectHandler.ListProcessingRuleUsages)
	monitorRoutes.GET("/log-processing-rules/:id/", logcollectHandler.GetProcessingRule)
	monitorRoutes.PATCH("/log-processing-rules/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateProcessingRule)
	monitorRoutes.PUT("/log-processing-rules/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateProcessingRule)
	monitorRoutes.POST("/log-processing-rules/batch-delete/", middleware.RequirePermission("monitor:delete"), logcollectHandler.BatchDeleteProcessingRules)
	monitorRoutes.GET("/log-collection-filter-rules/", logcollectHandler.ListFilterRules)
	monitorRoutes.POST("/log-collection-filter-rules/", middleware.RequirePermission("monitor:create"), logcollectHandler.CreateFilterRule)
	monitorRoutes.GET("/log-collection-filter-rules/:id/", logcollectHandler.GetFilterRule)
	monitorRoutes.PATCH("/log-collection-filter-rules/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateFilterRule)
	monitorRoutes.PUT("/log-collection-filter-rules/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateFilterRule)
	monitorRoutes.POST("/log-collection-filter-rules/batch-delete/", middleware.RequirePermission("monitor:delete"), logcollectHandler.BatchDeleteFilterRules)
	monitorRoutes.GET("/elasticsearch-clusters/", logcollectHandler.ListElasticsearchClusters)
	monitorRoutes.POST("/elasticsearch-clusters/", middleware.RequirePermission("monitor:create"), logcollectHandler.CreateElasticsearchCluster)
	monitorRoutes.GET("/elasticsearch-clusters/:id/", logcollectHandler.GetElasticsearchCluster)
	monitorRoutes.PATCH("/elasticsearch-clusters/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateElasticsearchCluster)
	monitorRoutes.PUT("/elasticsearch-clusters/:id/", middleware.RequirePermission("monitor:update"), logcollectHandler.UpdateElasticsearchCluster)
	monitorRoutes.POST("/elasticsearch-clusters/batch-delete/", middleware.RequirePermission("monitor:delete"), logcollectHandler.BatchDeleteElasticsearchClusters)
	monitorRoutes.GET("/elasticsearch-clusters/:id/test-connection/", middleware.RequirePermission("monitor:execute"), logcollectHandler.TestElasticsearchConnection)
	monitorRoutes.GET("/elasticsearch-clusters/:id/log-health/", logcollectHandler.ElasticsearchLogHealth)
	monitorRoutes.GET("/elasticsearch-clusters/:id/index-template/", logcollectHandler.GetElasticsearchIndexTemplate)
	monitorRoutes.POST("/elasticsearch-clusters/:id/pipeline-simulate/", logcollectHandler.SimulateElasticsearchPipeline)
	monitorRoutes.GET("/elasticsearch-clusters/:id/log-search/", logcollectHandler.ElasticsearchLogSearch)
	monitorRoutes.POST("/elasticsearch-clusters/:id/log-refresh/", middleware.RequirePermission("monitor:execute"), logcollectHandler.ElasticsearchLogRefresh)
	monitorRoutes.GET("/elasticsearch-clusters/:id/log-facet-stats/", logcollectHandler.ElasticsearchLogFacetStats)
	monitorRoutes.GET("/elasticsearch-clusters/:id/log-storage-overview/", logcollectHandler.GetLogStorageOverview)
	monitorRoutes.GET("/elasticsearch-clusters/:id/log-service-usage/", logcollectHandler.GetLogServiceUsage)
	monitorRoutes.GET("/log-targets/:id/config-preview/", logcollectHandler.GetHostLogConfigPreview)
	// 采集配置差异：期望片段 vs 主机上**已下发**的 inputs.d 片段，逐文件给出增/删/改/未变与两侧内容。
	// 只读（读主机上的文件、不写库不下发）；库里只有指纹、没有内容，所以"差异是什么"必须读主机。
	monitorRoutes.GET("/log-targets/:id/config-diff/", logcollectHandler.GetHostLogConfigDiff)
	monitorRoutes.GET("/targets/summary/", monitorHandler.Summary)
	monitorRoutes.GET("/targets/prometheus/overview/", monitorHandler.PrometheusOverview)
	monitorRoutes.GET("/targets/prometheus/targets/", monitorHandler.PrometheusTargets)
	monitorRoutes.GET("/current-alerts/", monitorHandler.VmalertAlerts)
	monitorRoutes.GET("/alert-rules/", monitorHandler.ManagedAlertRules)
	monitorRoutes.POST("/alert-rule-groups/", middleware.RequirePermission("monitor:create"), monitorHandler.SaveManagedAlertGroup)
	monitorRoutes.PATCH("/alert-rule-groups/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.SaveManagedAlertGroup)
	monitorRoutes.POST("/alert-rule-groups/batch-delete/", middleware.RequirePermission("monitor:delete"), monitorHandler.DeleteManagedAlertGroups)
	monitorRoutes.POST("/alert-rules/", middleware.RequirePermission("monitor:create"), monitorHandler.SaveManagedAlertRule)
	monitorRoutes.PATCH("/alert-rules/:id/", middleware.RequirePermission("monitor:update"), monitorHandler.SaveManagedAlertRule)
	monitorRoutes.PATCH("/alert-rules/:id/enabled/", middleware.RequirePermission("monitor:update"), monitorHandler.SetManagedAlertRuleEnabled)
	monitorRoutes.POST("/alert-rules/validate/", middleware.RequirePermission("monitor:create"), monitorHandler.ValidateManagedAlertRule)
	monitorRoutes.POST("/alert-rules/:id/validate/", middleware.RequirePermission("monitor:update"), monitorHandler.ValidateManagedAlertRule)
	monitorRoutes.POST("/alert-rules/batch-delete/", middleware.RequirePermission("monitor:delete"), monitorHandler.DeleteManagedAlertRules)
	monitorRoutes.POST("/alert-rules/publish/", middleware.RequirePermission("monitor:update"), middleware.RequirePermission("monitor:execute"), monitorHandler.PublishManagedAlertRules)
	monitorRoutes.GET("/vmalert/status/", monitorHandler.ManagedAlertRuntime)
	monitorRoutes.POST("/vmalert/upload/", middleware.RequirePermission("monitor:update"), middleware.RequirePermission("monitor:execute"), monitorHandler.UploadVmalert)
	monitorRoutes.POST("/vmalert/activate/", middleware.RequirePermission("monitor:update"), middleware.RequirePermission("monitor:execute"), monitorHandler.ActivateVmalert)
	monitorRoutes.GET("/targets/prometheus/tsdb-status/", monitorHandler.PrometheusTSDBStatus)
	monitorRoutes.GET("/targets/prometheus/config/", monitorHandler.PrometheusConfig)
	monitorRoutes.GET("/targets/prometheus/flags/", monitorHandler.PrometheusFlags)
	monitorRoutes.GET("/targets/prometheus/query/", monitorHandler.PrometheusQuery)
	monitorRoutes.GET("/targets/prometheus/query-range/", monitorHandler.PrometheusQueryRange)
	monitorRoutes.GET("/targets/prometheus/proxy/*apiPath", monitorHandler.PrometheusProxy)
	engine.GET("/monitor/prometheus/http-sd/", monitorHandler.MachineAuthenticate(), monitorHandler.PrometheusHTTPServiceDiscovery)
	engine.GET("/monitor/targets/prometheus/http-sd/", monitorHandler.MachineAuthenticate(), monitorHandler.PrometheusHTTPServiceDiscovery)
	engine.GET("/monitor/vmalert/rules.yaml", monitorHandler.AuthenticateVmalert, monitorHandler.ManagedAlertRuleFeed)
	engine.POST("/monitor/vmalert/api/v2/alerts", monitorHandler.AuthenticateVmalert, monitorHandler.VmalertWebhook)

	// Preserve Django's public route boundaries while handlers are migrated domain by domain.
	for _, prefix := range []string{"/sys", "/sys/scheduler", "/sys/automation", "/sys/inspection", "/sys/audit", "/assets", "/monitor", "/api/agent"} {
		engine.Group(prefix)
	}
	return engine, batchRunner, &AgentJobs{baseline: baselineHandler, inspection: inspectionHandler, scope: agentScope, monitor: monitorHandler, assets: assetsService, gateway: gateway, logcollect: logcollectHandler}, nil
}

func readiness(database *sql.DB) gin.HandlerFunc {
	return func(ginContext *gin.Context) {
		ctx, cancel := context.WithTimeout(ginContext.Request.Context(), 2*time.Second)
		defer cancel()
		if err := database.PingContext(ctx); err != nil {
			ginContext.JSON(http.StatusServiceUnavailable, response.Envelope{
				Code: 503,
				Msg:  "database unavailable",
				Data: nil,
			})
			return
		}
		response.Success(ginContext, gin.H{"status": "ready"})
	}
}
