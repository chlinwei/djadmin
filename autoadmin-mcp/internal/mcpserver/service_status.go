package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type statusService struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	BusinessID      int64  `json:"business_system"`
	EnvironmentName string `json:"environment_name"`
	Enabled         bool   `json:"enabled"`
}

type statusDeployment struct {
	ID         int64   `json:"id"`
	Name       string  `json:"instance_name"`
	Enabled    bool    `json:"enabled"`
	HostIP     string  `json:"host_ip"`
	ServiceIDs []int64 `json:"application_service_ids"`
}

type statusSnapshot struct {
	ID        int64   `json:"id"`
	Status    string  `json:"runtime_status"`
	Output    string  `json:"runtime_status_output"`
	CheckedAt *string `json:"last_status_check_time"`
}

type statusAssociation struct {
	ServiceID      int64  `json:"service_id"`
	Service        string `json:"service"`
	ServiceEnabled bool   `json:"service_enabled"`
	BusinessSystem string `json:"business_system"`
	Project        string `json:"project"`
	Environment    string `json:"environment"`
}

type statusInstance struct {
	ID         int64               `json:"id"`
	Name       string              `json:"name"`
	HostIP     string              `json:"host_ip"`
	Enabled    bool                `json:"enabled"`
	Status     string              `json:"status"`
	CheckedAt  *string             `json:"checked_at"`
	Stale      bool                `json:"stale"`
	Diagnostic string              `json:"diagnostic_preview,omitempty"`
	Services   []statusAssociation `json:"services"`
}

type statusSummary struct {
	Total               int `json:"total"`
	Running             int `json:"running"`
	Stopped             int `json:"stopped"`
	Error               int `json:"error"`
	Unknown             int `json:"unknown"`
	Stale               int `json:"stale"`
	ServiceTreeAbnormal int `json:"service_tree_abnormal"`
}

type serviceStatusResult struct {
	ObservedAt         time.Time           `json:"observed_at"`
	Summary            statusSummary       `json:"summary"`
	Instances          []statusInstance    `json:"instances"`
	ServicesNoInstance []statusAssociation `json:"services_without_instances"`
	UnlinkedCount      int                 `json:"unlinked_deployment_count"`
}

