package llm

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestClassifyImageIntent_multilingualEval is the model-backed proof that the
// semantic gate routes image intent by MEANING across languages — the property
// the old English/German keyword lists could not guarantee. It hits a real
// OpenAI-compatible endpoint, so it is skipped unless LOOM_IMAGE_INTENT_EVAL_BASEURL
// is set (CI has no model). Run it against a live backend with:
//
//	LOOM_IMAGE_INTENT_EVAL_BASEURL=http://localhost:1234/v1 \
//	LOOM_IMAGE_INTENT_EVAL_APIKEY=... \
//	go test ./internal/llm/ -run multilingualEval -v
//
// Each case pins the (message, attached, threadHasImage) inputs to an expected
// action. Cases are common-case, not exhaustive; a single failure flags a prompt
// regression to investigate, not a hard contract on every phrasing.
func TestClassifyImageIntent_multilingualEval(t *testing.T) {
	baseURL := os.Getenv("LOOM_IMAGE_INTENT_EVAL_BASEURL")
	if baseURL == "" {
		t.Skip("set LOOM_IMAGE_INTENT_EVAL_BASEURL to run the live multilingual eval")
	}
	c := mustClient(t, Config{BaseURL: baseURL, APIKey: os.Getenv("LOOM_IMAGE_INTENT_EVAL_APIKEY"), Timeout: 30 * time.Second}, nil)

	cases := []struct {
		msg          string
		attached     bool
		threadHasImg bool
		wantAction   ImageIntentAction
		wantText     *bool // nil = don't assert needs_text
	}{
		// --- create, across languages ---
		{msg: "draw a red fox in the snow", wantAction: ImageIntentCreate},
		{msg: "zeichne mir ein Bild von einem Fuchs", wantAction: ImageIntentCreate},
		{msg: "dessine-moi une affiche retro pour un festival", wantAction: ImageIntentCreate},
		{msg: "genera un'immagine di un gatto astronauta", wantAction: ImageIntentCreate},
		// --- create + typography (needs_text), across languages ---
		{msg: "create a logo for a bakery called 'Sonne'", wantAction: ImageIntentCreate, wantText: boolPtr(true)},
		{msg: "erstelle ein Plakat mit der Aufschrift 'Sommerfest'", wantAction: ImageIntentCreate, wantText: boolPtr(true)},
		// --- edit follow-up (prior image in thread) ---
		{msg: "make it bigger", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "mach es cyberpunk", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "rends-le plus lumineux", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "rendilo un acquerello", threadHasImg: true, wantAction: ImageIntentEdit},
		// --- coding / writing / data: must NOT route (the false positives the lexicon fought) ---
		{msg: "make the font bigger", threadHasImg: true, wantAction: ImageIntentNone},
		{msg: "mach die Schrift grösser in meinem CSS", threadHasImg: true, wantAction: ImageIntentNone},
		{msg: "render the JSON in this response as a table", wantAction: ImageIntentNone},
		{msg: "wandle das in CSV um", wantAction: ImageIntentNone},
		{msg: "write me a short summary of this article", wantAction: ImageIntentNone},
		{msg: "schreib mir eine E-Mail an das Team", wantAction: ImageIntentNone},
		// --- a correction of the answer, with an image in the thread: not an edit
		// (phrasings the prompt does not quote) ---
		{msg: "nope, that was the evening ride, not the morning one", threadHasImg: true, wantAction: ImageIntentNone},
		{msg: "Falsch, ich hatte vorher kaum geschlafen", threadHasImg: true, wantAction: ImageIntentNone},
		// --- a chart of data is code, not an image model's job ---
		{msg: "show my monthly distance as a bar chart", wantAction: ImageIntentNone},
		{msg: "mach aus dem Diagramm ein Liniendiagramm", threadHasImg: true, wantAction: ImageIntentNone},
		// --- a structure diagram is answer text the chat writes, not an image ---
		{msg: "erzeuge eine Mindmap mit den Themen aus dem Workshop-Thread", wantAction: ImageIntentNone},
		{msg: "zeichne ein Flussdiagramm vom Bestellprozess", wantAction: ImageIntentNone},
		{msg: "draw a sequence diagram of the login flow", wantAction: ImageIntentNone},
		{msg: "make an org chart of the club's teams", wantAction: ImageIntentNone},
		// --- an illustration with text stays an image ---
		{msg: "mach ein Poster fürs Sommerfest", wantAction: ImageIntentCreate},
		{msg: "create an infographic about recycling for the school hallway", wantAction: ImageIntentCreate},
		// --- looking at or looking up a place is not an image ---
		{msg: "Can you visit bay harbor (where dexter lived)? not the appartment but maybe the area?", wantAction: ImageIntentNone}, //nolint:misspell // the message as it was typed
		{msg: "what does the area around the old port of Marseille look like?", wantAction: ImageIntentNone},
		{msg: "schau dir mal das Quartier Lorraine in Bern an", wantAction: ImageIntentNone},
		{msg: "tell me about the neighbourhood where the show was filmed", wantAction: ImageIntentNone},
		// --- the same place, asked for as a picture, stays an image ---
		{msg: "mal mir Bay Harbor bei Sonnenuntergang", wantAction: ImageIntentCreate},
		{msg: "draw the waterfront of Bay Harbor at dusk", wantAction: ImageIntentCreate},
		// --- the doubt rule spares an edit of a present picture and a prompt-style request ---
		{msg: "now in winter", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "etwas wärmer", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "wie würde das in Blau aussehen?", threadHasImg: true, wantAction: ImageIntentEdit},
		{msg: "an old lighthouse in a storm, oil painting, dramatic light", wantAction: ImageIntentCreate},
		{msg: "show me what Bern would look like as a cyberpunk city", wantAction: ImageIntentCreate},
		// --- a making verb without a picture is not an image ---
		{msg: "design a REST API for the shop", wantAction: ImageIntentNone},
		{msg: "generate a list of test names for this function", wantAction: ImageIntentNone},
		{msg: "illustrate the difference with an example", wantAction: ImageIntentNone},
		// --- a question about a place, with a picture in the thread: not an edit ---
		{msg: "where exactly is that harbour?", threadHasImg: true, wantAction: ImageIntentNone},
	}

	for _, tc := range cases {
		t.Run(tc.msg, func(t *testing.T) {
			intent, err := c.ClassifyImageIntent(context.Background(), tc.msg, tc.attached, tc.threadHasImg)
			if err != nil {
				t.Fatalf("ClassifyImageIntent(%q) error = %v", tc.msg, err)
			}
			if intent.Action != tc.wantAction {
				t.Errorf("ClassifyImageIntent(%q) action = %q, want %q (full: %+v)", tc.msg, intent.Action, tc.wantAction, intent)
			}
			if tc.wantText != nil && intent.NeedsText != *tc.wantText {
				t.Errorf("ClassifyImageIntent(%q) needs_text = %v, want %v", tc.msg, intent.NeedsText, *tc.wantText)
			}
		})
	}
}

func boolPtr(b bool) *bool { return &b }
