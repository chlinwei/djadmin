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
	db "autoadmin/internal/platform/database/generated"

	"golang.org/x/sync/errgroup"
)

const (
	auditArchivePoll      = 10 * time.Second
	auditArchiveRefresh   = 5 * time.Minute
	auditArchiveBudget    = 25 * time.Second
	auditArchiveMaxRoutes = 256
)

type ruleAuditArchiveGateway interface {
	ReadySessionGenerations() map[string]uint64
	ExecuteOnSession(context.Context, string, uint64, *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error)
}

type ruleAuditRoute struct {
	Key    string `json:"key"`
	Stream string `json:"stream"`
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
	states := make(map[int64]ruleAuditArchiveState)
	policies := make(map[db.ListLinuxAuditArchivePoliciesRow]time.Time)
	ticker := time.NewTicker(auditArchivePoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		handler.reconcileRuleAuditArchives(ctx, gateway, states)
		handler.reconcileRuleAuditPolicies(ctx, policies)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (handler *Handler) reconcileRuleAuditArchives(ctx context.Context, gateway ruleAuditArchiveGateway, states map[int64]ruleAuditArchiveState) {
	sessions := gateway.ReadySessionGenerations()
	if len(sessions) == 0 && len(states) == 0 {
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
	next := make(map[int64]ruleAuditArchiveState)
	var nextMu sync.Mutex
	loadCluster := sync.OnceValues(func() (elasticsearchCluster, error) {
		clusterCtx, cancel := context.WithTimeout(ctx, auditArchivePoll)
		defer cancel()
		return handler.defaultElasticsearchCluster(clusterCtx)
	})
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
		previous := states[host.ID]
		if generation == 0 && !time.Now().Before(previous.retryAt) {
			continue
		}
		group.Go(func() error {
			state := previous
			if generation != 0 && !time.Now().Before(previous.retryAt) {
				var err error
				state, err = handler.reconcileRuleAuditHost(ctx, gateway, q, host, generation, previous, loadCluster, &prepared)
				if err != nil && ctx.Err() == nil {
					slog.WarnContext(ctx, "Linux audit archive reconciliation failed", "host_id", host.ID, "error", err)
				}
			}
			nextMu.Lock()
			next[host.ID] = state
			nextMu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	clear(states)
	for id, state := range next {
		states[id] = state
	}
}

func (handler *Handler) reconcileRuleAuditHost(ctx context.Context, gateway ruleAuditArchiveGateway, q *db.Queries, host db.ListLinuxAuditArchiveHostsRow, generation uint64, previous ruleAuditArchiveState, loadCluster func() (elasticsearchCluster, error), prepared *sync.Map) (ruleAuditArchiveState, error) {
	prepareCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
			request.Routes = append(request.Routes, ruleAuditRoute{Key: row.AuditKey, Stream: stream})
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
	runCtx, stop := context.WithDeadline(ctx, deadline.Add(3*time.Second))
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
	return stream, handler.ensureRuleAuditArchive(ctx, cluster, stream, row.RuleID, row.EnvironmentID, row.AuditKey, tier)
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
	var receipt struct {
		Audit struct {
			Version    int  `json:"version"`
			Configured bool `json:"archive_configured"`
		} `json:"linux_audit"`
	}
	if result == nil || result.Status != "success" || result.ExitCode != 0 || len(result.ResultDataJson) > 64*1024 ||
		json.Unmarshal([]byte(result.ResultDataJson), &receipt) != nil || receipt.Audit.Version != 1 || !receipt.Audit.Configured {
		return errors.New("missing or invalid rule audit archive Agent receipt")
	}
	return nil
}
