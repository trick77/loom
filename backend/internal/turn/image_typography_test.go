package turn

import "testing"

func TestIsTypographyImageRequest(t *testing.T) {
	cases := []struct {
		name   string
		prompt string
		want   bool
	}{
		{"logo noun", "a sleek minimalist logo for a coffee brand", true},
		{"quoted text", "a storefront banner that displays \"GRAND OPENING\"", true},
		{"german schriftzug", "ein eleganter schriftzug fuer eine baeckerei", true},
		{"mind map", "a mind map of the keynote with eight branches", true},
		{"plain animal", "a red fox in deep snow at dawn", false},
		{"contraction apostrophe", "a fox that doesn't like the cold winter", false},
		// A photo prompt that rules text out: in a locked thread text_heavy
		// moves the image off the thread's model.
		{"no text", "a fox at dusk, photorealistic, no text, no watermark", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTypographyImageRequest(tc.prompt); got != tc.want {
				t.Fatalf("isTypographyImageRequest(%q) = %v, want %v", tc.prompt, got, tc.want)
			}
		})
	}
}
