package assets

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"autoadmin/internal/agent"
	"autoadmin/internal/api/response"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/pagination"

	"github.com/gin-gonic/gin"
)

type Handler struct {
	service                *Service
	gateway                *agent.Gateway
	mediaRoot              string
	scheduleHostRetirement func(context.Context, int64) error
	retireHostExporters    func(context.Context, int64) error
	retireHostFilebeat     func(context.Context, int64) error
}

// mediaRoot 为空时回退 autoadmin 自身的 media 目录（与 monitor.Handler.packageRoot 一致）。
func NewHandler(service *Service, gateway *agent.Gateway, mediaRoot string) *Handler {
	if strings.TrimSpace(mediaRoot) == "" {
		mediaRoot = "media"
	}
	mediaRoot, _ = filepath.Abs(mediaRoot)
	return &Handler{service: service, gateway: gateway, mediaRoot: mediaRoot}
}

func (h *Handler) applyAgentPresence(host *Host) {
	if host == nil {
		return
	}
	// instance_name 即 dj-agent 的 DJ_AGENT_INSTANCE_NAME，作为 gRPC 会话 key。
	instanceName := ""
	if host.InstanceName != nil {
		instanceName = strings.TrimSpace(*host.InstanceName)
	}
	// The active gRPC session is authoritative; database heartbeat state may be stale.
	host.AgentOnline, host.AgentClock = h.gateway.Presence(instanceName)
}

func page(c *gin.Context) (pagination.Page, error) {
	number, err := strconv.ParseInt(defaultValue(c.Query("page"), "1"), 10, 32)
	if err != nil || number < 1 {
		return pagination.Page{}, apperror.ErrPageInvalid
	}
	sizeRaw := c.Query("page_size")
	if sizeRaw == "" {
		sizeRaw = c.Query("size")
	}
	size, err := strconv.ParseInt(defaultValue(sizeRaw, "10"), 10, 32)
	if err != nil || size < 1 {
		return pagination.Page{}, apperror.ErrPageSizeInvalid
	}
	return pagination.New(int32(number), int32(size))
}
func defaultValue(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
func resourceID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		response.Error(c, apperror.ErrIDInvalid)
		return 0, false
	}
	return id, true
}
func queryID(c *gin.Context, name string) (int64, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" || raw == "0" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0, apperror.ErrInvalidRequest
	}
	return value, nil
}
func requiredIDListQuery(c *gin.Context, name string) ([]int64, error) {
	raw, ok := c.GetQueryArray(name)
	if !ok || len(raw) != 1 || strings.TrimSpace(raw[0]) == "" {
		return nil, ErrInvalid
	}
	parts := strings.Split(raw[0], ",")
	ids := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id < 1 {
			return nil, ErrInvalid
		}
		ids = append(ids, id)
	}
	return ids, nil
}
func bind[T any](c *gin.Context) (T, bool) {
	var input T
	if err := c.ShouldBindBodyWithJSON(&input); err != nil {
		response.Error(c, apperror.ErrInvalidRequest)
		return input, false
	}
	return input, true
}
func respond(c *gin.Context, data any, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		if _, ok := apperror.As(err); !ok {
			err = apperror.WithCause(apperror.ErrInternal, err)
		}
		response.Error(c, err)
		return
	}
	response.Success(c, data)
}

