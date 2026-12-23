package mcp

import "strings"

// The transit contract (docs/transit.md) as loom addresses it. The
// loom-transit sidecar serves it; its tests hold these to its names.
const (
	TransitServer          = "transit"
	TransitConnectionsTool = "connections"
	TransitDeparturesTool  = "departures"
)

// TransitServerConfig is the loom-transit sidecar's endpoint. Best-effort like
// the weather: a dead sidecar costs public transport, never boot. Its tools
// are offered on public transport, trip planning and local questions only.
func TransitServerConfig(baseURL, token string) ServerConfig {
	return ServerConfig{
		Transport:  TransportStreamableHTTP,
		URL:        strings.TrimRight(baseURL, "/") + "/mcp",
		Headers:    map[string]string{"Authorization": "Bearer " + token},
		Categories: ContractCategories[TransitServer],
		BuiltIn:    true,
		ReadOnly:   true,
	}
}
