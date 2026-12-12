package mcp

import (
	"reflect"
	"testing"
)

func TestExposedToolNamePrefixesServerName(t *testing.T) {
	name := ExposedToolName("search", "web-search")
	if name != "search__web-search" {
		t.Fatalf("ExposedToolName() = %q, want search__web-search", name)
	}

	server, tool, ok := SplitExposedToolName(name)
	if !ok || server != "search" || tool != "web-search" {
		t.Fatalf("SplitExposedToolName() = %q %q %v", server, tool, ok)
	}
}

// The search sidecar is loom's own: bearer token, best-effort, and like any
// server its instructions stay out of the prompt.
func TestSearchServerConfig(t *testing.T) {
	cfg := SearchServerConfig("http://search:8030/", "tok")
	if cfg.Transport != TransportStreamableHTTP || cfg.URL != "http://search:8030/mcp" ||
		cfg.Headers["Authorization"] != "Bearer tok" || !cfg.BuiltIn || cfg.TrustInstructions || cfg.Artifacts {
		t.Fatalf("SearchServerConfig = %+v", cfg)
	}
}

func TestObscuraServerConfigAllowlistsNavigateAndSnapshot(t *testing.T) {
	cfg := ObscuraServerConfig("http://obscura:8090/mcp", "tok")
	if cfg.Transport != TransportStreamableHTTP || cfg.URL != "http://obscura:8090/mcp" || cfg.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("ObscuraServerConfig = %+v", cfg)
	}
	// The allowlist keeps the obscura surface to the two tools the fetch->obscura
	// fallback drives, instead of injecting the full ~20-tool browser surface into
	// every prompt.
	want := []string{"browser_navigate", "browser_snapshot"}
	if !reflect.DeepEqual(cfg.Tools, want) {
		t.Fatalf("Tools = %#v, want %#v", cfg.Tools, want)
	}
}
