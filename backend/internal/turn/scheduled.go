package turn

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
)

// ScheduledRun makes a persisted turn a schedule's headless run: the user's
// MCP tools only, a token budget and a soft deadline, the schedule's memory in
// the prompt, and every web tool outcome reported to Observe.
type ScheduledRun struct {
	// TokenBudget caps the tokens of every model call of the run; past it the
	// loop takes the forced final answer. Zero means no cap.
	TokenBudget int
	// SoftDeadline is when the loop stops offering tools and answers, cutting
	// a tool round still running then; zero means none.
	SoftDeadline time.Time
	// Memory is the schedule's research memory (sources, searches, last run)
	// for every call's system prompt.
	Memory string
	// Since is when the last run that answered started (read in
	// RunConfig.Timezone); zero before any. It anchors "since the last run" for a task
	// naming no time span, outside the memory: that block is facts, not
	// instructions.
	Since time.Time
	// Observe receives each web tool call's outcome; nil drops them.
	Observe func(ToolObservation)
	// Now is the clock the deadline is read against, and the turn's time when
	// RunConfig.Start is zero; nil is time.Now.
	Now func() time.Time
}

// ToolObservation is what one web tool call delivered, for a schedule's
// learned sources.
type ToolObservation struct {
	// Tool is "fetch", "browser" or "search".
	Tool  string
	URL   string
	Query string
	OK    bool
	// FellBack is a fetch that failed while the browser fallback delivered.
	FellBack bool
	// ResultURLs are the pages a search returned.
	ResultURLs []string
}

// Limits a scheduled run can reach (LoopResult.LimitHit).
const (
	LimitTokens = "tokens"
	LimitTime   = "time"
)

// Bounds on a scheduled run's tools. Every tool result is re-read by each
// later round (a run once re-sent 131k of its 135k tokens), so a run keeps
// them small. Web search is the one tool with a cost per call.
const (
	scheduledFetchMaxLength   = 8000
	scheduledSearchMaxResults = 5
	scheduledSearchCalls      = 10
	scheduledToolResultBytes  = 12 << 10
)

// searchLimitReached is the tool result of a search call past the run's limit.
var searchLimitReached = fmt.Sprintf("The search limit of this run (%d) is reached; answer from what you have.", scheduledSearchCalls)

// toolRoundInference is a tool round's metadata. A scheduled run's rounds
// only pick tools, so they ask for the least reasoning (a run once spent 48s
// thinking about its next search); its answer always comes from the forced
// final, which keeps the turn's level.
func (t *Run) toolRoundInference(round int) llm.InferenceMetadata {
	meta := inferenceWithPurpose(t.inference, "chat_tool_round", round)
	meta.LeastReasoning = t.scheduled != nil
	return meta
}

// roundContext bounds a scheduled run's tool round by its soft deadline, so a
// model call still running at the deadline is cut and the run answers from
// what it has instead of reaching the hard limit.
func (t *Run) roundContext(ctx context.Context) (context.Context, context.CancelFunc) {
	sr := t.scheduled
	if sr == nil || sr.SoftDeadline.IsZero() {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, sr.SoftDeadline.Sub(t.scheduledNow()))
}

func (t *Run) scheduledNow() time.Time {
	if t.scheduled != nil && t.scheduled.Now != nil {
		return t.scheduled.Now()
	}
	return time.Now()
}

// clampScheduledCall shrinks what a scheduled run's web call returns: a
// shorter fetch, fewer and shallower search results. The model picks these
// sizes itself and picks large ones.
func (t *Run) clampScheduledCall(call *llm.ToolCall) {
	if t.scheduled == nil {
		return
	}
	clamp := t.e.toolPolicy(call.Function.Name).scheduledClamp
	if clamp == nil {
		return
	}
	args, err := parseToolArguments(call.Function.Arguments)
	if err != nil {
		return
	}
	// Only a size the model set is lowered: the tools' own defaults are
	// smaller than the caps.
	clamp(args)
	if raw, err := json.Marshal(args); err == nil {
		call.Function.Arguments = string(raw)
	}
}

// searchCapped counts a scheduled run's paid search call and reports whether
// it is past the run's limit; such a call never starts.
func (t *Run) searchCapped(name string) bool {
	if t.scheduled == nil {
		return false
	}
	if !t.e.toolPolicy(name).scheduledLimited {
		return false
	}
	if t.searchCalls >= scheduledSearchCalls {
		return true
	}
	t.searchCalls++
	return false
}

// capScheduledOutput bounds a scheduled run's raw tool output before its
// sources are numbered, so no [n] points into a cut-off tail. It cuts on a
// nearby line end so a markdown link [title](url) is never cut in half.
//
// An entry-link server's result is left unchanged: the sidecar already bounds
// its text (mcpserver caps a result at 24 KB) and writes its own closing note
// and a header for the range it shows; a cut here drops entries, leaves the
// header claiming lines the model never saw and removes the note that says how
// to read on.
func (t *Run) capScheduledOutput(name, output string) string {
	if t.scheduled == nil || len(output) <= scheduledToolResultBytes {
		return output
	}
	if t.e != nil && t.e.mcp != nil {
		if server, _, ok := mcp.SplitExposedToolName(name); ok && t.e.mcp.EntryLinks(server) {
			return output
		}
	}
	// Room for the "\n…" the cut adds back.
	budget := scheduledToolResultBytes - len("\n"+truncationEllipsis)
	return truncateBytesOnLineBoundary(output, budget) + "\n" + truncationEllipsis
}

