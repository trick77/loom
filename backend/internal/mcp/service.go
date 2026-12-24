package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/ship/kit/logging"
)

// Server origin labels reported by ServerStatus: a built-in server is wired from
// first-class app settings, a file server comes from the mcp.json file (and is
// best-effort — an unreachable one degrades instead of failing boot).
const (
	OriginBuiltIn = "built-in"
	OriginFile    = "file"
)

const (
	// statusProbeTimeout bounds each per-server reachability probe in ServerStatus.
	statusProbeTimeout = 3 * time.Second
	// requiredDiscoveryRetryInterval lets required startup discovery wait out
	// short sidecar bind races without delaying callers that pass no deadline.
	requiredDiscoveryRetryInterval = 200 * time.Millisecond
)

// Service routes tool calls to registered MCP clients and enumerates tools for the model prompt.
type Service struct {
	// mu guards the registry below: Refresh replaces a server's tools while
	// turns read them.
	mu     sync.RWMutex
	tools  []llm.Tool
	routes map[string]toolRoute
	// servers is every server in registration order (required first, then
	// best-effort), including a best-effort one whose discovery failed, so a
	// refresh can retry it. Order decides which server keeps a contested name.
	servers []*registeredServer

	cfg        Config
	origins    map[string]string
	httpClient *http.Client

	// statusMu guards the ServerStatus cache. A status call probes every server
	// with a fresh client (a process, for stdio servers) and is reachable by any
	// signed-in user through the /mcp and /tools slash commands, so the result
	// is reused for statusCacheTTL.
	statusMu    sync.Mutex
	statusAt    time.Time
	statusCache []ServerStatus
	// statusProbe is closed when the in-flight probe lands; concurrent callers
	// wait on it instead of each probing.
	statusProbe chan struct{}
}

// statusCacheTTL is how long a ServerStatus result is reused. The panel may
// show a server up to this much later than it changed state, which is a fair
// trade against spawning a probe per keystroke.
const statusCacheTTL = 30 * time.Second

type toolRoute struct {
	client Client
	server string
	name   string
	title  string
	// readOnlyHint is the tool's own word that it only reads, actingHint
	// that it acts; ReadsOnly takes either from a trusted server only.
	readOnlyHint bool
	actingHint   bool
}

// registeredServer is one server's client and the tools it last listed. A nil
// client is a best-effort server that has not answered discovery yet.
type registeredServer struct {
	name   string
	client Client
	tools  []Tool
}

// ServerStatus reports a configured MCP server's live reachability and metadata.
// Endpoint is credential-free (host for HTTP, command for stdio) — headers and
// tokens are never included. Error carries the probe failure reason when a
// server is unreachable.
type ServerStatus struct {
	Name      string `json:"name"`
	Active    bool   `json:"active"`
	Transport string `json:"transport"`
	Endpoint  string `json:"endpoint"`
	Origin    string `json:"origin"`
	ToolCount int    `json:"toolCount"`
	Error     string `json:"error,omitempty"`
}

// ServerStatus live-probes every configured MCP server with a bounded timeout
// and reports reachability plus metadata. It uses a fresh client per probe so a
// server that recovered after a failed startup is reported active again (the
// routing clients cache their first init result and never recover). ToolCount is
// the number of tools currently exposed to the model, so a server that recovered
// post-startup can read active with a zero count until the next restart.
// A caller whose ctx is already done gets nil and starts no probe.
func (s *Service) ServerStatus(ctx context.Context) []ServerStatus {
	if s == nil || len(s.cfg.Servers) == 0 {
		return nil
	}
	// Checked first: a started probe could land before the wait below, and
	// select picks a ready case at random (data or nil, a CI flake).
	if ctx.Err() != nil {
		return nil
	}
	s.statusMu.Lock()
	if s.statusCache != nil && time.Since(s.statusAt) < statusCacheTTL {
		cached := append([]ServerStatus(nil), s.statusCache...)
		s.statusMu.Unlock()
		return cached
	}
	if s.statusProbe == nil {
		done := make(chan struct{})
		s.statusProbe = done
		// The probe is detached from the caller's context: a request that goes
		// away mid-probe (the panel was closed) must not record every server as
		// "context canceled" for everyone else for the next TTL. Each per-server
		// probe carries its own timeout, so the goroutine is bounded anyway.
		go func() {
			statuses := s.probeAll(context.WithoutCancel(ctx))
			s.statusMu.Lock()
			s.statusCache, s.statusAt, s.statusProbe = statuses, time.Now(), nil
			s.statusMu.Unlock()
			close(done)
		}()
	}
	done := s.statusProbe
	s.statusMu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return nil
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return append([]ServerStatus(nil), s.statusCache...)
}

