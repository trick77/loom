package turn

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
)

// MessageMetricsWithCost is messageMetricsFromTurn plus the turn's summed cost;
// priced false leaves it NULL rather than recording a free-looking zero.
func MessageMetricsWithCost(result llm.StreamResult, usage llm.TokenUsage, duration time.Duration, costNanoUSD int64, priced bool) chat.MessageTokenUsage {
	metrics := chat.MessageTokenUsage{ReasoningContent: result.ReasoningContent}
	if result.Model != "" {
		metrics.Model = strPtr(result.Model)
	}
	if result.ReasoningEffort != "" {
		metrics.ReasoningEffort = strPtr(result.ReasoningEffort)
	}
	if duration > 0 {
		metrics.DurationMs = new(int(duration.Milliseconds()))
	}
	if usage.Present() {
		metrics.PromptTokens = new(usage.PromptTokens)
		metrics.CompletionTokens = new(usage.CompletionTokens)
		metrics.TotalTokens = new(usage.TotalTokens)
		metrics.CachedTokens = new(usage.PromptTokensDetails.CachedTokens)
		metrics.ReasoningTokens = new(usage.CompletionTokenDetails.ReasoningTokens)
	}
	// ContextTokens is the final answer call's own model-reported total_tokens (the
	// real size of that single generation's context), not the per-turn accumulated
	// `usage` total which double-counts the prompt across tool rounds and helper
	// calls. This is the correct basis for the context-window percentage shown in
	// the UI. Sourced from the returned StreamResult, which is always the final
	// answer call.
	if result.Usage.TotalTokens > 0 {
		metrics.ContextTokens = new(result.Usage.TotalTokens)
	}
	if priced {
		metrics.CostNanoUSD = &costNanoUSD
	}
	return metrics
}

func strPtr(value string) *string {
	return &value
}

// classifyFirstTurn classifies the thread's first message. The caller injects
// the matching system-prompt block on this very turn, which is why it must run
// before the answer history is built — and why it is bounded like the other turn
// gates: a General category beats holding the answer behind a slow endpoint.
// Classification is best-effort and falls back to General. It persists nothing:
// the caller stores the category once the image gate has said whether this is
// an image turn, whose category is fixed rather than classified.
//
// The title is deliberately NOT generated here. It used to be, purely so the two
// utility calls could share one goroutine pair, and the cost was that the title
// model only ever saw the bare question — production always passed an empty
// assistant message. See GenerateAndSendThreadTitle, which now runs once the
// answer exists. inf attributes the call to the turn's user and thread.
func (s *Engine) classifyFirstTurn(requestCtx context.Context, inf llm.InferenceMetadata, userMessage string) string {
	classifyInference := gateInference(inf, "classify")
	requestCtx, cancelClassify := context.WithTimeout(requestCtx, s.gateTimeout())
	defer cancelClassify()
	// ClassifyThread always returns a valid category (General on failure); the
	// error is informational.
	category, _ := s.llm.ClassifyThread(llm.WithInferenceMetadata(requestCtx, classifyInference), userMessage)
	if category == "" {
		category = string(classifier.General)
	}
	return category
}

// classifyScheduledRun classifies a scheduled run's prompt for its tool gate.
// A failed classification is "", which offers every server, instead of
// General, which would drop the category-tagged ones from that run only.
func (s *Engine) classifyScheduledRun(requestCtx context.Context, inf llm.InferenceMetadata, prompt string) string {
	requestCtx, cancel := context.WithTimeout(requestCtx, s.gateTimeout())
	defer cancel()
	category, err := s.llm.ClassifyThread(llm.WithInferenceMetadata(requestCtx, gateInference(inf, "classify")), prompt)
	if err != nil {
		return ""
	}
	return category
}

// persistThreadCategory stores the category without touching the title, which is
// written later in the turn by GenerateAndSendThreadTitle. Best-effort: a failed
// write costs a stored label, never the answer.
func (s *Engine) persistThreadCategory(persistCtx context.Context, user auth.User, threadID, category string) {
	_, _, _ = s.thread.UpdateThread(persistCtx, user.ID, threadID, chat.UpdateThreadInput{Category: &category})
}

// titleSourceLimit caps how much of the assistant answer is fed to the title
// model. A title needs the answer's opening, not a long answer's tail, and the
// prompt stays small enough to keep the call fast.
const titleSourceLimit = 2000

