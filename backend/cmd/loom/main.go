// Command loom is the all-in-one server: API + embedded SPA, backed by SQLite.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/env"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/background"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/config"
	"github.com/trick77/loom/internal/documents"
	"github.com/trick77/loom/internal/httpapi"
	"github.com/trick77/loom/internal/ideas"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/rag"
	"github.com/trick77/loom/internal/sandbox"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/store"
	"github.com/trick77/loom/internal/strava"
	"github.com/trick77/loom/internal/toolactions"
	"github.com/trick77/loom/internal/tunewire"
	"github.com/trick77/loom/internal/usage"
	"github.com/trick77/loom/internal/webpush"
	"github.com/trick77/loom/web"
)

func main() {
	// The container probe (compose healthcheck) runs before any setup: it must
	// answer even when the rest of the environment is broken.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(httpx.Healthcheck(httpx.LocalURL(env.New(os.Getenv).String("BACKEND_ADDR", ":8080"), "/healthz")))
	}
	// First at the default level, so a bad BACKEND_LOG_LEVEL, which fails boot
	// instead of logging at info, is reported in the same format.
	logOptions := logging.Options{LevelVar: "BACKEND_LOG_LEVEL", Format: logging.ECS, Service: "loom"}
	_, err := logging.Setup(logOptions)
	if err == nil {
		logOptions.Level = os.Getenv("BACKEND_LOG_LEVEL")
		_, err = logging.Setup(logOptions)
	}
	if err == nil {
		err = runServer()
	}
	if err != nil {
		slog.Error("fatal", logging.Err(err))
		os.Exit(1)
	}
	slog.Info("stopped")
}

