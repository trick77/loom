package turn

import (
	"context"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/rag"
)

func TestKnowledgeContext_buildsBlockAndSources(t *testing.T) {
	s := &Engine{documents: &stubDocs{Chunks: []rag.RetrievedChunk{
		{DocumentID: "d1", Filename: "guide.pdf", Text: "Install with make build."},
		{DocumentID: "d1", Filename: "guide.pdf", Text: "Run make test."},
		{DocumentID: "d2", Filename: "notes.md", Text: "Remember the API key."},
	}}}
	thread := chat.Thread{ID: "t1"}

	block, citations := s.knowledgeContextForThread(context.Background(), "u1", thread, "how do I build", nil, newDocIndexer())
	if !strings.Contains(block, "guide.pdf") || !strings.Contains(block, "Install with make build.") {
		t.Errorf("knowledge block missing content: %q", block)
	}
	if !strings.Contains(block, "If the user asks about the document, file, upload, attachment, or source, answer from these excerpts") {
		t.Errorf("knowledge block missing document-answer directive: %q", block)
	}
	// AnythingLLM-style: one citation per retrieved chunk (frontend groups them).
	if len(citations) != 3 {
		t.Fatalf("citations = %d, want 3 (one per chunk)", len(citations))
	}
	if citations[0].Filename != "guide.pdf" || citations[0].Snippet == "" || citations[0].Score <= 0 {
		t.Errorf("citation[0] = %+v, want filename/snippet/score populated", citations[0])
	}
}

// Documents are numbered per document, not per chunk: several excerpts of one file
// share its marker, matching how the UI groups them.
func TestKnowledgeContextNumbersPerDocumentNotPerChunk(t *testing.T) {
	s := &Engine{documents: &stubDocs{Chunks: []rag.RetrievedChunk{
		{DocumentID: "d1", Filename: "guide.pdf", Text: "first chunk"},
		{DocumentID: "d1", Filename: "guide.pdf", Text: "second chunk"},
		{DocumentID: "d2", Filename: "notes.md", Text: "other doc"},
	}}}

	block, citations := s.knowledgeContextForThread(context.Background(), "u1",
		chat.Thread{ID: "t1"}, "q", nil, newDocIndexer())

	if !strings.Contains(block, "[1] guide.pdf") || !strings.Contains(block, "[2] notes.md") {
		t.Errorf("block should label each document with its marker:\n%s", block)
	}
	if strings.Contains(block, "[3]") {
		t.Errorf("a second chunk of d1 must reuse [1], not take a new number:\n%s", block)
	}
	got := []int{citations[0].Index, citations[1].Index, citations[2].Index}
	want := []int{1, 1, 2}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("citation indices = %v, want %v (both d1 chunks share [1])", got, want)
		}
	}
}

// Documents number 1..k before the tool loop, so web sources must continue after
// them — otherwise a [1] in the answer could mean either a document or a web page.
func TestWebSourceRegistryContinuesAfterDocuments(t *testing.T) {
	docs := newDocIndexer()
	docs.index("d1")
	docs.index("d2")

	reg := newWebSourceRegistryAfter(docs.count())
	first, ok := reg.add("https://example.com/a")
	if !ok || first != 3 {
		t.Fatalf("first web source index = %d, want 3 (after two documents)", first)
	}
	second, _ := reg.add("https://example.com/b")
	if second != 4 {
		t.Errorf("second web source index = %d, want 4", second)
	}
	// A repeat URL still resolves to its original index through the offset.
	again, _ := reg.add("https://example.com/a")
	if again != 3 {
		t.Errorf("repeat URL index = %d, want 3", again)
	}
	if cits := webSourceCitations(reg.all()); cits[0].Index != 3 || cits[1].Index != 4 {
		t.Errorf("citation indices = %d,%d, want 3,4", cits[0].Index, cits[1].Index)
	}
}