// Service tree counts distinct deployments, including disabled ones; stale is an
// independent flag because the UI still counts a stale stopped/error snapshot.
func (c *djadminClient) serviceStatus(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, serviceStatusResult, error) {
	var out serviceStatusResult
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	token, err := c.login(ctx)
	if err != nil {
		return nil, out, err
	}
	systems, err := readScope[hostTreeSystem](ctx, c, token, "assets/business-systems/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	services, err := readScope[statusService](ctx, c, token, "assets/application-services/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	deployments, err := readScope[statusDeployment](ctx, c, token, "assets/application-deployments/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	systemMap := make(map[int64]hostTreeSystem, len(systems))
	for _, system := range systems {
		if system.ID <= 0 || systemMap[system.ID].ID != 0 {
			return nil, out, fmt.Errorf("invalid or duplicate business system ID")
		}
		systemMap[system.ID] = system
	}
	serviceMap := make(map[int64]statusAssociation, len(services))
	for _, service := range services {
		system, ok := systemMap[service.BusinessID]
		if service.ID <= 0 || serviceMap[service.ID].ServiceID != 0 || !ok {
			return nil, out, fmt.Errorf("invalid service or missing business system for service %d", service.ID)
		}
		serviceMap[service.ID] = statusAssociation{ServiceID: service.ID, Service: service.Name, ServiceEnabled: service.Enabled,
			BusinessSystem: system.Name, Project: system.ProjectName, Environment: service.EnvironmentName}
	}
	out = serviceStatusResult{Instances: []statusInstance{}, ServicesNoInstance: []statusAssociation{}}
	seenDeployments := make(map[int64]bool)
	usedServices := make(map[int64]bool)
	for _, deployment := range deployments {
		if deployment.ID <= 0 || seenDeployments[deployment.ID] {
			return nil, serviceStatusResult{}, fmt.Errorf("invalid or duplicate deployment ID")
		}
		seenDeployments[deployment.ID] = true
		if len(deployment.ServiceIDs) == 0 {
			out.UnlinkedCount++
			continue
		}
		instance := statusInstance{ID: deployment.ID, Name: deployment.Name, Enabled: deployment.Enabled, HostIP: deployment.HostIP, Services: []statusAssociation{}}
		seenLinks := map[int64]bool{}
		for _, id := range deployment.ServiceIDs {
			service, ok := serviceMap[id]
			if !ok || seenLinks[id] {
				return nil, serviceStatusResult{}, fmt.Errorf("invalid or duplicate service link for deployment %d", deployment.ID)
			}
			seenLinks[id], usedServices[id] = true, true
			instance.Services = append(instance.Services, service)
		}
		out.Instances = append(out.Instances, instance)
	}
	for _, service := range services {
		if !usedServices[service.ID] {
			out.ServicesNoInstance = append(out.ServicesNoInstance, serviceMap[service.ID])
		}
	}
	for start := 0; start < len(out.Instances); start += 200 {
		end := min(start+200, len(out.Instances))
		ids := make([]string, 0, end-start)
		expected := make(map[int64]int, end-start)
		for i := start; i < end; i++ {
			ids = append(ids, strconv.FormatInt(out.Instances[i].ID, 10))
			expected[out.Instances[i].ID] = i
		}
		endpoint := c.baseURL.JoinPath("assets/application-deployments/runtime-status/")
		endpoint.RawQuery = url.Values{"ids": {strings.Join(ids, ",")}}.Encode()
		result, err := request[struct {
			Results []statusSnapshot `json:"results"`
		}](ctx, c, http.MethodGet, endpoint, nil, token)
		if err != nil {
			return nil, serviceStatusResult{}, fmt.Errorf("read deployment runtime snapshots: %w", err)
		}
		if result.Results == nil || len(result.Results) != len(expected) {
			return nil, serviceStatusResult{}, fmt.Errorf("incomplete deployment runtime snapshots; retry the query")
		}
		for _, snapshot := range result.Results {
			index, ok := expected[snapshot.ID]
			if !ok {
				return nil, serviceStatusResult{}, fmt.Errorf("unexpected or duplicate deployment runtime snapshot")
			}
			delete(expected, snapshot.ID)
			instance := &out.Instances[index]
			switch snapshot.Status {
			case "running", "stopped", "error", "unknown":
				instance.Status = snapshot.Status
			default:
				return nil, serviceStatusResult{}, fmt.Errorf("invalid deployment runtime status for %d", snapshot.ID)
			}
			instance.CheckedAt = snapshot.CheckedAt
			if snapshot.Output != "" {
				instance.Diagnostic = maskLogPreview(snapshot.Output)
			}
		}
	}
	out.ObservedAt = time.Now().UTC()
	for i := range out.Instances {
		instance := &out.Instances[i]
		if instance.CheckedAt != nil {
			checked, err := time.Parse(time.RFC3339Nano, *instance.CheckedAt)
			if err != nil {
				return nil, serviceStatusResult{}, fmt.Errorf("invalid runtime check time for deployment %d", instance.ID)
			}
			instance.Stale = instance.Enabled && out.ObservedAt.Sub(checked) >= 3*time.Minute
		}
		out.Summary.Total++
		if instance.Status == "stopped" || instance.Status == "error" {
			out.Summary.ServiceTreeAbnormal++
		}
		if instance.CheckedAt == nil {
			out.Summary.Unknown++
			continue
		}
		switch instance.Status {
		case "running":
			if !instance.Stale && instance.Enabled {
				out.Summary.Running++
			} else {
				out.Summary.Unknown++
			}
		case "stopped":
			out.Summary.Stopped++
		case "error":
			out.Summary.Error++
		default:
			out.Summary.Unknown++
		}
		if instance.Stale {
			out.Summary.Stale++
		}
	}
	return nil, out, nil
}
