package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/sse"
)

// incognitoThreadID is the synthetic id used for the ephemeral incognito thread.
// It is never written to the store — it exists only to satisfy the inference
// metadata and the SSE payload shapes the client already understands.
const incognitoThreadID = "incognito"

// handleIncognitoStreamMessage answers a single ephemeral turn and persists
// NOTHING: no threads/messages/artifacts rows, no usage accounting, and no user
// or project memory — neither read nor written. The client owns the transcript
// and replays it as History on every turn (the server has nothing to reload).
//
// It is deliberately a stripped-down sibling of handleStreamMessage: no
// GetThread/ListMessages/AddMessage*, no title generation, no attachments, no
// RAG/knowledge, no memory refresh. Tools are disabled entirely (see
// turn.Engine.RunIncognitoTurn) so no tool can write to the DB or disk.
func (s *server) handleIncognitoStreamMessage(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(w, r)
	if !ok {
		return
	}
	if s.llm == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "llm is not configured")
		return
	}
	var body incognitoStreamRequest
	if err := decodeJSONBodyLimit(w, r, &body, maxStreamBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(body.Content) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "message content is required")
		return
	}
	if len(body.Content) > chat.MaxMessageContentLength {
		httpx.WriteError(w, http.StatusBadRequest, "message content is too long")
		return
	}
	// The whole transcript is client-supplied every turn; bound it so a caller can't
	// force an unboundedly large prompt build. The model context window is the real
	// ceiling — this is a coarse guard well above any legitimate incognito session.
	if incognitoHistoryTooLarge(body.History) {
		httpx.WriteError(w, http.StatusBadRequest, "conversation is too long")
		return
	}
	if body.ChatSlot != "" && !s.hasChatSlot(body.ChatSlot) {
		httpx.WriteError(w, http.StatusBadRequest, "unknown chat slot")
		return
	}

	// Incognito reads no saved memory or context (matching "not added to memory" on
	// the read side too) and uses a tool-free system prompt so a tool-eager model
	// answers directly instead of emitting a stripped-to-empty inline tool call.
	priorMessages := incognitoPriorMessages(body.History)
	userMessage := chat.Message{Role: chat.RoleUser, Content: body.Content}
	// This request's own zone, else the kept one. Incognito keeps nothing, so
	// the zone is read, never written.
	zone := user.Timezone
	if tz, ok := requestTimezone(r); ok {
		zone = tz
	}
	history := turn.BuildIncognitoHistory(user, zone, priorMessages, userMessage)

	streamCtx, cancelStream := context.WithCancelCause(r.Context())
	defer cancelStream(nil)
	turnStart := time.Now()

	stream, err := sse.Open(w)
	if err != nil {
		sseOpenFailed(w, r, err)
		return
	}
	// Closed last: the recovery below still sends its error event.
	defer stream.Close()
	defer recoverToStream(stream, r)
	stream.Heartbeat(streamHeartbeatInterval)

	inference := llm.InferenceMetadata{UserID: user.ID, Username: user.Username, ThreadID: incognitoThreadID, Incognito: true,
		Deep: body.ChatSlot == llm.SlotDeep}
	titles := turn.NewReasoningTitleTracker(streamCtx, s.llm, stream, inference, user.ResponseLanguageName())
	defer titles.Wait()

	assistantResult, err := s.engine.RunIncognitoTurn(streamCtx, turn.IncognitoConfig{Stream: stream, Titles: titles, Inference: inference}, history)
	if err != nil {
		if turn.StreamCanceled(streamCtx, err) {
			cancelSource, cancelReason := streamCancelDetails(streamCtx)
			slog.Info("incognito stream canceled",
				"cancel_source", cancelSource,
				"reason", cancelReason,
				logging.Err(err),
				"content_bytes", len(assistantResult.Content),
				"reasoning_bytes", len(assistantResult.ReasoningContent))
			return
		}
		message := turn.StreamFailureMessage(err, assistantResult, "incognito", incognitoThreadID)
		_ = stream.SendJSON("error", map[string]string{"error": message})
		return
	}

	assistantContent := assistantResult.Content
	if strings.TrimSpace(assistantContent) == "" {
		slog.Warn("empty incognito assistant response",
			"content_bytes", len(assistantResult.Content),
			"reasoning_bytes", len(assistantResult.ReasoningContent))
		_ = stream.SendJSON("error", map[string]string{"error": "empty assistant response"})
		return
	}

	// Ensure background reasoning titles land before the trace/blocks are emitted,
	// mirroring the persisted path — but here the "message" is assembled in memory
	// and never stored.
	titles.Wait()
	titles.MergeInto(assistantResult.ActivityTrace)
	titles.MergeIntoBlocks(assistantResult.Blocks)

	activityTraceJSON, contentBlocksJSON := turn.MarshalTurnJSON(incognitoThreadID, assistantResult.ActivityTrace, assistantResult.Blocks)

	assistantMessage := chat.Message{
		ID:            "incognito-assistant",
		ThreadID:      incognitoThreadID,
		Role:          chat.RoleAssistant,
		Content:       assistantContent,
		ToolCalls:     json.RawMessage("[]"),
		Citations:     json.RawMessage("[]"),
		Artifacts:     json.RawMessage("[]"),
		Attachments:   json.RawMessage("[]"),
		ActivityTrace: activityTraceJSON,
		ContentBlocks: contentBlocksJSON,
		CreatedAt:     time.Now(),
	}
	// Incognito carries no token accounting, but the turn's cost is on the
	// stream result and the bubble shows the thread's running total from it.
	applyMessageMetrics(&assistantMessage, turn.MessageMetricsWithCost(assistantResult.StreamResult, llm.TokenUsage{}, time.Since(turnStart), assistantResult.CostNanoUSD, assistantResult.CostPriced))
	if err := stream.SendJSON("assistant_message", assistantMessage); err != nil {
		return
	}
	_ = stream.SendJSON("done", struct{}{})
}

