package turn

import (
	"testing"

	"github.com/trick77/loom/internal/llm"
)

// A forced final answer that ran out at the cap spent it reasoning; its retry
// asks for the least reasoning, or it runs out the same way. Any other empty
// final retries at the normal level.
func TestFinalRetryInferenceAsksForLeastReasoningOnlyAfterCapHit(t *testing.T) {
	base := llm.InferenceMetadata{ThreadID: "thr_1"}

	capped := finalRetryInference(base, llm.StreamResult{FinishReason: "length"})
	if !capped.LeastReasoning || capped.MaxCompletionTokens != finalAnswerMaxCompletionTokens || capped.Purpose != "chat_final_retry" {
		t.Fatalf("after cap hit: %+v, want least reasoning on the final budget", capped)
	}
	plain := finalRetryInference(base, llm.StreamResult{FinishReason: "stop"})
	if plain.LeastReasoning || plain.MaxCompletionTokens != finalAnswerMaxCompletionTokens {
		t.Fatalf("after stop: %+v, want the normal level on the final budget", plain)
	}
}

// A gate call takes only the turn's identity: a budget, reasoning level or
// incognito flag set on the turn's metadata must not reach it.
func TestGateInferenceKeepsOnlyIdentity(t *testing.T) {
	base := llm.InferenceMetadata{
		UserID: "user_1", Username: "jan", ThreadID: "thr_1",
		Purpose: "chat", Round: 3, LeastReasoning: true, MaxCompletionTokens: 99, Incognito: true,
	}

	got := gateInference(base, "classify")

	want := llm.InferenceMetadata{UserID: "user_1", Username: "jan", ThreadID: "thr_1", Purpose: "classify", Round: 1}
	if got != want {
		t.Fatalf("gateInference = %+v, want %+v", got, want)
	}
}
