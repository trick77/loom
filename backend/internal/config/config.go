// Package config loads loom's runtime configuration from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/rag"
	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/ship/kit/env"
)

// defaultChatMaxCompletionTokens covers reasoning plus answer: the cap counts
// both, and a reasoning model can think past a few thousand tokens on its own,
// so a tight cap leaves no room for the answer.
const defaultChatMaxCompletionTokens = 16384

// defaultChatTimeout is the coarse total wall-clock budget for a streamed chat
// turn. It only has to backstop a connection that hangs without the idle watchdog
// noticing, so it sits well above defaultChatIdleTimeout — the watchdog stays the
// thing that fires on a real stall — and below documentToolTimeout (llm/client.go),
// so timeoutForTools still widens document-generating turns to their 5m budget.
const defaultChatTimeout = 4 * time.Minute

// defaultKnowledgeInlineTokenBudget caps the total tokens of indexed knowledge
// documents auto-injected in full per chat turn. When the in-scope knowledge fits
// under this budget the whole of it goes inline (verbatim) and RAG retrieval is
// skipped; larger knowledge bases fall back to RAG excerpts. Sized to fit a
// typical briefing deck. Set BACKEND_KNOWLEDGE_INLINE_TOKEN_BUDGET=0 to disable
// full-document injection and always use RAG.
const defaultKnowledgeInlineTokenBudget = 24000

// defaultProjectSummaryTokenBudget bounds the total size of the cross-thread
// digest the read_project_threads tool returns (the source material the model
// summarizes when asked to "summarize the threads in this project"). Kept
// deliberately conservative: the digest has to coexist with the
// knowledge/memory/history context already in the prompt, and a smaller input
// summarizes more reliably than one filling the window. The per-thread share is
// this budget divided by the number of sibling threads, so every thread is
// represented rather than the tail being dropped. Tune via
// BACKEND_PROJECT_SUMMARY_TOKEN_BUDGET.
const defaultProjectSummaryTokenBudget = 6000

// defaultChatIdleTimeout aborts a chat stream that goes silent. The binding case
// is not inter-chunk cadence (gaps of a few seconds on a multi-minute reasoning
// turn) but time-to-first-token: the watchdog is armed at request entry, and
// only a data: line resets it (llmwire's header and idle bounds, both set from
// this value in llm/client.go), so an upstream queue wait before the first data
// frame counts in full as idle. A queueing upstream has been measured at 26s to
// first token on a round that succeeded and past 60s on one that failed. 120s
// roughly doubles the window over that observed stall while staying far below
// the total ChatTimeout. Set BACKEND_CHAT_IDLE_TIMEOUT=0 to disable the
// watchdog (the whole-call cap then remains the only bound).
const defaultChatIdleTimeout = 120 * time.Second

// AuthMode selects how Loom signs users in.
type AuthMode string

const (
	// AuthModeNone disables authentication.
	AuthModeNone AuthMode = ""
	// AuthModeOIDC uses OpenID Connect for authentication.
	AuthModeOIDC AuthMode = "oidc"
	// AuthModeDev uses local development authentication.
	AuthModeDev AuthMode = "dev"
)

