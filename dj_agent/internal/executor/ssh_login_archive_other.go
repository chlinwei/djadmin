//go:build !linux

package executor

import (
	"context"
	"errors"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

func configureSSHLoginArchive(_ context.Context, job protocol.Job) protocol.JobResult {
	return failedJobResult(job, time.Now(), errors.New("SSH login archive is supported only on Linux"))
}

func hasConfiguredSSHLoginArchive() (bool, error) { return false, nil }