// scheduledRunPrompt tells the model it runs unattended.
// The run sees every server's guidance and, when it writes the answer, the
// user's standing instructions, both written for a live chat, so it says
// which parts still apply.
const scheduledRunPrompt = "You are running a scheduled task unattended: nobody is in the chat, nobody can answer a question before the next run. Research with the tools the task needs, then answer what it asks for within the time span it names or, when it names none, since the last run started, naming each item's source. You never see earlier runs' answers, so never call an item new or new since the last run: give the date its source shows. With nothing to report, say so in one sentence. Never ask the user anything. These rules come before any standing instruction or tool guidance written for a live chat; follow those only where they fit an unattended run, such as answer language or tone."

// sinceNote is the run's anchor for "since the last run", read in the same
// zone and layout as startedNote so the two compare at a glance.
func (t *Run) sinceNote() string {
	if t.scheduled.Since.IsZero() {
		return "This is the schedule's first run."
	}
	return "Last run started: " + t.scheduled.Since.In(t.zone()).Format(promptTimeLayout) + "."
}

// scheduledResearchNote tells the rounds that offer tools not to write the
// answer: a scheduled run's answer always comes from the tool-free final
// call, the only one that sees the user memory, so a round's own answer is
// dropped unread. withFinalContext takes it out again for that call.
const scheduledResearchNote = "While tools are offered, only research: once you have what the task needs, reply with the single word DONE instead of an answer. A separate step writes the answer from your research."

// scheduledSandboxNote goes with the research note while run_python is
// offered: the answer step has no tools, so a chart left for it never gets
// drawn (a weekly run once told the user to rerun it for the chart).
const scheduledSandboxNote = "That step runs no tools: once you have the data, draw any chart the task asks for with run_python as your last step, then reply DONE. After run_python no other tool runs."

// scheduledChartAnswerNote is the answer step's share of the run_python
// guidance, which stays with the research rounds: their chart is already
// shown, and the step must not promise one it cannot draw.
const scheduledChartAnswerNote = "A chart drawn while researching is shown to the user automatically. " + chartPlaceRule +
	" Show no code and don't mention the sandbox. Never promise a chart the research did not draw."

// researchNote is the research-only note of a scheduled run's tool rounds;
// sandbox is whether they offer run_python.
func researchNote(sandbox bool) string {
	if sandbox {
		return scheduledResearchNote + " " + scheduledSandboxNote
	}
	return scheduledResearchNote
}

// allowTools keeps the tools a scheduled run may use: every MCP tool the
// user may use (offerTools already left out other accounts' servers) that
// only reads, and of the built-ins only a scheduledLastStep one
// (run_python, for a chart the task asks for). So no memory or schedule
// tool, never the image or a document tool (an unattended run researches;
// it does not spend on pictures or call the document sidecar), and no MCP
// tool that may act (Engine.acts): the run reads pages nobody watches. It
// records them for dispatch. Any other turn keeps all of them.
func (t *Run) allowTools(tools []llm.Tool, builtIns map[string]*toolSpec) ([]llm.Tool, map[string]*toolSpec) {
	if t.scheduled == nil {
		return tools, builtIns
	}
	allowed := map[string]*toolSpec{}
	for name, spec := range builtIns {
		if spec.scheduledLastStep {
			allowed[name] = spec
		}
	}
	tools = slices.DeleteFunc(tools, func(tool llm.Tool) bool {
		name := tool.Function.Name
		if builtIns[name] != nil {
			return allowed[name] == nil
		}
		return t.e.acts(name)
	})
	t.scheduledTools = make(map[string]bool, len(tools))
	for _, tool := range tools {
		t.scheduledTools[tool.Function.Name] = true
	}
	return tools, allowed
}

// afterLastStep reports whether a scheduled run refuses a call because a
// scheduledLastStep tool already ran: run_python may have printed whole
// files the run's tools returned (a per-user server's activity streams), and
// a later fetch could carry that out with nobody watching. Read at the start
// of a round, so a call the model wrote before it saw the output still runs.
func (t *Run) afterLastStep(name string) bool {
	return t.scheduled != nil && t.lastStepRan && !t.e.toolPolicy(name).scheduledLastStep
}

// afterLastStepRefusal is the tool result of a call afterLastStep refuses.
const afterLastStepRefusal = "Not run: after run_python this scheduled run calls no other tool. Reply DONE."

// docToolDenied reports whether a call names a document tool this turn was
// not offered: the gate (no file wanted, nowhere to store it) holds at call
// time too, whatever the model names.
func (t *Run) docToolDenied(name string) bool {
	return t.e.toolPolicy(name).documentGenerator && !t.offeredDocTools[name]
}