func (h *Handler) ListProjects(c *gin.Context) {
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	rows, count, err := h.service.ListProjects(c.Request.Context(), c.Query("search"), page)
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}
func (h *Handler) GetProject(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetProject(c.Request.Context(), id)
	respond(c, item, err)
}
func (h *Handler) CreateProject(c *gin.Context) {
	input, ok := bind[ProjectInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateProject(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateProject(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	if h.enabledPatch(c, id, "project", h.GetProject) {
		return
	}
	input, ok := bind[ProjectInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateProject(c.Request.Context(), id, input)
	respond(c, item, err)
}
func (h *Handler) ListBusinessSystems(c *gin.Context) {
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	// `project` 是可选过滤（服务树的「项目」节点用它取"这个项目下的业务系统"）：
	// 不传 = 全量（与其它列表接口"缺省不筛选"一致）；传了但不是整数 → 400，不静默当全量。
	projectID, err := optionalIDQuery(c, "project")
	if err != nil {
		response.Error(c, err)
		return
	}
	rows, count, err := h.service.ListBusinessSystems(c.Request.Context(), c.Query("search"), nullableInt64Ptr(projectID), page)
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}
func (h *Handler) GetBusinessSystem(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetBusinessSystem(c.Request.Context(), id)
	respond(c, item, err)
}
func (h *Handler) CreateBusinessSystem(c *gin.Context) {
	input, ok := bind[BusinessSystemInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateBusinessSystem(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateBusinessSystem(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	if h.enabledPatch(c, id, "business-system", h.GetBusinessSystem) {
		return
	}
	input, ok := bind[BusinessSystemInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateBusinessSystem(c.Request.Context(), id, input)
	respond(c, item, err)
}
func (h *Handler) ListEnvironments(c *gin.Context) {
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	rows, count, err := h.service.ListEnvironments(c.Request.Context(), c.Query("search"), page)
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}
func (h *Handler) GetEnvironment(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetEnvironment(c.Request.Context(), id)
	respond(c, item, err)
}
func (h *Handler) CreateEnvironment(c *gin.Context) {
	input, ok := bind[EnvironmentInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateEnvironment(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateEnvironment(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	if h.enabledPatch(c, id, "environment", h.GetEnvironment) {
		return
	}
	input, ok := bind[EnvironmentInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateEnvironment(c.Request.Context(), id, input)
	respond(c, item, err)
}
func (h *Handler) ListCredentials(c *gin.Context) {
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	usage := c.Query("usage")
	if usage != "" && usage != "ssh" {
		response.BusinessError(c, 400, "usage 仅支持 ssh", nil)
		return
	}
	rows, count, err := h.service.ListCredentials(c.Request.Context(), c.Query("search"), page, usage != "ssh")
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}
func (h *Handler) GetCredential(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetCredential(c.Request.Context(), id)
	respond(c, item, err)
}
func (h *Handler) CreateCredential(c *gin.Context) {
	input, ok := bind[CredentialInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateCredential(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateCredential(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	input, ok := bind[CredentialInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateCredential(c.Request.Context(), id, input)
	respond(c, item, err)
}
func (h *Handler) ListHostGroups(c *gin.Context) {
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	rows, count, err := h.service.ListHostGroups(c.Request.Context(), c.Query("search"), page)
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}
func (h *Handler) GetHostGroup(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetHostGroup(c.Request.Context(), id)
	respond(c, item, err)
}
func (h *Handler) CreateHostGroup(c *gin.Context) {
	input, ok := bind[HostGroupInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateHostGroup(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateHostGroup(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	input, ok := bind[HostGroupInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateHostGroup(c.Request.Context(), id, input)
	respond(c, item, err)
}
func (h *Handler) ListHosts(c *gin.Context) {
	ordering := strings.TrimSpace(c.Query("ordering"))
	if ordering != "" && ordering != "create_time" && ordering != "-create_time" {
		response.Error(c, ErrInvalid)
		return
	}
	page, err := page(c)
	if err != nil {
		response.Error(c, err)
		return
	}
	var groupID int64
	if strings.TrimSpace(c.Query("group_id")) == "ungrouped" {
		groupID = ungroupedHostListGroupID
	} else {
		groupID, err = queryID(c, "group_id")
		if err != nil {
			response.Error(c, err)
			return
		}
	}
	environmentID, err := queryID(c, "environment")
	if err != nil {
		response.Error(c, err)
		return
	}
	agentStatus := strings.ToLower(strings.TrimSpace(c.Query("agent_status")))
	switch agentStatus {
	case "", "all":
		agentStatus = ""
	case "online", "offline", "clock_abnormal", "disconnected", "never_connected":
	default:
		response.Error(c, ErrInvalid)
		return
	}
	collectionStatus := c.Query("collection_status")
	switch collectionStatus {
	case "", "collected", "failed", "never_collected":
	default:
		response.Error(c, ErrInvalid)
		return
	}
	if agentStatus != "" || collectionStatus != "" {
		h.listHostsByStatus(c, page, groupID, environmentID, agentStatus, collectionStatus, ordering)
		return
	}
	rows, count, err := h.service.ListHosts(c.Request.Context(), c.Query("search"), groupID, environmentID, page, ordering)
	if err != nil {
		respond(c, nil, err)
		return
	}
	for index := range rows {
		h.applyAgentPresence(&rows[index])
	}
	response.Paginated(c, rows, count, page.Number, page.Size)
}

func (h *Handler) HostStatistics(c *gin.Context) {
	groupID, err := queryID(c, "group_id")
	if err != nil {
		response.Error(c, err)
		return
	}
	environmentID, err := queryID(c, "environment")
	if err != nil {
		response.Error(c, err)
		return
	}
	statistics, err := h.service.HostStatistics(c.Request.Context(), groupID, environmentID, h.gateway.IsOnline)
	if err != nil {
		respond(c, nil, err)
		return
	}
	response.Success(c, statistics)
}

func (h *Handler) listHostsByStatus(c *gin.Context, page pagination.Page, groupID, environmentID int64, agentStatus, collectionStatus, ordering string) {
	const batchSize int32 = 30
	filtered := make([]Host, 0)
	var matched int64
	for batchNumber := int32(1); ; batchNumber++ {
		batch, err := pagination.New(batchNumber, batchSize)
		if err != nil {
			respond(c, nil, err)
			return
		}
		rows, count, err := h.service.ListHosts(c.Request.Context(), c.Query("search"), groupID, environmentID, batch, ordering)
		if err != nil {
			respond(c, nil, err)
			return
		}
		for index := range rows {
			h.applyAgentPresence(&rows[index])
			if !hostMatchesStatus(rows[index], agentStatus, collectionStatus) {
				continue
			}
			// Count every match, but retain only the requested page.
			if matched >= int64(page.Offset) && len(filtered) < int(page.Size) {
				filtered = append(filtered, rows[index])
			}
			matched++
		}
		if int64(batchNumber)*int64(batchSize) >= count {
			break
		}
	}

	response.Paginated(c, filtered, matched, page.Number, page.Size)
}

func hostMatchesStatus(host Host, agentStatus, collectionStatus string) bool {
	if collectionStatus != "" && hostCollectionStatus(host.CollectStatus, host.CollectTime != nil) != collectionStatus {
		return false
	}
	switch agentStatus {
	case "":
		return true
	case "offline":
		return !host.AgentOnline
	case "clock_abnormal":
		clock := host.AgentClock
		return clock != nil && (clock.Status == "warning" || clock.Status == "critical")
	default:
		return hostAgentStatus(host.AgentOnline, host.AgentOnlineTime != nil) == agentStatus
	}
}

func (h *Handler) GetHost(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	item, err := h.service.GetHost(c.Request.Context(), id)
	if err == nil {
		h.applyAgentPresence(&item)
		detail, detailErr := h.getHostDetail(c.Request.Context(), item)
		respond(c, detail, detailErr)
		return
	}
	respond(c, item, err)
}
func (h *Handler) CreateHost(c *gin.Context) {
	input, ok := bind[HostInput](c)
	if !ok {
		return
	}
	item, err := h.service.CreateHost(c.Request.Context(), input)
	respond(c, item, err)
}
func (h *Handler) UpdateHost(c *gin.Context) {
	id, ok := resourceID(c)
	if !ok {
		return
	}
	if c.Request.Method == http.MethodPatch {
		input, bound := bind[HostPatchInput](c)
		if !bound {
			return
		}
		item, err := h.service.PatchHost(c.Request.Context(), id, input)
		respond(c, item, err)
		return
	}
	input, ok := bind[HostInput](c)
	if !ok {
		return
	}
	item, err := h.service.UpdateHost(c.Request.Context(), id, input)
	respond(c, item, err)
}
