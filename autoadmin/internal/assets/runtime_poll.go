package assets

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/job"
	db "autoadmin/internal/platform/database/generated"
)

const deploymentCheckInterval = time.Minute

// RunDeploymentRuntimePoller runs only in the API role that owns the Agent sessions.
func (s *Service) RunDeploymentRuntimePoller(ctx, stopping context.Context, gateway *agent.Gateway) {
	ticker := time.NewTicker(deploymentCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stopping.Done():
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			if stopping.Err() != nil {
				return
			}
			targets, err := s.repository.queries.ListScheduledDeploymentChecks(stopping)
			if err != nil {
				if stopping.Err() == nil {
					slog.Error("list scheduled deployment checks", "error", err)
				}
				continue
			}
			pollDeploymentHosts(ctx, stopping, targets, func(ctx context.Context, id int64) {
				if _, err := s.executeDeploymentControl(ctx, gateway, id, "status"); err != nil &&
					ctx.Err() == nil && !errors.Is(err, ErrAgentUnavailable) {
					slog.Warn("scheduled deployment runtime check failed", "deployment_id", id, "error", err)
				}
			})
		}
	}
}

func pollDeploymentHosts(ctx, stopping context.Context, targets []db.ListScheduledDeploymentChecksRow, check func(context.Context, int64)) {
	var hosts []int64
	byHost := make(map[int64][]int64)
	for _, target := range targets {
		if len(byHost[target.HostID]) == 0 {
			hosts = append(hosts, target.HostID)
		}
		byHost[target.HostID] = append(byHost[target.HostID], target.ID)
	}
	// Serialize checks on each host and bound global load. Wait for the round
	// before accepting another tick; a slow host must not duplicate checks.
	slots := make(chan struct{}, 8)
	var active sync.WaitGroup
	for _, host := range hosts {
		if !job.AcquireAgentSlot(ctx, stopping, slots) {
			break
		}
		active.Go(func() {
			defer func() { <-slots }()
			for _, id := range byHost[host] {
				if stopping.Err() != nil || ctx.Err() != nil {
					return
				}
				check(ctx, id)
			}
		})
	}
	active.Wait()
}
