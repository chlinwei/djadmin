package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	listPageSize  = 25
	maxScopedRows = 250
)

type listPage[T any] struct {
	Count   *int64 `json:"count"`
	Results []T    `json:"results"`
}

func readPage[T any](ctx context.Context, c *djadminClient, token, path string, filters url.Values, page int) (listPage[T], error) {
	endpoint := c.baseURL.JoinPath(path)
	filters.Set("page", strconv.Itoa(page))
	filters.Set("page_size", strconv.Itoa(listPageSize))
	endpoint.RawQuery = filters.Encode()
	result, err := request[listPage[T]](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return result, fmt.Errorf("read %s: %w", path, err)
	}
	if result.Count == nil || *result.Count < 0 || result.Results == nil || len(result.Results) > listPageSize {
		return result, fmt.Errorf("invalid djadmin pagination for %s", path)
	}
	return result, nil
}

func normalizeListPage(page int) (int, error) {
	if page == 0 {
		return 1, nil
	}
	if page < 1 || page > math.MaxInt32/listPageSize+1 {
		return 0, fmt.Errorf("page is outside the supported range")
	}
	return page, nil
}

func readScope[T any](ctx context.Context, c *djadminClient, token, path string, filters url.Values) ([]T, error) {
	var rows []T
	var total int64
	for page := 1; ; page++ {
		result, err := readPage[T](ctx, c, token, path, filters, page)
		if err != nil {
			return nil, err
		}
		if page == 1 {
			total = *result.Count
			if total > maxScopedRows {
				return nil, fmt.Errorf("%s exceeds the limit of %d rows", path, maxScopedRows)
			}
		}
		remaining := total - int64(len(rows))
		if *result.Count != total || int64(len(result.Results)) != min(remaining, listPageSize) {
			return nil, fmt.Errorf("inconsistent pagination for %s; retry the query", path)
		}
		rows = append(rows, result.Results...)
		if int64(len(rows)) == total {
			return rows, nil
		}
	}
}

type hostSearchInput struct {
	Search string `json:"search,omitempty" jsonschema:"Optional hostname or IP search text; omit to list all hosts"`
	Page   int    `json:"page,omitempty" jsonschema:"Page number starting at 1; defaults to 1"`
}

type inventoryHost struct {
	ID              int64   `json:"id"`
	Name            *string `json:"instance_name"`
	IP              *string `json:"ip"`
	EnvironmentName string  `json:"environment_name"`
}

type hostSearchResult struct {
	Count   int64           `json:"count"`
	Page    int             `json:"page"`
	HasMore bool            `json:"has_more"`
	Hosts   []inventoryHost `json:"hosts"`
}

func (c *djadminClient) searchHosts(ctx context.Context, _ *mcp.CallToolRequest, input hostSearchInput) (*mcp.CallToolResult, hostSearchResult, error) {
	search := strings.TrimSpace(input.Search)
	page, err := normalizeListPage(input.Page)
	if err != nil {
		return nil, hostSearchResult{}, err
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, hostSearchResult{}, err
	}
	filters := url.Values{}
	if search != "" {
		filters.Set("search", search)
	}
	result, err := readPage[inventoryHost](ctx, c, token, "assets/hosts/", filters, page)
	if err != nil {
		return nil, hostSearchResult{}, err
	}
	return nil, hostSearchResult{
		Count: *result.Count, Page: page, HasMore: int64(page)*listPageSize < *result.Count, Hosts: result.Results,
	}, nil
}

type deploymentHostInput struct {
	Project        string `json:"project" jsonschema:"Project name or code"`
	BusinessSystem string `json:"business_system" jsonschema:"Business system name or code; use the spelling in djadmin"`
	Environment    string `json:"environment,omitempty" jsonschema:"Optional logical service environment name"`
}

type businessScope struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Code        string `json:"code"`
	ProjectName string `json:"project_name"`
	ProjectCode string `json:"project_code"`
}

type scopedService struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	EnvironmentID *int64 `json:"environment"`
	Environment   string `json:"environment_name"`
}

