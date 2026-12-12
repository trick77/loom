package docgen

import "testing"

// Models sometimes serialize the blocks array as a JSON-encoded string rather
// than a real array; parseBlocks must decode that form instead of dropping the document.
func TestParseBlocks_AcceptsJSONEncodedString(t *testing.T) {
	payload := map[string]any{
		"blocks": `[{"type":"heading","level":1,"text":"Title"},{"type":"code","text":"x=1","language":"python"}]`,
	}
	blocks := parseBlocks(payload)
	if len(blocks) != 2 {
		t.Fatalf("parseBlocks returned %d blocks, want 2", len(blocks))
	}
	if blocks[0].Type != "heading" || blocks[0].Level != 1 || blocks[0].Text != "Title" {
		t.Fatalf("block[0] = %+v, want heading/level1/Title", blocks[0])
	}
	if blocks[1].Type != "code" || blocks[1].Language != "python" {
		t.Fatalf("block[1] = %+v, want python code", blocks[1])
	}
}
