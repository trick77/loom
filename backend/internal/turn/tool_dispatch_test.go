package turn

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
)

// availableTools is the tool set testUser's turn in thread is offered (offer,
// as Prepare calls it), for tests that check only the offer.
func (s *Engine) availableTools(thread chat.Thread, gate toolGate) []llm.Tool {
	return offeredRun(s, thread, gate).plan.tools
}

// offeredRun is testUser's turn in thread, offered the tools gate lets through.
func offeredRun(e *Engine, thread chat.Thread, gate toolGate) *Run {
	run := &Run{e: e, user: testUser, thread: thread}
	run.plan.tools = run.offer(gate)
	return run
}

// A call runs the built-in only when this turn offered that built-in under
// the name; otherwise it goes to MCP. Built-ins still win when both are
// offered.
func TestExecuteBuiltInToolFollowsWhatWasOffered(t *testing.T) {
	// read_project_threads is offered in a project thread only.
	project := "p1"
	inProject, outside := chat.Thread{ID: "t1", ProjectID: &project}, chat.Thread{ID: "t1"}
	gate := newToolGate(string(classifier.General), "", "")
	call := llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: ProjectThreadsToolName, Arguments: `{}`}}
	e := &Engine{artifacts: fakeArtifactStore{}, usersDir: t.TempDir(), thread: &fakeThreadStore{},
		mcp: fakeMCPService{ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: ProjectThreadsToolName}}}}}

	if _, _, handled := offeredRun(e, outside, gate).executeBuiltInTool(context.Background(), call, nil); handled {
		t.Fatal("MCP tool of a gated-off built-in's name: handled, want the call left to MCP")
	}
	if _, _, handled := offeredRun(e, inProject, gate).executeBuiltInTool(context.Background(), call, nil); !handled {
		t.Fatal("built-in offered alongside an MCP tool of its name: not handled, want the built-in run")
	}
}

// executeToolCall runs one MCP call start to finish for user, outside a turn.
func (s *Engine) executeToolCall(ctx context.Context, user auth.User, call llm.ToolCall, round int, reg *webSourceRegistry) string {
	output, _ := (&Run{e: s, user: user}).finishToolCall(ctx, call, round, reg, s.runToolCall(ctx, call))
	return output
}

func TestExecuteToolCallFetchObscuraFallback(t *testing.T) {
	fetchCall := llm.ToolCall{
		Function: llm.ToolCallFunction{
			Name:      fetchToolName,
			Arguments: `{"url":"https://example.com"}`,
		},
	}
	available := map[string]bool{obscuraNavigateToolName: true, obscuraSnapshotToolName: true}

	t.Run("falls back to obscura when fetch fails", func(t *testing.T) {
		var navigated bool
		srv := &Engine{mcp: fakeMCPService{
			Available: available,
			CallFunc: func(_ context.Context, name string, args map[string]any) (string, error) {
				switch name {
				case fetchToolName:
					return "", errFakeTool
				case obscuraNavigateToolName:
					if args["url"] != "https://example.com" {
						t.Fatalf("navigate url = %v, want https://example.com", args["url"])
					}
					navigated = true
					return "ok", nil
				case obscuraSnapshotToolName:
					if !navigated {
						t.Fatal("snapshot called before navigate")
					}
					return "rendered page text", nil
				}
				return "", errFakeTool
			},
		}}

		got := srv.executeToolCall(context.Background(), auth.User{ID: "u1", Username: "u1"}, fetchCall, 0, newWebSourceRegistryAfter(0))

		// The fallback fetched https://example.com, so its snapshot is annotated
		// with that source's [n] marker for inline citation.
		if !strings.HasPrefix(got, "Source [1]: https://example.com") || !strings.Contains(got, "rendered page text") {
			t.Fatalf("output = %q, want the marked obscura snapshot text", got)
		}
	})

	// A fetch that ran into its deadline leaves an expired context behind; the
	// fallback must get its own budget or it can never rescue a timed-out fetch.
	t.Run("fallback gets its own deadline", func(t *testing.T) {
		var fetchDeadline, navigateDeadline time.Time
		srv := &Engine{mcp: fakeMCPService{
			Available: available,
			CallFunc: func(ctx context.Context, name string, _ map[string]any) (string, error) {
				switch name {
				case fetchToolName:
					fetchDeadline, _ = ctx.Deadline()
					time.Sleep(2 * time.Millisecond)
					return "", errFakeTool
				case obscuraNavigateToolName:
					navigateDeadline, _ = ctx.Deadline()
				}
				return "ok", nil
			},
		}}

		srv.executeToolCall(context.Background(), auth.User{ID: "u1", Username: "u1"}, fetchCall, 0, newWebSourceRegistryAfter(0))

		if !navigateDeadline.After(fetchDeadline) {
			t.Fatalf("navigate deadline %v not after fetch deadline %v", navigateDeadline, fetchDeadline)
		}
	})
}

