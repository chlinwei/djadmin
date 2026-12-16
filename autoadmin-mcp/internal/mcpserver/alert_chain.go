package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type alertChainInput struct {
	HistoryID int64 `json:"history_id" jsonschema:"Positive history ID from autoadmin_alert_history or autoadmin_current_alerts"`
}

type alertChainData struct {
	Alert struct {
		ID int64 `json:"id"`
	} `json:"alert"`
	PolicyTree struct {
		FinalPolicy struct {
			EventAllowed      *bool   `json:"event_allowed"`
			NotifyOnFiring    *bool   `json:"notify_on_firing"`
			NotifyOnResolved  *bool   `json:"notify_on_resolved"`
			UserGroupsLimited *bool   `json:"user_groups_limited"`
			MediaInherited    *bool   `json:"media_inherited"`
			EffectiveMediaIDs []int64 `json:"effective_media_ids"`
		} `json:"final_policy"`
	} `json:"policy_tree"`
	Event *struct {
		EventType          string     `json:"event_type"`
		Status             string     `json:"status"`
		AttemptCount       *int64     `json:"attempt_count"`
		MaintenanceWindows []struct{} `json:"maintenance_windows"`
	} `json:"event"`
	Medias []struct {
		Deliveries []struct {
			Status string `json:"status"`
		} `json:"deliveries"`
	} `json:"medias"`
}

type alertChainStrategy struct {
	EventAllowed      bool `json:"event_allowed"`
	NotifyOnFiring    bool `json:"notify_on_firing"`
	NotifyOnResolved  bool `json:"notify_on_resolved"`
	UserGroupsLimited bool `json:"user_groups_limited"`
	MediaInherited    bool `json:"media_inherited"`
	OutletCount       int  `json:"outlet_count"`
	Muted             bool `json:"muted"`
}

type alertChainEventOutcome struct {
	EventType              string `json:"event_type"`
	Status                 string `json:"status"`
	AttemptCount           int64  `json:"attempt_count"`
	MaintenanceWindowCount int    `json:"maintenance_window_count"`
}

type alertChainDeliveryOutcomes struct {
	Pending    int `json:"pending"`
	Sending    int `json:"sending"`
	Success    int `json:"success"`
	Failed     int `json:"failed"`
	Suppressed int `json:"suppressed"`
	Unknown    int `json:"unknown"`
}

type alertChainResult struct {
	HistoryID  int64                      `json:"history_id"`
	Strategy   alertChainStrategy         `json:"strategy"`
	Event      *alertChainEventOutcome    `json:"event"`
	Deliveries alertChainDeliveryOutcomes `json:"deliveries"`
}

// getAlertNotificationChain is the handler for autoadmin_alert_notification_chain.
func (c *djadminClient) getAlertNotificationChain(ctx context.Context, _ *mcp.CallToolRequest, input alertChainInput) (*mcp.CallToolResult, alertChainResult, error) {
	if input.HistoryID <= 0 {
		return nil, alertChainResult{}, fmt.Errorf("history_id must be a positive integer")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, alertChainResult{}, fmt.Errorf("could not authenticate to djadmin")
	}
	endpoint := c.baseURL.JoinPath("monitor/alert-notification/chain", strconv.FormatInt(input.HistoryID, 10)+"/")
	data, err := request[alertChainData](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return nil, alertChainResult{}, fmt.Errorf("could not read djadmin alert notification chain")
	}
	policy := data.PolicyTree.FinalPolicy
	if data.Alert.ID != input.HistoryID || policy.EventAllowed == nil || policy.NotifyOnFiring == nil ||
		policy.NotifyOnResolved == nil || policy.UserGroupsLimited == nil || policy.MediaInherited == nil ||
		policy.EffectiveMediaIDs == nil || data.Medias == nil {
		return nil, alertChainResult{}, fmt.Errorf("invalid djadmin alert notification chain")
	}
	result := alertChainResult{
		HistoryID: input.HistoryID,
		Strategy: alertChainStrategy{
			EventAllowed: *policy.EventAllowed, NotifyOnFiring: *policy.NotifyOnFiring,
			NotifyOnResolved: *policy.NotifyOnResolved, UserGroupsLimited: *policy.UserGroupsLimited,
			MediaInherited: *policy.MediaInherited, OutletCount: len(policy.EffectiveMediaIDs),
			Muted: len(policy.EffectiveMediaIDs) == 0,
		},
	}
	// The top-level event can survive removed or muted outlets; do not infer it from the current outlets.
	if event := data.Event; event != nil {
		if event.AttemptCount == nil || *event.AttemptCount < 0 || event.MaintenanceWindows == nil {
			return nil, alertChainResult{}, fmt.Errorf("invalid djadmin alert notification event")
		}
		result.Event = &alertChainEventOutcome{
			EventType: alertChainKnownValue(event.EventType, "firing", "resolved"),
			Status: alertChainKnownValue(event.Status, "pending", "sending", "success", "failed",
				"suppressed", "skipped", "partial_muted", "partial_skipped"),
			AttemptCount: *event.AttemptCount, MaintenanceWindowCount: len(event.MaintenanceWindows),
		}
	}
	// Only delivery rows visible under current outlets are counted; no per-recipient data leaves the adapter.
	for _, media := range data.Medias {
		if media.Deliveries == nil || (data.Event == nil && len(media.Deliveries) > 0) {
			return nil, alertChainResult{}, fmt.Errorf("invalid djadmin alert notification deliveries")
		}
		for _, delivery := range media.Deliveries {
			switch delivery.Status {
			case "pending":
				result.Deliveries.Pending++
			case "sending":
				result.Deliveries.Sending++
			case "success":
				result.Deliveries.Success++
			case "failed":
				result.Deliveries.Failed++
			case "suppressed":
				result.Deliveries.Suppressed++
			default:
				result.Deliveries.Unknown++
			}
		}
	}
	return nil, result, nil
}

// Copy only fixed vocabulary; status fields must not become an arbitrary text channel.
func alertChainKnownValue(value string, allowed ...string) string {
	for _, known := range allowed {
		if value == known {
			return known
		}
	}
	return "unknown"
}