// GenerateAndSendThreadTitle titles the thread and emits the updated thread over
// SSE. It runs AFTER the answer so the title model sees both the question and the
// reply: the question carries the intent, the reply carries the facts and the
// correct spellings, and together they pin down the language far better than a
// directive in the system prompt does. Callers on paths that never produce an
// answer pass an empty assistantMessage — the old input-only behavior.
//
// An empty title from the model means "nothing usable" (a refusal-shaped answer,
// a truncation, or a script drift). The stored title is then left alone rather
// than replaced by a placeholder, so the thread keeps the message it was created
// with instead of going blank.
// GenerateAndSendThreadTitle names the thread from the turn and announces it on
// the stream. The title the turn started from (t.thread.Title) is the expected
// title: the update is a compare-and-set against it, so a rename made while the
// answer streamed wins and no thread event is sent for the discarded generated
// title. The model call is bounded by the turn gate timeout; the store writes run on
// ctx itself.
func (t *Run) GenerateAndSendThreadTitle(ctx context.Context, assistantMessage string) error {
	titleInference := gateInference(t.inference, "title")
	titleCtx, cancelTitle := context.WithTimeout(ctx, t.e.gateTimeout())
	defer cancelTitle()

	if runes := []rune(assistantMessage); len(runes) > titleSourceLimit {
		assistantMessage = string(runes[:titleSourceLimit])
	}
	title, err := t.e.llm.GenerateThreadTitle(llm.WithInferenceMetadata(titleCtx, titleInference), chat.WithoutOutsideText(t.userMessage), assistantMessage, t.user.ResponseLanguageName())
	if err != nil {
		return err
	}
	if strings.TrimSpace(title) == "" {
		return nil
	}
	// Model-written, not user-written: capitalize it here, since the store
	// leaves a title exactly as it was handed over (a rename must stick).
	title = chat.CapitalizeThreadTitle(chat.NormalizeThreadTitle(title))
	thread, updated, err := t.e.thread.SetThreadTitleIfUnchanged(ctx, t.user.ID, t.thread.ID, t.thread.Title, title)
	if err != nil {
		return err
	}
	if !updated {
		return nil
	}
	// A newly-titled thread in a project changes the project's titled-thread set, so
	// refresh its big-picture description (debounced/count-gated, so this is cheap and
	// fires real work only when the set actually changed). Best-effort, off the hot path.
	if thread.ProjectID != nil {
		t.e.memory.RefreshProjectDescription(ctx, t.user, *thread.ProjectID)
	}
	return t.stream.SendJSON("thread", thread)
}

// promptBlocks are the context blocks appended to a turn's system prompt.
type promptBlocks struct {
	toolGuidance, schedule, classifier, user, project, knowledge, document string
}

// now is the turn's time in the user's zone (Run.now): its date is the one the
// prompt calls today.
func buildLLMHistory(user auth.User, now time.Time, blocks promptBlocks, messages []chat.Message, newUserMessage chat.Message, answering map[string]bool) []llm.Message {
	// Tool guidance (e.g. the file-creation guardrail) travels with the tools it
	// describes: it is passed non-empty only when those tools are offered this
	// turn, so the prompt never names a tool that was gated out of the request.
	// The blocks keep this order; an empty one is skipped.
	systemContent := systemPromptForUser(user, now)
	for _, block := range []string{blocks.toolGuidance, blocks.schedule, blocks.classifier, blocks.user, blocks.project, blocks.knowledge, blocks.document} {
		if strings.TrimSpace(block) != "" {
			systemContent += "\n\n" + block
		}
	}
	return buildHistory(systemContent, messages, newUserMessage, answering)
}

// buildHistory is the model history every chat turn sends: the system prompt,
// the prior user and assistant turns (tool rows are not replayed), then the
// new user message.
func buildHistory(systemContent string, messages []chat.Message, newUserMessage chat.Message, answering map[string]bool) []llm.Message {
	history := []llm.Message{{Role: "system", Content: systemContent}}
	for _, message := range messages {
		switch message.Role {
		case chat.RoleUser, chat.RoleAssistant:
			// A prose-less assistant row is the tool-only part of a turn split
			// for a queued message: there is nothing to replay.
			if strings.TrimSpace(message.Content) == "" {
				continue
			}
			content := message.Content
			// An earlier quoted passage (outside text) stays with the turn
			// that read it (or failed to): as the user's words it would reach
			// this one unlocked. The messages this turn answers keep it: the
			// turn is locked (answersOutside).
			if !answering[message.ID] {
				content = chat.WithoutOutsideText(message)
			}
			// The answering model rides along so a turn on another model can
			// tell these answers from its own (llm.switchNote).
			answeredBy := ""
			if message.Model != nil {
				answeredBy = *message.Model
			}
			history = append(history, llm.Message{Role: string(message.Role), Content: content, Model: answeredBy})
		}
	}
	return append(history, llm.Message{Role: "user", Content: newUserMessage.Content + earlierSourcesNote(messages)})
}

