package monitor

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"autoadmin/internal/api/response"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/alertscope"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type managedAlertGroup = alertscope.Group

type managedAlertDraft struct {
	Rules  []managedRule       `json:"rules"`
	Groups []managedAlertGroup `json:"groups"`
}

func decodeManagedAlertDraft(raw []byte) (managedAlertDraft, error) {
	var draft managedAlertDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return draft, err
	}
	if draft.Rules == nil || draft.Groups == nil {
		return draft, errors.New("invalid managed alert draft document")
	}
	groups := make(map[string]managedAlertGroup, len(draft.Groups))
	for _, group := range draft.Groups {
		if err := validateAlertGroupScope(group); err != nil {
			return draft, err
		}
		groups[group.Name] = group
	}
	for i := range draft.Rules {
		group, ok := groups[draft.Rules[i].Group]
		if !ok {
			return draft, errors.New("managed alert draft rule has no group")
		}
		draft.Rules[i].IntervalSeconds = group.IntervalSeconds
		draft.Rules[i].ApplicationID = group.ApplicationID
		draft.Rules[i].ServiceIDs = nil
	}
	return draft, nil
}

func (draft *managedAlertDraft) groupByName(name string) (managedAlertGroup, bool) {
	for _, group := range draft.Groups {
		if group.Name == name {
			return group, true
		}
	}
	return managedAlertGroup{}, false
}

func (handler *Handler) SaveManagedAlertGroup(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	var group managedAlertGroup
	if c.ShouldBindJSON(&group) != nil {
		response.Error(c, apperror.ErrInvalidRequest)
		return
	}
	group.Name = strings.TrimSpace(group.Name)
	if !ruleNamePattern.MatchString(group.Name) || !validManagedAlertInterval(group.IntervalSeconds) {
		response.Error(c, apperror.New(apperror.CodeInvalidArgument, "规则组名称或评估间隔无效"))
		return
	}
	group.ID = c.Param("id")
	if err := validateAlertGroupScope(group); err != nil {
		response.Error(c, err)
		return
	}
	if group.ApplicationID > 0 {
		if _, err := db.New(handler.db).GetApplication(c, group.ApplicationID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				err = apperror.New(apperror.CodeInvalidArgument, "应用不存在，请重新选择")
			}
			response.Error(c, err)
			return
		}
	}
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft, q *db.Queries) error {
		if existing, ok := draft.groupByName(group.Name); ok && existing.ID != group.ID {
			return apperror.New(apperror.CodeInvalidArgument, "规则组名称已存在")
		}
		if group.ID == "" {
			if len(draft.Groups) >= 100 {
				return apperror.New(apperror.CodeInvalidArgument, "最多支持 100 个规则组")
			}
			group.ID = uuid.NewString()
			draft.Groups = append(draft.Groups, group)
			return nil
		}
		for i, existing := range draft.Groups {
			if existing.ID != group.ID {
				continue
			}
			if existing.Scope == alertScopeApplication && group.Scope == "" {
				return apperror.New(apperror.CodeInvalidArgument, "请明确选择应用级规则组的新监控范围")
			}
			if existing.ApplicationID > 0 && existing.ApplicationID != group.ApplicationID {
				if err := requireUnboundAlertGroup(c, q, existing); err != nil {
					return err
				}
			}
			draft.Groups[i] = group
			for j := range draft.Rules {
				if draft.Rules[j].Group == existing.Name {
					draft.Rules[j].Group = group.Name
					draft.Rules[j].IntervalSeconds = group.IntervalSeconds
					draft.Rules[j].ApplicationID = group.ApplicationID
				}
			}
			return nil
		}
		return apperror.New(apperror.CodeNotFound, "规则组不存在")
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, group)
}

func (handler *Handler) DeleteManagedAlertGroups(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	var input struct {
		IDs []string `json:"ids"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.IDs) == 0 || len(input.IDs) > 100 {
		response.Error(c, apperror.New(apperror.CodeInvalidArgument, "请选择要删除的规则组"))
		return
	}
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft, q *db.Queries) error {
		ids := make(map[string]bool, len(input.IDs))
		for _, id := range input.IDs {
			ids[id] = true
		}
		names := make(map[string]bool, len(ids))
		for _, group := range draft.Groups {
			if ids[group.ID] {
				names[group.Name] = true
			}
		}
		if len(names) != len(ids) {
			return apperror.New(apperror.CodeNotFound, "部分规则组不存在，请刷新后重试")
		}
		for _, rule := range draft.Rules {
			if names[rule.Group] {
				return apperror.New(apperror.CodeInvalidArgument, "规则组「"+rule.Group+"」还有规则，请先迁移或删除组内规则")
			}
		}
		for _, group := range draft.Groups {
			if ids[group.ID] && group.ApplicationID > 0 {
				if err := requireUnboundAlertGroup(c, q, group); err != nil {
					return err
				}
			}
		}
		draft.Groups = slices.DeleteFunc(draft.Groups, func(group managedAlertGroup) bool { return ids[group.ID] })
		return nil
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{})
}

func requireUnboundAlertGroup(c *gin.Context, q *db.Queries, group managedAlertGroup) error {
	count, err := q.CountAlertGroupBindings(c, group.ID)
	if err != nil {
		return err
	}
	if count > 0 {
		return apperror.New(apperror.CodeInvalidArgument, "规则组「"+group.Name+"」仍有逻辑服务使用，请先解除关联")
	}
	return nil
}
