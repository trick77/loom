package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/trick77/loom/internal/classifier"
)

// The short gates are the calls a turn blocks on, so what they return when the
// endpoint misbehaves IS the product behaviour: every one of them has to
// degrade to a usable value rather than propagate a failure into the turn,
// for an error status and for a well-formed reply with no choices (which the
// endpoint does emit when it drops a request).
func TestShortGatesDegrade(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{name: "upstream error", status: http.StatusInternalServerError, body: `{"error":"boom"}`, wantErr: true},
		{name: "no choices", status: http.StatusOK, body: `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":0,"total_tokens":7}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)
			c := mustClient(t, Config{BaseURL: server.URL}, server.Client())
			ctx := context.Background()
			checkErr := func(gate string, err error) {
				t.Helper()
				if (err != nil) != tc.wantErr {
					t.Fatalf("%s: err = %v, wantErr %v", gate, err, tc.wantErr)
				}
			}

			intent, err := c.ClassifyImageIntent(ctx, "draw a fox", false, false)
			checkErr("image intent", err)
			if intent.Action != ImageIntentNone {
				t.Fatalf("action = %q, want %q — a failed gate must never route to the image tool", intent.Action, ImageIntentNone)
			}
			category, err := c.ClassifyThread(ctx, "how do I sort a slice?")
			checkErr("classify", err)
			if category != string(classifier.General) {
				t.Fatalf("category = %q, want %q", category, classifier.General)
			}
			title, err := c.GenerateThreadTitle(ctx, "hello", "", "")
			checkErr("thread title", err)
			if title != "" {
				t.Fatalf("title = %q, want empty", title)
			}
			reasoning, err := c.GenerateReasoningTitle(ctx, "some reasoning", "")
			checkErr("reasoning title", err)
			if reasoning != "" {
				t.Fatalf("reasoning title = %q, want empty", reasoning)
			}
		})
	}
}