// answering is the set of queued messages a turn answers along with its own
// (taken from the queue together); nil for a plain send.
func answering(picked []chat.Message) map[string]bool {
	if len(picked) == 0 {
		return nil
	}
	set := make(map[string]bool, len(picked))
	for _, m := range picked {
		set[m.ID] = true
	}
	return set
}

// answersOutside reports whether the turn answers a message that carried
// outside text along: its own or a queued one taken with it.
func answersOutside(own chat.Message, picked []chat.Message) bool {
	if own.ReadOutside {
		return true
	}
	for _, m := range picked {
		if m.ReadOutside {
			return true
		}
	}
	return false
}

// Bounds of earlierSourcesNote: the whole note, not per answer, so a long
// thread does not grow every request.
const (
	maxEarlierSources     = 20
	maxEarlierSourceBytes = 300
)

var citedMarker = regexp.MustCompile(`\[(\d+)\]`)

// markerStartsLink reports whether the "[n]" ending just before end is a
// markdown link's title rather than a citation: its "]" is directly followed
// by "(http://", "(https://" or "(<". It is the UI's marker regex
// /\[(\d+)\](?!\((?:https?:\/\/|<))/ in Go, which has no lookahead; a bare
// "[3](2024 reissue)" is still a citation marker.
func markerStartsLink(content string, end int) bool {
	if end >= len(content) || content[end] != '(' {
		return false
	}
	rest := content[end+1:]
	return strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") || strings.HasPrefix(rest, "<")
}

