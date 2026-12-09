package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"autoadmin/internal/agent"
	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/middleware"
	"autoadmin/internal/api/response"
	"autoadmin/internal/identity"
	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
)

const loginSessionWhatPermission = "security:linux-login:session-command"

type currentLoginSession struct {
	User    string     `json:"user"`
	TTY     string     `json:"tty"`
	Source  string     `json:"source"`
	LoginAt *time.Time `json:"login_at,omitempty"`
	Idle    string     `json:"idle"`
	What    string     `json:"what,omitempty"`
}

type currentLoginHost struct {
	ID          int64                 `json:"host_id"`
	Status      string                `json:"status"`
	CollectedAt *time.Time            `json:"collected_at,omitempty"`
	Sessions    []currentLoginSession `json:"sessions"`
}

func loginSessionHostIDs(raw string) ([]int64, error) {
	parts := strings.Split(raw, ",")
	if len(parts) > 10 {
		return nil, errors.New("单次最多采集 10 台主机")
	}
	ids := make([]int64, 0, len(parts))
	seen := make(map[int64]bool, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id < 1 || strings.Trim(part, "0123456789") != "" || seen[id] {
			return nil, errors.New("ids 必须为逗号分隔且不重复的正整数")
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

func decodeCurrentLoginSessions(raw string, includeWhat bool) ([]currentLoginSession, error) {
	var receipt struct{ Sessions []currentLoginSession }
	if len(raw) > 256*1024 || json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Sessions == nil || len(receipt.Sessions) > 128 {
		return nil, errors.New("invalid login session receipt")
	}
	for i := range receipt.Sessions {
		s := &receipt.Sessions[i]
		if s.User == "" || s.TTY == "" || len(s.User) > 256 || len(s.TTY) > 256 || len(s.Source) > 512 ||
			len(s.Idle) > 32 || len(s.What) > 2048 {
			return nil, errors.New("invalid login session fields")
		}
		if !includeWhat {
			s.What = ""
		}
	}
	return receipt.Sessions, nil
}

// This process-wide limit also bounds simultaneous refreshes from different users.
var loginSessionSlots = make(chan struct{}, 4)

func (h *Handler) SSHLoginCurrentSessions(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ids, err := loginSessionHostIDs(c.Query("ids"))
	if err != nil {
		response.BusinessError(c, 400, err.Error(), nil)
		return
	}
	if h.gateway == nil {
		response.BusinessError(c, 503, "Agent 通道未启用", nil)
		return
	}
	claims, _ := identity.ClaimsFromContext(c)
	includeWhat := middleware.HasPermission(claims, loginSessionWhatPermission)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	generations := h.gateway.ReadySessionGenerations()
	params := `{"include_what":false}`
	if includeWhat {
		params = `{"include_what":true}`
	}
	results := make([]currentLoginHost, len(ids))
	var workers sync.WaitGroup
	for i, id := range ids {
		workers.Go(func() {
			result := currentLoginHost{ID: id, Status: "failed"}
			defer func() { results[i] = result }()
			host, err := db.New(h.db).GetHost(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				result.Status = "unavailable"
				return
			}
			if err != nil {
				slog.WarnContext(ctx, "current login session host lookup failed", "host_id", id)
				return
			}
			instance := host.InstanceName.String
			generation := generations[instance]
			if generation == 0 {
				result.Status = "offline"
				return
			}
			select {
			case loginSessionSlots <- struct{}{}:
				defer func() { <-loginSessionSlots }()
			case <-ctx.Done():
				result.Status = "timeout"
				return
			}
			runCtx, stop := context.WithTimeout(ctx, 6*time.Second)
			defer stop()
			reply, err := h.gateway.ExecuteOnSession(runCtx, instance, generation, &pb.AutomationExecuteRequest{
				Type: "custom", Action: "observe_login_sessions", ParamsJson: params, TimeoutSeconds: 5,
			})
			switch {
			case errors.Is(err, agent.ErrAgentOffline):
				result.Status = "offline"
				return
			case runCtx.Err() != nil:
				result.Status = "timeout"
				return
			case err != nil || reply == nil || reply.Status != "success" || reply.ExitCode != 0:
				return
			}
			sessions, err := decodeCurrentLoginSessions(reply.ResultDataJson, includeWhat)
			if err != nil {
				slog.WarnContext(ctx, "invalid current login session receipt", "host_id", id)
				return
			}
			now := time.Now().UTC()
			result.Status, result.CollectedAt, result.Sessions = "collected", &now, sessions
		})
	}
	workers.Wait()
	response.Success(c, results)
}
