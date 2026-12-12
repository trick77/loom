package rag

import (
	"context"
	"strings"
	"testing"
)

type stubDescriber struct {
	gotMIME string
	gotData []byte
	text    string
	err     error
}

func (s *stubDescriber) DescribeImage(_ context.Context, data []byte, mime string) (string, error) {
	s.gotMIME = mime
	s.gotData = data
	return s.text, s.err
}

func TestExtractContent_routesImagesToDescriber(t *testing.T) {
	desc := &stubDescriber{text: "A bar chart of quarterly revenue."}
	ing := &Ingester{describer: desc}

	got, err := ing.extractContent(context.Background(), "chart.png", "image/png", strings.NewReader("PNGDATA"))
	if err != nil {
		t.Fatalf("extractContent error = %v", err)
	}
	if got != desc.text {
		t.Errorf("text = %q, want %q", got, desc.text)
	}
	if desc.gotMIME != "image/png" {
		t.Errorf("describer mime = %q, want image/png", desc.gotMIME)
	}
	if string(desc.gotData) != "PNGDATA" {
		t.Errorf("describer data = %q, want PNGDATA", desc.gotData)
	}
}
