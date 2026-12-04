package logcollect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"autoadmin/internal/agent/pb"
	"autoadmin/internal/api/response"
	platformdb "autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

const (
	auditArchivePoll    = 10 * time.Second
	auditArchiveRefresh = 5 * time.Minute
	// Filebeat startup probes can take over 20 seconds on slow hosts.
	// Leave room for the rest of the Agent work without exceeding its 60s expiry limit.
	auditArchiveBudget       = 40 * time.Second
	auditArchivePrepareTime  = 30 * time.Second
	auditArchiveReceiptGrace = 3 * time.Second
	auditArchiveMaxRoutes    = 256
	auditArchiveManualBudget = auditArchivePrepareTime + auditArchiveBudget + auditArchiveReceiptGrace + 7*time.Second
)

type ruleAuditArchiveGateway interface {
	ReadySessionGenerations() map[string]uint64
	ExecuteOnSession(context.Context, string, uint64, *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error)
}

type ruleAuditRoute struct {
	Key        string              `json:"key"`
	Stream     string              `json:"stream"`
	ExecFile   string              `json:"exec_file,omitempty"`
	Directory  *ruleAuditDirectory `json:"directory,omitempty"`
	Command    string              `json:"command,omitempty"`
	Permission json.RawMessage     `json:"permission,omitempty"`
	Syscall    json.RawMessage     `json:"syscall,omitempty"`
}

type ruleAuditDirectory struct {
	Path        string `json:"path"`
	Permissions string `json:"permissions"`
}

type ruleAuditArchiveRequest struct {
	HostID    string           `json:"host_id"`
	Output    string           `json:"output"`
	Routes    []ruleAuditRoute `json:"routes"`
	ExpiresAt string           `json:"expires_at"`
}

type ruleAuditArchiveState struct {
	generation uint64
	clusterID  int64
	prefix     string
	output     string
	desired    []db.ListDesiredLinuxAuditArchivesRow
	refreshAt  time.Time
	retryAt    time.Time
}