func runServer() error {
	// Logged first thing so the running build is identifiable even if startup later
	// fails (config error, DB open, etc.) — the "started" line only lands on success.
	slog.Info("starting", "version", version.String())

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	secureCookies := strings.HasPrefix(cfg.PublicURL, "https://")
	userStore := auth.NewUserStore(db)
	sessions, err := auth.NewSessions(cfg.SessionSecret, cfg.SessionTTL, secureCookies)
	if err != nil {
		return err
	}
	authMW := auth.NewMiddleware(sessions, userStore)
	threadStore := chat.NewStore(db)
	artifactStore := artifact.NewStore(db)
	usageStore := usage.NewStore(db)

	// Built before the RAG block so the ingester can use it to describe image
	// documents; reused below as the chat client.
	var llmClient *llm.Client
	if cfg.ChatEnabled {
		llmClient, err = llm.NewClient(chatClientConfigFromConfig(cfg), http.DefaultClient)
		if err != nil {
			return err
		}
	}

	// Document RAG is enabled only when an embeddings key is configured.
	var documentService httpapi.DocumentService
	var fetchPDF mcp.PDFExtractor
	reembed := func(context.Context) {}
	if cfg.EmbedEnabled {
		ragStore := rag.NewStore(db)
		if err := ragStore.ResetStuckIngestions(context.Background()); err != nil {
			return err
		}
		embedClient, err := rag.NewEmbedClient(rag.EmbedConfig{Model: cfg.EmbedModel.ID}, http.DefaultClient)
		if err != nil {
			return err
		}
		// A new embedding model with another width: rebuild the vector table at
		// the model's width. The chunks stay; the re-embed worker restores their
		// vectors below.
		if err := reconcileVectorWidth(context.Background(), ragStore, cfg.EmbedModel); err != nil {
			return err
		}
		// vec0 never frees a deleted vector's storage, and every search reads
		// all of it (rag.CompactVectors). Compacted here, before the listener
		// opens: the rebuild holds the write lock, which at boot blocks nobody.
		ragStore.CompactVectorsAtBoot(context.Background())
		tikaClient := documents.NewTikaClient(documents.TikaConfig{BaseURL: cfg.TikaURL})
		// Tika is an essential dependency of document RAG: fail fast at boot rather
		// than surface opaque extraction errors on the first upload.
		if err := requireSidecar("tika", cfg.TikaURL, tikaClient.Ping); err != nil {
			return err
		}
		fetchPDF = tikaClient.ExtractPDF
		ingester := rag.NewIngester(ragStore, documents.VolumeOpener{UsersDir: cfg.UsersDir}, tikaClient, embedClient)
		ingester.SetUsageRecorder(usageStore)
		if llmClient != nil {
			ingester.SetImageDescriber(llmClient)
		}
		reembed = func(ctx context.Context) { reembedUntilDone(ctx, ingester.ReembedMissing, run.Sleep) }
		docs := documents.NewService(ragStore, artifactStore, ingester, embedClient, cfg.UsersDir)
		docs.SetUsageRecorder(usageStore)
		documentService = docs
	}
	// The Python sandbox is optional and never blocks boot: its health probe
	// (a worker below) offers run_python while the sidecar answers.
	sandboxRunner, sandboxWatch := sandboxForConfig(cfg)
	var chatClient httpapi.ChatClient
	if llmClient != nil {
		chatClient = llmClient
	}
	var toolService httpapi.ToolService
	// mcpService is toolService's concrete service, for the startup summary.
	var mcpService *mcp.Service
	// mcpRefresh keeps the servers' tool lists current (see Service.RunRefresh).
	mcpRefresh := func(context.Context) {}
	toolCfg, err := toolConfigForConfig(cfg, fetchPDF)
	if err != nil {
		return err
	}
	warnOrphanedImageKey(cfg, os.Getenv)
	warnOrphanedSearchKey(cfg, os.Getenv)
	warnOrphanedGotenbergURL(cfg, os.Getenv)
	mcpConfig := toolCfg.union()
	if len(mcpConfig.Servers) > 0 {
		// Give discovery room for cold MCP sidecars: the fetch bridge boots a
		// Python interpreter on its first tools/list, and browser sidecars can be
		// slow on cold starts. The per-request and overall budgets are aligned so
		// a single slow server can actually use its window. Built-in servers are
		// required (boot fails if any fail); file-defined servers are best-effort
		// (a failure is logged and the server dropped) so a third-party outage or
		// exhausted quota cannot block startup.
		discoveryCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		discovered, err := mcp.NewServiceFromConfigs(discoveryCtx, toolCfg.Required, toolCfg.FileServers, &http.Client{Timeout: 30 * time.Second}, slog.Default())
		cancel()
		if err != nil {
			return err
		}
		toolService, mcpService = discovered, discovered
		mcpRefresh = func(ctx context.Context) { discovered.RunRefresh(ctx, slog.Default()) }
		slog.Info("tools discovered", "count", len(discovered.Tools()))
	}
	discoveredTools, imageToolUp, searchToolUp, searchServerUp, docgenTools := 0, false, false, false, 0
	weatherToolUp, shopToolUp, shopServerUp, transitToolUp, transitServerUp := false, false, false, false, false
	trafficToolUp, trafficServerUp := false, false
	if toolService != nil {
		discoveredTools = len(toolService.Tools())
		weatherToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.WeatherServer, mcp.WeatherForecastTool))
		shopToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.ShopServer, mcp.ShopSearchTool))
		shopServerUp = mcpService.Answered(mcp.ShopServer)
		transitToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.TransitServer, mcp.TransitConnectionsTool))
		transitServerUp = mcpService.Answered(mcp.TransitServer)
		trafficToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.TrafficServer, mcp.TrafficStatusTool))
		trafficServerUp = mcpService.Answered(mcp.TrafficServer)
		imageToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.ImagegenServer, mcp.ImagegenTool))
		searchToolUp = toolService.HasTool(mcp.ExposedToolName(mcp.SearchServer, mcp.SearchTool))
		searchServerUp = mcpService.Answered(mcp.SearchServer)
		docgenTools = serverToolCount(toolService.Tools(), mcp.DocgenServer)
	}
	var oidcService httpapi.OIDCService
	var devAuthClaims auth.Claims
	if cfg.AuthMode == config.AuthModeOIDC {
		discoveredOIDC, err := kitauth.NewOIDC(context.Background(), kitauth.OIDCConfig{
			Issuer:       cfg.OIDC.Issuer,
			ClientID:     cfg.OIDC.ClientID,
			ClientSecret: cfg.OIDC.ClientSecret,
			RedirectURL:  cfg.OIDC.RedirectURL,
			// loom's scopes: groups is not asked for, the IdP's client may not
			// allow it; the admin role reads the groups the profile carries.
			Scopes:       []string{"openid", "profile", "email"},
			CookiePrefix: "loom_",
			Secure:       secureCookies,
		})
		if err != nil {
			return err
		}
		oidcService = discoveredOIDC
	}
	if cfg.AuthMode == config.AuthModeDev {
		slog.Warn("development auth enabled; local loopback use only")
		devAuthClaims = auth.Claims{
			Subject:  cfg.DevUser.Subject,
			Username: cfg.DevUser.Username,
			Email:    cfg.DevUser.Email,
			Name:     cfg.DevUser.DisplayName,
			Groups:   []string{auth.DevAdminGroup},
			// The dev identity is fixed by config, so its email is as trustworthy
			// as the process that set it.
			EmailVerified: true,
		}
	}
	logStartupCapabilities(cfg, mcpConfig, startupRuntime{
		DocgenToolCount:     docgenTools,
		DiscoveredToolCount: discoveredTools,
		ImageToolUp:         imageToolUp,
		SearchToolUp:        searchToolUp,
		SearchServerUp:      searchServerUp,
		WeatherToolUp:       weatherToolUp,
		ShopToolUp:          shopToolUp,
		ShopServerUp:        shopServerUp,
		TransitToolUp:       transitToolUp,
		TransitServerUp:     transitServerUp,
		TrafficToolUp:       trafficToolUp,
		TrafficServerUp:     trafficServerUp,
	})

	// Post-turn refreshes outlive their request; serve() drains this group before
	// the deferred db.Close above runs.
	bg := background.New(context.Background())
	// Every request derives from base; serve() cancels it on shutdown, which
	// also ends the chat turns that run detached from their client.
	base, cancelBase := context.WithCancelCause(context.Background())
	defer cancelBase(nil)
	deps := httpapi.Deps{
		Background:                 bg,
		Lifetime:                   base,
		Model:                      chatModelInfo(cfg),
		Static:                     web.SPAHandler(),
		OIDC:                       oidcService,
		Auth:                       authMW,
		Sessions:                   sessions,
		Users:                      userStore,
		Thread:                     threadStore,
		Usage:                      usageStore,
		Artifacts:                  artifactStore,
		Documents:                  documentService,
		LLM:                        chatClient,
		MCP:                        toolService,
		Sandbox:                    sandboxRunner,
		AppleMusic:                 appleMusicService(cfg),
		AppleMusicUsers:            cfg.TunewireUsers,
		Strava:                     stravaService(cfg),
		StravaUsers:                cfg.StravaUsers,
		UsersDir:                   cfg.UsersDir,
		OIDCAdminGroup:             cfg.OIDC.AdminGroup,
		DevAuthClaims:              devAuthClaims,
		PostLogoutRedirectURL:      cfg.OIDC.PostLogoutRedirectURL,
		PublicURL:                  cfg.PublicURL,
		KnowledgeInlineTokenBudget: cfg.KnowledgeInlineTokenBudget,
		ProjectSummaryTokenBudget:  cfg.ProjectSummaryTokenBudget,
		// Ideas work without a model.
		Ideas:       ideas.NewStore(db),
		ToolActions: toolactions.NewStore(db),
	}
	// Scheduled tasks run chat turns and read intervals with the model: they
	// are on whenever chat is.
	if llmClient != nil {
		deps.Schedules = schedule.NewStore(db)
		deps.ScheduleLLM = llmClient
		deps.IdeaLLM = llmClient
		// Places are read from the facts with the model and looked up with
		// the weather sidecar: off while either is.
		deps.Locations = location.NewStore(db)
		deps.LocationLLM = llmClient
		deps.Commutes = commute.NewStore(db)
		deps.CommuteLLM = llmClient
		// Push carries the schedules' notifications to the users' devices.
		vapid, err := webpush.DeriveVAPID(cfg.SessionSecret, pushSubject(cfg.PublicURL))
		if err != nil {
			return fmt.Errorf("web push key: %w", err)
		}
		deps.Push = webpush.NewSender(vapid)
		deps.PushStore = webpush.NewStore(db)
	}
	handler, memoryWorker, scheduleWorker, commuteWorker := httpapi.NewWithWorkers(deps)

	srv := httpx.NewServer(cfg.Addr, handler)
	srv.BaseContext = func(net.Listener) context.Context { return base }
	// Bind synchronously so "address in use" fails startup here instead of
	// being logged from a goroutine while the process waits for a signal.
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}

	ctx, stop := run.Context(context.Background())
	defer stop()
	return serve(ctx, srv, ln, bg, cancelBase, memoryWorker.Run, memoryWorker.ResumeQueuedTurns, scheduleWorker.Run, commuteWorker.Run, sandboxWatch, reembed, mcpRefresh)
}

