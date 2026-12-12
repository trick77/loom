package artifact

import (
	"testing"
	"time"
)

// List joins threads, which has its own id and created_at: the keyset and the
// ORDER BY must name the artifacts alias on every column, or the boundary is
// ambiguous SQL.
func TestArtifactKeysetAndOrderQualifyTheArtifactsAlias(t *testing.T) {
	cursor := EncodeArtifactCursor(Artifact{ID: "art_1", DisplayFilename: "a", SizeBytes: 3, CreatedAt: time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC)}, SortByModified)
	clause, _, err := artifactKeysetClause(SortByModified, SortDesc, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if want := "(a.created_at, a.id) < (?, ?)"; clause.expr != want {
		t.Fatalf("keyset = %q, want %q", clause.expr, want)
	}
	if got, want := listOrderBy(SortByName, SortDesc), "a.display_filename COLLATE NOCASE DESC, a.id DESC"; got != want {
		t.Fatalf("order = %q, want %q", got, want)
	}
}