// probeAll probes every configured server concurrently and returns their
// statuses sorted by name.
func (s *Service) probeAll(ctx context.Context) []ServerStatus {
	names := sortedServerNames(s.cfg.Servers)

	counts := s.toolCounts()
	statuses := make([]ServerStatus, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			active, probeErr := s.probeServer(ctx, name)
			sc := s.cfg.Servers[name]
			origin := s.origins[name]
			if origin == "" {
				origin = OriginBuiltIn
			}
			statuses[i] = ServerStatus{
				Name:      name,
				Active:    active,
				Transport: sc.Transport,
				Endpoint:  endpointForServer(sc),
				Origin:    origin,
				ToolCount: counts[name],
				Error:     probeErr,
			}
		}(i, name)
	}
	wg.Wait()
	return statuses
}

// probeServer reports whether a server is reachable and, when it is not, the
// failure reason (already credential-scrubbed by the client's error path).
func (s *Service) probeServer(ctx context.Context, name string) (bool, string) {
	client := clientForServer(name, s.cfg.Servers[name], s.httpClient)
	defer func() { _ = client.Close() }()
	probeCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()
	var err error
	if probe, ok := client.(interface{ Probe(context.Context) error }); ok {
		err = probe.Probe(probeCtx)
	} else {
		_, err = client.ListTools(probeCtx)
	}
	if err != nil {
		// The reason is surfaced verbatim in the (auth-only) /mcp status panel, so
		// scrub credentials at this boundary regardless of which client path produced
		// the error.
		return false, scrubURLError(err).Error()
	}
	return true, ""
}

// toolCounts tallies how many exposed tools each server currently contributes,
// derived from the serverName__toolName exposed-name convention.
func (s *Service) toolCounts() map[string]int {
	counts := make(map[string]int, len(s.cfg.Servers))
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.tools {
		if server, _, ok := SplitExposedToolName(t.Function.Name); ok {
			counts[server]++
		}
	}
	return counts
}

// endpointForServer returns a display-safe endpoint with no credentials: the
// host for HTTP servers (url.Host excludes any userinfo, and path/query are
// dropped) and the command for stdio servers. Headers/tokens are never exposed.
func endpointForServer(sc ServerConfig) string {
	if sc.Transport == TransportStdio {
		return sc.Command
	}
	if u, err := url.Parse(sc.URL); err == nil && u.Host != "" {
		return u.Host
	}
	// A scheme-less or opaque URL (e.g. "admin:pw@host:port/path") parses with an
	// empty Host and its user:pass@ folded into the opaque/scheme, so returning it
	// verbatim would leak credentials into the panel. Re-parse with a synthetic
	// scheme so the authority — including any userinfo — is recognised and dropped,
	// keeping only the host.
	if u, err := url.Parse("http://" + strings.TrimPrefix(sc.URL, "//")); err == nil && u.Host != "" {
		return u.Host
	}
	// Last resort: strip any userinfo and query string by hand so credentials are
	// never surfaced.
	rest := stripURLUserinfo(sc.URL)
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// NewRequiredServiceFromConfig creates a Service from a Config, failing if any client's tool discovery fails.
func NewRequiredServiceFromConfig(ctx context.Context, cfg Config, httpClient *http.Client) (*Service, error) {
	clients := map[string]Client{}
	for name, server := range cfg.Servers {
		clients[name] = clientForServer(name, server, httpClient)
	}
	service, err := NewRequiredServiceFromClients(ctx, clients)
	if err != nil {
		return nil, err
	}
	service.cfg = cfg
	service.httpClient = httpClient
	return service, nil
}

// NewRequiredServiceFromClients creates a Service from clients, failing if any client's tool discovery fails.
func NewRequiredServiceFromClients(ctx context.Context, clients map[string]Client) (*Service, error) {
	service := &Service{routes: map[string]toolRoute{}}
	names := sortedServerNames(clients)
	for _, serverName := range names {
		client := clients[serverName]
		tools, err := listToolsRequired(ctx, client)
		if err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("list MCP tools for %s: %w", serverName, err)
		}
		if err := service.register(serverName, client, tools, failOnDuplicate); err != nil {
			return nil, err
		}
		service.servers = append(service.servers, &registeredServer{name: serverName, client: client, tools: tools})
	}
	return service, nil
}

// listToolsRequired retries discovery until ctx's deadline to wait out a cold
// sidecar. Rejected credentials are final: a wrong token does not heal, so
// waiting out the deadline would only hide it behind a generic failure.
func listToolsRequired(ctx context.Context, client Client) ([]Tool, error) {
	_, hasDeadline := ctx.Deadline()
	tools, err := client.ListTools(ctx)
	for {
		if err == nil {
			return tools, nil
		}
		if isAuthError(err) {
			return nil, fmt.Errorf("server refused loom's credentials (401/403: its token, or its Host/Origin rules): %w", err)
		}
		if !hasDeadline {
			return nil, err
		}
		timer := time.NewTimer(requiredDiscoveryRetryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, err
		case <-timer.C:
		}
		tools, err = client.ListTools(ctx)
	}
}

