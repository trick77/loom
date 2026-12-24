// Package inference holds the per-call metadata that rides the request context
// and the structured log lines every model call emits.
//
// It exists so the non-chat model clients — rag.EmbedClient (embeddings) and
// imagegen.FalClient (image generation) — can log with the same message and the
// same attribution attrs as the chat client without importing package llm
// (which they deliberately do not depend on). One ctx key, one log shape:
// the messages "llm inference completed" / "llm inference failed" cover every
// model call in the app, so a single grep accounts for all of them.
//
// Prompts and inputs are never logged here, by design — only the metadata,
// timing, token counts and per-call shape attrs the caller passes in.
package inference

import (
	"context"
	"log/slog"
	"time"

	"github.com/trick77/ship/kit/logging"
)

type metadataKey struct{}

// Metadata describes the request a model call belongs to. Anything set here
// shows up on the call's log line; the llm-specific fields additionally steer
// how the chat request is built.
type Metadata struct {
	UserID   string
	Username string
	ThreadID string
	Purpose  string
	Round    int
	// LeastReasoning asks for the least reasoning the model allows instead of
	// its balanced level. Set on a retry of a turn that spent its whole budget
	// reasoning: the same request again would run out the same way.
	LeastReasoning bool
	// MaxCompletionTokens overrides the turn's completion-token cap when > 0. The
	// forced-final answer sets a larger budget than the default chat cap so a
	// synthesis over many gathered sources has room to complete.
	MaxCompletionTokens int
	// Deep runs the turn on the deployment's deep model at its thorough
	// reasoning level, when one is configured: the user picked "think
	// longer" for the thread. Only the turn's own rounds read it; the short
	// gates a turn waits on stay on their model.
	Deep bool
	// Incognito marks an ephemeral turn whose content must never be written to
	// disk. It suppresses the dev-only response-body log (see
	// llm.wrapResponseLogger) so an incognito transcript leaves no trace even when
	// response logging is on.
	Incognito bool
}

// WithMetadata attaches metadata to a context for tracking inference calls.
func WithMetadata(ctx context.Context, metadata Metadata) context.Context {
	return context.WithValue(ctx, metadataKey{}, metadata)
}

// MetadataFromContext retrieves metadata from a context, returning a zero Metadata
// if none is attached.
func MetadataFromContext(ctx context.Context) Metadata {
	metadata, _ := ctx.Value(metadataKey{}).(Metadata)
	return metadata
}

// WithAttribution fills in the user/thread attribution a model call logs
// under, without disturbing anything already on the context. A chat turn
// attributes itself up front (see httpapi's handleStreamMessage), so this is
// for the model calls that reach a client from somewhere else: the detached
// ingest goroutine, which runs on a context carrying no metadata at all, and
// the image tool, whose dispatch context is not one of the attributed chat
// contexts. Existing values win, so a caller that already set a purpose or a
// round keeps it.
func WithAttribution(ctx context.Context, userID, username, threadID string) context.Context {
	metadata := MetadataFromContext(ctx)
	if metadata.UserID == "" {
		metadata.UserID = userID
	}
	if metadata.Username == "" {
		metadata.Username = username
	}
	if metadata.ThreadID == "" {
		metadata.ThreadID = threadID
	}
	return WithMetadata(ctx, metadata)
}

// WithPurpose re-tags the context's metadata for a specific call, keeping the
// user/thread attribution already on it. Used where one request makes model
// calls of several kinds (e.g. a chat turn that also embeds a RAG query).
func WithPurpose(ctx context.Context, purpose string) context.Context {
	metadata := MetadataFromContext(ctx)
	metadata.Purpose = purpose
	return WithMetadata(ctx, metadata)
}

// WithDefaultPurpose tags the call only when the caller has not already chosen a
// more specific purpose. Model clients use it so their log line always carries a
// purpose, even from a call path that attached no metadata at all.
func WithDefaultPurpose(ctx context.Context, purpose string) context.Context {
	if MetadataFromContext(ctx).Purpose != "" {
		return ctx
	}
	return WithPurpose(ctx, purpose)
}

// LogCompleted emits the success line for one model call. extra carries the
// per-client attrs (token usage, finish reason, stream progress, image size…).
func LogCompleted(ctx context.Context, model string, duration time.Duration, extra ...slog.Attr) {
	attrs := append(BaseAttrs(ctx, model, duration), extra...)
	slog.LogAttrs(ctx, slog.LevelInfo, "llm inference completed", attrs...)
}

// LogFailed emits the failure line for one model call. Every model client logs
// through here on every error path, so a call that never completes still leaves
// exactly one accounted-for line.
func LogFailed(ctx context.Context, model string, duration time.Duration, err error, extra ...slog.Attr) {
	attrs := BaseAttrs(ctx, model, duration)
	attrs = append(attrs, logging.Err(err))
	if cause := context.Cause(ctx); cause != nil {
		attrs = append(attrs, slog.String("cancel_cause", cause.Error()))
	}
	attrs = append(attrs, extra...)
	slog.LogAttrs(ctx, slog.LevelError, "llm inference failed", attrs...)
}

// BaseAttrs builds the attrs shared by every model call: what was called, how
// long it took, and who it was for.
func BaseAttrs(ctx context.Context, model string, duration time.Duration) []slog.Attr {
	metadata := MetadataFromContext(ctx)
	attrs := []slog.Attr{
		slog.String("model", model),
		slog.Duration("duration", duration),
	}
	if metadata.UserID != "" {
		attrs = append(attrs, slog.String("user_id", metadata.UserID))
	}
	if metadata.Username != "" {
		attrs = append(attrs, slog.String("user", metadata.Username))
	}
	if metadata.ThreadID != "" {
		attrs = append(attrs, slog.String("thread_id", metadata.ThreadID))
	}
	if metadata.Purpose != "" {
		attrs = append(attrs, slog.String("purpose", metadata.Purpose))
	}
	if metadata.Round != 0 {
		attrs = append(attrs, slog.Int("round", metadata.Round))
	}
	return attrs
}
