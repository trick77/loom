package main

import (
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/trick77/loom/internal/config"
	"github.com/trick77/loom/internal/mcp"
)

type startupRuntime struct {
	// DocgenToolCount is how many document tools discovery found.
	DocgenToolCount     int
	DiscoveredToolCount int
	// ImageToolUp: discovery found the image tool (a best-effort sidecar may
	// be configured and still not answering).
	ImageToolUp bool
	// SearchToolUp: discovery found the web search tool. SearchServerUp: its
	// server answered, with or without the tool.
	SearchToolUp   bool
	SearchServerUp bool
	// WeatherToolUp: discovery found the forecast tool.
	WeatherToolUp bool
	// ShopToolUp: discovery found the product search tool. ShopServerUp: its
	// server answered, with or without the tool (SHOP_UPSTREAM_URL=off).
	ShopToolUp   bool
	ShopServerUp bool
	// TransitToolUp: discovery found the connections tool. TransitServerUp:
	// its server answered, with or without the tool (no provider key).
	TransitToolUp   bool
	TransitServerUp bool
	// TrafficToolUp and TrafficServerUp likewise, for the route_status tool.
	TrafficToolUp   bool
	TrafficServerUp bool
}

type startupCapability struct {
	Name   string
	Status string
	Detail string
}

func logStartupCapabilities(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) {
	for _, item := range startupCapabilities(cfg, mcpConfig, runtime) {
		slog.Info("startup capability", "capability", item.Name, "state", item.Status, "detail", item.Detail)
	}
	// A model and its keys turn chat on, so a missing variable no longer fails
	// boot the way a missing endpoint did: outside dev auth that is a
	// deployment that cannot chat, and it must not pass as a routine line.
	if !cfg.ChatEnabled && cfg.AuthMode != config.AuthModeDev {
		slog.Warn("chat disabled by an unset variable, every turn will fail", "variable", cfg.ChatMissing)
	}
	if cfg.DeepMissing != "" {
		slog.Warn("deep chat model off by an unset variable, the composer offers the chat model only", "variable", cfg.DeepMissing)
	}
}

func startupCapabilities(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) []startupCapability {
	return []startupCapability{
		authCapability(cfg),
		chatCapability(cfg),
		embeddingsCapability(cfg),
		tikaCapability(cfg),
		artifactCapability(cfg),
		docgenCapability(mcpConfig, runtime),
		mcpCapability(mcpConfig, runtime),
		mcpFileCapability(cfg),
		searchCapability(mcpConfig, runtime),
		weatherCapability(cfg, mcpConfig, runtime),
		shopCapability(cfg, mcpConfig, runtime),
		transitCapability(cfg, mcpConfig, runtime),
		trafficCapability(cfg, mcpConfig, runtime),
		imageGenCapability(mcpConfig, runtime),
		sandboxCapability(cfg),
		responseLoggingCapability(cfg),
	}
}

// config.Load accepts only oidc and dev.
func authCapability(cfg config.Config) startupCapability {
	if cfg.AuthMode == config.AuthModeOIDC {
		return startupCapability{Name: "auth", Status: "oidc", Detail: "issuer=" + cfg.OIDC.Issuer}
	}
	return startupCapability{Name: "auth", Status: "dev", Detail: "local loopback only"}
}

func chatCapability(cfg config.Config) startupCapability {
	if !cfg.ChatEnabled {
		return startupCapability{Name: "chat", Status: "disabled", Detail: "set " + cfg.ChatMissing}
	}
	roles := cfg.ChatModels.Roles
	detail := "model=" + roles.Chat + " gate=" + roles.Gate + " vision=" + roles.Vision
	if roles.Deep != "" {
		detail += " deep=" + roles.Deep
	}
	return startupCapability{Name: "chat", Status: "enabled", Detail: detail}
}

func embeddingsCapability(cfg config.Config) startupCapability {
	if !cfg.EmbedEnabled {
		return startupCapability{Name: "embeddings", Status: "disabled", Detail: "set " + cfg.EmbedMissing}
	}
	return startupCapability{Name: "embeddings", Status: "enabled", Detail: "model=" + cfg.EmbedModel.ID}
}

func tikaCapability(cfg config.Config) startupCapability {
	if strings.TrimSpace(cfg.TikaURL) == "" {
		return startupCapability{Name: "document extraction", Status: "disabled", Detail: "set BACKEND_TIKA_URL"}
	}
	return startupCapability{Name: "document extraction", Status: "enabled", Detail: "url=" + cfg.TikaURL}
}

