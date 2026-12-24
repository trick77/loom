package turn

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/ship/kit/logging"
)

// imageRouting is this turn's image decision, derived from the semantic intent
// gate (llm.ClassifyImageIntent) instead of the former English/German keyword
// lists. Because the gate reads the user's own words in any language, routing is
// language-agnostic — a German, French, or Italian request routes the same as an
// English one.
type imageRouting struct {
	// generate routes the turn to the image tool: a create request, or an edit
	// with a source image available. Was the imageArtifactRequired bool.
	generate bool
	// reuseSource silently reuses the conversation's most recent image as the
	// model's vision input for a follow-up edit ("make it cyberpunk") when the
	// user attached nothing this turn. Was isImageEditFollowUp.
	reuseSource bool
	// sourceID is that image's artifact id when reuseSource is set: found once
	// by classifyImageTurn, so the turn never scans the thread twice.
	sourceID string
	// sourceModel is the model that made that image: the edit goes to it.
	sourceModel string
	// typography asks for the server's text-capable image model (the
	// text_heavy argument) for logo/text work, from the gate's NeedsText.
	typography bool
}

// defaultTurnGateTimeout bounds the small helper calls a turn blocks on before the
// answer can start: the image-intent gate and the drift classifier. Both are
// 32-64 token routing decisions, and both are fail-safe, so giving up is strictly
// better than making the user wait — a degraded endpoint was observed taking 78s
// on an image_intent call (prompt 99% cache-hit, so it was queueing, not work),
// and nothing bounded it: the turn context has no deadline (see the stream
// handler) and the client only applies its timeout on the streaming path.
//
// Config.TurnGateTimeout overrides it; tests shorten it there.
const defaultTurnGateTimeout = 30 * time.Second

// gateTimeout is the configured turn gate timeout, or the default.
func (s *Engine) gateTimeout() time.Duration {
	if s.turnGateTimeout > 0 {
		return s.turnGateTimeout
	}
	return defaultTurnGateTimeout
}

// classifyImageTurn decides how this turn routes to image generation/editing. It
// short-circuits (no LLM call) when image tooling is not configured or the turn
// carries no text, then asks the semantic gate and maps its answer with
// imageRoutingFor. The gate is fail-safe (ImageIntentNone on any error), so a
// classification failure — including the gate timeout expiring — degrades to
// the normal, non-image path instead of holding up the answer. inf attributes
// the gate call to the turn's user and thread.
func (s *Engine) classifyImageTurn(ctx context.Context, inf llm.InferenceMetadata, content string, hasAttachedImage bool, priorMessages []chat.Message) imageRouting {
	if !s.imageToolAvailable(inf.UserID) {
		return imageRouting{}
	}
	// An empty message never routes to the image tool (matching the old
	// token-count guard): a bare attachment with no instruction has nothing to do.
	if strings.TrimSpace(content) == "" {
		return imageRouting{}
	}
	sourceID, sourceModel := latestGeneratedImage(priorMessages)
	threadHasImage := sourceID != ""
	threadID := inf.ThreadID
	meta := gateInference(inf, "image_intent")
	timeout := s.gateTimeout()
	gateCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	intent, err := s.llm.ClassifyImageIntent(llm.WithInferenceMetadata(gateCtx, meta), content, hasAttachedImage, threadHasImage)
	if err != nil {
		// Log the deadline case distinctly: it means an image request was silently
		// answered as text, which looks like a routing bug from the outside.
		if errors.Is(gateCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			slog.Warn("image-intent gate timed out; routing as non-image",
				"thread_id", threadID, "waited", time.Since(started), "timeout", timeout)
		} else {
			slog.Warn("image-intent classification failed; routing as non-image", "thread_id", threadID, logging.Err(err))
		}
	}
	route := imageRoutingFor(intent, hasAttachedImage, threadHasImage)
	if route.reuseSource {
		route.sourceID, route.sourceModel = sourceID, sourceModel
	}
	return route
}

// imageRoutingFor maps a semantic intent plus the two image-presence flags to the
// concrete routing decision. Pure and language-agnostic, so it is unit-tested
// directly; the language understanding it depends on lives in the gate's prompt.
//
//   - create  -> generate a new image (typography follows needs_text).
//   - edit    -> route to the image tool only when a source image exists (the
//     attachment this turn or a prior generated image); reuse the prior image as
//     the edit source only when nothing was attached this turn.
//   - none    -> the normal chat/tool path.
func imageRoutingFor(intent llm.ImageIntent, hasAttachedImage, threadHasImage bool) imageRouting {
	switch intent.Action {
	case llm.ImageIntentCreate:
		return imageRouting{generate: true, typography: intent.NeedsText}
	case llm.ImageIntentEdit:
		hasSource := hasAttachedImage || threadHasImage
		return imageRouting{
			generate:    hasSource,
			reuseSource: !hasAttachedImage && threadHasImage,
			typography:  hasSource && intent.NeedsText,
		}
	default:
		return imageRouting{}
	}
}

// wordTokens lowercases content and splits it into alphanumeric tokens
// (Unicode-aware, so umlauts survive). Used by the typography fallback below,
// which scans the model-authored compiled image prompt.
func wordTokens(content string) []string {
	var tokens []string
	var current strings.Builder
	flush := func() {
		if current.Len() == 0 {
			return
		}
		tokens = append(tokens, current.String())
		current.Reset()
	}
	for _, r := range strings.ToLower(content) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			current.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return tokens
}

func containsAnyToken(tokens []string, set map[string]bool) bool {
	for _, token := range tokens {
		if set[token] {
			return true
		}
	}
	return false
}

// latestImageArtifactID returns the id of the conversation's newest image when
// the image tool made it, else "": the image a follow-up edit ("make it
// cyberpunk") silently reuses as its source, and the gate's "the thread has an
// image" flag. Messages arrive oldest-first (ORDER BY created_at ASC), so the
// scan runs from the end and stops at the first image.
//
// A chart from run_python or a picture another tool returned is data, not
// artwork: with it counted, the gate saw an image in every analysis thread,
// read a correction of the answer ("it was two hours after lunch") as an
// edit, and the image model painted the sentence into the newest chart.
// Changing a chart is new run_python code. Such an image on top also hides an
// older generated one: "make it hand-drawn" is about the chart in view, and
// redrawing a fox from many turns back would be the wrong picture.
func latestImageArtifactID(messages []chat.Message) string {
	id, _ := latestGeneratedImage(messages)
	return id
}

// latestGeneratedImage is latestImageArtifactID plus the model that made
// the image, as the server reported it.
func latestGeneratedImage(messages []chat.Message) (id, model string) {
	for _, message := range slices.Backward(messages) {
		if chat.IsEmptyJSON(message.Artifacts) {
			continue
		}
		var artifacts []struct {
			ID            string `json:"id"`
			MIMEType      string `json:"mimeType"`
			SnakeMIMEType string `json:"mime_type"`
			Generated     *bool  `json:"generated"`
			// Model: an image kept before Generated existed (no key) counts
			// when it names its model, as loom's image sidecar always did.
			Model string `json:"model"`
		}
		if err := json.Unmarshal(message.Artifacts, &artifacts); err != nil {
			continue
		}
		for _, item := range slices.Backward(artifacts) {
			if item.ID == "" {
				continue
			}
			if strings.HasPrefix(item.MIMEType, "image/") || strings.HasPrefix(item.SnakeMIMEType, "image/") {
				if (item.Generated != nil && *item.Generated) || (item.Generated == nil && item.Model != "") {
					return item.ID, strings.TrimSpace(item.Model)
				}
				return "", ""
			}
		}
	}
	return "", ""
}
