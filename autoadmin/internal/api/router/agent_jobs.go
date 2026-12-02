package router

import (
	"context"
	"fmt"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/assets"
	"autoadmin/internal/baseline"
	"autoadmin/internal/inspection"
	"autoadmin/internal/job"
	"autoadmin/internal/logcollect"
	"autoadmin/internal/monitor"
)

type AgentJobs struct {
	baseline   *baseline.Handler
	inspection *inspection.Handler
	scope      *job.AgentScope
	monitor    *monitor.Handler
	assets     *assets.Service
	gateway    *agent.Gateway
	logcollect *logcollect.Handler
}

func (jobs *AgentJobs) Start(ctx context.Context) error {
	resumeBaseline, err := jobs.baseline.RecoverDispatches(ctx)
	if err != nil {
		return fmt.Errorf("recover baseline jobs: %w", err)
	}
	resumeInspection, err := jobs.inspection.RecoverDispatches(ctx)
	if err != nil {
		return fmt.Errorf("recover inspection jobs: %w", err)
	}
	// 只在 API 角色显式启动时恢复通知，而不是在构造路由（含测试和工具）时发信。
	jobs.scope.Go(func(context.Context) { jobs.monitor.RunMaintenanceDelivery(jobs.scope.Stopping()) })
	if jobs.gateway != nil {
		jobs.scope.Go(func(ctx context.Context) {
			jobs.assets.RunDeploymentRuntimePoller(ctx, jobs.scope.Stopping(), jobs.gateway)
		})
		jobs.scope.Go(func(context.Context) {
			jobs.logcollect.RunRuleAuditArchiveReconciler(jobs.scope.Stopping(), jobs.gateway)
		})
	}
	jobs.scope.Go(func(context.Context) {
		// Avoid treating all persisted targets as offline while agents reconnect.
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-jobs.scope.Stopping().Done():
			return
		case <-timer.C:
		}
		resumeBaseline()
		resumeInspection()
		jobs.inspection.RunScheduler(jobs.scope.Stopping())
	})
	return nil
}

func (jobs *AgentJobs) Shutdown(ctx context.Context) error {
	return jobs.scope.Shutdown(ctx)
}
