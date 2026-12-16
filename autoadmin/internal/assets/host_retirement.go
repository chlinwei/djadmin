package assets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	"autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/batchwrite"
	"autoadmin/internal/shared/installhistory"

	"github.com/gin-gonic/gin"
)

func (handler *Handler) ConfigureHostRetirement(schedule func(context.Context, int64) error,
	exporters, filebeat func(context.Context, int64) error) {
	handler.scheduleHostRetirement = schedule
	handler.retireHostExporters = exporters
	handler.retireHostFilebeat = filebeat
}

func (handler *Handler) HostRetirements(c *gin.Context) {
	ids, err := requiredIDListQuery(c, "ids")
	if err != nil || len(ids) > 100 {
		respond(c, nil, ErrInvalid)
		return
	}
	rows, err := handler.service.repository.queries.ListHostRetirements(c, batchwrite.UniqueIDs(ids))
	respond(c, gin.H{"results": rows}, err)
}

func (handler *Handler) StartHostRetirement(c *gin.Context) {
	ids, ok := batchDeleteIDs(c)
	if !ok {
		return
	}
	if handler.scheduleHostRetirement == nil {
		response.Error(c, apperror.ErrInternal)
		return
	}
	claims, _ := identity.ClaimsFromContext(c)
	results := make([]response.BatchResult, 0, len(ids))
	for _, id := range batchwrite.UniqueIDs(ids) {
		jobID, err := handler.submitHostRetirement(c, claims, id)
		item := response.BatchItem(id, err)
		if err == nil {
			item.Detail = gin.H{"job_id": jobID}
		}
		results = append(results, item)
	}
	response.Batch(c, results)
}

func (handler *Handler) submitHostRetirement(ctx context.Context, claims *identity.Claims, id int64) (int64, error) {
	var jobID int64
	reused := false
	err := database.InTransaction(ctx, handler.service.repository.pool, func(q *db.Queries) error {
		// Target registration and install lock this same host before checking for an active retirement.
		host, err := q.LockHostForDeletion(ctx, id)
		if err != nil {
			return err
		}
		latest, err := q.GetLatestHostRetirement(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if latest.JobStatus == "pending" || latest.JobStatus == "running" {
			jobID, reused = latest.BatchJobID, true
			return nil
		}
		refs, err := q.ListHostDeleteReferences(ctx, []int64{id})
		if err != nil {
			return err
		}
		if err := hostRetirementPreflight(refs); err != nil {
			return err
		}
		if err := hostRetirementPermissions(claims, refs); err != nil {
			return err
		}
		now := time.Now().UTC()
		jobID, err = q.CreateLogBatchJob(ctx, db.CreateLogBatchJobParams{
			CreateTime: now, UpdateTime: now, Action: installhistory.HostRetirementAction,
			TotalCount: 1, Concurrency: 1, RequestedUsername: claims.Username,
			RequestedUserID: sql.NullInt64{Int64: int64(claims.UserID), Valid: claims.UserID > 0},
		})
		if err != nil {
			return err
		}
		return q.CreateLogBatchJobItem(ctx, db.CreateLogBatchJobItemParams{
			CreateTime: now, UpdateTime: now, BatchJobID: jobID,
			TargetID: id, HostID: id, HostName: host.InstanceName.String, HostIp: host.Ip.String,
		})
	})
	if err != nil {
		return 0, err
	}
	if !reused {
		if err := handler.scheduleHostRetirement(ctx, jobID); err != nil {
			// The committed pending job is retried by the queue reconciler even if publication failed.
			slog.ErrorContext(ctx, "publish host retirement", "job_id", jobID, "error", err)
		}
	}
	return jobID, nil
}

func hostRetirementPermissions(claims *identity.Claims, refs []db.ListHostDeleteReferencesRow) error {
	if claims == nil {
		return apperror.ErrTokenInvalid
	}
	for _, ref := range refs {
		var required []string
		switch ref.Kind {
		case "monitor":
			required = []string{"monitor:view", "monitor:update", "monitor:delete", "monitor:execute"}
		case "log_target":
			required = []string{"monitor:view", "monitor:log_collect:view", "monitor:log_collect:delete", "monitor:log_collect:execute"}
		}
		for _, permission := range required {
			if !middleware.HasPermission(claims, permission) {
				return apperror.New(403, fmt.Sprintf("缺少退役所需权限：%s", permission))
			}
		}
	}
	return nil
}

func hostRetirementPreflight(refs []db.ListHostDeleteReferencesRow) error {
	for _, ref := range refs {
		switch ref.Kind {
		case "monitor", "log_target", "credential", "system_snapshot", "hardware_snapshot", "disk_snapshot",
			"runtime_snapshot", "webssh_history", "automation_history", "agent_history", "install_history", "install_removal_pending":
			continue
		}
		labels := map[string]string{
			"deployment": "部署实例", "shared_log": "共享日志源", "linux_audit": "Linux 审计绑定",
			"ssh_audit": "SSH 登录审计", "webssh_active": "未结束的 WebSSH 会话",
			"automation_active": "未结束的自动化执行", "agent_active": "未结束的 Agent 作业",
			"install_active": "未结束或状态待确认的监控安装/卸载作业",
		}
		label := labels[ref.Kind]
		if label == "" {
			label = ref.Kind
		}
		return apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("先处理%s #%d，再重试主机退役", label, ref.ExampleID))
	}
	return nil
}