// NewServiceFromConfigs discovers two sets of servers into one Service: required
// servers fail the whole construction if any of them fails discovery (used for
// the built-in sidecars/remotes loom's boot depends on), while best-effort
// servers are merely logged and dropped on discovery failure (used for
// file-defined third-party servers, so an unreachable/expired/quota-exhausted
// one degrades gracefully instead of blocking startup). On a tool-name collision
// the already-registered route wins and the duplicate is skipped — required
// servers are processed first, so a file server cannot shadow a built-in tool.
func NewServiceFromConfigs(ctx context.Context, required, bestEffort Config, httpClient *http.Client, logger *slog.Logger) (*Service, error) {
	service, err := NewRequiredServiceFromConfig(ctx, required, httpClient)
	if err != nil {
		return nil, err
	}
	names := sortedServerNames(bestEffort.Servers)
	for _, serverName := range names {
		client := clientForServer(serverName, bestEffort.Servers[serverName], httpClient)
		tools, err := client.ListTools(ctx)
		if err != nil {
			if logger != nil {
				logger.Warn("MCP server discovery failed", "server", serverName, logging.Err(err))
			}
			_ = client.Close()
			service.servers = append(service.servers, &registeredServer{name: serverName})
			continue
		}
		_ = service.register(serverName, client, tools, skipDuplicate(logger))
		service.servers = append(service.servers, &registeredServer{name: serverName, client: client, tools: tools})
	}
	// Union the configs so ServerStatus live-probes best-effort servers too, and
	// record each server's origin so status can label built-in vs file-defined.
	merged := Config{Servers: make(map[string]ServerConfig, len(required.Servers)+len(bestEffort.Servers))}
	origins := make(map[string]string, len(required.Servers)+len(bestEffort.Servers))
	for name, sc := range required.Servers {
		merged.Servers[name] = sc
		origins[name] = OriginBuiltIn
	}
	for name, sc := range bestEffort.Servers {
		merged.Servers[name] = sc
		origins[name] = OriginFile
		if sc.BuiltIn {
			origins[name] = OriginBuiltIn
		}
	}
	service.cfg = merged
	service.origins = origins
	service.httpClient = httpClient
	return service, nil
}

func clientForServer(name string, server ServerConfig, httpClient *http.Client) Client {
	switch server.Transport {
	case TransportInProcess:
		return NewFetchClient(name, server.PDFExtractor)
	case TransportStdio:
		return NewStdioClient(name, server)
	default:
		return NewRemoteClient(name, server, httpClient)
	}
}

// Tools returns the list of all discovered MCP tools.
func (s *Service) Tools() []llm.Tool {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]llm.Tool(nil), s.tools...)
}

// ToolsFor returns the exposed tools whose server is relevant to the given active
// category set. A server that declares no Categories is category-neutral and
// always included (the safe default that keeps generically-useful servers like
// web search on for every turn); a server that declares Categories is included
// only when the active set contains one of them. A tool whose server is unknown
// to the config is included, so a missing config never silently drops tools.
// Passing an empty active set therefore yields only the category-neutral servers.
func (s *Service) ToolsFor(active map[string]bool) []llm.Tool {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]llm.Tool, 0, len(s.tools))
	for _, t := range s.tools {
		server, _, ok := SplitExposedToolName(t.Function.Name)
		if !ok {
			out = append(out, t)
			continue
		}
		cats := s.cfg.Servers[server].Categories
		if len(cats) == 0 || anyCategoryActive(cats, active) {
			out = append(out, t)
		}
	}
	return out
}

// CoversGated reports whether category alone already offers every
// category-gated server the account may use: then re-classifying a turn
// cannot add a server. A server the account may not use does not count.
func (s *Service) CoversGated(p Principal, category string) bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sc := range s.cfg.Servers {
		if len(sc.Categories) == 0 || !sc.userAllowed(p) {
			continue
		}
		if !slices.Contains(sc.Categories, category) {
			return false
		}
	}
	return true
}

func anyCategoryActive(cats []string, active map[string]bool) bool {
	for _, c := range cats {
		if active[c] {
			return true
		}
	}
	return false
}

// HasTool reports whether an exposed tool with the given name is registered.
func (s *Service) HasTool(name string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.routes[name]
	return ok
}

// Answered reports whether the server answered discovery (or a refresh since),
// tools or not: a server up with no tools is not one that is down.
func (s *Service) Answered(server string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, srv := range s.servers {
		if srv.name == server {
			return srv.client != nil
		}
	}
	return false
}