// sandboxProbeInterval is how quickly run_python follows the sidecar going
// down or coming back.
const sandboxProbeInterval = time.Minute

// sandboxForConfig builds the run_python client when BACKEND_SANDBOX_URL is
// set. The runner is nil otherwise (never a typed nil inside the interface),
// and the watch worker then returns at once.
func sandboxForConfig(cfg config.Config) (httpapi.SandboxRunner, func(context.Context)) {
	if cfg.SandboxURL == "" {
		return nil, func(context.Context) {}
	}
	client := sandbox.New(cfg.SandboxURL, cfg.SandboxToken, cfg.SandboxTimeout)
	return client, func(ctx context.Context) { client.Watch(ctx, sandboxProbeInterval) }
}

// shutdownTimeout bounds each stage of the graceful stop: in-flight requests
// get this long to finish once a signal arrives, then the background group
// gets the same.
const shutdownTimeout = 10 * time.Second

// shutdownGrace is how long in-flight requests get to finish on their own
// before the streams among them are cancelled.
const shutdownGrace = 2 * time.Second

// errServerShuttingDown is the cause every in-flight request context is
// canceled with at shutdown, so a stream logs it as such and not as a client
// disconnect.
var errServerShuttingDown = errors.New("server shutting down")

// serve accepts on ln until ctx is done or the listener fails, then stops in
// the order the deferred db.Close in runServer() needs:
//
//  1. cancel every request context with errServerShuttingDown, so an open SSE
//     stream unwinds now (persisting its partial answer on a detached context)
//     instead of holding Shutdown for the whole timeout;
//  2. Shutdown the listener and wait for handlers to return;
//  3. drain the background group, whose tasks still write to the database;
//  4. wait for the workers to return.
//
// cancelBase cancels srv's BaseContext, which every request derives from.
// workers are the long-running sweeps (memory refresh, re-embed); they stop when ctx does.
func serve(ctx context.Context, srv *http.Server, ln net.Listener, bg *background.Group, cancelBase context.CancelCauseFunc, workers ...func(context.Context)) error {
	defer cancelBase(nil)

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("started", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	workerCtx, stopWorkers := context.WithCancel(ctx)
	var running sync.WaitGroup
	for _, worker := range workers {
		running.Go(func() { worker(workerCtx) })
	}
	// Workers write to the database, so serve returns only once they are done,
	// on every way out. On shutdown they unwind alongside the background drain
	// and share its deadline rather than adding one of their own.
	var drainBy time.Time
	defer func() {
		stopWorkers()
		if drainBy.IsZero() {
			drainBy = time.Now().Add(shutdownTimeout)
		}
		stopped := make(chan struct{})
		go func() { running.Wait(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(time.Until(drainBy)):
			slog.Warn("workers did not stop", "timeout", shutdownTimeout)
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("serve on %s: %w", ln.Addr().String(), err)
		}
	}

	// Phase one: stop accepting and give in-flight requests a short grace to
	// finish on their own; a thread create mid-transaction completes instead
	// of failing with a cancelled context. Phase two, only when something is
	// still running at the end of the grace (an SSE stream): cancel every
	// request context with the shutdown cause so the streams unwind, and
	// wait for them.
	graceCtx, cancelGrace := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancelGrace()
	if err := srv.Shutdown(graceCtx); err != nil {
		cancelBase(errServerShuttingDown)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Warn("shutdown did not finish cleanly", logging.Err(err))
		}
	}
	stopWorkers()
	drainBy = time.Now().Add(shutdownTimeout)
	if err := bg.Stop(shutdownTimeout); err != nil {
		slog.Warn("background tasks did not drain", logging.Err(err))
	}
	return nil
}

// sidecarReadinessTimeout bounds each startup health probe. Tika is a declared
// service_healthy dependency in compose, so under Docker it is already up by
// the time loom boots; this window only needs to absorb a brief restart race,
// not a cold start.
const sidecarReadinessTimeout = 15 * time.Second

// requireSidecar probes an essential sidecar's health endpoint at startup and
// returns an error (aborting boot) when it is unreachable. This is a defensive,
// in-process guard on top of compose's depends_on: service_healthy — it keeps the
// backend from coming up able to accept work (document extraction) it cannot
// fulfil, failing fast with a clear cause instead of opaque per-request
// errors. It does not address slow/unavailable upstreams once serving.
func requireSidecar(name, url string, ping func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), sidecarReadinessTimeout)
	defer cancel()
	if err := ping(ctx); err != nil {
		return fmt.Errorf("%s sidecar not reachable at %s: %w", name, url, err)
	}
	slog.Info("sidecar ready", "sidecar", name, "url", url)
	return nil
}

