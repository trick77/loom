package turntest

import (
	"context"
	"errors"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
)

// ErrTool is the failure a fake tool call returns.
var ErrTool = errors.New("fake tool failed")

// ToolService is a tool service exposing ToolList; CallTool returns Result and
// Err unless CallFunc is set.
type ToolService struct {
	ToolList  []llm.Tool
	Result    string
	Err       error
	Available map[string]bool
	Servers   []mcp.ServerStatus
	CallFunc  func(ctx context.Context, name string, args map[string]any) (string, error)
	// Sources are the structured sources every successful call returns.
	Sources []mcp.Source
	// Files are the run_python files every successful call returns.
	Files []mcp.File
	// Images are the artifact images every successful call returns.
	Images []mcp.Image
	// DroppedImages is the refused image count every successful call returns.
	DroppedImages int
	// Documents and DroppedDocuments are the artifact documents and the
	// refused document count every successful call returns.
	Documents        []mcp.Document
	DroppedDocuments int
	// Items and Link are the card result every successful call returns.
	Items []mcp.ActionItem
	Link  *mcp.ActionLink
	// Artifacts marks servers (by name) that may return artifacts.
	Artifacts map[string]bool
	// Users limits a server (by name) to these loom user ids, mirroring a
	// mcp.ServerConfig users allowlist; a server absent here is open.
	Users map[string][]string
	// Instructions are the servers' guidance, by server name.
	Instructions map[string]string
	// EntryLinksByServer marks servers (by name) whose results carry markdown
	// links to keep on their entries (mirrors mcp.ServerConfig.EntryLinks).
	EntryLinksByServer map[string]bool
	// Titles are the tools' human-readable names, by exposed tool name.
	Titles map[string]string
	// ToolCategories optionally tags an exposed tool name with the categories its
	// server is relevant to, mirroring mcp.Service.ToolsFor. A tool absent here (or
	// with an empty list) is category-neutral and always returned.
	ToolCategories map[string][]string
	// Acting marks exposed tool names that may act (mcp.Service.ReadsOnly
	// false); every other tool only reads.
	Acting map[string]bool
	// Confirm marks exposed acting tool names that wait for the user's click
	// (mcp.Service.Confirms).
	Confirm map[string]bool
}

// ReadsOnly implements turn.ToolService: every tool not in Acting.
func (f ToolService) ReadsOnly(name string) bool {
	return !f.Acting[name]
}

// Confirms implements turn.ToolService: an acting tool in Confirm.
func (f ToolService) Confirms(name string) bool {
	return f.Acting[name] && f.Confirm[name]
}

// Tools implements turn.ToolService.
func (f ToolService) Tools() []llm.Tool {
	return f.ToolList
}

// CoversGated mirrors mcp.Service.CoversGated over ToolCategories (by tool,
// counting only tools the user may call).
func (f ToolService) CoversGated(p mcp.Principal, category string) bool {
	for name, cats := range f.ToolCategories {
		if len(cats) == 0 || !f.ToolAllowed(p, name) {
			continue
		}
		covered := false
		for _, c := range cats {
			covered = covered || c == category
		}
		if !covered {
			return false
		}
	}
	return true
}

// ToolsFor mirrors mcp.Service.ToolsFor semantics: a category-neutral tool (none
// registered in toolCategories) is always returned; a category-tagged tool is
// returned only when the active set contains one of its categories. With no
// toolCategories configured this returns the full list, preserving the behavior
// tests that predate category gating rely on.
func (f ToolService) ToolsFor(active map[string]bool) []llm.Tool {
	if len(f.ToolCategories) == 0 {
		return f.ToolList
	}
	out := make([]llm.Tool, 0, len(f.ToolList))
	for _, tool := range f.ToolList {
		cats := f.ToolCategories[tool.Function.Name]
		if len(cats) == 0 {
			out = append(out, tool)
			continue
		}
		for _, c := range cats {
			if active[c] {
				out = append(out, tool)
				break
			}
		}
	}
	return out
}

// ServerStatus returns Servers; no turn reads it.
func (f ToolService) ServerStatus(context.Context) []mcp.ServerStatus {
	return f.Servers
}

// CallTool implements turn.ToolService.
func (f ToolService) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	if f.CallFunc != nil {
		return f.CallFunc(ctx, name, args)
	}
	if f.Err != nil {
		return "", f.Err
	}
	return f.Result, nil
}

// CallToolResult implements turn.ToolService.
func (f ToolService) CallToolResult(ctx context.Context, name string, args map[string]any) (mcp.CallResult, error) {
	text, err := f.CallTool(ctx, name, args)
	if err != nil {
		return mcp.CallResult{}, err
	}
	return mcp.CallResult{Text: text, Sources: f.Sources, Files: f.Files, Images: f.Images, DroppedImages: f.DroppedImages,
		Documents: f.Documents, DroppedDocuments: f.DroppedDocuments, Items: f.Items, Link: f.Link}, nil
}

// ToolAllowed implements turn.ToolService.
func (f ToolService) ToolAllowed(user mcp.Principal, name string) bool {
	server, _, ok := mcp.SplitExposedToolName(name)
	if !ok {
		return true
	}
	return f.ServerAllowed(user, server)
}

// ServerAllowed mirrors mcp.Service.ServerAllowed: exact key match.
func (f ToolService) ServerAllowed(user mcp.Principal, server string) bool {
	users, restricted := f.Users[server]
	return !restricted || mcp.UsersAllow(users, user)
}

// ToolTitle implements turn.ToolService.
func (f ToolService) ToolTitle(name string) string {
	return f.Titles[name]
}

// ServerInstructions implements turn.ToolService.
func (f ToolService) ServerInstructions(server string) string {
	return f.Instructions[server]
}

// EntryLinks implements turn.ToolService: a server marked in EntryLinksByServer.
func (f ToolService) EntryLinks(server string) bool {
	return f.EntryLinksByServer[server]
}

// MakesArtifacts implements turn.ToolService: a server listed in Artifacts.
func (f ToolService) MakesArtifacts(name string) bool {
	server, _, ok := mcp.SplitExposedToolName(name)
	return ok && f.Artifacts[server]
}

// HasTool implements turn.ToolService.
func (f ToolService) HasTool(name string) bool {
	return f.Available[name]
}