// config.Load requires an absolute BACKEND_USERS_DIR, so artifacts are
// always on.
func artifactCapability(cfg config.Config) startupCapability {
	return startupCapability{Name: "artifacts", Status: "enabled", Detail: "users_dir=" + cfg.UsersDir}
}

// docgenCapability says who serves the document tools: the loom-docgen
// sidecar, or an mcp.json server named docgen that replaces it, and how many
// tools discovery found.
func docgenCapability(mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	server, ok := mcpConfig.Servers[mcp.DocgenServer]
	who := "mcp.json server " + mcp.DocgenServer
	if server.BuiltIn {
		who = "loom-docgen sidecar"
	}
	switch {
	case !ok:
		return startupCapability{Name: "document generation", Status: "disabled", Detail: "set BACKEND_DOCGEN_URL (loom-docgen sidecar)"}
	case !server.Artifacts:
		// Every file it returned would be dropped.
		return startupCapability{Name: "document generation", Status: "disabled", Detail: who + " lacks \"artifacts\": true"}
	case runtime.DocgenToolCount == 0:
		return startupCapability{Name: "document generation", Status: "configured", Detail: who + " not answering yet; offered once it does"}
	}
	return startupCapability{Name: "document generation", Status: "enabled", Detail: fmt.Sprintf("%s tools=%d", who, runtime.DocgenToolCount)}
}

func mcpCapability(mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	if len(mcpConfig.Servers) == 0 {
		return startupCapability{Name: "MCP tools", Status: "disabled", Detail: "no configured MCP servers"}
	}
	return startupCapability{Name: "MCP tools", Status: "enabled", Detail: fmt.Sprintf("servers=%d discovered_tools=%d", len(mcpConfig.Servers), runtime.DiscoveredToolCount)}
}

func mcpFileCapability(cfg config.Config) startupCapability {
	path := strings.TrimSpace(cfg.MCPServersFile)
	if path == "" {
		return startupCapability{Name: "MCP servers file", Status: "disabled", Detail: "set BACKEND_MCP_SERVERS_FILE"}
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return startupCapability{Name: "MCP servers file", Status: "disabled", Detail: "no file at " + path}
	}
	return startupCapability{Name: "MCP servers file", Status: "enabled", Detail: "file=" + path}
}

// searchCapability says who serves web search: the loom-search sidecar, or
// an mcp.json server named search that replaces it, and whether it answered
// discovery. The sidecar answers without a provider key but serves no tool,
// which is not the same as not answering.
func searchCapability(mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	server, ok := mcpConfig.Servers[mcp.SearchServer]
	who := "mcp.json server " + mcp.SearchServer
	if server.BuiltIn {
		who = "loom-search sidecar"
	}
	switch {
	case !ok:
		return startupCapability{Name: "Web search", Status: "disabled", Detail: "set BACKEND_SEARCH_URL (loom-search sidecar)"}
	case runtime.SearchToolUp:
		return startupCapability{Name: "Web search", Status: "enabled", Detail: who}
	case runtime.SearchServerUp:
		// The sidecar serves the tool only with a provider key.
		return startupCapability{Name: "Web search", Status: "disabled", Detail: who + " serves no " + mcp.SearchTool + " tool (the sidecar's provider key unset?)"}
	}
	return startupCapability{Name: "Web search", Status: "configured", Detail: who + " not answering yet; offered once it does"}
}

// optionalSidecar is a token-gated sidecar compose starts on every install
// (its URL always set), or an mcp.json server of its name replacing it.
type optionalSidecar struct {
	name    string // the capability's name
	server  string // the MCP server and contract name
	tool    string // the tool that shows it is served
	sidecar string // the binary, loom-<server>
	env     string // BACKEND_<ENV>_URL and _TOKEN
	url     string // the configured URL
	toolUp  bool   // discovery found tool
	// serverUp: the server answered discovery, with or without tool.
	serverUp bool
}

