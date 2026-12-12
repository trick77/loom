package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// intentServer stands up a fake chat-completions endpoint that captures the
// request body and replies with the given assistant content.
func intentServer(t *testing.T, reply string, captured *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if captured != nil {
			*captured = string(body)
		}
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": reply},
				"finish_reason": "stop",
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
}

func TestClassifyImageIntent_parsesReplyAndForwardsFlags(t *testing.T) {
	var body string
	srv := intentServer(t, `{"action":"create","needs_text":true}`, &body)
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())

	intent, err := c.ClassifyImageIntent(context.Background(), "erstelle ein Logo fuer eine Baeckerei", false, true)
	if err != nil {
		t.Fatalf("ClassifyImageIntent error = %v", err)
	}
	if intent.Action != ImageIntentCreate || !intent.NeedsText {
		t.Fatalf("intent = %+v, want create + needs_text", intent)
	}
	// The user's own (German) words and both presence flags must reach the model.
	if !strings.Contains(body, "erstelle ein Logo") {
		t.Errorf("request body did not carry the user message: %s", body)
	}
	if !strings.Contains(body, "image_attached_this_turn=false") || !strings.Contains(body, "conversation_already_has_an_image=true") {
		t.Errorf("request body did not carry the presence flags: %s", body)
	}
}

func TestParseImageIntent(t *testing.T) {
	tests := []struct {
		reply string
		want  ImageIntent
	}{
		{"Sure! ```json\n{\"action\":\"edit\"}\n```", ImageIntent{Action: ImageIntentEdit}},
		{`{"action":"CREATE"}`, ImageIntent{Action: ImageIntentCreate}}, // case-insensitive
		{`{"action":"nonsense"}`, ImageIntent{Action: ImageIntentNone}}, // unknown -> none
		{`not json at all`, ImageIntent{Action: ImageIntentNone}},
		// Two objects (echoed example, then the answer): the first BALANCED object is
		// parsed rather than joining both into invalid JSON that drops to none.
		{`{"action":"create","needs_text":true} {"action":"none"}`, ImageIntent{Action: ImageIntentCreate, NeedsText: true}},
		// needs_text on a none reply is dropped (meaningless without an image action).
		{`{"action":"none","needs_text":true}`, ImageIntent{Action: ImageIntentNone}},
	}
	for _, tt := range tests {
		if got := parseImageIntent(tt.reply); got != tt.want {
			t.Errorf("parseImageIntent(%q) = %+v, want %+v", tt.reply, got, tt.want)
		}
	}
}