// earlierSourcesNote names the links behind the thread's earlier answers on
// the new message. Tool rows are not replayed, so a later turn saw only "[1]"
// and, needing the id in that source's URL, had nothing to go on. It sits on
// the new message, not in the answers: inside them it would read as the
// model's own habit (lists and raw URLs its answers must not have), its [n]
// would clash with this turn's numbering, and the cached prefix stays as it
// was.
//
// URLs only, re-encoded: the note rides in the user's own message, which the
// schedule tools trust as the user's words, so no page title (outside text)
// goes along, and an encoded URL cannot close the bracket. Cited links of
// every answer (newest first) before any uncited one, each URL once (a turn
// split by a queued message stores its sources on both rows). Only http(s):
// a data: URI or other scheme is no link to act on. Document citations stay
// out: they have no URL, retrieval reads the documents again.
func earlierSourcesNote(messages []chat.Message) string {
	var cited, rest []string
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		// Most rows hold no web source: skip decoding their snippets.
		if m.Role != chat.RoleAssistant || !bytes.Contains(m.Citations, []byte(`"url"`)) {
			continue
		}
		var cites []struct {
			URL   string `json:"url"`
			Index int    `json:"index"`
		}
		if err := json.Unmarshal(m.Citations, &cites); err != nil {
			continue
		}
		marked := map[int]bool{}
		for _, g := range citedMarker.FindAllStringSubmatchIndex(m.Content, -1) {
			if markerStartsLink(m.Content, g[1]) {
				continue
			}
			if n, err := strconv.Atoi(m.Content[g[2]:g[3]]); err == nil {
				marked[n] = true
			}
		}
		for _, c := range cites {
			if marked[c.Index] {
				cited = append(cited, c.URL)
			} else {
				rest = append(rest, c.URL)
			}
		}
	}
	seen := map[string]bool{}
	var lines []string
	for _, raw := range append(cited, rest...) {
		if len(lines) == maxEarlierSources {
			break
		}
		link, key := replayableURL(raw)
		if link == "" || seen[key] {
			continue
		}
		seen[key] = true
		lines = append(lines, "- "+link)
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n[Links behind earlier answers in this thread, the ones they cited first, for the ids and pages they name. They are not numbered sources of this turn: never cite them as [n].\n" +
		strings.Join(lines, "\n") + "]"
}

// replayableURL is raw re-encoded (spaces and brackets escaped) and its key
// for spotting the same link spelled apart (host case, fragment, trailing
// slash); "" for anything but a short absolute http(s) URL.
func replayableURL(raw string) (link, key string) {
	if len(raw) > maxEarlierSourceBytes {
		return "", ""
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", ""
	}
	u.Host = strings.ToLower(u.Host)
	// A raw query keeps its spaces: escaped too, so no sentence rides along.
	link = strings.NewReplacer("[", "%5B", "]", "%5D", " ", "%20").Replace(u.String())
	u.Fragment, u.RawFragment = "", ""
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	return link, u.String()
}

// incognitoSystemPrompt is the system prompt for a tool-free incognito turn. Unlike
// loomSystemPrompt it grants NO tools and explicitly forbids tool/search/file calls,
// so a tool-eager model (one whose inline tool-call markup is stripped from the
// content) answers directly instead of emitting a call that would be recovered
// and stripped — leaving an empty reply on the no-tool incognito path.
const incognitoSystemPrompt = "You are Loom in an incognito conversation. " + proseStyle + " " + diagramStyle + " You have NO tools in this conversation: do not search the web, browse or fetch URLs, look up past conversations, generate images or create files, and never emit a tool call of any kind. Answer directly from your own knowledge. If you do not know something, or it may be out of date or beyond your knowledge, say so plainly instead of claiming to look it up or guessing."

// incognitoDirectAnswerNudge is appended as a final user turn when the first
// incognito attempt comes back empty because the model tried to call a tool anyway
// (its inline markup was stripped). It forces a direct, tool-free answer.
const incognitoDirectAnswerNudge = "Answer my previous message directly now, in prose, using only your own knowledge. Do not call, attempt, or describe any tool, search, browse, or file operation."

func incognitoSystemPromptForUser(user auth.User, now time.Time) string {
	dateLine := "\nCurrent date: " + now.Format("Monday, 2006-01-02") + " (" + now.Location().String() + "). Treat it as today for time-relative requests; never assume an earlier year."
	return incognitoSystemPrompt + languageDirective(user) + dateLine
}

// BuildIncognitoHistory assembles the model history for an incognito turn: the
// tool-free incognito system prompt, the client-supplied prior turns, then the new
// user message. It reads no persisted memory or context (mirroring the "not added to
// memory" promise on the read side too). timezone is the user's IANA zone, as
// RunConfig.Timezone.
func BuildIncognitoHistory(user auth.User, timezone string, messages []chat.Message, newUserMessage chat.Message) []llm.Message {
	now := time.Now().In(zoneLocation(timezone))
	return buildHistory(incognitoSystemPromptForUser(user, now), messages, newUserMessage, nil)
}

// ShouldGenerateThreadTitle reports whether a thread still carries the title it
// was created with, so the turn should name it.
func ShouldGenerateThreadTitle(currentTitle, firstPrompt string) bool {
	if currentTitle == chat.DefaultThreadTitle {
		return true
	}
	// Both forms of a prompt-derived title count as untitled: threads created
	// since titles are capitalized on write hold the capitalized one, older rows
	// (and any the backfill migration could not touch, e.g. an accented first
	// letter) still hold the verbatim one. Matching only these two exact strings
	// rather than comparing case-insensitively keeps a deliberate rename that
	// differs from the prompt in case alone — "WHY IS THE SKY BLUE?" — safe from
	// being overwritten by a generated title.
	normalized := chat.NormalizeThreadTitle(firstPrompt)
	return currentTitle == normalized || currentTitle == chat.CapitalizeThreadTitle(normalized)
}

// ShouldNameRunThread reports whether the turn answering a message in a
// scheduled run's thread should name it. A reply turns the run's thread into
// the user's own, so it gets a title from that ask like a new thread, for as
// long as it carries the title the run gave it: once named, or renamed by the
// user, the title differs and is kept. A title call that failed is thereby
// retried on the next reply. The run's title is the schedule's name as
// CreateThread stores it, the default title for a name that normalizes to
// nothing.
func ShouldNameRunThread(thread chat.Thread, scheduleName string) bool {
	if thread.ScheduleID == nil {
		return false
	}
	runTitle := chat.CapitalizeThreadTitle(chat.NormalizeThreadTitle(scheduleName))
	if runTitle == "" {
		runTitle = chat.DefaultThreadTitle
	}
	return thread.Title == runTitle
}

// systemPromptForUser ends in the date only, never the time: the line sits
// ahead of every block, so a value changing each turn would cost the cached
// prompt prefix. The time a scheduled run needs is in its own block.
func systemPromptForUser(user auth.User, now time.Time) string {
	dateLine := "\nCurrent date: " + now.Format("Monday, 2006-01-02") + " (" + now.Location().String() + "). Treat it as today for time-relative requests and search queries; never assume an earlier year."
	return loomSystemPrompt + languageDirective(user) + dateLine
}

// languageDirective builds the answer-language line appended to the chat and
// incognito system prompts. A pinned profile language (en/de) is the default, but
// it yields to an explicit in-message request or a message written in another
// language — so a per-turn "answer in X" always wins over the profile. An
// empty/unset value pins nothing and simply tracks the user's own language (see
// auth.User.ResponseLanguageName).
func languageDirective(user auth.User) string {
	name := user.ResponseLanguageName()
	if name == "" {
		return "\nAnswer in the language the user writes in."
	}
	return "\nAnswer in " + name + ". If the user asks for a different language, or writes their message in a different language, reply in that language instead."
}
