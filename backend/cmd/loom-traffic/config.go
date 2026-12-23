package main

import (
	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/ship/kit/env"
)

const (
	defaultAddr = ":8130"
	defaultURL  = "https://api.opentransportdata.swiss/TDP/Soap_Datex2"
)

type config struct {
	addr  string
	token string
	// url is the traffic data platform's base. Each service has its own key:
	// without countersKey the sidecar serves no tool, without situationsKey it
	// knows speeds but no incidents.
	url           string
	countersKey   string
	situationsKey string
}

// loadConfig reads TRAFFIC_* through kit's env reader: trimmed, empty is unset.
func loadConfig(getenv func(string) string) (config, error) {
	r := env.New(getenv)
	cfg := config{
		addr:          r.String("TRAFFIC_ADDR", defaultAddr),
		token:         r.String("TRAFFIC_TOKEN", ""),
		countersKey:   r.String("TRAFFIC_COUNTERS_KEY", ""),
		situationsKey: r.String("TRAFFIC_SITUATIONS_KEY", ""),
	}
	// Like the transit sidecar: a missing token keeps it up and refuses every
	// call, one that is set must be a good one.
	if msg := sidecar.TokenProblem("TRAFFIC_TOKEN", cfg.token); cfg.token != "" && msg != "" {
		r.Fail("%s", msg)
	}
	if u := r.URL("TRAFFIC_URL", defaultURL); u != nil {
		cfg.url = u.String()
	}
	if err := r.Err(); err != nil {
		return config{}, err
	}
	return cfg, nil
}