func responseLogDirForConfig(cfg config.Config) string {
	if cfg.AuthMode != config.AuthModeDev {
		return ""
	}
	return cfg.ChatLogDir
}

func chatClientConfigFromConfig(cfg config.Config) llm.Config {
	return llm.Config{
		Models:              cfg.ChatModels.Roles,
		MaxCompletionTokens: cfg.ChatMaxCompletionTokens,
		Timeout:             cfg.ChatTimeout,
		IdleTimeout:         cfg.ChatIdleTimeout,
		ResponseLogDir:      responseLogDirForConfig(cfg),
	}
}

// appleMusicService is the tunewire sidecar's token routes for the settings
// page; nil (section hidden) when the sidecar is off. A nil *tunewire.Client
// must not reach the interface, or the nil check in httpapi would pass.
func appleMusicService(cfg config.Config) httpapi.AppleMusicService {
	if strings.TrimSpace(cfg.TunewireURL) == "" {
		return nil
	}
	return tunewire.New(cfg.TunewireURL, cfg.TunewireToken)
}

// The loom-tunewire sidecar's two MCP servers: the user's Apple Music library
// (restricted to BACKEND_TUNEWIRE_USERS) and catalog search (every user).
const (
	tunewireLibraryServer = "tunewire"
	tunewireCatalogServer = "applemusic"
	// stravaServer is the loom-strava sidecar's tools (strava__…).
	stravaServer = "strava"
)

