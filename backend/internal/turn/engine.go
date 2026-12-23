package turn

import (
	"context"
	"sync"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
)

// Engine runs chat turns: it holds what a turn reads and writes, and nothing
// about HTTP. One Engine serves every turn; per-turn state lives in a Run.
type Engine struct {
	thread    ThreadStore
	usage     UsageStore
	artifacts ArtifactStore
	documents DocumentService
	llm       ChatClient
	mcp       ToolService
	sandbox   SandboxRunner
	usersDir  string
	// knowledgeInlineTokenBudget bounds the full-document knowledge injected
	// per turn (0 disables it, falling back to pure RAG retrieval).
	knowledgeInlineTokenBudget int
	// projectSummaryTokenBudget bounds the cross-thread digest returned by the
	// read_project_threads tool.
	projectSummaryTokenBudget int
	memory                    Memory
	// schedules runs the schedule tools; nil keeps them off.
	schedules ScheduleTools
	ideas     IdeaTools
	actions   ToolActions
	// places is where a user is, for outdoor_windows; nil plans only where
	// the user names.
	places Places
	// commutes is the ways to work, for road_traffic; nil knows none.
	commutes Commutes
	// reasoningTitleHold and reasoningTitleStartBytes tune the reasoning title
	// timing; zero means the default (see titleHold, titleStartBytes).
	reasoningTitleHold       time.Duration
	reasoningTitleStartBytes int
	// turnGateTimeout bounds the gate calls; zero means the default (see
	// gateTimeout).
	turnGateTimeout time.Duration
	// toolsOnce guards the tool registry: the built-ins in offer order, and
	// toolsByName every spec loom knows, MCP policies included (see registry).
	toolsOnce   sync.Once
	tools       []toolSpec
	toolsByName map[string]*toolSpec
	// scheduledSandbox is the one sidecar slot scheduled runs' run_python
	// jobs share (scheduledSandboxSlot).
	scheduledSandbox chan struct{}
}

// Config is what New builds an Engine from. Nil stores and services turn the
// features that need them off, as the HTTP layer's Deps documents.
type Config struct {
	Thread    ThreadStore
	Usage     UsageStore
	Artifacts ArtifactStore
	Documents DocumentService
	LLM       ChatClient
	MCP       ToolService
	// Sandbox runs run_python; nil keeps the tool off.
	Sandbox  SandboxRunner
	UsersDir string
	// KnowledgeInlineTokenBudget bounds the full-document knowledge injected
	// per turn (0 disables it, falling back to pure RAG retrieval).
	KnowledgeInlineTokenBudget int
	// ProjectSummaryTokenBudget bounds the cross-thread digest returned by the
	// read_project_threads tool.
	ProjectSummaryTokenBudget int
	// Memory supplies the user and project context; nil means none, as for a
	// user with no memory stored.
	Memory Memory
	// Schedules runs the schedule tools; nil keeps them off.
	Schedules ScheduleTools
	// Ideas runs the idea tools; nil keeps them off.
	Ideas IdeaTools
	// ToolActions records the calls a turn shows as cards for the user's
	// click (ToolService.Confirms); nil lets such a tool act like any other.
	ToolActions ToolActions
	// Places is where a user is today; nil plans outdoor windows only where
	// the user names.
	Places Places
	// Commutes is the ways to work and their speeds; nil knows none.
	Commutes Commutes
	// ReasoningTitleHold bounds how long the first answer word waits for its
	// round's reasoning title; ReasoningTitleStartBytes is how much reasoning
	// must have streamed before that title generates. Zero keeps the defaults;
	// tests shorten them.
	ReasoningTitleHold       time.Duration
	ReasoningTitleStartBytes int
	// TurnGateTimeout bounds each gate call (image intent, classification,
	// drift, thread title). Zero keeps the default; tests shorten it.
	TurnGateTimeout time.Duration
}

// New builds an Engine from c.
func New(c Config) *Engine {
	memory := c.Memory
	if memory == nil {
		memory = noMemory{}
	}
	return &Engine{
		thread:                     c.Thread,
		usage:                      c.Usage,
		artifacts:                  c.Artifacts,
		documents:                  c.Documents,
		llm:                        c.LLM,
		mcp:                        c.MCP,
		sandbox:                    c.Sandbox,
		scheduledSandbox:           make(chan struct{}, 1),
		usersDir:                   c.UsersDir,
		knowledgeInlineTokenBudget: c.KnowledgeInlineTokenBudget,
		projectSummaryTokenBudget:  c.ProjectSummaryTokenBudget,
		memory:                     memory,
		schedules:                  c.Schedules,
		ideas:                      c.Ideas,
		actions:                    c.ToolActions,
		places:                     c.Places,
		commutes:                   c.Commutes,
		reasoningTitleHold:         c.ReasoningTitleHold,
		reasoningTitleStartBytes:   c.ReasoningTitleStartBytes,
		turnGateTimeout:            c.TurnGateTimeout,
	}
}

// Memory is the user and project memory a turn reads into its prompt and
// refreshes after it. It lives outside the engine, which only calls it.
type Memory interface {
	// UserContext returns the user's memory block for the system prompt, or ""
	// when there is none.
	UserContext(ctx context.Context, userID string) string
	// ProjectContext returns the thread's project memory block for the system
	// prompt, or "" when the thread is not in a project or has none.
	ProjectContext(ctx context.Context, userID string, thread chat.Thread) string
	// RefreshProjectDescription refreshes a project's description in the
	// background after a turn titled one of its threads. It returns at once.
	RefreshProjectDescription(ctx context.Context, user auth.User, projectID string)
}

// noMemory is a Memory with no user or project context, as for a user with
// none stored. New uses it when Config.Memory is nil.
type noMemory struct{}

func (noMemory) UserContext(context.Context, string) string                   { return "" }
func (noMemory) ProjectContext(context.Context, string, chat.Thread) string   { return "" }
func (noMemory) RefreshProjectDescription(context.Context, auth.User, string) {}
