package main

import (
	"strings"
	"testing"
)

func TestValidateRequestRejectsBadInput(t *testing.T) {
	big := make([]byte, maxInputBytes/2+1)
	cases := map[string]runRequest{
		"empty code":     {Code: "  \n"},
		"code too large": {Code: strings.Repeat("x", maxCodeBytes+1)},
		"path traversal": {Code: "1", Files: []wireFile{{Name: "../etc/passwd"}}},
		"slash":          {Code: "1", Files: []wireFile{{Name: "a/b.csv"}}},
		"dotfile":        {Code: "1", Files: []wireFile{{Name: ".bashrc"}}},
		"too big":        {Code: "1", Files: []wireFile{{Name: "a.csv", Data: big}, {Name: "b.csv", Data: big}}},
	}
	for name, req := range cases {
		if _, err := validateRequest(req); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	env := map[string]string{"SANDBOX_TOKEN": "0123456789abcdef"}
	getenv := func(k string) string { return env[k] }
	cfg, err := loadConfig(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.slots != 2 || cfg.memLimit != 1280<<20 || cfg.totalMemory != 3584<<20 || cfg.addr != defaultAddr {
		t.Fatalf("defaults: %+v", cfg)
	}
	// compose's defaults: two 320 MiB slot tmpfs fit the budget.
	if err := checkMemoryBudget(cfg, []uint64{320 << 20, 320 << 20}); err != nil {
		t.Fatalf("default budget: %v", err)
	}

	env["SANDBOX_SLOTS"] = "0"
	if _, err := loadConfig(getenv); err == nil {
		t.Error("zero slots accepted")
	}
	env["SANDBOX_SLOTS"] = "1"
	env["SANDBOX_MEM_LIMIT_MB"] = "abc"
	if _, err := loadConfig(getenv); err == nil {
		t.Error("bad memory limit accepted")
	}
	env["SANDBOX_MEM_LIMIT_MB"] = "2560"
	cfg, err = loadConfig(getenv)
	if err != nil || cfg.memLimit != 2560<<20 || cfg.slots != 1 {
		t.Fatalf("overrides: %+v %v", cfg, err)
	}

	// 2 slots × (2560 MiB + a 320 MiB tmpfs) + 64 MiB shm does not fit 3584 MiB,
	// nor do bigger slot tmpfs than compose's.
	if err := checkMemoryBudget(cfg, []uint64{320 << 20, 320 << 20}); err == nil || !strings.Contains(err.Error(), "SANDBOX_TOTAL_MEMORY_MB") {
		t.Fatalf("over-budget address space accepted: %v", err)
	}
	cfg.memLimit = 1280 << 20
	if err := checkMemoryBudget(cfg, []uint64{1 << 30, 1 << 30}); err == nil {
		t.Fatal("over-budget slot tmpfs accepted")
	}
	env["SANDBOX_TOTAL_MEMORY_MB"] = "x"
	if _, err := loadConfig(getenv); err == nil {
		t.Fatal("bad total accepted")
	}
	env["SANDBOX_TOTAL_MEMORY_MB"] = ""

	env["SANDBOX_TOKEN"] = "short"
	if _, err := loadConfig(getenv); err == nil {
		t.Error("short token accepted")
	}
	env["SANDBOX_TOKEN"] = ""
	if cfg, err := loadConfig(getenv); err != nil || cfg.token != "" {
		t.Errorf("no token must be allowed: %v", err)
	}
}