// Config holds all runtime settings. Secrets come from ENV only.
type Config struct {
	Addr      string // HTTP listen address
	DBPath    string // path to the SQLite file
	UsersDir  string // root for per-user volumes: <UsersDir>/<user-id>/
	PublicURL string // https://<PUBLIC_FQDN>; http://<Addr> in dev; empty without either

	// The chat models are configuration: BACKEND_CHAT_MODEL, and optionally
	// BACKEND_GATE_MODEL and BACKEND_VISION_MODEL (both default to the chat
	// model), resolved against llmwire's registry at load. The endpoints are
	// llmwire's: each model's profile names a provider and ships its host, and
	// llmwire reads the key from LLMWIRE_<PROVIDER>_API_KEY. Chat is on when a
	// chat model is set and every key its roles need is set; ChatMissing names
	// what is not. The keys themselves never pass through this struct.
	ChatModels  llm.Resolved
	ChatEnabled bool
	ChatMissing string
	// DeepMissing names the unset key of a configured BACKEND_DEEP_CHAT_MODEL.
	// The deep slot is optional: without its key it is dropped from
	// ChatModels and chat stays on.
	DeepMissing             string
	ChatMaxCompletionTokens int
	ChatTimeout             time.Duration
	ChatIdleTimeout         time.Duration
	// ChatLogDir is where dev auth logs raw LLM responses; empty
	// (BACKEND_CHAT_LOG_DIR=off) logs none.
	ChatLogDir string
	// EmbedModel is BACKEND_EMBED_MODEL resolved against llmwire's registry;
	// embeddings are on when it is set and its key is set, EmbedMissing names
	// what is not.
	EmbedModel   rag.EmbedModel
	EmbedEnabled bool
	EmbedMissing string
	// KnowledgeInlineTokenBudget bounds the full-document knowledge injected per
	// turn (0 disables it, falling back to pure RAG retrieval).
	KnowledgeInlineTokenBudget int
	// ProjectSummaryTokenBudget bounds the cross-thread digest the
	// read_project_threads tool returns when summarizing a project's threads.
	ProjectSummaryTokenBudget int
	// ImageGenURL is the loom-imagegen sidecar (docs/imagegen.md); empty keeps
	// image generation off unless an mcp.json server named imagegen serves it.
	// ImageGenToken is its IMAGEGEN_TOKEN (sidecar.TokenProblem), required with
	// the URL.
	ImageGenURL   string
	ImageGenToken string
	// SearchURL is the loom-search sidecar (docs/search.md); empty keeps web
	// search off unless an mcp.json server named search serves it.
	// SearchToken is its SEARCH_TOKEN (sidecar.TokenProblem), required with
	// the URL.
	SearchURL   string
	SearchToken string
	// WeatherURL is the loom-weather sidecar (docs/weather.md); empty keeps the
	// weather off unless an mcp.json server named weather serves it.
	// WeatherToken is its WEATHER_TOKEN; without one the weather is off.
	WeatherURL   string
	WeatherToken string
	// ShopURL is the loom-shop sidecar (docs/shop.md); empty keeps product
	// search off unless an mcp.json server named shop serves it. ShopToken is
	// its SHOP_TOKEN; without one product search is off.
	ShopURL   string
	ShopToken string
	// TransitURL is the loom-transit sidecar (docs/transit.md); empty keeps
	// public transport off unless an mcp.json server named transit serves it.
	// TransitToken is its TRANSIT_TOKEN; without one public transport is off.
	TransitURL   string
	TransitToken string
	// TrafficURL is the loom-traffic sidecar (docs/traffic.md); empty keeps
	// the traffic on the way to work off unless an mcp.json server named
	// traffic serves it. TrafficToken is its TRAFFIC_TOKEN; without one it is
	// off.
	TrafficURL   string
	TrafficToken string
	// DocgenURL is the loom-docgen sidecar (docs/docgen.md); empty keeps the
	// document tools off unless an mcp.json server named docgen serves them.
	// DocgenToken is its DOCGEN_TOKEN (sidecar.TokenProblem), required with
	// the URL.
	DocgenURL   string
	DocgenToken string

	TikaURL       string
	ObscuraMCPURL string
	// ObscuraMCPToken is the sidecar's OBSCURA_MCP_TOKEN, sent as a bearer
	// token; required with ObscuraMCPURL (minObscuraMCPToken).
	ObscuraMCPToken string
	// TunewireURL is the loom-tunewire sidecar (Apple Music); empty keeps it
	// off. TunewireToken is its TUNEWIRE_TOKEN (minTunewireToken), required
	// with the URL. TunewireUsers are the loom user ids its library and
	// settings serve (BACKEND_TUNEWIRE_USERS, comma-separated, like
	// BACKEND_PEEQ_USERS); each connects their own Apple Music account, which
	// the sidecar keeps per user. Catalog search is open to every user.
	TunewireURL   string
	TunewireToken string
	TunewireUsers []string
	// StravaURL is the loom-strava sidecar; empty keeps it off. StravaToken is
	// its STRAVA_TOKEN (minStravaToken), required with the URL. StravaUsers are
	// the loom user ids who may connect their own Strava account
	// (BACKEND_STRAVA_USERS, comma-separated); the sidecar keeps one connection
	// per user, never shared.
	StravaURL   string
	StravaToken string
	StravaUsers []string
	// SandboxURL is the loom-sandbox sidecar that runs run_python; empty keeps
	// the tool off. SandboxToken authenticates loom to it, SandboxTimeout caps
	// one job.
	SandboxURL     string
	SandboxToken   string
	SandboxTimeout time.Duration
	// SandboxProblem says why a configured sandbox was turned off at boot.
	SandboxProblem string
	// MCPServersFile points at an optional JSON file (standard `mcpServers`
	// format) whose servers are merged on top of the built-in MCP servers.
	// Defaults to /conf/mcp.json (the mounted conf dir); an absent file is a
	// no-op. See mcp.LoadServersFromFile.
	MCPServersFile string

	// SessionSecret signs the session cookies (kit's, keyed by a derivation
	// of it; at least 32 characters, auth.NewSessions). Rotating it signs
	// everyone out.
	SessionSecret string
	// SessionTTL is how long a login stays valid. Group membership and the
	// admin role are recomputed at login, so this bounds how long a revoked
	// group membership keeps working.
	SessionTTL time.Duration
	AuthMode   AuthMode
	OIDC       OIDCConfig
	DevUser    DevUserConfig
}

