package classifier

import (
	"strings"
	"testing"
)

// Values returns every category value in catalog order, including General.
func Values() []Category {
	out := make([]Category, 0, len(catalog))
	for _, c := range catalog {
		out = append(out, c.cat)
	}
	return out
}

func TestNormalize(t *testing.T) {
	cases := map[string]Category{
		"coding":         Coding,
		"not_a_category": General,
		"Coding":         General, // case-sensitive: only exact lowercase values are valid
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatch(t *testing.T) {
	cases := map[string]Category{
		"\"coding.\"":               Coding, // wrapping quotes, trailing punctuation
		"The category is Coding":    Coding, // surrounding prose, case-insensitive
		"url_lookup":                URLLookup,
		"definitely not a category": General,
		"encoding":                  General, // must not partial-match "coding"
	}
	for in, want := range cases {
		if got := Match(in); got != want {
			t.Errorf("Match(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBlock(t *testing.T) {
	// Unknown values inject nothing.
	if Block("not_a_category") != "" {
		t.Errorf("Block(unknown) = %q, want empty", Block("not_a_category"))
	}
	if Block(string(Coding)) == "" || Block(string(General)) == "" {
		t.Error("a catalog category injects no directive")
	}
	// Both turns that see the training tools carry the heart-rate zone rule.
	for _, c := range []Category{Training, Health} {
		if !strings.HasSuffix(Block(string(c)), hrZoneRule) || !strings.Contains(hrZoneRule, "marks as defaults") {
			t.Errorf("Block(%q) lacks the heart-rate zone rule", c)
		}
	}
}

func TestPromptGuideExcludes(t *testing.T) {
	if guide := PromptGuide(); !strings.Contains(guide, string(Coding)) {
		t.Errorf("PromptGuide() missing category %q", Coding)
	}
	guide := PromptGuide(URLLookup)
	// The excluded category's menu line is withheld for this call only. Probe for
	// the "- value:" line, not the bare value, so a gloss merely mentioning the
	// category by name would not false-positive.
	if strings.Contains(guide, "- "+string(URLLookup)+":") {
		t.Errorf("PromptGuide(URLLookup) must not offer %q", URLLookup)
	}
	// Exclusion is per-call, not a validity change: the category stays valid.
	if !Valid(string(URLLookup)) {
		t.Errorf("Valid(%q) = false, want true (exclusion must not invalidate)", URLLookup)
	}
	for _, c := range Values() {
		if c == URLLookup || c == ImageGeneration {
			continue
		}
		if !strings.Contains(guide, string(c)) {
			t.Errorf("PromptGuide(URLLookup) missing category %q", c)
		}
	}
}

func TestImageGenerationIsHiddenButValid(t *testing.T) {
	// A valid category so a persisted "image_generation" is never coerced away.
	if got := Normalize(string(ImageGeneration)); got != ImageGeneration {
		t.Errorf("Normalize(%q) = %q, want %q", ImageGeneration, got, ImageGeneration)
	}
	// It injects no block — the image path ignores the classifier block anyway.
	if got := Block(string(ImageGeneration)); got != "" {
		t.Errorf("Block(%q) = %q, want empty", ImageGeneration, got)
	}
	// And it is never offered to the classifying model.
	if strings.Contains(PromptGuide(), string(ImageGeneration)) {
		t.Errorf("PromptGuide() must not contain hidden category %q", ImageGeneration)
	}
	// Match never returns a hidden category, even if the reply names it: the model
	// is never shown it, so such a token is a hallucination, not a choice.
	if got := Match(string(ImageGeneration)); got != General {
		t.Errorf("Match(%q) = %q, want General (hidden categories are not matchable)", ImageGeneration, got)
	}
}
