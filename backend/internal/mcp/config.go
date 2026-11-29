// Package mcp contains Loom's MCP client configuration and tool registry.
package mcp

import (
	"context"
	"strings"

	"github.com/trick77/loom/internal/classifier"
)

const (
	// TransportStreamableHTTP denotes the Streamable HTTP protocol for MCP servers.
	TransportStreamableHTTP = "streamable-http"
	// TransportStdio denotes stdio-based MCP servers.
	TransportStdio = "stdio"
	// TransportInProcess routes a server to an in-process Client implemented in
	// Go, with no network or subprocess. Used by the built-in fetch tool.
	TransportInProcess = "in-process"
)

// Config is the runtime MCP server configuration built from first-class app settings.
type Config struct {
	Servers map[string]ServerConfig `json:"servers"`
}

// ServerConfig describes one MCP server.
type ServerConfig struct {
	Transport string            `json:"transport"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	// Tools is an optional allowlist of server-side tool names. When non-empty,
	// only tools whose original name appears here are exposed; an empty list
	// exposes every tool the server advertises.
	Tools []string `json:"tools"`
	// Categories is an optional list of conversation classifier categories this
	// server is relevant to (e.g. ["coding"]). When non-empty, the server's tools
	// are injected into the prompt only for turns whose active category set
	// includes one of these values; an empty list is category-neutral and always
	// injected. Values are opaque strings here — the turn engine maps them to
	// its classifier categories — so an unrecognized value simply never matches
	// and hides the server. See Service.ToolsFor.
	Categories []string `json:"categories"`
	// RestrictUsers limits the server's tools to the loom accounts in Users:
	// the server reads one person's data (a personal library behind one token),
	// which other accounts on this loom must not reach. An empty Users with
	// RestrictUsers set serves nobody: an unset allowlist fails closed.
	RestrictUsers bool `json:"restrictUsers"`
	// Users holds loom user ids, the one key that never changes: the
	// username is the IdP's mutable preferred_username (or email) and is not
	// unique, and the stored OIDC subject is rewritten when an account is
	// adopted by verified email.
	Users []string `json:"users"`
	// PerUser marks one of loom's own sidecars that keeps a separate account
	// per loom user: every tool call carries the caller's id
	// (loomuser.Header) and a call without one is refused, never sent.
	// Personal data is never shared across users; the Users list only says who
	// may connect. Built-ins only: a third-party server never learns a loom id.
	PerUser bool `json:"-"`
	// TrustInstructions lets the server's own instructions into the system
	// prompt while its tools are offered. Off by default: a third-party server
	// could change them at any refresh.
	TrustInstructions bool `json:"trustInstructions"`
	// EntryLinks says the server's results write each entry as a markdown link
	// on its title ([title](url)): the model keeps that link where it names the
	// entry, instead of loom's rule against writing a source's URL. Only with
	// TrustInstructions: a third-party server's links are outside text.
	EntryLinks bool `json:"entryLinks"`
	// Artifacts lets the server's images and documents (blob resources)
	// become artifacts in the caller's volume, and its replies grow to fit
	// one (maxArtifactRPCBytes).
	// Off by default: a server that is not asked to make files cannot write
	// into anyone's volume or make loom buffer a large reply.
	Artifacts bool `json:"artifacts"`
	// ReadOnly marks a server whose tools only read: none changes, creates
	// or spends anything. Off by default, and then a tool counts as acting
	// unless it says readOnlyHint on a TrustInstructions server: once outside
	// content is in a turn, an acting tool refuses, since that content could
	// be what asks for the call (prompt injection).
	ReadOnly bool `json:"readOnly"`
	// Confirm makes every acting tool of the server wait for the user: the
	// turn shows the call as a card with its arguments and only the user's
	// click runs it, with exactly those arguments. Outside content in the
	// turn can then propose such a call but never make it.
	Confirm bool `json:"confirm"`
	// BuiltIn marks one of loom's own servers that is discovered best-effort
	// (a sidecar loom must boot without): status labels it built-in, not
	// file-defined.
	BuiltIn bool `json:"-"`
	// PDFExtractor, for the in-process fetch server only, turns a fetched PDF
	// into text outside the backend process. Nil leaves PDFs unextracted.
	PDFExtractor PDFExtractor `json:"-"`
}

// PDFExtractor extracts the text of a fetched PDF (webfetch.Options.PDFHandler).
type PDFExtractor func(ctx context.Context, body []byte) (string, error)

// Principal names a loom account to a users allowlist by its user id.
type Principal struct {
	ID string
}

type principalKey struct{}

// WithPrincipal returns ctx carrying the account a tool call is made for. A
// per-user server (ServerConfig.PerUser) reads it; without it the call fails.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom is the account WithPrincipal put into ctx.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok && p.ID != ""
}

// UsersAllow reports whether a users allowlist admits the account: an exact
// match on the opaque user id. It is the single definition, shared with the
// turn test fake so the two cannot drift.
func UsersAllow(users []string, p Principal) bool {
	for _, allowed := range users {
		if allowed != "" && allowed == p.ID {
			return true
		}
	}
	return false
}

// userAllowed reports whether the account may use this server's tools.
func (cfg ServerConfig) userAllowed(p Principal) bool {
	return !cfg.RestrictUsers || UsersAllow(cfg.Users, p)
}

// entryLinks reports whether the server's entry links are effective: only
// with TrustInstructions, since a third-party server's links are outside text.
// The one definition, shared with Service.EntryLinks and sourceLimit.
func (cfg ServerConfig) entryLinks() bool {
	return cfg.TrustInstructions && cfg.EntryLinks
}

// sourceLimit is how many sources one of the server's tool results may
// contribute: an entry-link server's list carries one link per entry, so a
// long list keeps every entry's source; any other server keeps the small cap.
func (cfg ServerConfig) sourceLimit() int {
	if cfg.entryLinks() {
		return maxEntrySources
	}
	return maxStructuredSources
}

// ExposedToolName constructs the exposed tool name by joining server and tool names with "__".
func ExposedToolName(serverName, toolName string) string {
	return serverName + "__" + toolName
}

// SplitExposedToolName parses an exposed tool name into its server and tool components.
func SplitExposedToolName(name string) (string, string, bool) {
	server, tool, ok := strings.Cut(name, "__")
	if !ok || server == "" || tool == "" {
		return "", "", false
	}
	return server, tool, true
}

// FetchServerConfig builds the config for the built-in fetch tool. Fetch runs
// in-process (via the shared github.com/trick77/toolkit/webfetch package) rather than as
// an external MCP sidecar, so there is no URL; the exposed tool name and surface
// ("fetch__fetch") are unchanged. pdf may be nil.
func FetchServerConfig(pdf PDFExtractor) ServerConfig {
	return ServerConfig{
		Transport:    TransportInProcess,
		Tools:        []string{"fetch"},
		PDFExtractor: pdf,
		ReadOnly:     true,
	}
}

// TunewireLibraryServerConfig is the loom-tunewire sidecar's library endpoint:
// each listed user's own Apple Music library, behind that user's own token in
// the sidecar (PerUser), so only users may call it (an empty list serves
// nobody). Loom's own sidecar: its instructions are trusted.
func TunewireLibraryServerConfig(baseURL, token string, users []string) ServerConfig {
	return ServerConfig{
		Transport:         TransportStreamableHTTP,
		URL:               strings.TrimRight(baseURL, "/") + "/mcp/library",
		Headers:           map[string]string{"Authorization": "Bearer " + token},
		RestrictUsers:     true,
		Users:             users,
		PerUser:           true,
		TrustInstructions: true,
		EntryLinks:        true,
		BuiltIn:           true,
		ReadOnly:          true,
		Categories:        tunewireLibraryCategories(),
	}
}

// tunewireLibraryCategories are the conversation categories that get the
// user's own Apple Music library: music turns and recommendations. Other
// turns are spared their schemas. A fresh slice per call: no two configs
// share one.
func tunewireLibraryCategories() []string {
	return []string{string(classifier.Music), string(classifier.EntertainmentRecs)}
}

// TunewireCatalogServerConfig is the sidecar's catalog search: Apple Music
// links for songs, albums and artists. It reads no personal data, so every
// user gets it.
func TunewireCatalogServerConfig(baseURL, token string) ServerConfig {
	return ServerConfig{
		Transport:         TransportStreamableHTTP,
		URL:               strings.TrimRight(baseURL, "/") + "/mcp/catalog",
		Headers:           map[string]string{"Authorization": "Bearer " + token},
		TrustInstructions: true,
		EntryLinks:        true,
		BuiltIn:           true,
		ReadOnly:          true,
		// Gated like the library: it was ungated ("a song can come up in any
		// turn"), but in 90 production days all 164 calls came from music
		// and recommendation turns, while its schema, instructions and the
		// citation override rode on every other turn.
		Categories: tunewireLibraryCategories(),
	}
}

// ObscuraServerConfig builds the config for the headless-browser sidecar. The
// Tools allowlist deliberately exposes only navigate + snapshot: those are the
// two tools the deterministic fetch->obscura fallback drives (see
// obscuraNavigateToolName/obscuraSnapshotToolName in the turn package), and
// they cover read-style browsing. The full obscura surface (~20 interactive
// browser tools: click/type/form-fill/evaluate/...) is not injected — it would
// dominate the prompt's tool budget on every turn and Loom's flows do not drive
// interactive browser automation.
//
// token is the sidecar's OBSCURA_MCP_TOKEN, sent as a bearer token: obscura
// v0.2.3+ refuses to serve MCP beyond loopback without one and answers 401 to
// a request that lacks it (config.Load requires one with the URL).
func ObscuraServerConfig(url, token string) ServerConfig {
	return ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       url,
		Headers:   map[string]string{"Authorization": "Bearer " + token},
		Tools:     []string{"browser_navigate", "browser_snapshot"},
		ReadOnly:  true,
	}
}
