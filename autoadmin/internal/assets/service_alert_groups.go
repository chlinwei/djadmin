package assets

import (
	"context"
	"fmt"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/alertscope"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
)

func (handler *Handler) ApplicationServiceAlertGroupOptions(c *gin.Context) {
	application, err := optionalIDQuery(c, "application_id")
	if err != nil || application <= 0 {
		response.Error(c, apperror.New(apperror.CodeInvalidArgument, "请选择应用"))
		return
	}
	raw, err := handler.service.repository.queries.GetManagedAlertDraft(c.Request.Context())
	if err != nil {
		response.Error(c, err)
		return
	}
	options, err := alertscope.Options(raw, application)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"results": options})
}

func validateServiceAlertGroups(options []alertscope.Option, ids []string) ([]alertscope.Option, error) {
	available := make(map[string]alertscope.Option, len(options))
	for _, option := range options {
		available[option.ID] = option
	}
	selected := make([]alertscope.Option, 0, len(ids))
	for _, id := range ids {
		option, ok := available[id]
		if !ok {
			return nil, apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("告警组 %s 重复、不存在或不属于此应用", id))
		}
		delete(available, id)
		selected = append(selected, option)
	}
	return selected, nil
}

func saveServiceAlertGroups(ctx context.Context, q *db.Queries, serviceID, applicationID int64, existing bool, submitted *[]string) error {
	var ids []string
	if submitted != nil {
		ids = *submitted
	} else if existing {
		var err error
		ids, err = q.ListServiceAlertGroupIDs(ctx, serviceID)
		if err != nil {
			return err
		}
	}
	if len(ids) > 100 {
		return apperror.New(apperror.CodeInvalidArgument, "最多可关联 100 个告警组")
	}
	if len(ids) > 0 || (existing && submitted != nil) {
		// Serialize selection changes with rule group edits and the final publication check.
		raw, err := q.LockManagedAlertDraft(ctx)
		if err != nil {
			return err
		}
		options, err := alertscope.Options(raw, applicationID)
		if err != nil {
			return err
		}
		if _, err := validateServiceAlertGroups(options, ids); err != nil {
			return err
		}
	}
	if submitted == nil || (!existing && len(ids) == 0) {
		return nil
	}
	if existing {
		if err := q.DeleteServiceAlertGroups(ctx, serviceID); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if err := q.AddServiceAlertGroup(ctx, db.AddServiceAlertGroupParams{ServiceID: serviceID, GroupID: id}); err != nil {
			return err
		}
	}
	return nil
}