// maxIncognitoHistoryBytes caps the combined size of the client-supplied prior
// turns. It is intentionally generous — dozens of full-length messages — since the
// real limit is the model's context window; this only rejects pathological input.
const maxIncognitoHistoryBytes = 40 * chat.MaxMessageContentLength

func incognitoHistoryTooLarge(history []incognitoHistoryEntry) bool {
	total := 0
	for _, entry := range history {
		total += len(entry.Content)
		if total > maxIncognitoHistoryBytes {
			return true
		}
	}
	return false
}

// incognitoPriorMessages converts the client-supplied history into the store's
// Message shape for buildLLMHistory. Only user/assistant turns are kept; anything
// else (e.g. a stray tool role) is dropped.
func incognitoPriorMessages(history []incognitoHistoryEntry) []chat.Message {
	messages := make([]chat.Message, 0, len(history))
	for _, entry := range history {
		role := chat.Role(entry.Role)
		if role != chat.RoleUser && role != chat.RoleAssistant {
			continue
		}
		message := chat.Message{Role: role, Content: entry.Content}
		if role == chat.RoleAssistant && entry.Model != "" {
			message.Model = &entry.Model
		}
		messages = append(messages, message)
	}
	return messages
}

// applyMessageMetrics copies the turn's per-message stats onto an in-memory
// message so the incognito assistant bubble shows the same model/token/duration
// footer as a persisted one, without ever touching the store.
func applyMessageMetrics(message *chat.Message, metrics chat.MessageTokenUsage) {
	message.ReasoningContent = metrics.ReasoningContent
	message.Model = metrics.Model
	message.ReasoningEffort = metrics.ReasoningEffort
	message.DurationMs = metrics.DurationMs
	message.PromptTokens = metrics.PromptTokens
	message.CompletionTokens = metrics.CompletionTokens
	message.TotalTokens = metrics.TotalTokens
	message.CachedTokens = metrics.CachedTokens
	message.ReasoningTokens = metrics.ReasoningTokens
	message.ContextTokens = metrics.ContextTokens
	message.CostNanoUSD = metrics.CostNanoUSD
}
