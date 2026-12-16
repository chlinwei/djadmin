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

type topologyInput struct {
	Project     string `json:"project" jsonschema:"Exact project name or code as shown in djadmin"`
	Environment string `json:"environment" jsonschema:"Exact environment name or code as shown in djadmin"`
}

type topologyScope struct {
	ProjectID     int64 `json:"project_id"`
	EnvironmentID int64 `json:"environment_id"`
}

type topologyNode struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Code               string `json:"code"`
	BusinessSystemName string `json:"business_system_name"`
	Enabled            bool   `json:"enabled"`
}

type topologyEdge struct {
	SourceServiceID     int64  `json:"source_service_id"`
	TargetServiceID     int64  `json:"target_service_id"`
	InteractionTypeName string `json:"interaction_type_name"`
	Strength            string `json:"strength"`
}

type topologyResult struct {
	Scope topologyScope  `json:"scope"`
	Nodes []topologyNode `json:"nodes"`
	Edges []topologyEdge `json:"edges"`
}

type topologyScopeOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Code string `json:"code"`
}

type topologyInstance struct {
	ID           int64   `json:"id"`
	InstanceName string  `json:"instance_name"`
	HostID       int64   `json:"host_id"`
	HostIP       *string `json:"host_ip"`
}

type topologySnapshotNode struct {
	topologyNode
	Instances []topologyInstance `json:"instances"`
}

type topologySnapshot struct {
	Scope topologyScope          `json:"scope"`
	Nodes []topologySnapshotNode `json:"nodes"`
	Edges []topologyEdge         `json:"edges"`
}

func (c *djadminClient) resolveTopologyScopeID(ctx context.Context, token, path, kind, query string) (int64, error) {
	options, err := readScope[topologyScopeOption](ctx, c, token, path, url.Values{"search": {query}})
	if err != nil {
		return 0, err
	}
	var id int64
	var matches int
	for _, option := range options {
		if strings.EqualFold(option.Name, query) || strings.EqualFold(option.Code, query) {
			id = option.ID
			matches++
		}
	}
	if matches != 1 {
		return 0, fmt.Errorf("expected one exact %s match by name or code, found %d", kind, matches)
	}
	if id < 1 {
		return 0, fmt.Errorf("djadmin returned an invalid %s ID", kind)
	}
	return id, nil
}

func (c *djadminClient) readTopology(ctx context.Context, input topologyInput) (topologySnapshot, error) {
	project, environment := strings.TrimSpace(input.Project), strings.TrimSpace(input.Environment)
	if project == "" || environment == "" {
		return topologySnapshot{}, fmt.Errorf("project and environment are required")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	token, err := c.login(ctx)
	if err != nil {
		return topologySnapshot{}, err
	}
	projectID, err := c.resolveTopologyScopeID(ctx, token, "assets/projects/", "project", project)
	if err != nil {
		return topologySnapshot{}, err
	}
	environmentID, err := c.resolveTopologyScopeID(ctx, token, "assets/business-environments/", "environment", environment)
	if err != nil {
		return topologySnapshot{}, err
	}
	endpoint := c.baseURL.JoinPath("assets/service-dependencies/topology/")
	endpoint.RawQuery = url.Values{
		"project":     {strconv.FormatInt(projectID, 10)},
		"environment": {strconv.FormatInt(environmentID, 10)},
	}.Encode()
	result, err := request[topologySnapshot](ctx, c, http.MethodGet, endpoint, nil, token)
	if err != nil {
		return topologySnapshot{}, fmt.Errorf("query djadmin service topology: %w", err)
	}
	if result.Scope != (topologyScope{ProjectID: projectID, EnvironmentID: environmentID}) || result.Nodes == nil || result.Edges == nil {
		return topologySnapshot{}, fmt.Errorf("invalid djadmin service topology for the requested scope")
	}
	nodes := make(map[int64]bool, len(result.Nodes))
	for _, node := range result.Nodes {
		if node.ID < 1 || nodes[node.ID] {
			return topologySnapshot{}, fmt.Errorf("invalid or duplicate service topology node ID")
		}
		nodes[node.ID] = true
	}
	for _, edge := range result.Edges {
		if !nodes[edge.SourceServiceID] || !nodes[edge.TargetServiceID] {
			return topologySnapshot{}, fmt.Errorf("service topology edge refers to a missing node")
		}
	}
	return result, nil
}

func (c *djadminClient) serviceTopology(ctx context.Context, _ *mcp.CallToolRequest, input topologyInput) (*mcp.CallToolResult, topologyResult, error) {
	snapshot, err := c.readTopology(ctx, input)
	if err != nil {
		return nil, topologyResult{}, err
	}
	result := topologyResult{Scope: snapshot.Scope, Nodes: make([]topologyNode, 0, len(snapshot.Nodes)), Edges: snapshot.Edges}
	for _, node := range snapshot.Nodes {
		result.Nodes = append(result.Nodes, node.topologyNode)
	}
	return nil, result, nil
}
