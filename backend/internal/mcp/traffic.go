package mcp

import "strings"

// The traffic contract (docs/traffic.md) as loom addresses it. The
// loom-traffic sidecar serves it; its tests hold these to its names.
const (
	TrafficServer     = "traffic"
	TrafficRouteTool  = "resolve_route"
	TrafficStatusTool = "route_status"
)

// loomOnly are the tools loom calls itself and never offers a turn, whoever
// serves them: they take and return codes no model can use.
var loomOnly = map[string]bool{
	ExposedToolName(TrafficServer, TrafficRouteTool):  true,
	ExposedToolName(TrafficServer, TrafficStatusTool): true,
}

// TrafficServerConfig is the loom-traffic sidecar's endpoint. Best-effort like
// the weather: a dead sidecar costs the way to work's traffic, never boot.
func TrafficServerConfig(baseURL, token string) ServerConfig {
	return ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       strings.TrimRight(baseURL, "/") + "/mcp",
		Headers:   map[string]string{"Authorization": "Bearer " + token},
		BuiltIn:   true,
		ReadOnly:  true,
	}
}