// pushSubject is the contact the push services see: the public URL, or in
// dev (plain http, which Apple refuses as a subject) a mailto: placeholder.
func pushSubject(publicURL string) string {
	if strings.HasPrefix(publicURL, "https://") {
		return publicURL
	}
	return "mailto:loom@localhost"
}

// stravaService is the strava sidecar's connection routes for the settings
// page; nil (section hidden) when the sidecar is off. Like appleMusicService,
// a nil *strava.Client must not reach the interface.
func stravaService(cfg config.Config) httpapi.StravaService {
	if strings.TrimSpace(cfg.StravaURL) == "" {
		return nil
	}
	return strava.New(cfg.StravaURL, cfg.StravaToken)
}

// toolServerConfig splits MCP servers by discovery policy: Required servers are
// the curated built-ins loom's boot depends on (discovery failure is fatal);
// FileServers are discovered best-effort: the optional JSON file's, plus the
// built-ins loom boots without (ServerConfig.BuiltIn, e.g. loom-tunewire).
type toolServerConfig struct {
	Required    mcp.Config
	FileServers mcp.Config
}

// union merges both sets (file entries win on a name collision) for the startup
// summary and the "any servers configured?" guard.
func (t toolServerConfig) union() mcp.Config {
	out := mcp.Config{Servers: make(map[string]mcp.ServerConfig, len(t.Required.Servers)+len(t.FileServers.Servers))}
	for name, sc := range t.Required.Servers {
		out.Servers[name] = sc
	}
	for name, sc := range t.FileServers.Servers {
		out.Servers[name] = sc
	}
	return out
}