// OIDCConfig holds OpenID Connect settings.
type OIDCConfig struct {
	Issuer                string
	ClientID              string
	ClientSecret          string
	RedirectURL           string
	PostLogoutRedirectURL string
	AdminGroup            string
}

// DevUserConfig holds the fixed local-only development identity.
type DevUserConfig struct {
	Subject     string
	Username    string
	Email       string
	DisplayName string
}

// minSessionSecret is the shortest BACKEND_SESSION_SECRET accepted: a short
// one can be guessed offline from a single cookie, and any session forged.
const minSessionSecret = 32

// minObscuraMCPToken is obscura's own floor (v0.2.3+): below it the sidecar
// refuses to serve MCP beyond loopback at all.
const minObscuraMCPToken = 32

// exampleSessionSecret is .env.example's placeholder, public and so refused.
const exampleSessionSecret = "change-me-to-a-long-random-string"

// defaultSessionTTL is the login lifetime when BACKEND_SESSION_TTL is unset.
const defaultSessionTTL = 30 * 24 * time.Hour

// loadChatModels resolves the chat roles and decides whether chat is on. No
// chat model is a boot error outside dev auth and leaves chat off in dev (a UI
// session needs no model); a model llmwire does not know, or one short of its
// role, is a boot error naming the valid choices.
func loadChatModels(r *env.Reader, cfg *Config) error {
	roles := llm.Roles{
		Chat:   strings.TrimSpace(r.String("BACKEND_CHAT_MODEL", "")),
		Gate:   strings.TrimSpace(r.String("BACKEND_GATE_MODEL", "")),
		Vision: strings.TrimSpace(r.String("BACKEND_VISION_MODEL", "")),
		Deep:   strings.TrimSpace(r.String("BACKEND_DEEP_CHAT_MODEL", "")),
	}
	if strings.EqualFold(roles.Deep, "off") {
		roles.Deep = ""
	}
	if roles.Chat == "" {
		// Outside dev auth a deployment without a chat model cannot answer a
		// turn; boot must say so rather than serve a chat that fails every time.
		if cfg.AuthMode != AuthModeDev {
			return fmt.Errorf("BACKEND_CHAT_MODEL is required: an llmwire model id (see .env.example)")
		}
		cfg.ChatMissing = "BACKEND_CHAT_MODEL"
		return nil
	}
	resolved, err := llm.ResolveRoles(nil, roles)
	if err != nil {
		return err
	}
	cfg.ChatModels = resolved
	var missing []string
	for _, key := range resolved.KeyEnvs() {
		if strings.TrimSpace(r.String(key, "")) == "" {
			missing = append(missing, key)
		}
	}
	cfg.ChatMissing = strings.Join(missing, ", ")
	cfg.ChatEnabled = len(missing) == 0
	if key := resolved.DeepKeyEnv(); key != "" && strings.TrimSpace(r.String(key, "")) == "" {
		cfg.DeepMissing = key
		cfg.ChatModels = resolved.WithoutDeep()
	}
	return nil
}

// loadEmbedModel resolves BACKEND_EMBED_MODEL and decides whether embeddings
// (document RAG) are on, the way loadChatModels does for chat.
func loadEmbedModel(r *env.Reader, cfg *Config) error {
	id := strings.TrimSpace(r.String("BACKEND_EMBED_MODEL", ""))
	if id == "" {
		// A set embedding key without a model is the configuration from before
		// the model was configurable: outside dev auth, fail boot rather than
		// quietly switch document search off. A key a chat role reads too is
		// no such sign: a chat-only deployment on that provider is valid.
		if cfg.AuthMode != AuthModeDev {
			chatKeys := cfg.ChatModels.KeyEnvs()
			for _, key := range rag.EmbedKeyEnvs(nil) {
				if strings.TrimSpace(r.String(key, "")) != "" && !slices.Contains(chatKeys, key) {
					return fmt.Errorf("BACKEND_EMBED_MODEL is required when %s is set: an llmwire embedding model id (see .env.example)", key)
				}
			}
		}
		cfg.EmbedMissing = "BACKEND_EMBED_MODEL"
		return nil
	}
	m, err := rag.ResolveEmbedModel(nil, id)
	if err != nil {
		return err
	}
	cfg.EmbedModel = m
	if strings.TrimSpace(r.String(m.KeyEnv, "")) == "" {
		cfg.EmbedMissing = m.KeyEnv
		return nil
	}
	cfg.EmbedEnabled = true
	return nil
}

