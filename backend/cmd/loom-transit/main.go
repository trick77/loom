// Command loom-transit serves Swiss public transport over MCP
// (docs/transit.md): connections and departures in real time with their
// disruption notices, answered by the national journey planner. It holds every
// fact about the provider, so loom names none; any server answering the same
// contract replaces it.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/version"
)

const (
	// providerTimeout bounds one provider request.
	providerTimeout = 15 * time.Second
	// shutdownTimeout lets a running request finish on SIGTERM.
	shutdownTimeout = 20 * time.Second
)

func main() {
	sidecar.Main("loom-transit", "TRANSIT_ADDR", defaultAddr, serve)
}

func serve() error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	srv := httpx.NewServer(cfg.addr, newServer(cfg, &http.Client{Timeout: providerTimeout}, version.Version, time.Now))
	if cfg.token == "" {
		slog.Warn("TRANSIT_TOKEN is unset: refusing every tool call, public transport stays off")
	}
	if cfg.ojpKey == "" {
		slog.Warn("TRANSIT_OJP_KEY is unset: serving no tool, public transport stays off")
	}
	slog.Info("transit listening", "addr", cfg.addr, "tools", cfg.ojpKey != "")
	return httpx.Serve(context.Background(), srv, shutdownTimeout)
}