type deployment struct {
	Host       int64   `json:"host"`
	IP         string  `json:"host_ip"`
	ServiceIDs []int64 `json:"application_service_ids"`
}

type deploymentHost struct {
	ID       int64    `json:"id"`
	IP       string   `json:"ip"`
	Services []string `json:"services"`
}

type deploymentHostResult struct {
	Count int              `json:"count"`
	Hosts []deploymentHost `json:"hosts"`
}

func (c *djadminClient) deploymentHosts(ctx context.Context, _ *mcp.CallToolRequest, input deploymentHostInput) (*mcp.CallToolResult, deploymentHostResult, error) {
	project, business := strings.TrimSpace(input.Project), strings.TrimSpace(input.BusinessSystem)
	environment := strings.TrimSpace(input.Environment)
	if project == "" || business == "" {
		return nil, deploymentHostResult{}, fmt.Errorf("project and business_system are required")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	token, err := c.login(ctx)
	if err != nil {
		return nil, deploymentHostResult{}, err
	}
	systems, err := readScope[businessScope](ctx, c, token, "assets/business-systems/", url.Values{"search": {business}})
	if err != nil {
		return nil, deploymentHostResult{}, err
	}
	var matches []int64
	for _, system := range systems {
		if (strings.EqualFold(project, system.ProjectName) || strings.EqualFold(project, system.ProjectCode)) &&
			(strings.EqualFold(business, system.Name) || strings.EqualFold(business, system.Code)) {
			matches = append(matches, system.ID)
		}
	}
	if len(matches) != 1 || matches[0] < 1 {
		return nil, deploymentHostResult{}, fmt.Errorf("expected one matching business system in the project, found %d", len(matches))
	}
	id := strconv.FormatInt(matches[0], 10)
	services, err := readScope[scopedService](ctx, c, token, "assets/application-services/", url.Values{"business_system": {id}})
	if err != nil {
		return nil, deploymentHostResult{}, err
	}
	selected := make(map[int64]string)
	var environmentID *int64
	for _, service := range services {
		if environment == "" || strings.EqualFold(environment, service.Environment) {
			selected[service.ID] = service.Name
			if environment != "" {
				if service.EnvironmentID == nil || *service.EnvironmentID < 1 {
					return nil, deploymentHostResult{}, fmt.Errorf("djadmin service has no valid environment ID")
				}
				if environmentID != nil && *environmentID != *service.EnvironmentID {
					return nil, deploymentHostResult{}, fmt.Errorf("more than one environment matches the supplied name")
				}
				environmentID = service.EnvironmentID
			}
		}
	}
	result := deploymentHostResult{Hosts: []deploymentHost{}}
	if len(selected) == 0 {
		return nil, result, nil
	}
	filters := url.Values{"application_service__business_system": {id}}
	if environmentID != nil {
		filters.Set("application_service__environment", strconv.FormatInt(*environmentID, 10))
	}
	deployments, err := readScope[deployment](ctx, c, token, "assets/application-deployments/", filters)
	if err != nil {
		return nil, deploymentHostResult{}, err
	}
	// Match both scope and environment on the same linked service, not separate deployment filters.
	byHost := make(map[int64]deploymentHost)
	for _, d := range deployments {
		if d.Host < 1 || len(d.ServiceIDs) == 0 {
			return nil, deploymentHostResult{}, fmt.Errorf("invalid djadmin deployment host or service links")
		}
		for _, serviceID := range d.ServiceIDs {
			name, ok := selected[serviceID]
			if !ok {
				continue
			}
			host := byHost[d.Host]
			host.ID, host.IP = d.Host, d.IP
			host.Services = append(host.Services, name)
			byHost[d.Host] = host
		}
	}
	for _, host := range byHost {
		slices.Sort(host.Services)
		host.Services = slices.Compact(host.Services)
		result.Hosts = append(result.Hosts, host)
	}
	slices.SortFunc(result.Hosts, func(a, b deploymentHost) int {
		if a.IP != b.IP {
			return strings.Compare(a.IP, b.IP)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	result.Count = len(result.Hosts)
	return nil, result, nil
}
