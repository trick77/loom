package turn

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/ideas"
	"github.com/trick77/ship/kit/logging"
)

// maxPastedTextsBytes caps the serialized paste-blocks column. The block text is
// render-only (also folded into content, which the store already caps), so an
// oversized or forged payload is simply dropped rather than failing the send —
// the message still persists, just without the collapsed chips.
const maxPastedTextsBytes = 2 << 20 // 2 MiB

// MarshalPastedTexts serializes the composer's collapsed paste blocks for storage
// on the message. Returns "[]" when there are none, or when the payload exceeds
// the cap (best-effort, render-only).
func MarshalPastedTexts(blocks []chat.MessagePastedText) json.RawMessage {
	if len(blocks) == 0 {
		return json.RawMessage("[]")
	}
	blocks = slices.Clone(blocks)
	for i := range blocks {
		if !blocks[i].Outside {
			// Only an idea's passage names its idea.
			blocks[i].IdeaID, blocks[i].IdeaTitle, blocks[i].Source = "", "", ""
			continue
		}
		// The labels are render-only: one short line each; the id is an id.
		blocks[i].Source = labelLine(blocks[i].Source)
		blocks[i].IdeaTitle = labelLine(blocks[i].IdeaTitle)
		if len(blocks[i].IdeaID) > maxPastedIdeaIDBytes {
			blocks[i].IdeaID = ""
		}
	}
	// The blocks are folded into the content, which the store caps far below
	// this: only a forged payload is this big, and it loses its chips.
	raw, err := json.Marshal(blocks)
	if err != nil || len(raw) > maxPastedTextsBytes {
		return json.RawMessage("[]")
	}
	return raw
}

// maxPastedIdeaIDBytes bounds an idea id on a pasted block (ids are short).
const maxPastedIdeaIDBytes = 64

// maxPastedSourceRunes caps a pasted block's labels (a thread or idea title).
const maxPastedSourceRunes = 200

// labelLine is a label cleaned like an idea's title: one line, no control
// or bidi characters, at most maxPastedSourceRunes.
func labelLine(s string) string {
	return ideas.CleanLine(s, maxPastedSourceRunes)
}

// ResolveSentAttachments turns the image-artifact and document ids a user sent
// with a message into the persisted MessageAttachment list, so the sent previews
// survive a reload.
//
// Every id is resolved through the user-scoped stores, so a forged id pointing at
// another user's artifact or document can never attach. Documents must also fall
// in the thread's scope (private to this chat, or in its project). Ids that do
// not resolve or are out of scope are skipped — best-effort, mirroring
// documentInlineContext — rather than failing the send. Returns a JSON array,
// "[]" when nothing resolved.
//
// images, when non-nil, is the batch lookup the caller already made for the
// same ids (the vision path resolves them first); nil looks them up here.
func (s *Engine) ResolveSentAttachments(ctx context.Context, userID string, thread chat.Thread, imageIDs, documentIDs []string, images map[string]artifact.Artifact) json.RawMessage {
	attachments := make([]chat.MessageAttachment, 0, len(imageIDs)+len(documentIDs))

	if s.artifacts != nil && len(imageIDs) > 0 {
		found := images
		if found == nil {
			// One user-scoped batch lookup; unknown ids are absent from the map.
			var err error
			found, err = s.artifacts.GetMany(ctx, userID, imageIDs)
			if err != nil {
				slog.Warn("sent image attachment lookup failed", logging.Err(err))
				found = nil
			}
		}
		seen := make(map[string]bool)
		for _, id := range imageIDs {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			art, ok := found[id]
			if !ok || art.Deleted {
				slog.Warn("sent image attachment not found", "artifact_id", id)
				continue
			}
			attachments = append(attachments, chat.MessageAttachment{
				Kind:         chat.AttachmentKindImage,
				ArtifactID:   art.ID,
				Filename:     art.DisplayFilename,
				MIMEType:     art.MIMEType,
				SizeBytes:    art.SizeBytes,
				DownloadURL:  art.DownloadURL,
				ThumbnailURL: art.ThumbnailURL,
			})
		}
	}

	if s.documents != nil {
		seen := make(map[string]bool)
		for _, id := range documentIDs {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			doc, ok, err := s.documents.Get(ctx, userID, id)
			if err != nil {
				slog.Warn("sent document attachment lookup failed", "document_id", id, logging.Err(err))
				continue
			}
			if !ok || !documentInThreadScope(doc.ProjectID, doc.ThreadID, thread) {
				slog.Warn("sent document attachment out of scope", "document_id", id, "thread_id", thread.ID)
				continue
			}
			attachments = append(attachments, chat.MessageAttachment{
				Kind:       chat.AttachmentKindDocument,
				DocumentID: doc.ID,
				Filename:   doc.Filename,
				MIMEType:   doc.MIME,
				SizeBytes:  doc.SizeBytes,
			})
		}
	}

	if len(attachments) == 0 {
		return json.RawMessage("[]")
	}
	encoded, err := json.Marshal(attachments)
	if err != nil {
		slog.Warn("encode sent attachments failed", logging.Err(err))
		return json.RawMessage("[]")
	}
	return encoded
}
