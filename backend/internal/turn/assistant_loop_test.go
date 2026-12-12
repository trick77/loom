package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/trick77/loom/internal/llm"
)

func TestFallbackImageToolCallBuildsAGenerateImageCall(t *testing.T) {
	call, ok := fallbackImageToolCall(imageToolName, "  Draw Darth Vader grocery shopping in the local deli  ")
	if !ok {
		t.Fatal("fallbackImageToolCall() reported no call for a non-empty prompt")
	}
	if call.Function.Name != imageToolName {
		t.Fatalf("tool name = %q, want %s", call.Function.Name, imageToolName)
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		t.Fatalf("unmarshal arguments: %v", err)
	}
	if args["prompt"] != "Draw Darth Vader grocery shopping in the local deli" {
		t.Fatalf("prompt = %q, want the trimmed user text", args["prompt"])
	}
	// The provider derives the filename from the prompt; sending one here would
	// bypass that and reach the artifact store with characters it cannot keep.
	if _, ok := args["filename"]; ok {
		t.Fatalf("arguments carry a filename: %v", args)
	}
}

func TestKeepInterruptedKeepsEarlierRoundsProse(t *testing.T) {
	b := &blockBuilder{}
	b.addText("Searching first.")
	result := llm.StreamResult{}
	if !b.keepInterrupted(&result, context.Canceled, nil) {
		t.Fatal("keepInterrupted dropped a turn whose earlier round streamed prose")
	}
	if result.Content != "Searching first." {
		t.Fatalf("content = %q, want the earlier round's prose", result.Content)
	}
	if b.keepInterrupted(&llm.StreamResult{}, errors.New("boom"), nil) {
		t.Fatal("keepInterrupted kept a turn that failed rather than being interrupted")
	}
	// A stall is the upstream's failure, not the user's stop: it still has to
	// reach the user as an error unless the stalled round itself streamed text.
	stalled := fmt.Errorf("read: %w", llm.ErrStreamStalled)
	if b.keepInterrupted(&llm.StreamResult{}, stalled, nil) {
		t.Fatal("keepInterrupted turned a stalled round into a finished answer")
	}
}