// scheduledDenies reports whether a scheduled run refuses a tool call: one
// to a tool it was not offered, whatever the model names.
func (t *Run) scheduledDenies(name string) bool {
	return t.scheduled != nil && !t.scheduledTools[name]
}

// overLimit reports which limit the scheduled run reached, or "".
func (t *Run) overLimit() string {
	sr := t.scheduled
	if sr == nil {
		return ""
	}
	if sr.TokenBudget > 0 && t.acc != nil && t.acc.Total().TotalTokens >= sr.TokenBudget {
		return LimitTokens
	}
	if !sr.SoftDeadline.IsZero() && !t.scheduledNow().Before(sr.SoftDeadline) {
		return LimitTime
	}
	return ""
}

// observeToolCall reports a finished web tool call to the scheduled run.
func (t *Run) observeToolCall(name string, arguments map[string]any, sources []mcp.Source, ok, fellBack bool) {
	if t.scheduled == nil || t.scheduled.Observe == nil {
		return
	}
	observe := t.e.toolPolicy(name).observe
	if observe == nil {
		return
	}
	o := observe(arguments, sources)
	o.OK, o.FellBack = ok, fellBack
	t.scheduled.Observe(o)
}

// withFinalContext is history for a scheduled run's call that offers no
// tools and writes the answer: the research-only block (the note and the
// run_python guidance, exactly as Prepare put them in) taken out of the
// system prompt, and the user memory and directives added.
// Any other turn's history comes back as it is.
func (t *Run) withFinalContext(history []llm.Message) []llm.Message {
	if t.scheduled == nil {
		return history
	}
	out := slices.Clone(history)
	if len(out) > 0 && out[0].Role == "system" {
		out[0].Content = joinNonEmptyBlocks(strings.Replace(out[0].Content, t.plan.researchBlock, "", 1), t.plan.finalContext)
		return out
	}
	if t.plan.finalContext == "" {
		return out
	}
	return append([]llm.Message{{Role: "system", Content: t.plan.finalContext}}, out...)
}

// notesBudgetTokens caps the research notes of the turn's final call.
func (t *Run) notesBudgetTokens() int {
	if t.scheduled != nil {
		return scheduledNotesBudgetTokens
	}
	return finalSynthesisNotesBudgetTokens
}

// markdownImage is an inline or reference markdown image: ![alt](src) or
// ![alt][ref].
var markdownImage = regexp.MustCompile(`!\[([^\]]*)\](\([^)]*\)|\[[^\]]*\])`)

// chartImage is a chart's placement line (chartPlaceRule): a PNG the sandbox
// stored, named bare in loom-sandbox's safeName shape. No scheme, path or
// query: nothing loads from it, the UI shows the stored artifact instead.
var chartImage = regexp.MustCompile(`!\[[^\[\]\n]*\]\([A-Za-z0-9][A-Za-z0-9._-]{0,95}\.png\)`)

// dropImages leaves no markdown image but a chart's placement line: a plain
// one keeps its alt text, and any other image marker (balanced brackets in
// the alt, a shortcut reference) loses its "!" and is left a link, which
// needs a click. Every image starts with "![", so none is left whatever the
// renderer makes of the rest; code blocks are not spared, as a guess at
// where one ends can be wrong. Removing one can close up a new one
// (![![x](y)](z), !![), so each pass repeats until none is left. Placement
// lines sit out the passes as NUL stand-ins (a NUL of the text's own is
// dropped first), so no pass can join them into an image with a URL.
func dropImages(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	var charts []string
	s = chartImage.ReplaceAllStringFunc(s, func(m string) string {
		charts = append(charts, m)
		return "\x00"
	})
	for markdownImage.MatchString(s) {
		s = markdownImage.ReplaceAllString(s, "$1")
	}
	for strings.Contains(s, "![") {
		s = strings.ReplaceAll(s, "![", "[")
	}
	for _, chart := range charts {
		s = strings.Replace(s, "\x00", chart, 1)
	}
	return s
}

// dropAnswerImages strips the images from a scheduled run's answer and its
// reasoning, both rendered as markdown. Opening the thread would load them,
// so an image an injected page slipped in could carry what the run knows out
// in its URL, without a click.
func dropAnswerImages(out LoopResult) LoopResult {
	out.Content = dropImages(out.Content)
	out.ActivityTrace = dropReasoningImages(out.ActivityTrace)
	out.Blocks = slices.Clone(out.Blocks)
	for i := range out.Blocks {
		out.Blocks[i].Events = dropReasoningImages(out.Blocks[i].Events)
		if out.Blocks[i].Type == "text" {
			out.Blocks[i].Content = dropImages(out.Blocks[i].Content)
		}
	}
	return out
}

// dropReasoningImages is events with the images taken out of each
// reasoning text, on a copy: blocks and the trace may share them.
func dropReasoningImages(events []ActivityTraceEvent) []ActivityTraceEvent {
	events = slices.Clone(events)
	for i := range events {
		if events[i].Type == "reasoning" {
			events[i].Content = dropImages(events[i].Content)
		}
	}
	return events
}
