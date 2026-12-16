package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostIDInput struct {
	HostID int64 `json:"host_id" jsonschema:"Positive djadmin host ID"`
}

type hostSystem struct {
	Hostname        *string `json:"hostname"`
	OSType          *string `json:"os_type"`
	OSVersion       *string `json:"os_version"`
	KernelVersion   *string `json:"kernel_version"`
	AgentVersion    *string `json:"agent_version"`
	TimezoneName    *string `json:"timezone_name"`
	UTCOffset       *string `json:"utc_offset"`
	CollectorSource *string `json:"collector_source"`
	AgentOnline     bool    `json:"agent_online"`
	AgentLastSeenAt *string `json:"agent_last_seen_at"`
}

type hostHardware struct {
	CPUCores        *int64   `json:"cpu_cores"`
	CPUModel        *string  `json:"cpu_model"`
	MemoryGB        *float64 `json:"memory_gb"`
	DiskTotalGB     *float64 `json:"disk_total_gb"`
	DiskUsedPercent *float64 `json:"disk_used_percent"`
	Architecture    *string  `json:"architecture"`
}

type hostCPUTimes struct {
	User        *float64 `json:"us"`
	System      *float64 `json:"sy"`
	Nice        *float64 `json:"ni"`
	Idle        *float64 `json:"id"`
	Wait        *float64 `json:"wa"`
	HardwareIRQ *float64 `json:"hi"`
	SoftwareIRQ *float64 `json:"si"`
	Steal       *float64 `json:"st"`
}

type hostMemory struct {
	Total     *string `json:"total"`
	Used      *string `json:"used"`
	Free      *string `json:"free"`
	Available *string `json:"available"`
}

type hostDiskSpeed struct {
	Device     string  `json:"device,omitempty"`
	ReadSpeed  *string `json:"read_speed"`
	WriteSpeed *string `json:"write_speed"`
	Read       *string `json:"read,omitempty"`
	Write      *string `json:"write,omitempty"`
}

type hostRuntime struct {
	CPUUsagePercent    *float64        `json:"cpu_usage_percent"`
	CPUTimes           *hostCPUTimes   `json:"cpu_times"`
	MemoryUsagePercent *float64        `json:"memory_usage_percent"`
	Memory             *hostMemory     `json:"memory"`
	DiskIO             []hostDiskSpeed `json:"disk_io"`
	OSUptimeSeconds    *int64          `json:"os_uptime_seconds"`
	OSBootTime         *string         `json:"os_boot_time"`
	SampleWindowMS     *int64          `json:"metrics_sample_window_ms"`
	CollectedAt        *string         `json:"collected_at"`
}

