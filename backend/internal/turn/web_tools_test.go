package turn

import (
	"testing"

	"github.com/trick77/loom/internal/mcp"
)

// What is particular to a web tool rides on its policy; dispatch only reads it.
func TestWebToolPolicies(t *testing.T) {
	e := &Engine{}
	// Search cites by its structured sources: no relabel of its own.
	if search := e.toolPolicy(searchToolName); !search.scheduledLimited || !search.concurrent || search.relabel != nil || search.counts == nil || search.counts.label != "web_search" {
		t.Error("search: scheduled limit, concurrency or counter lost, or a relabel crept back")
	}
	if e.toolPolicy(fetchToolName).fallback == nil || e.toolPolicy(fetchToolName).relabel == nil {
		t.Error("fetch: fallback or url relabel lost")
	}
	for _, name := range []string{fetchToolName, searchToolName, obscuraNavigateToolName} {
		if e.toolPolicy(name).observe == nil {
			t.Errorf("%s: no scheduled observation", name)
		}
	}
	args := map[string]any{"max_results": float64(50), "depth": "advanced"}
	e.toolPolicy(searchToolName).scheduledClamp(args)
	if args["max_results"] != any(scheduledSearchMaxResults) || args["depth"] != "basic" {
		t.Errorf("search clamp: %v", args)
	}
	// A count under the cap stays the model's.
	args = map[string]any{"max_results": float64(3)}
	e.toolPolicy(searchToolName).scheduledClamp(args)
	if args["max_results"] != float64(3) {
		t.Errorf("search clamp raised: %v", args)
	}
	o := e.toolPolicy(searchToolName).observe(map[string]any{"query": "q"}, []mcp.Source{{URL: "https://r.example"}})
	if o.Tool != "search" || o.Query != "q" || len(o.ResultURLs) != 1 {
		t.Errorf("search observe: %+v", o)
	}
	if o := e.toolPolicy(obscuraNavigateToolName).observe(map[string]any{"url": "https://u.example"}, nil); o.Tool != "browser" || o.URL != "https://u.example" {
		t.Errorf("browser observe: %+v", o)
	}
}
