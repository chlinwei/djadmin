package monitor

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"autoadmin/internal/api/response"
	"autoadmin/internal/shared/apperror"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type managedAlertGroup struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IntervalSeconds int    `json:"interval_seconds"`
}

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
	intervals := make(map[string]int, len(draft.Groups))
	for _, group := range draft.Groups {
		intervals[group.Name] = group.IntervalSeconds
	}
	for i := range draft.Rules {
		interval, ok := intervals[draft.Rules[i].Group]
		if !ok {
			return draft, errors.New("managed alert draft rule has no group")
		}
		draft.Rules[i].IntervalSeconds = interval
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
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft) error {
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
			draft.Groups[i] = group
			for j := range draft.Rules {
				if draft.Rules[j].Group == existing.Name {
					draft.Rules[j].Group = group.Name
					draft.Rules[j].IntervalSeconds = group.IntervalSeconds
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
	err := handler.editManagedDraft(c, func(draft *managedAlertDraft) error {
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
		draft.Groups = slices.DeleteFunc(draft.Groups, func(group managedAlertGroup) bool { return ids[group.ID] })
		return nil
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{})
}
