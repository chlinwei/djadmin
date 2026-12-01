package alertscope

import (
	"encoding/json"
	"errors"
)

const Application = "application"

type Group struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IntervalSeconds int    `json:"interval_seconds"`
	Scope           string `json:"scope,omitempty"`
	ApplicationID   int64  `json:"application_id,omitempty"`
}

type Option struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func Options(raw []byte, applicationID int64) ([]Option, error) {
	var draft struct {
		Groups []Group `json:"groups"`
	}
	if err := json.Unmarshal(raw, &draft); err != nil {
		return nil, err
	}
	if draft.Groups == nil {
		return nil, errors.New("invalid managed alert draft groups")
	}
	options := make([]Option, 0)
	for _, group := range draft.Groups {
		if group.Scope == Application && group.ApplicationID == applicationID {
			options = append(options, Option{ID: group.ID, Name: group.Name})
		}
	}
	return options, nil
}
