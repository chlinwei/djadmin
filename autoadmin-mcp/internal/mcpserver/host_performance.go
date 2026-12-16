package mcpserver

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostPerformanceInput struct {
	HostID      int64  `json:"host_id" jsonschema:"Positive djadmin host ID"`
	Metric      string `json:"metric" jsonschema:"One of cpu, memory, load, swap, disk, inode, disk_throughput, disk_iops, disk_latency, network_throughput, network_errors, tcp_connections, file_descriptor, processes, context_switches, interrupts, time_offset"`
	Start       string `json:"start" jsonschema:"Range start in RFC3339 with time zone"`
	End         string `json:"end" jsonschema:"Range end in RFC3339 with time zone"`
	StepSeconds int    `json:"step_seconds" jsonschema:"Positive seconds between evaluations, at most 1000 points"`
}

type hostPerformanceResult struct {
	HostID     int64            `json:"host_id"`
	IP         string           `json:"ip"`
	Port       int              `json:"port"`
	Metric     string           `json:"metric"`
	Prometheus prometheusResult `json:"prometheus"`
}

// Keep these expressions aligned with the host detail performance charts.
var hostPerformanceQueries = map[string]string{
	"cpu":                `100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{%[1]s,mode="idle"}[5m])))`,
	"memory":             `100 * (1 - node_memory_MemAvailable_bytes{%[1]s} / node_memory_MemTotal_bytes{%[1]s})`,
	"load":               `node_load1{%[1]s} or node_load5{%[1]s} or node_load15{%[1]s}`,
	"swap":               `100 * (1 - node_memory_SwapFree_bytes{%[1]s} / node_memory_SwapTotal_bytes{%[1]s}) and on(instance) (node_memory_SwapTotal_bytes{%[1]s} > 0)`,
	"disk":               `100 * (1 - node_filesystem_avail_bytes{%[1]s,fstype!~"tmpfs|overlay|squashfs|nsfs|tracefs",mountpoint!~".*/var/snap.*"} / node_filesystem_size_bytes{%[1]s,fstype!~"tmpfs|overlay|squashfs|nsfs|tracefs",mountpoint!~".*/var/snap.*"})`,
	"inode":              `100 * (1 - node_filesystem_files_free{%[1]s,fstype!~"tmpfs|overlay|squashfs|nsfs|tracefs",mountpoint!~".*/var/snap.*"} / node_filesystem_files{%[1]s,fstype!~"tmpfs|overlay|squashfs|nsfs|tracefs",mountpoint!~".*/var/snap.*"})`,
	"disk_throughput":    `label_replace(sum by (device) (rate(node_disk_read_bytes_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m])) / 1024 / 1024, "direction", "读取", "", "") or label_replace(sum by (device) (rate(node_disk_written_bytes_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m])) / 1024 / 1024, "direction", "写入", "", "")`,
	"disk_iops":          `label_replace(sum by (device) (rate(node_disk_reads_completed_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m])), "direction", "读取", "", "") or label_replace(sum by (device) (rate(node_disk_writes_completed_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m])), "direction", "写入", "", "")`,
	"disk_latency":       `label_replace(1000 * rate(node_disk_read_time_seconds_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m]) / clamp_min(rate(node_disk_reads_completed_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m]), 0.001), "direction", "读取", "", "") or label_replace(1000 * rate(node_disk_write_time_seconds_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m]) / clamp_min(rate(node_disk_writes_completed_total{%[1]s,device!~"loop.*|ram.*|fd.*|sr.*"}[5m]), 0.001), "direction", "写入", "", "")`,
	"network_throughput": `label_replace(sum by (device) (rate(node_network_receive_bytes_total{%[1]s,device!~"lo|docker.*|veth.*|br-.*"}[5m])) / 1024 / 1024, "direction", "接收", "", "") or label_replace(sum by (device) (rate(node_network_transmit_bytes_total{%[1]s,device!~"lo|docker.*|veth.*|br-.*"}[5m])) / 1024 / 1024, "direction", "发送", "", "")`,
	"network_errors":     `label_replace(sum by (device) (rate(node_network_receive_errs_total{%[1]s,device!~"lo|docker.*|veth.*|br-.*"}[5m])), "direction", "接收", "", "") or label_replace(sum by (device) (rate(node_network_transmit_errs_total{%[1]s,device!~"lo|docker.*|veth.*|br-.*"}[5m])), "direction", "发送", "", "")`,
	"tcp_connections":    `node_netstat_Tcp_CurrEstab{%[1]s}`,
	"file_descriptor":    `100 * node_filefd_allocated{%[1]s} / node_filefd_maximum{%[1]s}`,
	"processes":          `label_replace(node_procs_running{%[1]s}, "state", "运行", "", "") or label_replace(node_procs_blocked{%[1]s}, "state", "阻塞", "", "")`,
	"context_switches":   `rate(node_context_switches_total{%[1]s}[5m])`,
	"interrupts":         `rate(node_intr_total{%[1]s}[5m])`,
	"time_offset":        `abs(node_timex_offset_seconds{%[1]s})`,
}

func (c *djadminClient) hostPerformance(ctx context.Context, _ *mcp.CallToolRequest, input hostPerformanceInput) (*mcp.CallToolResult, hostPerformanceResult, error) {
	var out hostPerformanceResult
	template, ok := hostPerformanceQueries[input.Metric]
	if !ok {
		return nil, out, fmt.Errorf("unknown host performance metric %q", input.Metric)
	}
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
	if host.IP == nil || net.ParseIP(*host.IP) == nil {
		return nil, out, fmt.Errorf("host has no valid IP address")
	}
	var port int
	for _, monitor := range host.Monitors {
		if monitor.Name == "node_exporter" && monitor.Enabled {
			if port != 0 {
				return nil, out, fmt.Errorf("host has multiple enabled node_exporters")
			}
			port = monitor.Port
			if port == 0 {
				port = 9100
			}
		}
	}
	if port < 1 || port > 65535 {
		return nil, out, fmt.Errorf("host has no enabled node_exporter with a valid port")
	}
	selector := "instance=" + strconv.Quote(net.JoinHostPort(*host.IP, strconv.Itoa(port)))
	_, data, err := c.prometheusRange(ctx, nil, prometheusRangeInput{
		Query: fmt.Sprintf(template, selector), Start: input.Start, End: input.End, StepSeconds: input.StepSeconds,
	})
	if err != nil {
		return nil, out, err
	}
	return nil, hostPerformanceResult{HostID: host.ID, IP: *host.IP, Port: port, Metric: input.Metric, Prometheus: data}, nil
}
