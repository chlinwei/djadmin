package installhistory

import (
	"context"
	"database/sql"
	"errors"

	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
)

const HostRetirementAction = "retire_host"

// RequireHostNotRetiring runs in the caller's transaction and locks in the same order as retirement submission.
func RequireHostNotRetiring(ctx context.Context, q *db.Queries, hostID int64) error {
	if _, err := q.LockHostForDeletion(ctx, hostID); err != nil {
		return err
	}
	retirement, err := q.GetLatestHostRetirement(ctx, hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if retirement.JobStatus == "pending" || retirement.JobStatus == "running" {
		return apperror.New(apperror.CodeInvalidArgument, "主机正在退役，不能重新安装采集或监控组件")
	}
	return nil
}
