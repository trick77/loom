package main

import (
	"fmt"
	"time"

	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/ship/kit/env"
)

const (
	defaultAddr   = ":8120"
	defaultOJPURL = "https://api.opentransportdata.swiss/ojp20"
	// swissZone is the clock every time is read and written in.
	swissZone = "Europe/Zurich"
)

type config struct {
	addr  string
	token string
	// ojpURL is the journey planner's endpoint, ojpKey its API key; without a
	// key the sidecar serves no tool.
	ojpURL string
	ojpKey string
	zone   *time.Location
}

// loadConfig reads TRANSIT_* through kit's env reader: trimmed, empty is unset.
func loadConfig(getenv func(string) string) (config, error) {
	r := env.New(getenv)
	cfg := config{
		addr:   r.String("TRANSIT_ADDR", defaultAddr),
		token:  r.String("TRANSIT_TOKEN", ""),
		ojpKey: r.String("TRANSIT_OJP_KEY", ""),
	}
	// Like the shop: compose starts the sidecar on every install, so a missing
	// token keeps it up (health probe) and refuses every call; a token that is
	// set must be a good one. loom checks its side alike.
	if msg := sidecar.TokenProblem("TRANSIT_TOKEN", cfg.token); cfg.token != "" && msg != "" {
		r.Fail("%s", msg)
	}
	if u := r.URL("TRANSIT_OJP_URL", defaultOJPURL); u != nil {
		cfg.ojpURL = u.String()
	}
	if err := r.Err(); err != nil {
		return config{}, err
	}
	zone, err := time.LoadLocation(swissZone)
	if err != nil {
		return config{}, fmt.Errorf("load zone %s: %w", swissZone, err)
	}
	cfg.zone = zone
	return cfg, nil
}