// pdf is the fetch tool's PDF extractor: the boot-checked Tika client when
// document RAG runs, else nil (PDFs then come back unextracted).
func toolConfigForConfig(cfg config.Config, pdf mcp.PDFExtractor) (toolServerConfig, error) {
	required := mcp.Config{Servers: map[string]mcp.ServerConfig{}}
	// Fetch runs in-process (no sidecar), so it is always available. Fetched
	// PDFs are parsed in the Tika sidecar (pdf), never in the backend.
	required.Servers["fetch"] = mcp.FetchServerConfig(pdf)
	if strings.TrimSpace(cfg.ObscuraMCPURL) != "" {
		required.Servers["obscura"] = mcp.ObscuraServerConfig(cfg.ObscuraMCPURL, cfg.ObscuraMCPToken)
	}
	// Servers from the optional JSON file are best-effort and override a built-in
	// of the same name (the built-in is dropped from the required set so user
	// configuration always wins, and a flaky override can't fail boot).
	fileServers, err := mcp.LoadServersFromFile(cfg.MCPServersFile, os.LookupEnv)
	if err != nil {
		return toolServerConfig{}, err
	}
	out := toolServerConfig{Required: required, FileServers: mcp.Config{Servers: map[string]mcp.ServerConfig{}}}
	// loom-tunewire is best-effort, like the sandbox: a dead Apple Music
	// sidecar costs its tools, never boot. Entries in the file still win.
	if strings.TrimSpace(cfg.TunewireURL) != "" {
		out.FileServers.Servers[tunewireLibraryServer] = mcp.TunewireLibraryServerConfig(cfg.TunewireURL, cfg.TunewireToken, cfg.TunewireUsers)
		out.FileServers.Servers[tunewireCatalogServer] = mcp.TunewireCatalogServerConfig(cfg.TunewireURL, cfg.TunewireToken)
	}
	// loom-strava likewise: each listed user's own Strava, best-effort.
	if strings.TrimSpace(cfg.StravaURL) != "" {
		out.FileServers.Servers[stravaServer] = mcp.StravaServerConfig(cfg.StravaURL, cfg.StravaToken, cfg.StravaUsers)
	}
	// loom-imagegen likewise (docs/imagegen.md): a dead sidecar costs the
	// image tool. An mcp.json server named imagegen replaces it.
	if imageGenConfigured(cfg) {
		out.FileServers.Servers[mcp.ImagegenServer] = mcp.ImagegenServerConfig(cfg.ImageGenURL, cfg.ImageGenToken)
	}
	// loom-search likewise (docs/search.md): a dead sidecar costs web search.
	// An mcp.json server named search replaces it.
	if searchConfigured(cfg) {
		out.FileServers.Servers[mcp.SearchServer] = mcp.SearchServerConfig(cfg.SearchURL, cfg.SearchToken)
	}
	// loom-weather likewise (docs/weather.md): a dead sidecar costs the
	// weather. An mcp.json server named weather replaces it. compose sets the
	// URL; without a token the weather is simply off.
	if cfg.WeatherOn() {
		out.FileServers.Servers[mcp.WeatherServer] = mcp.WeatherServerConfig(cfg.WeatherURL, cfg.WeatherToken)
	}
	// loom-shop likewise (docs/shop.md): a dead sidecar costs product search.
	// An mcp.json server named shop replaces it. compose sets the URL; without
	// a token product search is simply off.
	if cfg.ShopOn() {
		out.FileServers.Servers[mcp.ShopServer] = mcp.ShopServerConfig(cfg.ShopURL, cfg.ShopToken)
	}
	// loom-transit likewise (docs/transit.md): a dead sidecar costs public
	// transport. An mcp.json server named transit replaces it. compose sets
	// the URL; without a token public transport is simply off.
	if cfg.TransitOn() {
		out.FileServers.Servers[mcp.TransitServer] = mcp.TransitServerConfig(cfg.TransitURL, cfg.TransitToken)
	}
	// loom-traffic likewise (docs/traffic.md): a dead sidecar costs the way to
	// work's traffic. loom calls it itself, no turn is offered its tools.
	if cfg.TrafficOn() {
		out.FileServers.Servers[mcp.TrafficServer] = mcp.TrafficServerConfig(cfg.TrafficURL, cfg.TrafficToken)
	}
	// loom-docgen likewise (docs/docgen.md): a dead sidecar costs the
	// document tools. An mcp.json server named docgen replaces it.
	if docgenConfigured(cfg) {
		out.FileServers.Servers[mcp.DocgenServer] = mcp.DocgenServerConfig(cfg.DocgenURL, cfg.DocgenToken)
	}
	for name, server := range fileServers {
		// entryLinksFromBuiltIn is set when the override inherited the flag
		// from the built-in it replaces, so the generic warning below stays
		// quiet for a server that never set it itself.
		entryLinksFromBuiltIn := false
		if _, exists := required.Servers[name]; exists {
			slog.Warn("MCP servers file overrides built-in server", "server", name)
			delete(required.Servers, name)
		}
		// A server named for a reading built-in serves its contract
		// (docs/<name>.md), configured here or not: it stays read-only, or
		// every search or fetch after the first would refuse as an action.
		if readingContracts[name] {
			server.ReadOnly = true
		} else if !server.ReadOnly && !actingContracts[name] {
			slog.Warn("MCP server is not readOnly: its tools count as actions, refused once a turn read outside content and never offered to a scheduled run; set \"readOnly\": true if every tool only reads",
				"server", name)
		}
		if existing, ok := out.FileServers.Servers[name]; ok && existing.BuiltIn {
			slog.Warn("MCP servers file overrides built-in server", "server", name)
			// The override replaces the endpoint, never who may use it: a
			// built-in that reads personal data keeps its users and stays per
			// user (each caller's own account), whatever the file says, so the
			// tools and the settings page always agree.
			if existing.RestrictUsers {
				if server.RestrictUsers && !slices.Equal(server.Users, existing.Users) {
					slog.Warn("MCP servers file sets users for a personal built-in; its users stay", "server", name)
				}
				server.RestrictUsers, server.Users = true, existing.Users
			}
			server.PerUser = existing.PerUser
			// The sidecar behind the name writes linked entries whatever
			// endpoint the file names: an override keeps its entry links.
			if existing.EntryLinks {
				server.EntryLinks = true
				if !server.TrustInstructions {
					entryLinksFromBuiltIn = true
					slog.Warn("MCP servers file overrides a built-in server without trustInstructions: its results link every entry, but the rule that keeps those links reaches the prompt only for a trusted server; add \"trustInstructions\": true",
						"server", name)
				}
			}
			// Nor when its tools are offered: an override that names no
			// categories keeps the built-in's; "categories": [] offers it on
			// every turn.
			if server.Categories == nil && existing.Categories != nil {
				server.Categories = existing.Categories
				slog.Info("MCP servers file override keeps the built-in's categories; set \"categories\": [] to offer it on every turn",
					"server", name, "categories", existing.Categories)
			}
		}
		// The generic wording is for a file server that set entryLinks itself;
		// one inherited from the overridden built-in got its own, actionable
		// warning above.
		if server.EntryLinks && !server.TrustInstructions && !entryLinksFromBuiltIn {
			slog.Warn("MCP server sets entryLinks without trustInstructions: entryLinks has no effect, since only a trusted server's guidance and links reach the prompt",
				"server", name)
		}
		// Offered where its contract is with the sidecar off too: compose's
		// URL without a token leaves no built-in to inherit from.
		if cats, ok := mcp.ContractCategories[name]; ok && server.Categories == nil {
			server.Categories = cats
		}
		out.FileServers.Servers[name] = server
	}
	return out, nil
}

