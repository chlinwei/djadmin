package assets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	platformdb "autoadmin/internal/platform/database"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/batchwrite"
	"autoadmin/internal/shared/pagination"
)

type Repository struct {
	pool    *sql.DB
	queries *db.Queries
}

func NewRepository(pool *sql.DB) *Repository { return &Repository{pool: pool, queries: db.New(pool)} }

func (r *Repository) ListProjects(ctx context.Context, search string, page pagination.Page) ([]db.ListProjectsRow, int64, error) {
	p := pattern(search)
	count, err := r.queries.CountProjects(ctx, db.CountProjectsParams{Pattern: p})
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListProjects(ctx, db.ListProjectsParams{Pattern: p, Limit: page.Size, Offset: page.Offset})
	return rows, count, err
}
func (r *Repository) GetProject(ctx context.Context, id int64) (db.GetProjectRow, error) {
	return r.queries.GetProject(ctx, id)
}
func (r *Repository) CreateProject(ctx context.Context, p db.CreateProjectParams) (int64, error) {
	result, err := r.queries.CreateProject(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateProject(ctx context.Context, p db.UpdateProjectParams) error {
	tx, err := r.beginServiceIdentityWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := db.New(tx).UpdateProject(ctx, p); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Repository) DeleteProject(ctx context.Context, id int64) error {
	count, err := r.queries.CountBusinessSystemsByProject(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrDeleteProtected
	}
	return batchwrite.RequireRow(r.queries.DeleteProject(ctx, id))
}

// ListBusinessSystems 业务系统列表。projectID 非空时只返回该项目下的业务系统（服务树的「项目」节点）。
//
// 为什么要有这个过滤：前端一直在传 `project`，而这条查询原先没有该条件——于是"某个项目"节点下
// 列出的是**全部**业务系统（现场 2026-09-20），连它下面聚合出来的服务数/实例数一起错。
// 过滤放 SQL 层（与逻辑服务列表的 `business_system` 参数同一做法）：分页计数才算得对。
func (r *Repository) ListBusinessSystems(ctx context.Context, search string, projectID *int64, page pagination.Page) ([]db.ListBusinessSystemsRow, int64, error) {
	p := pattern(search)
	project := nullableInt(projectID)
	count, err := r.queries.CountBusinessSystems(ctx, db.CountBusinessSystemsParams{Pattern: p, ProjectID: project})
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListBusinessSystems(ctx, db.ListBusinessSystemsParams{Pattern: p, ProjectID: project, Limit: page.Size, Offset: page.Offset})
	return rows, count, err
}
func (r *Repository) GetBusinessSystem(ctx context.Context, id int64) (db.GetBusinessSystemRow, error) {
	return r.queries.GetBusinessSystem(ctx, id)
}
func (r *Repository) CreateBusinessSystem(ctx context.Context, p db.CreateBusinessSystemParams) (int64, error) {
	result, err := r.queries.CreateBusinessSystem(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateBusinessSystem(ctx context.Context, p db.UpdateBusinessSystemParams) error {
	tx, err := r.beginServiceIdentityWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := db.New(tx).UpdateBusinessSystem(ctx, p); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Repository) DeleteBusinessSystem(ctx context.Context, id int64) error {
	return batchwrite.RequireRow(r.queries.DeleteBusinessSystem(ctx, id))
}

func (r *Repository) ListEnvironments(ctx context.Context, search string, page pagination.Page) ([]db.AssetsBusinessEnvironment, int64, error) {
	p := pattern(search)
	count, err := r.queries.CountBusinessEnvironments(ctx, db.CountBusinessEnvironmentsParams{Pattern: p})
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListBusinessEnvironments(ctx, db.ListBusinessEnvironmentsParams{Pattern: p, Limit: page.Size, Offset: page.Offset})
	return rows, count, err
}
func (r *Repository) GetEnvironment(ctx context.Context, id int64) (db.AssetsBusinessEnvironment, error) {
	return r.queries.GetBusinessEnvironment(ctx, id)
}
func (r *Repository) CreateEnvironment(ctx context.Context, p db.CreateBusinessEnvironmentParams) (int64, error) {
	result, err := r.queries.CreateBusinessEnvironment(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateEnvironment(ctx context.Context, p db.UpdateBusinessEnvironmentParams) error {
	tx, err := r.beginServiceIdentityWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := db.New(tx).UpdateBusinessEnvironment(ctx, p); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) beginServiceIdentityWrite(ctx context.Context) (*sql.Tx, error) {
	tx, err := beginLogConfigWrite(ctx, r.pool)
	if err != nil {
		return nil, err
	}
	// All four stream identity dimensions share the recycler's cluster lock.
	// Lock before editing rows, in cluster ID order, so neither a new service nor
	// a hierarchy rename can acquire a candidate during the external ES delete.
	q := db.New(tx)
	ids, err := q.ListServiceDeletionClusterIDs(ctx)
	if err == nil {
		for _, id := range ids {
			if _, err = q.LockElasticsearchClusterForGuard(ctx, id); err != nil {
				break
			}
		}
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}
func (r *Repository) DeleteEnvironment(ctx context.Context, id int64) error {
	count, err := r.queries.CountHostsByEnvironment(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrDeleteProtected
	}
	return batchwrite.RequireRow(r.queries.DeleteBusinessEnvironment(ctx, id))
}

func (r *Repository) ListCredentials(ctx context.Context, search string, page pagination.Page, includeApplication bool) ([]db.AssetsCredential, int64, error) {
	p := pattern(search)
	applicationType := int32(1)
	if includeApplication {
		applicationType = credentialAuthApplicationPassword
	}
	count, err := r.queries.CountCredentials(ctx, db.CountCredentialsParams{Pattern: p, ApplicationAuthType: applicationType})
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListCredentials(ctx, db.ListCredentialsParams{Pattern: p, ApplicationAuthType: applicationType, Limit: page.Size, Offset: page.Offset})
	return rows, count, err
}
func (r *Repository) GetCredential(ctx context.Context, id int64) (db.AssetsCredential, error) {
	return r.queries.GetCredential(ctx, id)
}
func (r *Repository) CreateCredential(ctx context.Context, p db.CreateCredentialParams) (int64, error) {
	result, err := r.queries.CreateCredential(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateCredential(ctx context.Context, p db.UpdateCredentialParams) error {
	return r.queries.UpdateCredential(ctx, p)
}
func (r *Repository) DeleteCredential(ctx context.Context, id int64) error {
	count, err := r.queries.CountHostCredentialsByCredential(ctx, id)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrDeleteProtected
	}
	return batchwrite.RequireRow(r.queries.DeleteCredential(ctx, id))
}

func (r *Repository) ListHostGroups(ctx context.Context, search string, page pagination.Page) ([]db.ListHostGroupsRow, int64, error) {
	p := pattern(search)
	count, err := r.queries.CountHostGroups(ctx, db.CountHostGroupsParams{Pattern: p})
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListHostGroups(ctx, db.ListHostGroupsParams{Pattern: p, Limit: page.Size, Offset: page.Offset})
	return rows, count, err
}
func (r *Repository) GetHostGroup(ctx context.Context, id int64) (db.GetHostGroupRow, error) {
	return r.queries.GetHostGroup(ctx, id)
}
func (r *Repository) ListAllHostGroups(ctx context.Context) ([]db.ListAllHostGroupsRow, error) {
	return r.queries.ListAllHostGroups(ctx)
}
func (r *Repository) CreateHostGroup(ctx context.Context, p db.CreateHostGroupParams) (int64, error) {
	result, err := r.queries.CreateHostGroup(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateHostGroup(ctx context.Context, p db.UpdateHostGroupParams) error {
	return r.queries.UpdateHostGroup(ctx, p)
}
func (r *Repository) DeleteHostGroup(ctx context.Context, id int64) error {
	value := sql.NullInt64{Int64: id, Valid: true}
	hosts, err := r.queries.CountHostsByGroup(ctx, value)
	if err != nil {
		return err
	}
	if hosts > 0 {
		return ErrDeleteProtected
	}
	return batchwrite.RequireRow(r.queries.DeleteHostGroup(ctx, id))
}

const ungroupedHostListGroupID int64 = -1

func (r *Repository) ListHosts(ctx context.Context, search string, groupID, environmentID int64, page pagination.Page, ordering string) ([]db.ListHostsRow, int64, error) {
	ungrouped := groupID == ungroupedHostListGroupID
	if ungrouped {
		groupID = 0
	}
	params := db.CountHostsParams{Pattern: pattern(search), GroupID: sql.NullInt64{Int64: groupID, Valid: true}, Ungrouped: ungrouped, EnvironmentID: sql.NullInt64{Int64: environmentID, Valid: true}}
	count, err := r.queries.CountHosts(ctx, params)
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.queries.ListHosts(ctx, db.ListHostsParams{Pattern: params.Pattern, GroupID: params.GroupID, Ungrouped: params.Ungrouped, EnvironmentID: params.EnvironmentID, Limit: page.Size, Offset: page.Offset, Ordering: ordering})
	return rows, count, err
}

func (r *Repository) HostStatistics(ctx context.Context, groupID, environmentID int64) (db.GetHostStatisticsSummaryRow, []db.GetHostStatisticsDistributionsRow, error) {
	group := sql.NullInt64{Int64: groupID, Valid: true}
	environment := sql.NullInt64{Int64: environmentID, Valid: true}
	summary, err := r.queries.GetHostStatisticsSummary(ctx, db.GetHostStatisticsSummaryParams{GroupID: group, EnvironmentID: environment})
	if err != nil {
		return db.GetHostStatisticsSummaryRow{}, nil, err
	}
	distributions, err := r.queries.GetHostStatisticsDistributions(ctx, db.GetHostStatisticsDistributionsParams{GroupID: group, EnvironmentID: environment})
	return summary, distributions, err
}

func (r *Repository) GetHost(ctx context.Context, id int64) (db.GetHostRow, error) {
	return r.queries.GetHost(ctx, id)
}

// HostIPExists 判断同一 IP 是否已被其他主机占用（IP 是主机的自然唯一标识，
// 创建/更新时由服务层校验，不依赖 DB 唯一约束以便存量重复数据平滑收敛）。
func (r *Repository) HostIPExists(ctx context.Context, ip string, excludeHostID int64) (bool, error) {
	count, err := r.queries.CountOtherHostsByIP(ctx, db.CountOtherHostsByIPParams{
		Ip: sql.NullString{String: ip, Valid: true}, ExcludeID: excludeHostID,
	})
	return count > 0, err
}

// InstanceNameExists 判断同一 instance_name 是否已被其他主机占用（instance_name 是
// 主机的业务标识，也是 dj-agent 的 DJ_AGENT_INSTANCE_NAME 全局唯一键）。
func (r *Repository) InstanceNameExists(ctx context.Context, instanceName string, excludeHostID int64) (bool, error) {
	count, err := r.queries.CountOtherHostsByInstanceName(ctx, db.CountOtherHostsByInstanceNameParams{
		InstanceName: sql.NullString{String: instanceName, Valid: true}, ExcludeID: excludeHostID,
	})
	return count > 0, err
}
func (r *Repository) CreateHost(ctx context.Context, p db.CreateHostParams) (int64, error) {
	result, err := r.queries.CreateHost(ctx, p)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *Repository) UpdateHost(ctx context.Context, p db.UpdateHostParams) error {
	return r.queries.UpdateHost(ctx, p)
}
func (r *Repository) DeleteHost(ctx context.Context, id int64) error {
	return r.DeleteHosts(ctx, []int64{id})
}

func (r *Repository) DeleteCredentials(ctx context.Context, ids []int64) error {
	return platformdb.InTransaction(ctx, r.pool, func(queries *db.Queries) error {
		return batchwrite.Each(ids, func(id int64) error {
			count, err := queries.CountHostCredentialsByCredential(ctx, id)
			if err != nil {
				return err
			}
			if count > 0 {
				return ErrDeleteProtected
			}
			return translate(batchwrite.RequireRow(queries.DeleteCredential(ctx, id)))
		})
	})
}

func (r *Repository) DeleteHosts(ctx context.Context, ids []int64) error {
	return platformdb.InTransaction(ctx, r.pool, func(queries *db.Queries) error {
		return batchwrite.Each(ids, func(id int64) error {
			// Lock the parent before cleanup so new FK references cannot race past the delete.
			host, err := queries.LockHostForDeletion(ctx, id)
			if err != nil {
				return translate(err)
			}
			for _, cleanup := range []func(context.Context, int64) error{
				queries.DeleteHostCredentialBindings,
				queries.DeleteHostSystemSnapshots,
				queries.DeleteHostHardwareSnapshots,
				queries.DeleteHostDisks,
				queries.DeleteHostRuntimeSnapshots,
			} {
				if err := cleanup(ctx, id); err != nil {
					return translate(err)
				}
			}
			hostID := sql.NullInt64{Int64: id, Valid: true}
			if err := queries.DetachFinishedHostAgentJobs(ctx, hostID); err != nil {
				return translate(err)
			}
			if err := queries.DetachFinishedHostAutomationLogs(ctx, hostID); err != nil {
				return translate(err)
			}
			// Keep install history searchable even on upgraded databases that still enforce its host FK.
			if err := queries.DetachFinishedHostInstallHistory(ctx, db.DetachFinishedHostInstallHistoryParams{
				HostNameSnapshot: host.InstanceName.String, HostIpSnapshot: host.Ip.String, HostID: hostID,
			}); err != nil {
				return translate(err)
			}
			// Fresh schemas may not have a host FK on install history, but active jobs still block retirement.
			historyID, err := queries.GetRemainingHostInstallHistoryID(ctx, hostID)
			if err == nil {
				return apperror.New(apperror.CodeInvalidArgument, fmt.Sprintf("监控安装/卸载作业 #%d 尚未结束，主机已保留", historyID))
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return translate(err)
			}
			if err := queries.DetachFinishedHostWebSSHSessions(ctx, db.DetachFinishedHostWebSSHSessionsParams{
				HostNameSnapshot: host.InstanceName.String, HostIpSnapshot: host.Ip.String, ProtectedHostID: hostID,
			}); err != nil {
				return translate(err)
			}
			err = batchwrite.RequireRow(queries.DeleteHost(ctx, id))
			mapped := translate(err)
			if errors.Is(mapped, ErrDeleteProtected) {
				slog.WarnContext(ctx, "host deletion rejected by foreign key", "host_id", id, "error", err)
			}
			return mapped
		})
	})
}