// Load reads configuration from the environment, applying defaults. A variable
// set to the empty string counts as unset (kit's env). Every unparsable or
// out-of-range number and duration is reported at once.
func Load() (Config, error) {
	r := env.New(os.Getenv)
	cfg := Config{
		Addr:                    r.String("BACKEND_ADDR", ":8080"),
		DBPath:                  r.String("BACKEND_DB_PATH", "/data/loom.db"),
		UsersDir:                r.String("BACKEND_USERS_DIR", "/data/users"),
		ChatMaxCompletionTokens: defaultChatMaxCompletionTokens,
		ChatLogDir:              optional(r, "BACKEND_CHAT_LOG_DIR", "logs/llm-responses"),
		ImageGenURL:             r.String("BACKEND_IMAGE_GEN_URL", ""),
		ImageGenToken:           r.String("BACKEND_IMAGE_GEN_TOKEN", ""),
		TikaURL:                 r.String("BACKEND_TIKA_URL", "http://tika:9998"),
		SearchURL:               optional(r, "BACKEND_SEARCH_URL", ""),
		SearchToken:             r.String("BACKEND_SEARCH_TOKEN", ""),
		WeatherURL:              optional(r, "BACKEND_WEATHER_URL", ""),
		WeatherToken:            r.String("BACKEND_WEATHER_TOKEN", ""),
		ShopURL:                 optional(r, "BACKEND_SHOP_URL", ""),
		ShopToken:               r.String("BACKEND_SHOP_TOKEN", ""),
		TransitURL:              optional(r, "BACKEND_TRANSIT_URL", ""),
		TransitToken:            r.String("BACKEND_TRANSIT_TOKEN", ""),
		TrafficURL:              optional(r, "BACKEND_TRAFFIC_URL", ""),
		TrafficToken:            r.String("BACKEND_TRAFFIC_TOKEN", ""),
		DocgenURL:               optional(r, "BACKEND_DOCGEN_URL", ""),
		DocgenToken:             r.String("BACKEND_DOCGEN_TOKEN", ""),
		ObscuraMCPURL:           r.String("BACKEND_OBSCURA_MCP_URL", ""),
		ObscuraMCPToken:         r.String("BACKEND_OBSCURA_MCP_TOKEN", ""),
		TunewireURL:             r.String("BACKEND_TUNEWIRE_URL", ""),
		TunewireToken:           r.String("BACKEND_TUNEWIRE_TOKEN", ""),
		TunewireUsers:           r.List("BACKEND_TUNEWIRE_USERS", nil),
		StravaURL:               r.String("BACKEND_STRAVA_URL", ""),
		StravaToken:             r.String("BACKEND_STRAVA_TOKEN", ""),
		StravaUsers:             r.List("BACKEND_STRAVA_USERS", nil),
		SandboxURL:              r.String("BACKEND_SANDBOX_URL", ""),
		SandboxToken:            r.String("BACKEND_SANDBOX_TOKEN", ""),
		MCPServersFile:          r.String("BACKEND_MCP_SERVERS_FILE", "/conf/mcp.json"),
		SessionSecret:           r.String("BACKEND_SESSION_SECRET", ""),
		AuthMode:                AuthMode(r.String("BACKEND_AUTH_MODE", "")),
		OIDC: OIDCConfig{
			Issuer:                r.String("BACKEND_OIDC_ISSUER", ""),
			ClientID:              r.String("BACKEND_OIDC_CLIENT_ID", ""),
			ClientSecret:          r.String("BACKEND_OIDC_CLIENT_SECRET", ""),
			RedirectURL:           r.String("BACKEND_OIDC_REDIRECT_URL", ""),
			PostLogoutRedirectURL: r.String("BACKEND_OIDC_POST_LOGOUT_REDIRECT_URL", ""),
			AdminGroup:            r.String("BACKEND_OIDC_ADMIN_GROUP", ""),
		},
		DevUser: DevUserConfig{
			Subject:     r.String("BACKEND_DEV_USER_SUBJECT", "dev-admin"),
			Username:    r.String("BACKEND_DEV_USER_USERNAME", "dev"),
			Email:       r.String("BACKEND_DEV_USER_EMAIL", "dev@example.local"),
			DisplayName: r.String("BACKEND_DEV_USER_NAME", "Dev Admin"),
		},
	}
	if err := loadChatModels(r, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadEmbedModel(r, &cfg); err != nil {
		return Config{}, err
	}
	// An unparsable value is r's fault and comes back as the default, so each
	// range check below fires only on a parsed value.
	cfg.ChatMaxCompletionTokens = r.Int("BACKEND_CHAT_MAX_COMPLETION_TOKENS", defaultChatMaxCompletionTokens)
	if cfg.ChatMaxCompletionTokens <= 0 {
		r.Fail("BACKEND_CHAT_MAX_COMPLETION_TOKENS must be an integer greater than 0")
	}
	cfg.ChatTimeout = r.Duration("BACKEND_CHAT_TIMEOUT", defaultChatTimeout)
	if cfg.ChatTimeout <= 0 {
		r.Fail("BACKEND_CHAT_TIMEOUT must be a duration greater than 0")
	}
	cfg.ChatIdleTimeout = r.Duration("BACKEND_CHAT_IDLE_TIMEOUT", defaultChatIdleTimeout)
	if cfg.ChatIdleTimeout < 0 {
		r.Fail("BACKEND_CHAT_IDLE_TIMEOUT must be a non-negative duration (0 disables the idle watchdog)")
	}
	cfg.KnowledgeInlineTokenBudget = r.Int("BACKEND_KNOWLEDGE_INLINE_TOKEN_BUDGET", defaultKnowledgeInlineTokenBudget)
	if cfg.KnowledgeInlineTokenBudget < 0 {
		r.Fail("BACKEND_KNOWLEDGE_INLINE_TOKEN_BUDGET must be a non-negative integer (0 disables full-document knowledge injection)")
	}
	cfg.ProjectSummaryTokenBudget = r.Int("BACKEND_PROJECT_SUMMARY_TOKEN_BUDGET", defaultProjectSummaryTokenBudget)
	if cfg.ProjectSummaryTokenBudget <= 0 {
		r.Fail("BACKEND_PROJECT_SUMMARY_TOKEN_BUDGET must be an integer greater than 0")
	}
	// The secret signs the session cookies: checked here, before the store
	// opens and migrates, so a bad one changes nothing on disk.
	switch {
	case cfg.SessionSecret == "":
		r.Fail("BACKEND_SESSION_SECRET is required")
	case len(cfg.SessionSecret) < minSessionSecret:
		r.Fail("BACKEND_SESSION_SECRET must be at least %d characters: it signs the session cookies", minSessionSecret)
	case cfg.SessionSecret == exampleSessionSecret:
		r.Fail("BACKEND_SESSION_SECRET is .env.example's placeholder: anyone could sign a session; set your own (openssl rand -hex 32)")
	}
	// Obscura is a required MCP server once its URL is set: without a token it
	// does not even start, so say which setting is missing before boot waits on it.
	if strings.TrimSpace(cfg.ObscuraMCPURL) != "" && len(cfg.ObscuraMCPToken) < minObscuraMCPToken {
		r.Fail("BACKEND_OBSCURA_MCP_TOKEN must be at least %d characters when BACKEND_OBSCURA_MCP_URL is set: obscura refuses MCP without it (openssl rand -hex 32)", minObscuraMCPToken)
	}
	if msg := tunewireProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := imagegenProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := searchProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := weatherProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := shopProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := transitProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := trafficProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := docgenProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	if msg := stravaProblem(cfg); msg != "" {
		r.Fail("%s", msg)
	}
	cfg.SessionTTL = r.Duration("BACKEND_SESSION_TTL", defaultSessionTTL)
	if cfg.SessionTTL <= 0 {
		r.Fail("BACKEND_SESSION_TTL must be a duration greater than 0")
	}
	if err := r.Err(); err != nil {
		return Config{}, err
	}
	loadSandbox(&cfg)
	if !filepath.IsAbs(cfg.UsersDir) {
		return Config{}, fmt.Errorf("BACKEND_USERS_DIR must be an absolute path")
	}
	if r.String("BACKEND_PUBLIC_URL", "") != "" {
		slog.Warn("BACKEND_PUBLIC_URL is no longer read: the public URL is https://<PUBLIC_FQDN>; remove it from .env")
	}
	if cfg.AuthMode == AuthModeNone && cfg.OIDC.Issuer != "" {
		cfg.AuthMode = AuthModeOIDC
	}
	switch cfg.AuthMode {
	case AuthModeNone:
		// No mode and no issuer to infer one from: the server would boot with
		// no way to sign in. Fail loudly instead.
		return Config{}, fmt.Errorf("BACKEND_AUTH_MODE is required (one of: oidc, dev)")
	case AuthModeOIDC:
		if cfg.OIDC.Issuer == "" {
			return Config{}, fmt.Errorf("BACKEND_OIDC_ISSUER is required when BACKEND_AUTH_MODE=oidc")
		}
		if cfg.OIDC.ClientID == "" {
			return Config{}, fmt.Errorf("BACKEND_OIDC_CLIENT_ID is required when BACKEND_OIDC_ISSUER is set")
		}
		if cfg.OIDC.ClientSecret == "" {
			return Config{}, fmt.Errorf("BACKEND_OIDC_CLIENT_SECRET is required when BACKEND_OIDC_ISSUER is set")
		}
		if cfg.OIDC.RedirectURL == "" {
			return Config{}, fmt.Errorf("BACKEND_OIDC_REDIRECT_URL is required when BACKEND_OIDC_ISSUER is set")
		}
		if strings.TrimSpace(cfg.OIDC.AdminGroup) == "" {
			slog.Warn("BACKEND_OIDC_ADMIN_GROUP is empty: no OIDC login will be granted the admin role")
		}
		// Raw, not kit's trimmed read: Traefik's Host rule uses the raw value, so
		// a stray space must fail here rather than leave loom and Traefik
		// disagreeing.
		publicURL, err := publicURLFromFQDN(os.Getenv("PUBLIC_FQDN"))
		if err != nil {
			return Config{}, err
		}
		cfg.PublicURL = publicURL
	case AuthModeDev:
		if !isLoopbackAddr(cfg.Addr) {
			return Config{}, fmt.Errorf("BACKEND_AUTH_MODE=dev requires BACKEND_ADDR to bind to localhost or a loopback address")
		}
		// PUBLIC_FQDN is ignored: compose.dev.yaml loads the production .env whole.
		cfg.PublicURL = "http://" + cfg.Addr
	default:
		return Config{}, fmt.Errorf("BACKEND_AUTH_MODE must be one of: oidc, dev")
	}
	return cfg, nil
}

// optional reads a setting that has a default and can be switched off. kit's
// env counts an empty variable as unset, so the default applies to it; "off"
// is the way to turn the setting off.
func optional(r *env.Reader, name, def string) string {
	if v := r.String(name, def); !strings.EqualFold(v, "off") {
		return v
	}
	return ""
}

// publicURLFromFQDN is the one place the public URL comes from: the hostname
// Traefik routes on, never a second setting that could drift from it. Without
// it session cookies lose Secure, so it is required.
func publicURLFromFQDN(fqdn string) (string, error) {
	if fqdn == "" {
		return "", fmt.Errorf("PUBLIC_FQDN is required when BACKEND_AUTH_MODE=oidc: loom is served at https://<PUBLIC_FQDN>")
	}
	u, err := url.Parse("https://" + fqdn)
	if err != nil || u.Host != fqdn || u.Hostname() != fqdn {
		return "", fmt.Errorf("PUBLIC_FQDN must be a bare hostname such as loom.example.com, got %q", fqdn)
	}
	return "https://" + fqdn, nil
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isAbsoluteHTTPURL reports whether raw parses as an http(s) URL with a host.
func isAbsoluteHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

// maxSandboxTimeout is the sidecar's own ceiling for one job; a longer value
// would only be clamped there.
const maxSandboxTimeout = 60 * time.Second

// loadSandbox reads the optional run_python settings. The sandbox never
// blocks boot: a bad value turns the tool off with a warning instead.
func loadSandbox(cfg *Config) {
	cfg.SandboxTimeout = maxSandboxTimeout
	if cfg.SandboxURL == "" {
		return
	}
	if problem := sandboxProblem(cfg); problem != "" {
		// Loud, and repeated in the startup summary: a misconfigured optional
		// feature must not stop chat, but it must not go unnoticed either.
		slog.Error("run_python disabled", "problem", problem)
		cfg.SandboxURL, cfg.SandboxToken = "", ""
		cfg.SandboxTimeout = maxSandboxTimeout
		cfg.SandboxProblem = problem
	}
}

// minTunewireToken is the sidecar's own floor for TUNEWIRE_TOKEN.
const minTunewireToken = 32

// tunewireProblem says what is wrong with a configured tunewire sidecar. It
// fails boot: a half-set sidecar would hold personal Apple Music tokens with
// nobody allowed to connect or see them.
func tunewireProblem(cfg Config) string {
	if strings.TrimSpace(cfg.TunewireURL) == "" {
		return ""
	}
	switch {
	case !isAbsoluteHTTPURL(cfg.TunewireURL):
		return "BACKEND_TUNEWIRE_URL must be an absolute http(s) URL"
	case len(cfg.TunewireToken) < minTunewireToken:
		return fmt.Sprintf("BACKEND_TUNEWIRE_TOKEN must be at least %d characters when BACKEND_TUNEWIRE_URL is set: the sidecar refuses to start without it (openssl rand -hex 32)", minTunewireToken)
	case len(cfg.TunewireUsers) == 0:
		return "BACKEND_TUNEWIRE_USERS must list the loom user id(s) who may connect their own Apple Music account when BACKEND_TUNEWIRE_URL is set"
	}
	return ""
}

// imagegenProblem says what is wrong with a configured imagegen sidecar: one
// that refuses to start without its token would only cost the image tool,
// silently.
func imagegenProblem(cfg Config) string {
	if strings.TrimSpace(cfg.ImageGenURL) == "" {
		return ""
	}
	switch {
	case !isAbsoluteHTTPURL(cfg.ImageGenURL):
		return "BACKEND_IMAGE_GEN_URL must be an absolute http(s) URL"
	}
	// The sidecar's own rule: a token it refuses must fail here, not as a
	// silently missing tool.
	if msg := sidecar.TokenProblem("BACKEND_IMAGE_GEN_TOKEN", cfg.ImageGenToken); msg != "" {
		return msg + " when BACKEND_IMAGE_GEN_URL is set: the sidecar refuses to start without a valid one"
	}
	return ""
}

// sidecarProblem says what is wrong with a configured sidecar compose starts
// by default: a URL that is not one, or a token it refuses. compose sets the
// URL, so an upgraded install meets this first and the message (what) names
// the sidecar, what it does without the token, and its doc. An optional
// sidecar takes a missing token as off.
func sidecarProblem(urlVar, rawURL, tokenVar, token, what, doc string, optional bool) string {
	if strings.TrimSpace(rawURL) == "" {
		return ""
	}
	if !isAbsoluteHTTPURL(rawURL) {
		return urlVar + " must be an absolute http(s) URL"
	}
	if optional && token == "" {
		return ""
	}
	if msg := sidecar.TokenProblem(tokenVar, token); msg != "" {
		return msg + ": " + what + " (" + doc + ")"
	}
	return ""
}

// searchProblem says what is wrong with a configured search sidecar.
func searchProblem(cfg Config) string {
	return sidecarProblem("BACKEND_SEARCH_URL", cfg.SearchURL, "BACKEND_SEARCH_TOKEN", cfg.SearchToken,
		"web search runs in the loom-search sidecar, which shares it and refuses to start without it", "docs/search.md", false)
}

// weatherProblem says what is wrong with a configured weather sidecar. The
// weather is optional: without a token it is off (WeatherOn), so an upgrade
// that brings the default URL never fails boot over it.
func weatherProblem(cfg Config) string {
	return sidecarProblem("BACKEND_WEATHER_URL", cfg.WeatherURL, "BACKEND_WEATHER_TOKEN", cfg.WeatherToken,
		"the weather runs in the loom-weather sidecar, which shares it and refuses every call without it; leave it empty to keep the weather off", "docs/weather.md", true)
}

// WeatherOn reports whether the weather sidecar is configured: a URL and a
// token both set.
func (c Config) WeatherOn() bool {
	return strings.TrimSpace(c.WeatherURL) != "" && c.WeatherToken != ""
}

// shopProblem says what is wrong with a configured shop sidecar. Product
// search is optional like the weather: without a token it is off (ShopOn).
func shopProblem(cfg Config) string {
	return sidecarProblem("BACKEND_SHOP_URL", cfg.ShopURL, "BACKEND_SHOP_TOKEN", cfg.ShopToken,
		"product search runs in the loom-shop sidecar, which shares it and refuses every call without it; leave it empty to keep product search off", "docs/shop.md", true)
}

// ShopOn reports whether the shop sidecar is configured: a URL and a token
// both set.
func (c Config) ShopOn() bool {
	return strings.TrimSpace(c.ShopURL) != "" && c.ShopToken != ""
}

// transitProblem says what is wrong with a configured transit sidecar. Public
// transport is optional like the weather: without a token it is off
// (TransitOn).
func transitProblem(cfg Config) string {
	return sidecarProblem("BACKEND_TRANSIT_URL", cfg.TransitURL, "BACKEND_TRANSIT_TOKEN", cfg.TransitToken,
		"public transport runs in the loom-transit sidecar, which shares it and refuses every call without it; leave it empty to keep public transport off", "docs/transit.md", true)
}

// TransitOn reports whether the transit sidecar is configured: a URL and a
// token both set.
func (c Config) TransitOn() bool {
	return strings.TrimSpace(c.TransitURL) != "" && c.TransitToken != ""
}

// trafficProblem says what is wrong with a configured traffic sidecar. It is
// optional like the weather: without a token it is off (TrafficOn).
func trafficProblem(cfg Config) string {
	return sidecarProblem("BACKEND_TRAFFIC_URL", cfg.TrafficURL, "BACKEND_TRAFFIC_TOKEN", cfg.TrafficToken,
		"road traffic runs in the loom-traffic sidecar, which shares it and refuses every call without it; leave it empty to keep road traffic off", "docs/traffic.md", true)
}

// TrafficOn reports whether the traffic sidecar is configured: a URL and a
// token both set.
func (c Config) TrafficOn() bool {
	return strings.TrimSpace(c.TrafficURL) != "" && c.TrafficToken != ""
}

// docgenProblem says what is wrong with a configured docgen sidecar.
func docgenProblem(cfg Config) string {
	return sidecarProblem("BACKEND_DOCGEN_URL", cfg.DocgenURL, "BACKEND_DOCGEN_TOKEN", cfg.DocgenToken,
		"the document tools run in the loom-docgen sidecar, which shares it and refuses to start without it", "docs/docgen.md", false)
}

// minStravaToken is the sidecar's own floor for STRAVA_TOKEN.
const minStravaToken = 32

// stravaProblem says what is wrong with a configured strava sidecar. It fails
// boot like tunewire's: a half-set sidecar would hold personal Strava tokens
// with nobody allowed to connect or see them. Strava's OAuth comes back to
// loom's public URL, so oidc mode needs PUBLIC_FQDN (checked elsewhere) and
// dev mode the loopback address.
func stravaProblem(cfg Config) string {
	if strings.TrimSpace(cfg.StravaURL) == "" {
		return ""
	}
	switch {
	case !isAbsoluteHTTPURL(cfg.StravaURL):
		return "BACKEND_STRAVA_URL must be an absolute http(s) URL"
	case len(cfg.StravaToken) < minStravaToken:
		return fmt.Sprintf("BACKEND_STRAVA_TOKEN must be at least %d characters when BACKEND_STRAVA_URL is set: the sidecar refuses to start without it (openssl rand -hex 32)", minStravaToken)
	case len(cfg.StravaUsers) == 0:
		return "BACKEND_STRAVA_USERS must list the loom user id(s) who may connect their own Strava account when BACKEND_STRAVA_URL is set"
	}
	return ""
}

func sandboxProblem(cfg *Config) string {
	// Its own reader: a bad value turns run_python off, it never fails boot.
	r := env.New(os.Getenv)
	timeout := r.Duration("BACKEND_SANDBOX_TIMEOUT", maxSandboxTimeout)
	if r.Err() != nil || timeout <= 0 {
		return "BACKEND_SANDBOX_TIMEOUT must be a duration greater than 0"
	}
	if timeout > maxSandboxTimeout {
		slog.Warn("BACKEND_SANDBOX_TIMEOUT above the sidecar's maximum; using it", "max", maxSandboxTimeout, "given", timeout)
		timeout = maxSandboxTimeout
	}
	cfg.SandboxTimeout = timeout
	if !isAbsoluteHTTPURL(cfg.SandboxURL) {
		return "BACKEND_SANDBOX_URL must be an absolute http(s) URL"
	}
	// The token is optional: the sidecar sits on a network only loom shares
	// and its jobs cannot open network sockets.
	if cfg.SandboxToken != "" && len(cfg.SandboxToken) < 16 {
		return "BACKEND_SANDBOX_TOKEN, when set, must be at least 16 characters"
	}
	return ""
}