// readingContracts are the built-in servers whose every tool only reads;
// actingContracts the ones that make files and images, acting by design. Not
// shop or transit: an existing mcp.json server of such a common name may place
// orders or book tickets, and forcing it read-only would let outside content
// call it; a replacement says "readOnly": true itself (docs/shop.md,
// docs/transit.md).
var (
	readingContracts = map[string]bool{
		"fetch": true, "obscura": true, mcp.SearchServer: true, mcp.WeatherServer: true,
		stravaServer: true, tunewireLibraryServer: true, tunewireCatalogServer: true,
	}
	actingContracts = map[string]bool{mcp.DocgenServer: true, mcp.ImagegenServer: true}
)

func docgenConfigured(cfg config.Config) bool {
	return strings.TrimSpace(cfg.DocgenURL) != ""
}

// warnOrphanedGotenbergURL points an install run without compose and
// upgraded past the move to the sidecar at it: loom no longer renders PDFs
// with the Gotenberg it still names, and the document tools would quietly be
// gone. It reports whether it warned.
func warnOrphanedGotenbergURL(cfg config.Config, getenv func(string) string) bool {
	if docgenConfigured(cfg) || strings.TrimSpace(getenv("BACKEND_GOTENBERG_URL")) == "" {
		return false
	}
	slog.Warn("BACKEND_GOTENBERG_URL is set, but the document tools now run in the loom-docgen sidecar: set BACKEND_DOCGEN_URL and BACKEND_DOCGEN_TOKEN, and DOCGEN_GOTENBERG_URL on the sidecar (docs/docgen.md)")
	return true
}

