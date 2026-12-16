package mcpserver

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostImpactInput struct {
	topologyInput
	IP string `json:"ip" jsonschema:"Exact IPv4 or IPv6 address of the deployment host"`
}

type hostedService struct {
	topologyNode
	HostInstances  []topologyInstance `json:"host_instances"`
	OtherInstances []topologyInstance `json:"other_instances"`
}

type serviceDependent struct {
	topologyEdge
	SourceService topologyNode `json:"source_service"`
}

type hostImpactResult struct {
	IP               string             `json:"ip"`
	Scope            topologyScope      `json:"scope"`
	Services         []hostedService    `json:"services"`
	DirectDependents []serviceDependent `json:"direct_dependents"`
}

func parseHostIP(value string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("ip must be an exact IPv4 or IPv6 address without a zone")
	}
	return ip.Unmap(), nil
}

func sameHostIP(ip netip.Addr, value string) bool {
	other, err := parseHostIP(value)
	return err == nil && ip == other
}

func (c *djadminClient) hostServiceImpact(ctx context.Context, _ *mcp.CallToolRequest, input hostImpactInput) (*mcp.CallToolResult, hostImpactResult, error) {
	ip, err := parseHostIP(input.IP)
	if err != nil {
		return nil, hostImpactResult{}, err
	}
	snapshot, err := c.readTopology(ctx, input.topologyInput)
	if err != nil {
		return nil, hostImpactResult{}, err
	}
	result := hostImpactResult{IP: ip.String(), Scope: snapshot.Scope, Services: []hostedService{}, DirectDependents: []serviceDependent{}}
	nodes := make(map[int64]topologyNode, len(snapshot.Nodes))
	hosted := make(map[int64]bool)
	for _, node := range snapshot.Nodes {
		nodes[node.ID] = node.topologyNode
		if node.Instances == nil {
			return nil, hostImpactResult{}, fmt.Errorf("missing deployment instances for service %d", node.ID)
		}
		service := hostedService{topologyNode: node.topologyNode, HostInstances: []topologyInstance{}, OtherInstances: []topologyInstance{}}
		for _, instance := range node.Instances {
			if instance.HostIP != nil && sameHostIP(ip, *instance.HostIP) {
				service.HostInstances = append(service.HostInstances, instance)
			} else {
				service.OtherInstances = append(service.OtherInstances, instance)
			}
		}
		if len(service.HostInstances) > 0 {
			hosted[node.ID] = true
			result.Services = append(result.Services, service)
		}
	}
	// Source depends on target: only incoming edges to hosted services indicate possible dependents.
	for _, edge := range snapshot.Edges {
		if hosted[edge.TargetServiceID] {
			result.DirectDependents = append(result.DirectDependents, serviceDependent{topologyEdge: edge, SourceService: nodes[edge.SourceServiceID]})
		}
	}
	return nil, result, nil
}
