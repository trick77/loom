package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"testing"
)

type recordingProvider struct{ got GenerateRequest }

func (p *recordingProvider) Generate(_ context.Context, req GenerateRequest) (GenerateResult, error) {
	p.got = req
	return GenerateResult{Filename: req.Filename, MIMEType: "image/png", Bytes: []byte("\x89PNG\r\n\x1a\nx"), Provider: "p", Model: req.Model, Width: req.Width, Height: req.Height}, nil
}

func pngOfSize(t *testing.T, w, h int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// An edit keeps its source's proportions: restyling a 16:9 photo must not
// come back square. An explicit shape still wins.
func TestServiceEditKeepsSourceShape(t *testing.T) {
	p := &recordingProvider{}
	svc := NewService(p, "", "")
	wide := []InputImage{{Data: pngOfSize(t, 1920, 1080), MimeType: "image/png"}}
	if _, err := svc.Generate(context.Background(), CallArgs{Prompt: "watercolor", InputImages: wide}); err != nil {
		t.Fatal(err)
	}
	if p.got.AspectRatio != "16:9" || len(p.got.InputImages) != 1 {
		t.Fatalf("request aspect %q, %d input images; want 16:9 and the source", p.got.AspectRatio, len(p.got.InputImages))
	}
	if _, err := svc.Generate(context.Background(), CallArgs{Prompt: "watercolor", InputImages: wide, AspectRatio: "3:4"}); err != nil {
		t.Fatal(err)
	}
	if p.got.AspectRatio != "3:4" {
		t.Fatalf("explicit aspect lost: %q", p.got.AspectRatio)
	}
	// A shape outside the common ones survives an edit: a generated 3:1
	// banner must not come back 16:9.
	banner := []InputImage{{Data: pngOfSize(t, 1024, 352), MimeType: "image/png"}}
	if _, err := svc.Generate(context.Background(), CallArgs{Prompt: "cyberpunk", InputImages: banner}); err != nil {
		t.Fatal(err)
	}
	got, err := p.got.Normalized()
	if err != nil || got.Width != 1024 || got.Height != 352 {
		t.Fatalf("edit of a 1024x352 banner asks for %dx%d (%v), want its shape kept", got.Width, got.Height, err)
	}
}

func TestServicePicksModel(t *testing.T) {
	cases := []struct {
		name      string
		args      CallArgs
		wantModel string
	}{
		{"default", CallArgs{Prompt: "a fox"}, "pro"},
		// A thread's first picture (a FLUX photo) must not keep a later
		// infographic off the model that renders text: it came back garbled.
		{"text wins over locked", CallArgs{Prompt: "a mind map", TextHeavy: true, Model: "pro"}, "max"},
		{"locked wins without text", CallArgs{Prompt: "a fox", Model: "legacy"}, "legacy"},
		// An edit stays with the model that made its source (loom sends it):
		// another model redraws the whole picture in its own look.
		{"edit keeps its model over text", CallArgs{Prompt: "the sign says BAKERY", TextHeavy: true, Model: "pro", InputImages: []InputImage{{Data: "iVBORw0KGgo=", MimeType: "image/png"}}}, "pro"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &recordingProvider{}
			out, err := NewService(p, "pro", "max").Generate(context.Background(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if p.got.Model != tc.wantModel || out.Model != tc.wantModel {
				t.Fatalf("model = %q (reported %q), want %q", p.got.Model, out.Model, tc.wantModel)
			}
		})
	}
}

func TestServiceRejectsBadInput(t *testing.T) {
	svc := NewService(&recordingProvider{}, "", "")
	if _, err := svc.Generate(context.Background(), CallArgs{Prompt: "x", InputImages: []InputImage{{Data: "%%%"}}}); err == nil {
		t.Error("non-base64 input image accepted")
	}
	if _, err := svc.Call(context.Background(), json.RawMessage(`{"prompt":`)); err == nil {
		t.Error("broken arguments accepted")
	}
}

// Text needs pixels: the typography model draws every shape at about 2 MP
// (1024×576 leaves a mind map's labels a few pixels per letter). An explicit
// smaller size is kept; a larger one comes down to the target.
func TestServiceTypographySize(t *testing.T) {
	cases := []struct {
		name string
		args CallArgs
		w, h int
	}{
		{"16:9", CallArgs{AspectRatio: "16:9"}, 1920, 1088},
		{"explicit small kept", CallArgs{Width: 800, Height: 600}, 800, 600},
		{"explicit large scaled down", CallArgs{Width: 2560, Height: 1440}, 1920, 1088},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &recordingProvider{}
			tc.args.Prompt, tc.args.TextHeavy = "a mind map", true
			if _, err := NewService(p, "pro", "max").Generate(context.Background(), tc.args); err != nil {
				t.Fatal(err)
			}
			if p.got.Width != tc.w || p.got.Height != tc.h {
				t.Fatalf("size %dx%d, want %dx%d", p.got.Width, p.got.Height, tc.w, tc.h)
			}
		})
	}
}

// A mistyped optional value is dropped, the image still made; a numeric
// string counts. An explicit zero safety tolerance is kept.
func TestServiceCallIsLenientWithModelArgs(t *testing.T) {
	p := &recordingProvider{}
	svc := NewService(p, "", "")
	_, err := svc.Call(context.Background(), json.RawMessage(`{"prompt":"x","width":"512","height":"600px","seed":3.5,"safety_tolerance":0,"text_heavy":"yes"}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.got.Width != 512 || p.got.Height != 0 || p.got.Seed != nil || p.got.SafetyTolerance == nil || *p.got.SafetyTolerance != 0 {
		t.Fatalf("request %+v", p.got)
	}
	// More input images than the provider takes fail, never silently shrink.
	five := make([]InputImage, MaxInputImages+1)
	for i := range five {
		five[i] = InputImage{Data: pngOfSize(t, 4, 4), MimeType: "image/png"}
	}
	if _, err := svc.Generate(context.Background(), CallArgs{Prompt: "x", InputImages: five}); err == nil {
		t.Fatal("too many input images accepted")
	}
}