// serverToolCount counts the discovered tools of one server.
func serverToolCount(tools []llm.Tool, server string) int {
	n := 0
	for _, tool := range tools {
		if s, _, ok := mcp.SplitExposedToolName(tool.Function.Name); ok && s == server {
			n++
		}
	}
	return n
}

func searchConfigured(cfg config.Config) bool {
	return strings.TrimSpace(cfg.SearchURL) != ""
}

// warnOrphanedSearchKey points an install run without compose and upgraded
// past the move to the sidecar at it: loom no longer calls Tavily with the
// key it still sets, and web search would quietly be gone. (compose sets
// BACKEND_SEARCH_URL and hands loom only "set" for the key.) It reports
// whether it warned.
func warnOrphanedSearchKey(cfg config.Config, getenv func(string) string) bool {
	if searchConfigured(cfg) || strings.TrimSpace(getenv("BACKEND_TAVILY_API_KEY")) == "" {
		return false
	}
	slog.Warn("BACKEND_TAVILY_API_KEY is set, but web search now runs in the loom-search sidecar: set BACKEND_SEARCH_URL and BACKEND_SEARCH_TOKEN (docs/search.md)")
	return true
}

func imageGenConfigured(cfg config.Config) bool {
	return strings.TrimSpace(cfg.ImageGenURL) != ""
}

// warnOrphanedImageKey points an install upgraded past the move to the
// sidecar at it: loom no longer reads the fal key it still sets, and image
// requests would quietly become text. It reports whether it warned.
func warnOrphanedImageKey(cfg config.Config, getenv func(string) string) bool {
	if imageGenConfigured(cfg) || strings.TrimSpace(getenv("BACKEND_IMAGE_GEN_API_KEY")) == "" {
		return false
	}
	slog.Warn("BACKEND_IMAGE_GEN_API_KEY is set, but image generation now runs in the loom-imagegen sidecar: set COMPOSE_PROFILES=imagegen, BACKEND_IMAGE_GEN_URL and BACKEND_IMAGE_GEN_TOKEN (docs/imagegen.md)")
	return true
}
