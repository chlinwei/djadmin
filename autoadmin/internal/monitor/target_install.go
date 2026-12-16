package monitor

import (
	"autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"

	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"autoadmin/internal/api/response"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/installhistory"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// exporter 监控目标（monitor_target）的人工重试/重新下发，对应 Django retry action。
// 前端"重新下发"按钮对 install_status 不做限制（失败重试 + 修复历史遗留），
// 后端只看 managed_enabled 决定装还是卸；安装/卸载复用监控软件仓库绑定 playbook，
// 与 Filebeat 派发同链路（automation_execution_job + monitor_target_install_history）。
// 业务失败（无 agent/无包/无 playbook/文件缺失）沿用 Django 行为：把原因写入
// target.install_message 后仍返回目标对象，只有数据库错误才走 400。

type targetInstallRow struct {
	ID             int64
	HostID         int64
	ManagedEnabled bool
	ExporterType   string
	HostName       string
	HostIP         string
	OSID           string
	OSIDLike       string
	OSVersionID    string
	Architecture   string
}

func loadMonitorTargetRow(ginContext context.Context, pool *sql.DB, id int64) (targetInstallRow, error) {
	row, err := db.New(pool).GetTargetInstallContext(ginContext, id)
	if err != nil {
		return targetInstallRow{}, err
	}
	return targetInstallRow{
		ID: row.ID, HostID: row.HostID, ManagedEnabled: row.ManagedEnabled, ExporterType: row.ExporterType,
		HostName: row.InstanceName, HostIP: row.Ip, OSID: row.OsID, OSIDLike: row.OsIDLike,
		OSVersionID: row.OsVersionID, Architecture: row.Architecture,
	}, nil
}

func (handler *Handler) RetryTarget(ginContext *gin.Context) {
	id := parseID(ginContext.Param("id"))
	row, err := loadMonitorTargetRow(ginContext, handler.db, id)
	if err == sql.ErrNoRows {
		response.BusinessError(ginContext, 404, "monitor target not found", nil)
		return
	}
	if err != nil {
		response.Error(ginContext, err)
		return
	}
	if row.HostID == 0 {
		response.BusinessError(ginContext, 400, "监控目标未关联主机，无法重试", nil)
		return
	}
	// 人工触发视为新一轮操作周期，重置历史重试计数。
	// 注意：这里不先把 install_status 写成 pending，否则派发里的 pending 防重会直接短路。
	if err = db.New(handler.db).ResetTargetInstallRetry(ginContext, db.ResetTargetInstallRetryParams{
		UpdateTime: time.Now().UTC(), ID: id,
	}); err != nil {
		response.Error(ginContext, err)
		return
	}
	if _, err = handler.dispatchExporterJob(ginContext, row); err != nil {
		var guard guardFailure
		if !errors.As(err, &guard) {
			response.Error(ginContext, err)
			return
		}
		// 业务失败原因已写入 target，按 Django 行为仍返回目标对象。
	}
	handler.GetTarget(ginContext)
}

// guardFailure 表示派发前置守卫未通过（无 agent/无包/无 playbook/pending 冲突）。
// 原因已写入 target.install_message，调用方应继续返回目标对象而不是 500。
type guardFailure struct {
	status  string
	message string
}

func (failure guardFailure) Error() string {
	return failure.message
}

// setTargetInstallState 记录业务失败/挂起原因，成功时以 guardFailure 回传给上层识别。
func (handler *Handler) setTargetInstallState(ginContext context.Context, id int64, status, message string) error {
	if err := db.New(handler.db).SetTargetInstallState(ginContext, db.SetTargetInstallStateParams{
		InstallStatus: status, InstallMessage: message, UpdateTime: time.Now().UTC(), ID: id,
	}); err != nil {
		return err
	}
	return guardFailure{status: status, message: message}
}

func (handler *Handler) dispatchExporterJob(ginContext *gin.Context, row targetInstallRow) (int64, error) {
	return handler.enqueueExporterJob(ginContext, row, false)
}

func (handler *Handler) enqueueExporterJob(ginContext *gin.Context, row targetInstallRow, explicitUninstall bool) (int64, error) {
	return handler.executeExporterJob(ginContext, row, explicitUninstall, false, 0)
}

func (handler *Handler) RetireHostExporters(ctx context.Context, hostID int64) error {
	targets, err := db.New(handler.db).ListMonitorTargetsByHost(ctx, db.ListMonitorTargetsByHostParams{HostID: hostID})
	if err != nil {
		return err
	}
	var failures []error
	for _, target := range targets {
		if err := handler.uninstallAndRemoveExporter(ctx, target.ID, target.ExporterType); err != nil {
			failures = append(failures, fmt.Errorf("%s #%d：%w", target.ExporterType, target.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (handler *Handler) uninstallAndRemoveExporter(ctx context.Context, id int64, exporter string) error {
	pending, err := db.New(handler.db).GetPendingExporterRemoval(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err == nil {
		if pending.JobStatus == "running" {
			return fmt.Errorf("卸载作业 #%d 尚未结束，请稍后重试", pending.JobID)
		}
		return handler.runExporterJob(ctx, targetInstallRow{ID: id, ExporterType: exporter}, "uninstall", pending.JobID, pending.ID, pending.CreateTime, true)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	removed, err := handler.removeExporterWithoutUninstall(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if removed || err != nil {
		return err
	}
	row, err := loadMonitorTargetRow(ctx, handler.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = handler.executeExporterJob(ctx, row, true, true, 0)
	return err
}

func (handler *Handler) removeExporterWithoutUninstall(ctx context.Context, id int64) (bool, error) {
	var removed bool
	err := database.InTransaction(ctx, handler.db, func(q *db.Queries) error {
		if _, err := q.GetMonitorTargetPatchForUpdate(ctx, id); err != nil {
			return err
		}
		state, err := q.GetExporterRetirementState(ctx, id)
		if err != nil {
			return err
		}
		if state.InstallStatus == "pending" || state.LastStatus == "pending" || state.LastStatus == "running" {
			return apperror.New(apperror.CodeInvalidArgument, "Exporter 安装/卸载任务尚未结束，请等待后重试")
		}
		if !(state.InstallStatus == "unknown" && !state.LastDispatchManual && state.LastStatus == "") &&
			!(state.InstallStatus == "success" && state.LastAction == "uninstall" && state.LastStatus == "success") {
			return nil
		}
		active, err := q.HasActiveMonitorTargetAutomationJob(ctx, sql.NullInt64{Int64: id, Valid: true})
		if err != nil {
			return err
		}
		if active {
			return apperror.New(apperror.CodeInvalidArgument, "Exporter 自动化任务尚未结束，请等待后重试")
		}
		deleted, err := removeRetiredExporter(ctx, q, id)
		if err != nil {
			return err
		}
		if deleted != 1 {
			return fmt.Errorf("Exporter #%d 状态已变化，请重试", id)
		}
		removed = true
		return nil
	})
	return removed && err == nil, err
}

func removeRetiredExporter(ctx context.Context, q *db.Queries, id int64) (int64, error) {
	if err := q.DetachInstallHistoryFromMonitorTarget(ctx, sql.NullInt64{Int64: id, Valid: true}); err != nil {
		return 0, err
	}
	return q.DeleteRetiredExporterTarget(ctx, id)
}

func (handler *Handler) executeExporterJob(ginContext context.Context, row targetInstallRow, explicitUninstall, retire bool, reinstallPort uint32) (int64, error) {
	reinstall := reinstallPort != 0
	if reinstall && row.ManagedEnabled {
		return 0, apperror.New(apperror.CodeInvalidArgument, "Exporter 已启用纳管，请刷新后重试")
	}
	if explicitUninstall && !retire && !row.ManagedEnabled {
		return 0, apperror.New(apperror.CodeInvalidArgument, "Exporter 已停用纳管，请使用重新卸载处理失败任务")
	}
	action := "install"
	if (!row.ManagedEnabled && !reinstall) || explicitUninstall {
		action = "uninstall"
	}
	exporter := strings.TrimSpace(row.ExporterType)
	fail := func(status, message string) error {
		if explicitUninstall || reinstall {
			return apperror.New(apperror.CodeInvalidArgument, message)
		}
		return handler.setTargetInstallState(ginContext, row.ID, status, message)
	}
	if strings.TrimSpace(row.HostName) == "" {
		return 0, fail("failed", fmt.Sprintf("主机未绑定 agent 实例，无法下发 %s %s任务", exporter, action))
	}
	if handler.gateway == nil || !handler.gateway.IsOnline(row.HostName) {
		return 0, fail("failed", "主机 agent 离线，无法下发任务，请先确认 agent 运行状态")
	}
	pending, _, err := monitorTargetPending(ginContext, handler.db, row.ID)
	if err != nil {
		return 0, err
	}
	if pending {
		// 与 Django 一致：保持 pending 并提示已有任务，由用户先取消再重试。
		return 0, fail("pending", fmt.Sprintf("%s任务已存在（pending）", action))
	}

	packageRow, playbookID, extra, err := handler.prepareExporterDispatchWithGuard(ginContext, row, action, fail)
	if err != nil {
		var failure guardFailure
		if errors.As(err, &failure) && action == "uninstall" {
			return 0, fail(failure.status, failure.message)
		}
		return 0, err
	}
	content, err := playbookContent(ginContext, handler.db, playbookID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		return 0, fail("failed", fmt.Sprintf("%s 绑定的 %s Playbook 已不存在，请重新在监控软件仓库中选择", exporter, action))
	}

	summary := "已下发安装任务"
	if action == "uninstall" {
		summary = "已下发卸载任务"
	}
	now := time.Now().UTC()
	inventory := gin.H{"selected_host_ids": []int64{row.HostID}, "hosts": []gin.H{{
		"host_id": row.HostID, "host_name": row.HostName, "host_ip": row.HostIP,
		"group_id": nil, "group_name": "", "group_path": "", "agent_online": true,
	}}}
	inventoryJSON, _ := json.Marshal(inventory)
	extraJSON, _ := json.Marshal(extra)
	tx, err := handler.db.BeginTx(ginContext, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	queries := db.New(tx)
	if action == "install" {
		if err = installhistory.RequireHostNotRetiring(ginContext, queries, row.HostID); err != nil {
			return 0, err
		}
	}
	// Serialize dispatch per target and publish the desired state and job together.
	locked, err := queries.GetMonitorTargetPatchForUpdate(ginContext, row.ID)
	if err != nil {
		return 0, err
	}
	if locked.ManagedEnabled != row.ManagedEnabled || locked.ExporterType != row.ExporterType {
		return 0, apperror.New(apperror.CodeInvalidArgument, "Exporter 配置已变化，请刷新后重试")
	}
	latest, err := queries.GetTargetInstallHistoryForTimeout(ginContext, sql.NullInt64{Int64: row.ID, Valid: true})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if latest.Status == "pending" || latest.Status == "running" {
		return 0, apperror.New(apperror.CodeInvalidArgument, "有任务正在执行，请等待结束")
	}
	if retire || reinstall {
		state, err := queries.GetMonitorTargetState(ginContext, row.ID)
		if err != nil {
			return 0, err
		}
		active, err := queries.HasActiveMonitorTargetAutomationJob(ginContext, sql.NullInt64{Int64: row.ID, Valid: true})
		if err != nil {
			return 0, err
		}
		if active || state.InstallStatus == "pending" {
			return 0, apperror.New(apperror.CodeInvalidArgument, "Exporter 自动化任务尚未结束，请等待后重试")
		}
	}
	if (explicitUninstall && !retire) || reinstall {
		port := locked.ScrapePort
		if reinstall {
			port = reinstallPort
		}
		// 重新启用与安装任务一起提交；派发失败时保留原停用状态。
		if err := queries.UpdateMonitorTargetPatch(ginContext, db.UpdateMonitorTargetPatchParams{
			ExporterType: locked.ExporterType, ScrapePort: port, Labels: locked.Labels,
			Remark: locked.Remark, UpdateTime: now, ID: row.ID, ManagedEnabled: reinstall,
		}); err != nil {
			return 0, err
		}
	}
	jobID, err := queries.CreateMonitorTargetJob(ginContext, db.CreateMonitorTargetJobParams{
		CreateTime: now, UpdateTime: now, JobID: uuid.NewString(),
		InventorySnapshot: inventoryJSON, ExtraVars: extraJSON,
		ResultSummary:           json.RawMessage(fmt.Sprintf(`{"message":"%s %s job queued"}`, exporter, action)),
		TaskNameSnapshot:        fmt.Sprintf("%s %s", exporter, action),
		TemplateNameSnapshot:    exporter,
		TemplateContentSnapshot: content,
		WorkDirectorySnapshot:   packageRow.WorkDirectory,
		RequestedUsername:       "system",
	})
	if err != nil {
		return 0, err
	}
	historyID, err := queries.CreateTargetInstallHistory(ginContext, db.CreateTargetInstallHistoryParams{
		CreateTime: now, UpdateTime: now, Action: action,
		HostIDSnapshot:            sql.NullInt32{Int32: int32(row.HostID), Valid: true},
		HostNameSnapshot:          row.HostName,
		HostIpSnapshot:            row.HostIP,
		ExporterTypeSnapshot:      exporter,
		SummaryMessage:            summary,
		RequestedUsernameSnapshot: "system",
		StartTime:                 sql.NullTime{Time: now, Valid: true},
		HostID:                    sql.NullInt64{Int64: row.HostID, Valid: true},
		TargetID:                  sql.NullInt64{Int64: row.ID, Valid: true},
		AutomationJobIDSnapshot:   sql.NullInt64{Int64: jobID, Valid: true},
	})
	if err != nil {
		return 0, err
	}
	if retire {
		if err := queries.MarkRemovalInstallHistory(ginContext, historyID); err != nil {
			return 0, err
		}
	}
	if err = queries.MarkTargetInstallPending(ginContext, db.MarkTargetInstallPendingParams{
		InstallMessage: summary, UpdateTime: now, ID: row.ID,
	}); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if retire {
		return jobID, handler.runExporterJob(ginContext, row, action, jobID, historyID, now, true)
	}
	// 单独安装/卸载入口仍立即返回，历史记录展示最终结果。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if err := handler.runExporterJob(ctx, row, action, jobID, historyID, now, false); err != nil {
			log.Printf("run exporter task %d: %v", historyID, err)
		}
	}()
	return jobID, nil
}

func (handler *Handler) runExporterJob(ctx context.Context, row targetInstallRow, action string,
	jobID, historyID int64, dispatchedAt time.Time, retire bool) error {
	if handler.jobs != nil {
		_ = handler.jobs.RunJobByID(ctx, jobID)
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	finalStatus := "failed"
	var summaryMessage string
	var jobStatus string
	// 结果摘要里的 message 在应用层解析（原实现用 MySQL 的 JSON_UNQUOTE(JSON_EXTRACT(...))）。
	if summaryRow, err := db.New(handler.db).GetJobResultSummary(finishCtx, jobID); err == nil {
		jobStatus = summaryRow.Status
		var summaryBody struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(summaryRow.ResultSummary, &summaryBody) == nil {
			summaryMessage = summaryBody.Message
		}
		if jobStatus == "success" {
			finalStatus = "success"
		}
		if retire && (jobStatus == "pending" || jobStatus == "running") {
			return fmt.Errorf("Exporter 卸载作业 #%d 尚未结束，请稍后重试", jobID)
		}
	} else if retire {
		return fmt.Errorf("读取 Exporter 卸载作业 #%d：%w", jobID, err)
	}
	if summaryMessage == "" {
		summaryMessage = fmt.Sprintf("%s %s任务执行失败", row.ExporterType, action)
	}
	message := summaryMessage
	if finalStatus == "success" {
		message = ""
	}
	finish := time.Now().UTC()
	// 时长在应用层算：历史的 create_time 就是派发时刻（now），原实现用 MySQL 的 TIMESTAMPDIFF。
	committed, err := installhistory.Finish(finishCtx, handler.db, db.FinishTargetInstallHistoryParams{
		Status: finalStatus, SummaryMessage: message, EndTime: sql.NullTime{Time: finish, Valid: true},
		DurationSeconds: sql.NullFloat64{Float64: finish.Sub(dispatchedAt).Seconds(), Valid: true},
		UpdateTime:      finish, ID: historyID,
	}, func(q *db.Queries) (int64, error) {
		updated, err := q.FinishTargetInstallState(finishCtx, db.FinishTargetInstallStateParams{
			InstallStatus: finalStatus, InstallMessage: message, UpdateTime: finish, ID: row.ID,
		})
		if err != nil || updated != 1 || !retire || finalStatus != "success" {
			return updated, err
		}
		// Keep the successful uninstall and record removal atomic so retries skip completed components.
		return removeRetiredExporter(finishCtx, q, row.ID)
	})
	if err != nil {
		return fmt.Errorf("保存 Exporter 任务结果 #%d：%w", historyID, err)
	}
	if !committed {
		return fmt.Errorf("Exporter 任务已取消，未删除目标")
	}
	if finalStatus != "success" {
		return fmt.Errorf("%s", message)
	}
	return nil
}

type exporterPackageRow struct {
	Version            string
	Arch               string
	Family             string
	Major              string
	Format             string
	File               string
	SHA256             string
	ServiceFileContent string
	RunAsUser          string
	RunAsGroup         string
	WorkDirectory      string
}

// prepareExporterDispatch 选包、取 playbook 并组装 extra_vars。
// 失败原因写入 target.install_message（返回 nil error 时 handler 仍会返回目标对象）。
func (handler *Handler) prepareExporterDispatch(ginContext context.Context, target targetInstallRow, action string) (exporterPackageRow, int64, gin.H, error) {
	return handler.prepareExporterDispatchWithGuard(ginContext, target, action, func(status, message string) error {
		return handler.setTargetInstallState(ginContext, target.ID, status, message)
	})
}

func (handler *Handler) prepareExporterDispatchWithGuard(ginContext context.Context, target targetInstallRow, action string, fail func(string, string) error) (exporterPackageRow, int64, gin.H, error) {
	exporter := strings.TrimSpace(target.ExporterType)
	noop := exporterPackageRow{}
	if action == "uninstall" {
		row, err := db.New(handler.db).GetUninstallPackageForTarget(ginContext, exporter)
		if err == sql.ErrNoRows {
			return noop, 0, nil, guardFailure{status: "failed", message: fmt.Sprintf("本地软件仓库缺少 %s 的启用安装包，无法下发卸载任务", exporter)}
		}
		if err != nil {
			return noop, 0, nil, err
		}
		if !row.UninstallPlaybookTemplateID.Valid {
			return noop, 0, nil, guardFailure{status: "failed", message: fmt.Sprintf("%s 未配置卸载 Playbook，请在监控软件仓库中选择", exporter)}
		}
		return exporterPackageRow{
			Version: row.Version, Arch: row.Arch, Family: row.PlatformFamily, Major: row.PlatformMajor,
			Format: row.PackageFormat, File: row.File, SHA256: row.Sha256,
			ServiceFileContent: row.ServiceFileContent, RunAsUser: row.ServiceRunAsUser,
			RunAsGroup: row.ServiceRunAsGroup, WorkDirectory: row.WorkDirectory,
		}, row.UninstallPlaybookTemplateID.Int64, gin.H{"exporter_name": exporter, "service_name": exporter + ".service"}, nil
	}

	// 安装：按 /etc/os-release 与 CPU 架构选唯一适配包，rpm/deb 不做跨发行版兜底，tar.gz(any) 作可移植兜底。
	packageRows, err := db.New(handler.db).ListInstallPackagesForTarget(ginContext, exporter)
	if err != nil {
		return noop, 0, nil, err
	}
	candidates := make([]exporterPackageRow, 0, len(packageRows))
	playbookIDs := make([]sql.NullInt64, 0, len(packageRows))
	for _, packageRow := range packageRows {
		candidates = append(candidates, exporterPackageRow{
			Version: packageRow.Version, Arch: packageRow.Arch, Family: packageRow.PlatformFamily,
			Major: packageRow.PlatformMajor, Format: packageRow.PackageFormat, File: packageRow.File,
			SHA256: packageRow.Sha256, ServiceFileContent: packageRow.ServiceFileContent,
			RunAsUser: packageRow.ServiceRunAsUser, RunAsGroup: packageRow.ServiceRunAsGroup,
			WorkDirectory: packageRow.WorkDirectory,
		})
		playbookIDs = append(playbookIDs, packageRow.InstallPlaybookTemplateID)
	}
	if len(candidates) == 0 {
		return noop, 0, nil, fail("failed", fmt.Sprintf("本地软件仓库缺少 %s 的启用 exporter 安装包，请先上传对应的离线安装包", exporter))
	}
	family, major, arch := normalizeExporterPlatform(target)
	if arch == "" {
		// 架构来自资产采集（hosthardware）。缺了就先自动补采一次再继续选包，省去用户
		// 先手动去主机页采集再回来重试。补采失败/agent 离线时才回退到原来的提示。
		if handler.refreshHostInfo != nil && target.HostID != 0 {
			if refreshErr := handler.refreshHostInfo(ginContext, target.HostID); refreshErr == nil {
				if refreshed, loadErr := loadMonitorTargetRow(ginContext, handler.db, target.ID); loadErr == nil {
					family, major, arch = normalizeExporterPlatform(refreshed)
				}
			}
		}
	}
	if arch == "" {
		return noop, 0, nil, fail("failed", "主机架构信息缺失且自动采集未获取到，请确认 agent 在线后重试（或先执行资产采集）")
	}
	// 包格式取决于平台族（rhel→rpm、ubuntu/debian→deb），架构只参与 family/arch 匹配键。
	expectedFormat := map[string]string{"rhel": "rpm", "ubuntu": "deb", "debian": "deb"}[family]
	selected, playbookID := -1, sql.NullInt64{}
	if expectedFormat != "" {
		for index, item := range candidates {
			if item.Arch == arch && item.Family == family && item.Major == major && item.Format == expectedFormat {
				selected, playbookID = index, playbookIDs[index]
				break
			}
		}
	}
	if selected < 0 {
		// 通用 tar.gz 包以 platform_family=any 发布，作为可移植兜底。
		for index, item := range candidates {
			if item.Arch == arch && item.Format == "tar.gz" && item.Family == "any" && item.Major == "" {
				selected, playbookID = index, playbookIDs[index]
				break
			}
		}
	}
	if selected < 0 {
		familyLabel, majorLabel := family, major
		if familyLabel == "" {
			familyLabel = "unknown"
		}
		if majorLabel == "" {
			majorLabel = "unknown"
		}
		return noop, 0, nil, fail("failed",
			fmt.Sprintf("本地软件仓库缺少 %s 的 %s-%s/%s 安装包；请先上传匹配的离线 rpm/deb 包", exporter, familyLabel, majorLabel, arch))
	}
	if !playbookID.Valid {
		return noop, 0, nil, fail("failed", fmt.Sprintf("%s 未配置安装 Playbook，请在监控软件仓库中选择", exporter))
	}
	pkg := candidates[selected]
	packageLocalPath := filepath.Join(handler.packageRoot, filepath.FromSlash(pkg.File))
	if info, statErr := os.Stat(packageLocalPath); statErr != nil || info.IsDir() {
		return noop, 0, nil, fail("failed", fmt.Sprintf("%s 的安装包文件不存在，请重新上传并启用对应包", exporter))
	}
	// 同名同版本跨平台包的校验和清单，供 playbook 做一致性校验。
	checksumRows, err := db.New(handler.db).ListPackageChecksums(ginContext, db.ListPackageChecksumsParams{
		Name: exporter, Version: pkg.Version,
	})
	if err != nil {
		return noop, 0, nil, err
	}
	checksums := gin.H{}
	for _, checksumRow := range checksumRows {
		checksums[checksumRow.Os+"-"+checksumRow.Arch] = checksumRow.Sha256
	}
	extra := gin.H{
		"exporter_name":           exporter,
		"exporter_version":        pkg.Version,
		"service_name":            exporter + ".service",
		"service_file_content":    pkg.ServiceFileContent,
		"service_run_as_user":     defaultString(pkg.RunAsUser, "dj-agent"),
		"service_run_as_group":    defaultString(pkg.RunAsGroup, "dj-agent"),
		"package_local_path":      packageLocalPath,
		"package_file_name":       filepath.Base(pkg.File),
		"package_format":          pkg.Format,
		"package_platform_family": pkg.Family,
		"package_platform_major":  pkg.Major,
		"package_sha256":          pkg.SHA256,
		"checksums":               checksums,
	}
	return pkg, playbookID.Int64, extra, nil
}

// normalizeExporterPlatform 将 agent 上报的 os-release 与 uname 架构归一为仓库匹配键，
// 与 Django monitor/package_selector.normalize_host_platform 契约一致。
func normalizeExporterPlatform(row targetInstallRow) (family, major, arch string) {
	osID := strings.ToLower(strings.TrimSpace(row.OSID))
	osIDLike := strings.ToLower(strings.TrimSpace(row.OSIDLike))
	rhelIDs := map[string]bool{"rhel": true, "centos": true, "rocky": true, "almalinux": true, "ol": true}
	if rhelIDs[osID] {
		family = "rhel"
	} else {
		for _, id := range strings.Fields(osIDLike) {
			if rhelIDs[id] {
				family = "rhel"
				break
			}
		}
	}
	if family == "" {
		switch {
		case osID == "ubuntu":
			family = "ubuntu"
		case osID == "debian" || strings.Contains(osIDLike, "debian"):
			family = "debian"
		}
	}
	switch strings.ToLower(strings.TrimSpace(row.Architecture)) {
	case "x86_64", "amd64":
		arch = "amd64"
	case "aarch64", "arm64":
		arch = "arm64"
	}
	version := strings.TrimSpace(row.OSVersionID)
	if index := strings.Index(version, "."); index > 0 {
		major = version[:index]
	} else {
		major = version
	}
	return family, major, arch
}

// monitorTargetPending 检查目标最近一次安装/卸载历史是否仍在执行。
// 派发 goroutine 兜底 30 分钟超时，因此超过 31 分钟的 pending 视为进程中断遗留，
// 置为 failed 后放行本次下发（对应 Django 的 stale pending 过期逻辑）。
func monitorTargetPending(ginContext context.Context, pool *sql.DB, id int64) (bool, int64, error) {
	queries := db.New(pool)
	latest, err := queries.GetTargetInstallHistoryForTimeout(ginContext, sql.NullInt64{Int64: id, Valid: true})
	if err == sql.ErrNoRows {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	historyID, status, createTime := latest.ID, latest.Status, latest.CreateTime
	if status != "pending" && status != "running" {
		return false, historyID, nil
	}
	if time.Since(createTime) > 31*time.Minute {
		if _, err = queries.ExpireTargetInstallHistory(ginContext, db.ExpireTargetInstallHistoryParams{
			UpdateTime: time.Now().UTC(), ID: historyID,
		}); err != nil {
			return false, 0, err
		}
		return false, historyID, nil
	}
	return true, historyID, nil
}
