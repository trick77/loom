package turn

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn/turntest"
	"github.com/trick77/ship/kit/waittest"
)

// hangingIntentChatClient answers every helper call except the image-intent gate,
// which blocks until its context is done — the degraded-endpoint case that used to
// stall a whole turn (an observed 78s image_intent call on an unbounded context).
type hangingIntentChatClient struct {
	fakeChatClient
	entered chan struct{}
}

func (f *hangingIntentChatClient) ClassifyImageIntent(ctx context.Context, _ string, _, _ bool) (llm.ImageIntent, error) {
	close(f.entered)
	<-ctx.Done()
	return llm.ImageIntent{Action: llm.ImageIntentNone}, ctx.Err()
}

func TestClassifyImageTurnGivesUpOnAStalledGate(t *testing.T) {
	chat := &hangingIntentChatClient{entered: make(chan struct{})}
	s := New(Config{
		LLM:             chat,
		MCP:             turntest.ImageService(t, fakeImageProvider{}, "", ""),
		Artifacts:       fakeArtifactStore{},
		UsersDir:        t.TempDir(),
		TurnGateTimeout: 50 * time.Millisecond,
	})

	done := make(chan imageRouting, 1)
	go func() {
		done <- s.classifyImageTurn(context.Background(), llm.InferenceMetadata{UserID: "user-1", Username: "jan", ThreadID: "thread-1"}, "draw a red fox", false, nil)
	}()

	waittest.Done(t, "the gate call", chat.entered)

	// Well below the default, or an ignored TurnGateTimeout would pass.
	var route imageRouting
	select {
	case route = <-done:
	case <-time.After(defaultTurnGateTimeout - 10*time.Second):
		t.Fatal("classifyImageTurn did not give up on the stalled gate at its configured timeout")
	}
	if route.generate || route.reuseSource || route.typography {
		t.Fatalf("a timed-out gate must route as non-image, got %+v", route)
	}
}
