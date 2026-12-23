// Command loom-traffic serves Swiss motorway traffic over MCP
// (docs/traffic.md): the speed at the counters along a way and the incidents
// on it. It holds every fact about the provider, so loom names none; any
// server answering the same contract replaces it.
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
	// providerTimeout bounds one provider request: the counters' table is the
	// slowest.
	providerTimeout = 30 * time.Second
	// shutdownTimeout lets a running request finish on SIGTERM.
	shutdownTimeout = 35 * time.Second
)

func main() {
	sidecar.Main("loom-traffic", "TRAFFIC_ADDR", defaultAddr, serve)
}

func serve() error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	h, err := newServer(cfg, &http.Client{Timeout: providerTimeout}, version.Version, time.Now)
	if err != nil {
		return err
	}
	if cfg.token == "" {
		slog.Warn("TRAFFIC_TOKEN is unset: refusing every tool call, road traffic stays off")
	}
	if cfg.countersKey == "" {
		slog.Warn("TRAFFIC_COUNTERS_KEY is unset: serving no tool, road traffic stays off")
	}
	if cfg.situationsKey == "" {
		slog.Warn("TRAFFIC_SITUATIONS_KEY is unset: no incidents, speeds only")
	}
	slog.Info("traffic listening", "addr", cfg.addr, "tools", cfg.countersKey != "", "incidents", cfg.situationsKey != "")
	return httpx.Serve(context.Background(), httpx.NewServer(cfg.addr, h), shutdownTimeout)
}
