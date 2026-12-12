package turn

import (
	"strings"
	"testing"
)

// bigCode returns a code body with n lines so size-gate cases are explicit.
func bigCode(n int) string {
	return strings.TrimRight(strings.Repeat("x = 1\n", n), "\n")
}

func fence(lang, body string) string {
	return "```" + lang + "\n" + body + "\n```\n"
}

func TestQualifyingCodeBlocks_GatesByLanguageAndSize(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		wantCount int
		wantExt   string
	}{
		{"large python qualifies", fence("python", bigCode(60)), 1, "py"},
		{"large bash maps to sh", fence("bash", bigCode(60)), 1, "sh"},
		{"short python snippet skipped", fence("python", "print(1)"), 0, ""},
		{"no language tag skipped", fence("", bigCode(60)), 0, ""},
		{"json data skipped", fence("json", strings.Repeat("{\"a\":1}\n", 60)), 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := qualifyingCodeBlocks(tt.content)
			if len(got) != tt.wantCount {
				t.Fatalf("qualifyingCodeBlocks() = %d blocks, want %d", len(got), tt.wantCount)
			}
			if tt.wantCount == 1 && got[0].extension != tt.wantExt {
				t.Fatalf("extension = %q, want %q", got[0].extension, tt.wantExt)
			}
		})
	}
}

// A block is named from the heading right above it, else by its position;
// an identical block repeated is kept once.
func TestQualifyingCodeBlocks_Names(t *testing.T) {
	block := fence("go", bigCode(55))
	got := qualifyingCodeBlocks("## Server Setup\n\n" + fence("python", bigCode(60)) + "\n" + block + "\n" + block)
	if len(got) != 2 || got[0].filename != "server-setup.py" || got[1].filename != "code-2.go" {
		t.Fatalf("blocks = %+v, want server-setup.py and code-2.go", got)
	}
}