// sidecarCapability says who serves an optional sidecar's contract and why
// it is off: a missing token is the usual reason, compose setting the URL.
func sidecarCapability(s optionalSidecar, mcpConfig mcp.Config) startupCapability {
	server, ok := mcpConfig.Servers[s.server]
	who := "mcp.json server " + s.server
	if server.BuiltIn {
		who = s.sidecar + " sidecar"
	}
	switch {
	case !ok && strings.TrimSpace(s.url) != "":
		return startupCapability{Name: s.name, Status: "disabled", Detail: "set BACKEND_" + s.env + "_TOKEN (" + s.sidecar + " sidecar)"}
	case !ok:
		return startupCapability{Name: s.name, Status: "disabled", Detail: "set BACKEND_" + s.env + "_URL and BACKEND_" + s.env + "_TOKEN (" + s.sidecar + " sidecar)"}
	case s.toolUp:
		return startupCapability{Name: s.name, Status: "enabled", Detail: who}
	case s.serverUp:
		return startupCapability{Name: s.name, Status: "disabled", Detail: who + " serves no " + s.tool + " tool"}
	}
	return startupCapability{Name: s.name, Status: "configured", Detail: who + " not answering yet; offered once it does"}
}

func weatherCapability(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	return sidecarCapability(optionalSidecar{name: "weather", server: mcp.WeatherServer, tool: mcp.WeatherForecastTool,
		sidecar: "loom-weather", env: "WEATHER", url: cfg.WeatherURL, toolUp: runtime.WeatherToolUp}, mcpConfig)
}

func shopCapability(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	return sidecarCapability(optionalSidecar{name: "product search", server: mcp.ShopServer, tool: mcp.ShopSearchTool,
		sidecar: "loom-shop", env: "SHOP", url: cfg.ShopURL, toolUp: runtime.ShopToolUp, serverUp: runtime.ShopServerUp}, mcpConfig)
}

func transitCapability(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	return sidecarCapability(optionalSidecar{name: "public transport", server: mcp.TransitServer, tool: mcp.TransitConnectionsTool,
		sidecar: "loom-transit", env: "TRANSIT", url: cfg.TransitURL, toolUp: runtime.TransitToolUp, serverUp: runtime.TransitServerUp}, mcpConfig)
}

func trafficCapability(cfg config.Config, mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	return sidecarCapability(optionalSidecar{name: "road traffic", server: mcp.TrafficServer, tool: mcp.TrafficStatusTool,
		sidecar: "loom-traffic", env: "TRAFFIC", url: cfg.TrafficURL, toolUp: runtime.TrafficToolUp, serverUp: runtime.TrafficServerUp}, mcpConfig)
}

// imageGenCapability says who serves the image tool: the loom-imagegen
// sidecar, or an mcp.json server named imagegen that replaces it, and whether
// it answered discovery.
func imageGenCapability(mcpConfig mcp.Config, runtime startupRuntime) startupCapability {
	server, ok := mcpConfig.Servers[mcp.ImagegenServer]
	who := "mcp.json server " + mcp.ImagegenServer
	if server.BuiltIn {
		who = "loom-imagegen sidecar"
	}
	switch {
	case !ok:
		return startupCapability{Name: "Image generation", Status: "disabled", Detail: "set BACKEND_IMAGE_GEN_URL (loom-imagegen sidecar)"}
	case !server.Artifacts:
		return startupCapability{Name: "Image generation", Status: "disabled", Detail: who + " lacks \"artifacts\": true"}
	case !runtime.ImageToolUp:
		return startupCapability{Name: "Image generation", Status: "configured", Detail: who + " not answering yet; offered once it does"}
	}
	return startupCapability{Name: "Image generation", Status: "enabled", Detail: who}
}

// sandboxCapability reports the configuration only: whether run_python is
// actually offered follows the sidecar's health probe at run time.
func sandboxCapability(cfg config.Config) startupCapability {
	if cfg.SandboxProblem != "" {
		return startupCapability{Name: "Python sandbox", Status: "misconfigured", Detail: cfg.SandboxProblem}
	}
	if cfg.SandboxURL == "" {
		return startupCapability{Name: "Python sandbox", Status: "disabled", Detail: "set BACKEND_SANDBOX_URL"}
	}
	return startupCapability{Name: "Python sandbox", Status: "configured", Detail: fmt.Sprintf("url=%s timeout=%s (offered while healthy)", cfg.SandboxURL, cfg.SandboxTimeout)}
}

func responseLoggingCapability(cfg config.Config) startupCapability {
	if responseLogDirForConfig(cfg) == "" {
		return startupCapability{Name: "LLM response logging", Status: "disabled", Detail: "enabled only in dev auth mode"}
	}
	return startupCapability{Name: "LLM response logging", Status: "enabled", Detail: "dir=" + cfg.ChatLogDir}
}