// RunRuleAuditArchiveReconciler only runs on the API role that owns the Agent
// sessions. SQL is authoritative; receipt caching only suppresses repeat writes.
func (handler *Handler) RunRuleAuditArchiveReconciler(ctx context.Context, gateway ruleAuditArchiveGateway) {
	policies := make(map[db.ListLinuxAuditArchivePoliciesRow]time.Time)
	ticker := time.NewTicker(auditArchivePoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		handler.reconcileRuleAuditArchives(ctx, gateway)
		handler.reconcileRuleAuditPolicies(ctx, policies)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (handler *Handler) reconcileRuleAuditArchives(ctx context.Context, gateway ruleAuditArchiveGateway) {
	sessions := gateway.ReadySessionGenerations()
	if len(sessions) == 0 {
		return
	}
	q := db.New(handler.db)
	queryCtx, cancel := context.WithTimeout(ctx, auditArchivePoll)
	hosts, err := q.ListLinuxAuditArchiveHosts(queryCtx)
	cancel()
	if err != nil {
		slog.WarnContext(ctx, "cannot load Linux audit archive hosts", "error", err)
		return
	}
	loadCluster := handler.ruleAuditClusterLoader(ctx)
	// Many hosts share the same rule and environment. Provision once per
	// distinct storage revision per pass, not once per bound host.
	var prepared sync.Map
	var group errgroup.Group
	group.SetLimit(8)
	for _, host := range hosts {
		if ctx.Err() != nil {
			break
		}
		generation := sessions[host.InstanceName.String]
		if generation == 0 {
			continue
		}
		group.Go(func() error {
			_, err := handler.syncRuleAuditHost(ctx, gateway, q, host, generation, false, loadCluster, &prepared)
			if err != nil && !errors.Is(err, errAuditArchiveBusy) && ctx.Err() == nil {
				slog.WarnContext(ctx, "Linux audit archive reconciliation failed", "host_id", host.ID, "error", err)
			}
			return nil
		})
	}
	_ = group.Wait()
}

var errAuditArchiveBusy = errors.New("主机归档同步正在进行，或上一次下发尚未确认，请稍后重试")

func (handler *Handler) ruleAuditClusterLoader(ctx context.Context) func() (elasticsearchCluster, error) {
	return sync.OnceValues(func() (elasticsearchCluster, error) {
		clusterCtx, cancel := context.WithTimeout(ctx, auditArchivePoll)
		defer cancel()
		return handler.defaultElasticsearchCluster(clusterCtx)
	})
}

func (handler *Handler) syncRuleAuditHost(ctx context.Context, gateway ruleAuditArchiveGateway, q *db.Queries, host db.ListLinuxAuditArchiveHostsRow, generation uint64, force bool, loadCluster func() (elasticsearchCluster, error), prepared *sync.Map) (ruleAuditArchiveState, error) {
	if !handler.auditArchivePurge.TryRLock() {
		return ruleAuditArchiveState{}, errAuditArchiveBusy
	}
	defer handler.auditArchivePurge.RUnlock()
	// Both triggers share the receipt and expiry fence: a manual retry must
	// not race a periodic write or replace a command that might still execute.
	if _, busy := handler.auditArchiveActive.LoadOrStore(host.ID, struct{}{}); busy {
		return ruleAuditArchiveState{}, errAuditArchiveBusy
	}
	defer handler.auditArchiveActive.Delete(host.ID)
	var previous ruleAuditArchiveState
	if cached, ok := handler.auditArchiveStates.Load(host.ID); ok {
		previous = cached.(ruleAuditArchiveState)
	}
	if time.Now().Before(previous.retryAt) {
		return previous, errAuditArchiveBusy
	}
	if force {
		previous.refreshAt = time.Time{}
	}
	state, err := handler.reconcileRuleAuditHost(ctx, gateway, q, host, generation, previous, loadCluster, prepared)
	handler.auditArchiveStates.Store(host.ID, state)
	return state, err
}

type ruleAuditSyncResult struct {
	HostID int64  `json:"host_id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (handler *Handler) SyncRuleAuditArchive(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		response.Error(c, apperror.New(400, "审计规则 ID 无效"))
		return
	}
	if !handler.auditArchiveManual.TryLock() {
		response.Error(c, apperror.New(409, "正在处理另一次归档同步，请稍后重试"))
		return
	}
	defer handler.auditArchiveManual.Unlock()
	started := time.Now().UTC()
	ctx, cancel := context.WithTimeout(c.Request.Context(), auditArchiveManualBudget)
	defer cancel()
	q := db.New(handler.db)
	rule, err := q.GetLinuxAuditRule(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = apperror.New(404, "审计规则不存在")
	}
	if err != nil {
		response.Error(c, err)
		return
	}
	if rule.Archived {
		response.Error(c, apperror.New(409, "已归档规则不可同步"))
		return
	}
	if !auditevent.SupportsArchive(rule.RuleType) ||
		rule.RuleType == auditevent.PermissionRuleType && auditevent.PermissionPreset(rule.RuleConfig) == "" {
		response.Error(c, apperror.New(409, "该规则类型当前只支持保存，尚不支持归档同步"))
		return
	}
	bindings, err := q.ListLinuxAuditAssignedHosts(ctx, []int64{id})
	if err != nil {
		response.Error(c, err)
		return
	}
	var gateway ruleAuditArchiveGateway
	if handler.gateway != nil {
		gateway = handler.gateway
	}
	results := handler.syncRuleAuditBindings(ctx, gateway, q, rule, bindings)
	// Reserve a short separate window to store even timed-out host results.
	saveCtx, stop := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer stop()
	err = platformdb.InTransaction(saveCtx, handler.db, func(q *db.Queries) error {
		for _, result := range results {
			// A binding recreated during this sync must not inherit the old binding's receipt.
			if err := q.SetLinuxAuditAssignmentArchiveSyncStatus(saveCtx, db.SetLinuxAuditAssignmentArchiveSyncStatusParams{
				RuleID: id, HostID: result.HostID, InstanceName: result.Name, Status: result.Status, SyncStartedAt: started,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		response.Error(c, apperror.WithCause(apperror.New(500, "同步已结束，但未能保存主机同步状态"), err))
		return
	}
	response.Success(c, gin.H{"results": results})
}

func (handler *Handler) syncRuleAuditBindings(ctx context.Context, gateway ruleAuditArchiveGateway, q *db.Queries, rule db.GetLinuxAuditRuleRow, bindings []db.ListLinuxAuditAssignedHostsRow) []ruleAuditSyncResult {
	var sessions map[string]uint64
	if gateway != nil {
		sessions = gateway.ReadySessionGenerations()
	}
	loadCluster := handler.ruleAuditClusterLoader(ctx)
	var prepared sync.Map
	var group errgroup.Group
	group.SetLimit(8)
	results := make([]ruleAuditSyncResult, len(bindings))
	for i, binding := range bindings {
		results[i] = ruleAuditSyncResult{HostID: binding.HostID, Name: binding.InstanceName, Status: "failed", Detail: "同步超时，未确认归档配置"}
		if ctx.Err() != nil {
			continue
		}
		group.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			result := &results[i]
			generation := sessions[binding.InstanceName]
			if generation == 0 {
				result.Status, result.Detail = "offline", "当前 API 未连接到该主机的 Agent"
				return nil
			}
			host, err := q.GetHost(ctx, binding.HostID)
			if err == nil && (!host.InstanceName.Valid || host.InstanceName.String != binding.InstanceName) {
				result.Detail = "主机 Agent 标识已变更，请先核验绑定"
				return nil
			}
			if err == nil {
				target := db.ListLinuxAuditArchiveHostsRow{ID: binding.HostID, InstanceName: host.InstanceName}
				state, syncErr := handler.syncRuleAuditHost(ctx, gateway, q, target, generation, true, loadCluster, &prepared)
				err = syncErr
				if err == nil {
					switch {
					case slices.ContainsFunc(state.desired, func(row db.ListDesiredLinuxAuditArchivesRow) bool { return row.RuleID == rule.ID }):
						result.Status, result.Detail = "configured", "Agent 已确认应用归档配置"
					case rule.ArchiveTier == "":
						result.Status, result.Detail = "disabled", "未设置归档档位，Agent 已确认配置不含此规则"
					default:
						result.Status, result.Detail = "inactive", "此规则未进入归档配置，请检查业务环境、保留档位及规则下发记录"
					}
					return nil
				}
			}
			var agentErr ruleAuditAgentError
			switch {
			case errors.Is(err, errAuditArchiveBusy):
				result.Status, result.Detail = "busy", errAuditArchiveBusy.Error()
			case errors.As(err, &agentErr):
				result.Detail = agentErr.Error()
			case ctx.Err() == nil:
				result.Detail = "归档同步未确认，请检查 API 归档对账日志"
			}
			if !errors.Is(err, errAuditArchiveBusy) {
				slog.WarnContext(ctx, "Linux audit archive reconciliation failed", "rule_id", rule.ID, "host_id", binding.HostID, "error", err)
			}
			return nil
		})
	}
	_ = group.Wait()
	return results
}

func (handler *Handler) reconcileRuleAuditHost(ctx context.Context, gateway ruleAuditArchiveGateway, q *db.Queries, host db.ListLinuxAuditArchiveHostsRow, generation uint64, previous ruleAuditArchiveState, loadCluster func() (elasticsearchCluster, error), prepared *sync.Map) (ruleAuditArchiveState, error) {
	prepareCtx, cancel := context.WithTimeout(ctx, auditArchivePrepareTime)
	defer cancel()
	scope := db.ListDesiredLinuxAuditArchivesParams{HostID: host.ID, InstanceName: host.InstanceName.String}
	desired, err := loadDesiredRuleAuditArchives(prepareCtx, q, scope)
	if err != nil {
		// A DB failure is not evidence that the desired configuration is empty.
		return previous, err
	}
	target := ruleAuditArchiveState{generation: generation, desired: desired}
	request := ruleAuditArchiveRequest{HostID: strconv.FormatInt(host.ID, 10), Routes: make([]ruleAuditRoute, 0, len(desired))}
	var cluster elasticsearchCluster
	if len(desired) > auditArchiveMaxRoutes {
		err = fmt.Errorf("host exceeds the Linux audit archive limit of %d routes", auditArchiveMaxRoutes)
	} else if len(desired) > 0 {
		cluster, err = loadCluster()
		if err == nil {
			target.clusterID, target.prefix = cluster.ID, cluster.IndexPrefix
			target.output, err = firstElasticsearchURL(cluster.Hosts)
		}
	}
	if err == nil && previous.generation == generation && previous.clusterID == target.clusterID &&
		previous.prefix == target.prefix && previous.output == target.output &&
		slices.Equal(previous.desired, desired) && time.Now().Before(previous.refreshAt) {
		return previous, nil
	}
	if err == nil && len(desired) > 0 {
		request.Output = target.output
		for _, row := range desired {
			if row.RuleType == auditevent.PermissionRuleType && auditevent.PermissionPreset(row.RuleConfig) == "" {
				err = errors.New("invalid or unsupported permission audit archive preset")
				break
			}
			prepare := sync.OnceValues(func() (string, error) {
				return handler.prepareRuleAuditStream(prepareCtx, q, cluster, row)
			})
			revision := row
			revision.AssignedInstance, revision.CurrentInstance = "", sql.NullString{}
			load, _ := prepared.LoadOrStore(revision, prepare)
			var stream string
			stream, err = load.(func() (string, error))()
			if err != nil {
				break
			}
			// Persist before any remote write: a lost receipt cannot hide history.
			err = q.RecordLinuxAuditArchiveRoute(prepareCtx, db.RecordLinuxAuditArchiveRouteParams{
				HostID: host.ID, ClusterID: cluster.ID, Stream: stream, RuleID: row.RuleID,
			})
			if err != nil {
				break
			}
			route := ruleAuditRoute{Key: row.AuditKey, Stream: stream}
			if row.RuleType == auditevent.FileRuleType && row.Permissions == "x" {
				route.ExecFile = row.Path
			} else if row.RuleType == auditevent.DirectoryRuleType {
				var directory ruleAuditDirectory
				if err = json.Unmarshal([]byte(row.RuleConfig), &directory); err != nil {
					break
				}
				route.Directory = &directory
			} else if row.RuleType == auditevent.CommandRuleType {
				var command struct {
					Preset string `json:"preset"`
				}
				if err = json.Unmarshal([]byte(row.RuleConfig), &command); err == nil && !auditevent.ValidCommandPreset(command.Preset) {
					err = errors.New("invalid command audit archive preset")
				}
				if err != nil {
					break
				}
				route.Command = command.Preset
			} else if row.RuleType == auditevent.PermissionRuleType {
				route.Permission = json.RawMessage(row.RuleConfig)
			} else if row.RuleType == auditevent.SyscallRuleType {
				route.Syscall = json.RawMessage(row.RuleConfig)
			}
			request.Routes = append(request.Routes, route)
		}
		if err == nil {
			// Provisioning can take longer than a binding or environment change.
			// Never dispatch a route that is already known to be stale.
			latest, checkErr := loadDesiredRuleAuditArchives(prepareCtx, q, scope)
			if checkErr != nil {
				return previous, checkErr
			}
			if !slices.Equal(desired, latest) {
				err = errors.New("Linux audit archive desired state changed during preparation")
			}
		}
	}
	preparationErr := err
	if preparationErr != nil {
		// Never leave a stale route sending to a former environment when the
		// replacement cannot be prepared. Do not send partially prepared routes.
		request.Output, request.Routes = "", request.Routes[:0]
		if previous.generation == generation && previous.output == "" && previous.refreshAt.After(time.Now()) {
			return previous, preparationErr
		}
		target = ruleAuditArchiveState{generation: generation}
	}

	started := time.Now().UTC()
	deadline := started.Add(auditArchiveBudget)
	request.ExpiresAt = deadline.Format(time.RFC3339Nano)
	runCtx, stop := context.WithDeadline(ctx, deadline.Add(auditArchiveReceiptGrace))
	defer stop()
	if err := dispatchRuleAuditArchive(runCtx, gateway, host.InstanceName.String, generation, request, started); err != nil {
		// A lost receipt may mean the old command is still runnable. Wait for
		// its expiry before allowing another configuration for that host.
		return ruleAuditArchiveState{retryAt: deadline}, errors.Join(preparationErr, err)
	}
	target.refreshAt = time.Now().Add(auditArchiveRefresh)
	return target, preparationErr
}

func loadDesiredRuleAuditArchives(ctx context.Context, q *db.Queries, scope db.ListDesiredLinuxAuditArchivesParams) ([]db.ListDesiredLinuxAuditArchivesRow, error) {
	rows, err := q.ListDesiredLinuxAuditArchives(ctx, scope)
	if err != nil {
		return nil, err
	}
	// MySQL's collation may fold case. Agent routing and tier codes are exact.
	return slices.DeleteFunc(rows, func(row db.ListDesiredLinuxAuditArchivesRow) bool {
		return row.AssignedInstance != scope.InstanceName || !row.CurrentInstance.Valid ||
			row.CurrentInstance.String != scope.InstanceName || row.SelectedTier != row.TierCode
	}), nil
}

func (handler *Handler) reconcileRuleAuditPolicies(ctx context.Context, previous map[db.ListLinuxAuditArchivePoliciesRow]time.Time) {
	queryCtx, cancel := context.WithTimeout(ctx, auditArchivePoll)
	rows, err := db.New(handler.db).ListLinuxAuditArchivePolicies(queryCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "cannot load Linux audit archive policies", "error", err)
		}
		return
	}
	next := make(map[db.ListLinuxAuditArchivePoliciesRow]time.Time, len(rows))
	var group errgroup.Group
	group.SetLimit(8)
	var mu sync.Mutex
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			refreshAt := previous[row]
			if !time.Now().Before(refreshAt) {
				rowCtx, cancel := context.WithTimeout(ctx, auditArchivePoll)
				err := handler.refreshRuleAuditPolicy(rowCtx, row)
				cancel()
				if err != nil {
					if ctx.Err() == nil {
						slog.WarnContext(ctx, "Linux audit archive retention reconciliation failed", "stream", row.Stream, "error", err)
					}
					return nil
				}
				refreshAt = time.Now().Add(auditArchiveRefresh)
			}
			mu.Lock()
			next[row] = refreshAt
			mu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	clear(previous)
	for row, expiry := range next {
		previous[row] = expiry
	}
}

func (handler *Handler) refreshRuleAuditPolicy(ctx context.Context, row db.ListLinuxAuditArchivePoliciesRow) error {
	if !handler.auditArchivePurge.TryRLock() {
		return errAuditArchiveBusy
	}
	defer handler.auditArchivePurge.RUnlock()
	if !auditArchiveStreamName.MatchString(row.Stream) || !strings.Contains(row.Stream, "-host-audit-") || row.SelectedTier != row.TierCode {
		return errors.New("invalid Linux audit archive policy identity")
	}
	cluster, err := handler.loadElasticsearchClusterByID(ctx, row.ClusterID)
	if err != nil {
		return err
	}
	// Only adjust retention on history that this rule/environment owns; a
	// cleared tier is excluded and leaves the existing policy alone.
	exists, err := handler.auditArchiveStreamExists(ctx, cluster, row.Stream)
	if err != nil {
		return err
	}
	owned, err := handler.checkRuleAuditTemplate(ctx, cluster, row.Stream, ruleAuditArchiveOwner(row.RuleID, row.EnvironmentID))
	if err != nil {
		return err
	}
	if !exists || !owned {
		return fmt.Errorf("unconfirmed Elasticsearch archive ownership: %s", row.Stream)
	}
	tier := retentionTierRow{Code: row.TierCode, RetentionValue: int64(row.RetentionValue), RetentionUnit: row.RetentionUnit,
		DailySizeGB: row.DailySizeGb, RolloverMinIndexAge: row.RolloverMinIndexAge}
	return handler.putAuditArchiveResource(ctx, cluster, "_ilm/policy/"+row.Stream+"-retention", buildILMPolicyBody(cluster.IndexPrefix, tier))
}

func (handler *Handler) prepareRuleAuditStream(ctx context.Context, q *db.Queries, cluster elasticsearchCluster, row db.ListDesiredLinuxAuditArchivesRow) (string, error) {
	identity := db.GetLinuxAuditRuleArchiveStreamParams{RuleID: row.RuleID, EnvironmentID: row.EnvironmentID, ClusterID: cluster.ID}
	stream, err := q.GetLinuxAuditRuleArchiveStream(ctx, identity)
	if errors.Is(err, sql.ErrNoRows) {
		stream, err = ruleAuditStreamName(cluster.IndexPrefix, row.EnvironmentCode, row.Name, row.RuleID)
		if err == nil {
			err = q.RecordLinuxAuditRuleArchiveStream(ctx, db.RecordLinuxAuditRuleArchiveStreamParams{
				RuleID: row.RuleID, EnvironmentID: row.EnvironmentID, ClusterID: cluster.ID, Stream: stream,
			})
		}
		if err == nil {
			// Use the winner if another API replica allocated this identity.
			stream, err = q.GetLinuxAuditRuleArchiveStream(ctx, identity)
		}
	}
	if err != nil {
		return "", err
	}
	tier := retentionTierRow{Code: row.TierCode, RetentionValue: int64(row.RetentionValue), RetentionUnit: row.RetentionUnit,
		DailySizeGB: row.DailySizeGb, RolloverMinIndexAge: row.RolloverMinIndexAge}
	return stream, handler.ensureRuleAuditArchive(ctx, cluster, stream, row.RuleID, row.EnvironmentID, row.AuditKey, tier, row.RuleType == auditevent.CommandRuleType)
}

func ruleAuditStreamName(prefix, environment, ruleName string, ruleID int64) (string, error) {
	if !auditArchiveSlug.MatchString(prefix) || !auditArchiveSlug.MatchString(environment) || ruleID < 1 {
		return "", errors.New("invalid Linux audit archive cluster prefix, environment code or rule ID")
	}
	suffix := "-r" + strconv.FormatInt(ruleID, 10)
	// Double hyphen unambiguously separates these exact streams from former
	// environment/tier streams and disambiguates hyphens in environment codes.
	base := prefix + "-host-audit-" + environment + "--"
	limit := min(200-len(base), 129-len(environment)-2) - len(suffix)
	if limit < len("rule") {
		return "", errors.New("Linux audit archive stream name exceeds 200 characters")
	}
	// Only ASCII letters and digits are permitted by the Agent and Elasticsearch.
	parts := strings.FieldsFunc(strings.ToLower(ruleName), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	slug := strings.Join(parts, "-")
	slug = strings.TrimRight(slug[:min(len(slug), limit)], "-")
	if slug == "" {
		slug = "rule"
	}
	return base + slug + suffix, nil
}

type ruleAuditAgentError string

func (err ruleAuditAgentError) Error() string { return string(err) }

func dispatchRuleAuditArchive(ctx context.Context, gateway ruleAuditArchiveGateway, instance string, generation uint64, request ruleAuditArchiveRequest, started time.Time) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	result, err := gateway.ExecuteOnSession(ctx, instance, generation, &pb.AutomationExecuteRequest{
		JobId: fmt.Sprintf("rule-audit-archive-%s-%d", request.HostID, started.UnixNano()),
		Type:  "custom", Action: "configure_rule_audit_archive", ParamsJson: string(payload),
		TimeoutSeconds: int32(auditArchiveBudget / time.Second),
	})
	if err != nil {
		return fmt.Errorf("rule audit archive Agent receipt missing: %w", err)
	}
	if result != nil && (result.Status != "success" || result.ExitCode != 0) {
		if text := []rune(strings.TrimSpace(result.ErrorMessage)); len(text) != 0 {
			return ruleAuditAgentError(string(text[:min(400, len(text))]))
		}
	}
	var receipt struct {
		Audit struct {
			Version    int  `json:"version"`
			Configured bool `json:"archive_configured"`
		} `json:"linux_audit"`
	}
	if result == nil || result.Status != "success" || result.ExitCode != 0 || len(result.ResultDataJson) > 64*1024 ||
		json.Unmarshal([]byte(result.ResultDataJson), &receipt) != nil || receipt.Audit.Version != 1 || !receipt.Audit.Configured {
		return ruleAuditAgentError("未收到有效归档回执，请检查 Agent 版本与运行状态")
	}
	return nil
}