func TestStartToolRuns(t *testing.T) {
	fetch := func(url string) llm.ToolCall {
		return llm.ToolCall{Function: llm.ToolCallFunction{Name: fetchToolName, Arguments: fmt.Sprintf(`{"url":%q}`, url)}}
	}
	// A tool loom does not know: stateful as far as loom can tell.
	search := llm.ToolCall{Function: llm.ToolCallFunction{Name: "other__lookup", Arguments: `{}`}}

	t.Run("skipped and stateful calls are not started", func(t *testing.T) {
		srv := &Engine{mcp: fakeMCPService{Result: "ok"}}
		calls := []llm.ToolCall{fetch("https://a.example"), search, fetch("https://b.example"), fetch("https://c.example")}
		runs := srv.startToolRuns(context.Background(), calls, []bool{false, false, false, true})
		if runs[0] == nil || runs[2] == nil || runs[1] != nil || runs[3] != nil {
			t.Fatalf("runs = %v, want only the two live fetches started", runs)
		}
		if got := <-runs[0]; got.err != nil || got.output != "ok" {
			t.Fatalf("run = %+v, want the tool output", got)
		}
		<-runs[2]
	})

	t.Run("a panicking call fails that call only", func(t *testing.T) {
		srv := &Engine{mcp: fakeMCPService{CallFunc: func(_ context.Context, _ string, args map[string]any) (string, error) {
			if args["url"] == "https://a.example" {
				panic("boom")
			}
			return "ok", nil
		}}}
		runs := srv.startToolRuns(context.Background(), []llm.ToolCall{fetch("https://a.example"), fetch("https://b.example")}, []bool{false, false})
		if got := <-runs[0]; got.err == nil {
			t.Fatal("panicking run reported no error")
		}
		if got := <-runs[1]; got.err != nil || got.output != "ok" {
			t.Fatalf("run = %+v, want the tool output", got)
		}
	})

	t.Run("a cancelled round releases the calls still waiting for a slot", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		srv := &Engine{mcp: fakeMCPService{CallFunc: func(context.Context, string, map[string]any) (string, error) {
			<-release
			return "ok", nil
		}}}
		calls := make([]llm.ToolCall, concurrentToolRuns+1)
		for i := range calls {
			calls[i] = fetch(fmt.Sprintf("https://%d.example", i))
		}
		runs := srv.startToolRuns(ctx, calls, make([]bool, len(calls)))
		merged := make(chan toolRun, len(runs))
		for _, run := range runs {
			go func() { merged <- <-run }()
		}
		cancel()
		// Every slot holder is still blocked in its call, so the first run to
		// finish can only be the one that was waiting for a slot.
		if got := <-merged; !errors.Is(got.err, context.Canceled) {
			t.Fatalf("first finished run = %+v, want the cancelled waiter", got)
		}
		close(release)
		for range len(runs) - 1 {
			<-merged
		}
	})
}
