//go:build !linux

package executor

import (
	"context"
	"errors"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func configureAuditArchive(ctx context.Context, job protocol.Job) protocol.JobResult {
	return runLinuxAudit(ctx, job)
}

func RunRuleAuditArchive(context.Context) {}

func hasConfiguredRuleAuditArchive() (bool, error) { return false, nil }

func runLinuxAudit(_ context.Context, job protocol.Job) protocol.JobResult {
	return failedJobResult(job, time.Now(), errors.New("Linux audit is only supported on Linux"))
}