func (handler *Handler) RunHostRetirement(ctx context.Context, id int64) error {
	q := handler.service.repository.queries
	if _, err := q.GetHostTargetIdentity(ctx, id); errors.Is(err, sql.ErrNoRows) {
		// A replay after the final delete committed must not report a failure.
		return nil
	} else if err != nil {
		return err
	}
	refs, err := q.ListHostDeleteReferences(ctx, []int64{id})
	if err != nil {
		return err
	}
	if err := hostRetirementPreflight(refs); err != nil {
		return err
	}
	if handler.retireHostExporters == nil || handler.retireHostFilebeat == nil {
		return fmt.Errorf("主机退役组件卸载器未装配")
	}
	exporterErr := handler.retireHostExporters(ctx, id)
	filebeatErr := handler.retireHostFilebeat(ctx, id)
	if exporterErr != nil || filebeatErr != nil {
		exporters, filebeat := "监控目标已清理或无需清理", "Filebeat 目标已清理或无需清理"
		if exporterErr != nil {
			exporters = exporterErr.Error()
		}
		if filebeatErr != nil {
			filebeat = filebeatErr.Error()
		}
		return fmt.Errorf("%s；%s。保留主机，可重试退役", exporters, filebeat)
	}
	refs, err = q.ListHostDeleteReferences(ctx, []int64{id})
	if err != nil {
		return err
	}
	if err := hostRetirementPreflight(refs); err != nil {
		return err
	}
	// The existing transactional host deletion rechecks FK constraints under the host lock.
	err = handler.service.DeleteHost(ctx, id)
	if !errors.Is(err, ErrDeleteProtected) {
		return err
	}
	// Requery only after rollback: a concurrent reference can appear after the final preflight.
	refs, err = q.ListHostDeleteReferences(ctx, []int64{id})
	if err != nil {
		slog.ErrorContext(ctx, "load references after rejected host retirement", "host_id", id, "error", err)
		return fmt.Errorf("主机 #%d 删除被数据库拒绝，且无法查询阻塞项；主机已保留", id)
	}
	if err := hostRetirementPreflight(refs); err != nil {
		return err
	}
	for _, ref := range refs {
		switch ref.Kind {
		case "monitor":
			return fmt.Errorf("主机 #%d 仍有监控目标 #%d，请重试退役", id, ref.ExampleID)
		case "log_target":
			return fmt.Errorf("主机 #%d 仍有 Filebeat 目标 #%d，请重试退役", id, ref.ExampleID)
		}
	}
	return fmt.Errorf("主机 #%d 删除被数据库外键拒绝，现有预检未识别该引用；主机已保留，请管理员查看后端日志", id)
}
