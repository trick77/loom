package commute

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/trick77/loom/internal/mcp"
)

// The traffic server's tools (docs/traffic.md) as loom calls them.
var (
	RouteTool  = mcp.ExposedToolName(mcp.TrafficServer, mcp.TrafficRouteTool)
	StatusTool = mcp.ExposedToolName(mcp.TrafficServer, mcp.TrafficStatusTool)
)

// Caller is the MCP tool service the traffic is asked through.
type Caller interface {
	CallToolResult(ctx context.Context, name string, args map[string]any) (mcp.CallResult, error)
	HasTool(name string) bool
}

// On reports whether a traffic server is there.
func On(c Caller) bool { return c.HasTool(RouteTool) && c.HasTool(StatusTool) }

// Spot is a town's centre.
type Spot struct{ Latitude, Longitude float64 }

// Route is a motorway between two towns; no points when none leads there or
// more than one does (Roads).
type Route struct {
	Road   string   `json:"road"`
	Points []Point  `json:"points"`
	Roads  []string `json:"roads"`
}

// FindRoute asks for the way along road ("" when not known) between two towns.
func FindRoute(ctx context.Context, c Caller, road string, from, to Spot) (Route, error) {
	var out Route
	err := call(ctx, c, RouteTool, map[string]any{"road": road,
		"from_latitude": from.Latitude, "from_longitude": from.Longitude,
		"to_latitude": to.Latitude, "to_longitude": to.Longitude}, &out)
	return out, err
}

// Reading is a route's traffic at one moment. A half that is not known could
// not be read.
type Reading struct {
	Stations       []StationNow
	StationsKnown  bool
	Incidents      []Incident
	IncidentsKnown bool
}

// StationNow is one counter's last minute.
type StationNow struct {
	ID    string    `json:"id"`
	Ahead string    `json:"ahead"`
	Speed int       `json:"speed"`
	At    time.Time `json:"at"`
}

// Key names the counter and its direction in traffic_speeds.
func (s StationNow) Key() string { return s.ID + ">" + s.Ahead }

// Read asks for the traffic on the route along the points.
func Read(ctx context.Context, c Caller, codes []string) (Reading, error) {
	var out Reading
	err := call(ctx, c, StatusTool, map[string]any{"points": codes}, &out)
	return out, err
}

func call(ctx context.Context, c Caller, tool string, args map[string]any, out any) error {
	res, err := c.CallToolResult(ctx, tool, args)
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if err := json.Unmarshal([]byte(res.Text), out); err != nil {
		return fmt.Errorf("%s: unreadable reply: %w", tool, err)
	}
	return nil
}
