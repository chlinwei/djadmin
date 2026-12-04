package linuxaudit

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"

	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
)

func (h *Handler) BatchDelete(cleanArchive func(context.Context, *db.Queries, int64) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			IDs []int64 `json:"ids" binding:"required,min=1,max=100,dive,gt=0"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			response.Error(c, apperror.ErrInvalidRequest)
			return
		}
		ctx := c.Request.Context()
		claims, _ := identity.ClaimsFromContext(c)
		slices.Sort(input.IDs)
		results := make([]response.BatchResult, 0, len(input.IDs))
		for _, id := range slices.Compact(input.IDs) {
			err := h.purgeRule(ctx, id, cleanArchive)
			slog.InfoContext(ctx, "Linux audit rule permanent deletion", "actor", claims.Username, "rule_id", id, "error", err)
			results = append(results, response.BatchItem(id, err))
		}
		response.Batch(c, results)
	}
}

func (h *Handler) purgeRule(ctx context.Context, id int64, cleanArchive func(context.Context, *db.Queries, int64) error) error {
	return h.transact(ctx, func(q *db.Queries) error {
		if _, err := q.LockLinuxAuditRule(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil // An interrupted response may follow a committed purge.
			}
			return err
		}
		if err := requireUnassigned(ctx, q, id); err != nil {
			return err
		}
		// If Elasticsearch fails or SQL rolls back, keep the keys and stream
		// ownership needed to retry any work that was only partially completed.
		if err := cleanArchive(ctx, q, id); err != nil {
			return err
		}
		for _, remove := range []func(context.Context, int64) error{
			q.DeleteLinuxAuditRuleArchiveRoutes, q.DeleteLinuxAuditRuleArchiveStreams,
			q.DeleteLinuxAuditRuleTasks, q.DeleteLinuxAuditRuleVersions, q.DeleteLinuxAuditRule,
		} {
			if err := remove(ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
}