// ToolTitle returns the server's human-readable name for an exposed tool, or
// "" when the server gave none (the UI then describes the call itself).
func (s *Service) ToolTitle(name string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.routes[name].title
}

// ReadsOnly reports whether a tool only reads: its server is configured
// ReadOnly, or the tool says readOnlyHint and its server is trusted
// (TrustInstructions): an annotation is the server's own word, which a
// third-party server could give its sending tool. Anything else, an unknown
// name included, may act (fail closed). A trusted server's explicit
// readOnlyHint: false beats its configured ReadOnly: an mcp.json written
// before the server grew an acting tool must not run that tool as a read.
func (s *Service) ReadsOnly(name string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readsOnly(name)
}

// readsOnly is ReadsOnly under s.mu.
func (s *Service) readsOnly(name string) bool {
	route, ok := s.routes[name]
	if !ok {
		return false
	}
	cfg := s.cfg.Servers[route.server]
	if cfg.TrustInstructions && route.actingHint {
		return false
	}
	return cfg.ReadOnly || (route.readOnlyHint && cfg.TrustInstructions)
}

// Confirms reports whether a tool runs only after the user's click on a
// card in the thread: an acting tool of a server configured Confirm. The turn
// proposes such a call instead of making it.
func (s *Service) Confirms(name string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	route, ok := s.routes[name]
	if !ok {
		return false
	}
	return s.cfg.Servers[route.server].Confirm && !s.readsOnly(name)
}

// MakesArtifacts reports whether a tool's server may turn its results into
// artifacts (ServerConfig.Artifacts): such a call gets ArtifactCallTimeout.
func (s *Service) MakesArtifacts(name string) bool {
	if s == nil {
		return false
	}
	server, _, ok := SplitExposedToolName(name)
	if !ok {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Servers[server].Artifacts
}

// CallTool invokes an MCP tool by its exposed name and returns its text.
func (s *Service) CallTool(ctx context.Context, name string, arguments map[string]any) (string, error) {
	result, err := s.CallToolResult(ctx, name, arguments)
	return result.Text, err
}

// CallToolResult invokes an MCP tool by its exposed name, routing to the
// appropriate client, and returns its text with any structured sources.
func (s *Service) CallToolResult(ctx context.Context, name string, arguments map[string]any) (CallResult, error) {
	s.mu.RLock()
	route, ok := s.routes[name]
	server, _, _ := SplitExposedToolName(name)
	sc := s.cfg.Servers[server]
	s.mu.RUnlock()
	if !ok {
		return CallResult{}, fmt.Errorf("unknown MCP tool %q", name)
	}
	if err := perUserReady(ctx, sc, name); err != nil {
		return CallResult{}, err
	}
	return route.client.CallTool(ctx, route.name, arguments)
}

// perUserReady fails closed for a per-user server: without the caller it
// cannot pick the account and must never fall back to someone else's, and
// only the HTTP transport carries the caller (loomuser.Header). It holds
// whatever client serves the route, an mcp.json override included.
func perUserReady(ctx context.Context, sc ServerConfig, name string) error {
	if !sc.PerUser {
		return nil
	}
	if _, ok := PrincipalFrom(ctx); !ok {
		return fmt.Errorf("MCP tool %q needs the calling user", name)
	}
	if sc.Transport != TransportStreamableHTTP {
		return fmt.Errorf("MCP tool %q keeps one account per user and needs the HTTP transport to name the caller", name)
	}
	return nil
}

// sortedServerNames returns a map's keys in a stable order, so discovery and
// registration run (and log) in the same order every boot.
func sortedServerNames[V any](servers map[string]V) []string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// register exposes a server's tools to the model. onDuplicate decides what a
// tool name already taken by another server means: an error for a required
// server (the operator's configuration is contradictory), a logged skip for a
// best-effort one (the built-in keeps the name).
func (s *Service) register(serverName string, client Client, tools []Tool, onDuplicate func(serverName, tool string) error) error {
	for _, tool := range tools {
		if _, exists := s.routes[tool.Name]; exists {
			if err := onDuplicate(serverName, tool.Name); err != nil {
				return err
			}
			continue
		}
		s.routes[tool.Name] = toolRoute{client: client, server: serverName, name: tool.OriginalName, title: tool.Title, readOnlyHint: tool.ReadOnly, actingHint: tool.Acting}
		if loomOnly[tool.Name] {
			continue
		}
		s.tools = append(s.tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
			},
		})
	}
	return nil
}

func failOnDuplicate(_, tool string) error {
	return fmt.Errorf("duplicate MCP tool name %q", tool)
}

func skipDuplicate(logger *slog.Logger) func(serverName, tool string) error {
	return func(serverName, tool string) error {
		if logger != nil {
			logger.Warn("skipping duplicate MCP tool name", "tool", tool, "server", serverName)
		}
		return nil
	}
}
