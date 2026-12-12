package imagegen

import (
	"strings"
	"testing"
)

// The model passes a ratio as the user named it, and the image turn makes one
// call: a spelling the server cannot read costs the whole image.
func TestParseAspectReadsCommonSpellings(t *testing.T) {
	for _, tc := range []struct {
		ratio string
		want  float64
	}{
		{"16:9", 16.0 / 9}, {"16x9", 16.0 / 9}, {"16×9", 16.0 / 9}, {"16/9", 16.0 / 9}, {"2,35:1", 2.35},
	} {
		if got, ok := parseAspect(tc.ratio); !ok || got != tc.want {
			t.Errorf("parseAspect(%q) = %v, %v; want %v", tc.ratio, got, ok, tc.want)
		}
	}
}

func TestNormalizeResolvesAspectRatio(t *testing.T) {
	for _, tc := range []struct {
		ratio        string
		wantW, wantH int
	}{
		{"1:1", 1024, 1024},
		{"16:9", 1024, 576},
		{"9:16", 576, 1024},
		{"3:2", 1024, 688},
		{"21:9", 1024, 432},
		// Past 4:1 the short side would fall under the provider's floor, which
		// raises it and changes the shape unseen: the ratio stops at 4:1.
		{"10:1", 1024, 256},
	} {
		t.Run(tc.ratio, func(t *testing.T) {
			got, err := GenerateRequest{Prompt: "a wide canyon", AspectRatio: tc.ratio}.Normalized()
			if err != nil {
				t.Fatalf("Normalized() error = %v", err)
			}
			if got.Width != tc.wantW || got.Height != tc.wantH {
				t.Fatalf("%s -> %dx%d, want %dx%d", tc.ratio, got.Width, got.Height, tc.wantW, tc.wantH)
			}
		})
	}
}

// Explicit pixels are the escape hatch for "make it exactly 512x512", so they
// must win rather than being overwritten by a ratio the model also guessed at.
func TestNormalizeExplicitSizeBeatsAspectRatio(t *testing.T) {
	got, err := GenerateRequest{Prompt: "x", AspectRatio: "16:9", Width: 512, Height: 512}.Normalized()
	if err != nil {
		t.Fatalf("Normalized() error = %v", err)
	}
	if got.Width != 512 || got.Height != 512 {
		t.Fatalf("got %dx%d, want the explicit 512x512", got.Width, got.Height)
	}
}

// A value that is no ratio is a model mistake, and the error has to show the
// form so the model can correct itself on the retry.
func TestNormalizeRejectsUnreadableAspectRatio(t *testing.T) {
	_, err := GenerateRequest{Prompt: "x", AspectRatio: "wide"}.Normalized()
	if err == nil {
		t.Fatal("Normalized() accepted an aspect ratio that is none")
	}
	for _, want := range []string{"aspect_ratio", "W:H", "16:9"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
}

func TestAspectRatioForSize(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		want string
	}{
		{"exact 16:9 photo", 1920, 1080, "16:9"},
		{"4:3 camera frame", 4032, 3024, "4:3"},
		// A shape outside the common ones is kept, not snapped to the nearest:
		// an edited 3:1 banner came back 16:9.
		{"3:1 banner", 1024, 352, "32:11"},
		{"undecodable falls back to square", 0, 0, "1:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AspectRatioForSize(tc.w, tc.h); got != tc.want {
				t.Fatalf("AspectRatioForSize(%d, %d) = %q, want %q", tc.w, tc.h, got, tc.want)
			}
		})
	}
}

// A partial size must complete from the ratio. Letting the missing side fall back
// to the 1024 square default produced a shape matching neither the request nor the
// ratio: "800 wide, 16:9" came out 800x1024, portrait.
func TestNormalizePartialSizeCompletesFromAspectRatio(t *testing.T) {
	for _, tc := range []struct {
		name         string
		w, h         int
		ratio        string
		wantW, wantH int
	}{
		{"width only", 800, 0, "16:9", 800, 464},
		{"height only", 0, 600, "16:9", 1072, 608},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GenerateRequest{Prompt: "x", Width: tc.w, Height: tc.h, AspectRatio: tc.ratio}.Normalized()
			if err != nil {
				t.Fatalf("Normalized() error = %v", err)
			}
			if got.Width != tc.wantW || got.Height != tc.wantH {
				t.Fatalf("got %dx%d, want %dx%d", got.Width, got.Height, tc.wantW, tc.wantH)
			}
		})
	}
}