// Host runtime disk_io is either an object keyed by device or an array.
func (r *hostRuntime) UnmarshalJSON(data []byte) error {
	type alias hostRuntime
	var value struct {
		alias
		DiskIO json.RawMessage `json:"disk_io"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*r = hostRuntime(value.alias)
	if len(value.DiskIO) == 0 || string(value.DiskIO) == "null" {
		return nil
	}
	switch value.DiskIO[0] {
	case '{':
		var speeds map[string]hostDiskSpeed
		if err := json.Unmarshal(value.DiskIO, &speeds); err != nil {
			return err
		}
		keys := make([]string, 0, len(speeds))
		for device := range speeds {
			keys = append(keys, device)
		}
		sort.Strings(keys)
		r.DiskIO = make([]hostDiskSpeed, 0, len(keys))
		for _, device := range keys {
			speed := speeds[device]
			speed.Device = device
			r.DiskIO = append(r.DiskIO, speed)
		}
	case '[':
		if err := json.Unmarshal(value.DiskIO, &r.DiskIO); err != nil {
			return err
		}
	default:
		return fmt.Errorf("invalid host disk_io")
	}
	return nil
}

type hostDisk struct {
	Device       string   `json:"device"`
	MountPoint   *string  `json:"mount_point"`
	Filesystem   *string  `json:"filesystem"`
	SizeGB       *float64 `json:"size_gb"`
	UsedGB       *float64 `json:"used_gb"`
	UsagePercent *float64 `json:"usage_percent"`
}

type hostMonitor struct {
	Name          string `json:"name"`
	Port          int    `json:"port"`
	Enabled       bool   `json:"enabled"`
	InstallStatus string `json:"install_status"`
}

type hostDetail struct {
	ID              int64         `json:"id"`
	Name            *string       `json:"instance_name"`
	IP              *string       `json:"ip"`
	EnvironmentID   *int64        `json:"environment"`
	EnvironmentName string        `json:"environment_name"`
	Remark          *string       `json:"remark"`
	AgentOnline     *bool         `json:"agent_online"`
	CollectStatus   *string       `json:"collect_status"`
	LastCollectTime *string       `json:"last_collect_time"`
	System          *hostSystem   `json:"system"`
	Hardware        *hostHardware `json:"hardware"`
	Runtime         *hostRuntime  `json:"runtime"`
	Disks           []hostDisk    `json:"disks"`
	Monitors        []hostMonitor `json:"monitors"`
}

func (c *djadminClient) readHostDetail(ctx context.Context, token string, id int64) (hostDetail, error) {
	if id <= 0 {
		return hostDetail{}, fmt.Errorf("host_id must be positive")
	}
	endpoint := c.baseURL.JoinPath("assets", "hosts", strconv.FormatInt(id, 10))
	endpoint.Path += "/"
	host, err := request[hostDetail](ctx, c, "GET", endpoint, nil, token)
	if err != nil {
		return hostDetail{}, fmt.Errorf("read host detail: %w", err)
	}
	if host.ID != id {
		return hostDetail{}, fmt.Errorf("invalid host detail ID")
	}
	return host, nil
}

func (c *djadminClient) hostSnapshot(ctx context.Context, _ *mcp.CallToolRequest, input hostIDInput) (*mcp.CallToolResult, hostDetail, error) {
	if input.HostID <= 0 {
		return nil, hostDetail{}, fmt.Errorf("host_id must be positive")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, hostDetail{}, err
	}
	host, err := c.readHostDetail(ctx, token, input.HostID)
	return nil, host, err
}

type hostTreeDeployment struct {
	ID         int64   `json:"id"`
	Name       string  `json:"instance_name"`
	Host       int64   `json:"host"`
	ServiceIDs []int64 `json:"application_service_ids"`
}

type hostTreeService struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	BusinessID    int64  `json:"business_system"`
	EnvironmentID *int64 `json:"environment"`
}

type hostTreeSystem struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ProjectID   *int64 `json:"project"`
	ProjectName string `json:"project_name"`
}

type hostTreeBinding struct {
	ProjectID     *int64 `json:"project_id"`
	ProjectName   string `json:"project_name"`
	BusinessID    int64  `json:"business_system_id"`
	BusinessName  string `json:"business_system_name"`
	EnvironmentID int64  `json:"environment_id"`
	Environment   string `json:"environment_name"`
	ServiceID     int64  `json:"service_id"`
	ServiceName   string `json:"service_name"`
	DeploymentID  int64  `json:"deployment_id"`
	Deployment    string `json:"deployment_name"`
}

type hostTreeAnomaly struct {
	DeploymentID int64  `json:"deployment_id"`
	ServiceID    int64  `json:"service_id"`
	Reason       string `json:"reason"`
}

type hostTreeResult struct {
	HostID          int64                `json:"host_id"`
	EnvironmentID   *int64               `json:"environment_id"`
	EnvironmentName string               `json:"environment_name"`
	DeploymentCount int                  `json:"deployment_count"`
	ServiceCount    int                  `json:"service_count"`
	Bindings        []hostTreeBinding    `json:"bindings"`
	Unlinked        []hostTreeDeployment `json:"unlinked"`
	Anomalies       []hostTreeAnomaly    `json:"anomalies"`
}

func (c *djadminClient) hostServiceTree(ctx context.Context, _ *mcp.CallToolRequest, input hostIDInput) (*mcp.CallToolResult, hostTreeResult, error) {
	var out hostTreeResult
	if input.HostID <= 0 {
		return nil, out, fmt.Errorf("host_id must be positive")
	}
	token, err := c.login(ctx)
	if err != nil {
		return nil, out, err
	}
	host, err := c.readHostDetail(ctx, token, input.HostID)
	if err != nil {
		return nil, out, err
	}
	deployments, err := readScope[hostTreeDeployment](ctx, c, token, "assets/application-deployments/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	services, err := readScope[hostTreeService](ctx, c, token, "assets/application-services/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	systems, err := readScope[hostTreeSystem](ctx, c, token, "assets/business-systems/", url.Values{})
	if err != nil {
		return nil, out, err
	}
	serviceMap := make(map[int64]hostTreeService, len(services))
	for _, s := range services {
		serviceMap[s.ID] = s
	}
	systemMap := make(map[int64]hostTreeSystem, len(systems))
	for _, s := range systems {
		systemMap[s.ID] = s
	}
	out = hostTreeResult{HostID: host.ID, EnvironmentID: host.EnvironmentID, EnvironmentName: host.EnvironmentName,
		Bindings: []hostTreeBinding{}, Unlinked: []hostTreeDeployment{}, Anomalies: []hostTreeAnomaly{}}
	seen := map[int64]bool{}
	for _, deployment := range deployments {
		if deployment.Host != host.ID {
			continue
		}
		out.DeploymentCount++
		if len(deployment.ServiceIDs) == 0 {
			out.Unlinked = append(out.Unlinked, deployment)
		}
		for _, id := range deployment.ServiceIDs {
			service, ok := serviceMap[id]
			reason := ""
			if !ok {
				reason = "service_not_found"
			} else if host.EnvironmentID == nil || service.EnvironmentID == nil || *host.EnvironmentID != *service.EnvironmentID {
				reason = "environment_mismatch"
			}
			system, systemOK := systemMap[service.BusinessID]
			if reason == "" && !systemOK {
				reason = "business_system_not_found"
			}
			if reason != "" {
				out.Anomalies = append(out.Anomalies, hostTreeAnomaly{DeploymentID: deployment.ID, ServiceID: id, Reason: reason})
				continue
			}
			seen[id] = true
			out.Bindings = append(out.Bindings, hostTreeBinding{ProjectID: system.ProjectID, ProjectName: system.ProjectName,
				BusinessID: system.ID, BusinessName: system.Name, EnvironmentID: *host.EnvironmentID, Environment: host.EnvironmentName,
				ServiceID: service.ID, ServiceName: service.Name, DeploymentID: deployment.ID, Deployment: deployment.Name})
		}
	}
	out.ServiceCount = len(seen)
	return nil, out, nil
}
