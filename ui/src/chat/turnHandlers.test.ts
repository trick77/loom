import { expect, test, vi } from "vitest";

import type { RunState } from "./streamRuns";
import { createTurnHandlers, type RunPatch } from "./turnHandlers";

function harness() {
  let run: RunState = {
    blocks: [],
    sources: [],
    toolPending: false,
  } as unknown as RunState;
  const patches: RunPatch[] = [];
  const patch = (next: RunPatch) => {
    patches.push(next);
    run = { ...run, ...(typeof next === "function" ? next(run) : next) };
  };
  const onAssistantMessage = vi.fn();
  const turn = createTurnHandlers({ patch, onAssistantMessage });
  return { turn, patches, onAssistantMessage, run: () => run };
}

test("a burst of deltas accumulates into one text block and one run patch per microtask", async () => {
  const { turn, patches, run } = harness();
  turn.handlers.onDelta("Hel");
  turn.handlers.onDelta("lo");
  expect(patches).toHaveLength(0);
  await Promise.resolve();
  expect(patches).toHaveLength(1);
  expect(run().blocks).toEqual([{ type: "text", content: "Hello" }]);
  expect(turn.liveBlocks()).toEqual(run().blocks);
});

test("a flush queued before the assistant message does not resurrect the blocks", async () => {
  const { turn, run } = harness();
  turn.handlers.onDelta("answer");
  turn.handlers.onAssistantMessage({
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content: "answer",
    createdAt: "x",
  });
  await Promise.resolve();
  await Promise.resolve();
  expect(run().blocks).toEqual([]);
});

test("a tool call clears the pending flag and upserts its trace block", async () => {
  const { turn, run } = harness();
  turn.handlers.onToolPending?.();
  expect(run().toolPending).toBe(true);
  turn.handlers.onToolCall?.({
    id: "c1",
    name: "fetch__fetch",
    arguments: "{}",
  });
  expect(run().toolPending).toBe(false);
  await Promise.resolve();
  expect(run().blocks[0]?.type).toBe("trace");
});

test("the assistant message receives the live blocks and the run is reset", () => {
  const { turn, onAssistantMessage, run } = harness();
  turn.handlers.onDelta("answer");
  const message = {
    id: "m1",
    threadId: "t1",
    role: "assistant" as const,
    content: "answer",
    createdAt: "x",
  };
  turn.handlers.onAssistantMessage(message);
  expect(onAssistantMessage).toHaveBeenCalledWith(message, [
    { type: "text", content: "answer" },
  ]);
  expect(run().blocks).toEqual([]);
  expect(run().toolPending).toBe(false);
});

test("source snapshots replace only their own kind", () => {
  const { turn, run } = harness();
  turn.handlers.onKnowledgeSources?.([
    { index: 1, filename: "doc.pdf" } as never,
  ]);
  turn.handlers.onWebSources?.([{ index: 2, url: "https://a" } as never]);
  turn.handlers.onWebSources?.([{ index: 2, url: "https://b" } as never]);
  expect(run().sources.map((s) => s.url ?? s.filename)).toEqual([
    "doc.pdf",
    "https://b",
  ]);
});

test("the run shows it is locating until this page has answered", async () => {
  let run = { locating: false } as RunState;
  let done = () => {};
  const answerPosition = vi
    .fn()
    .mockReturnValueOnce(null)
    .mockReturnValueOnce(new Promise<void>((resolve) => (done = resolve)));
  const { handlers } = createTurnHandlers({
    patch: (next) =>
      (run = { ...run, ...(typeof next === "function" ? next(run) : next) }),
    onAssistantMessage: vi.fn(),
    answerPosition,
  });
  // Another device's request leaves the page as it is.
  handlers.onPositionRequest?.({ id: "r1", sendId: "phone" });
  expect(run.locating).toBe(false);

  handlers.onPositionRequest?.({ id: "r2", sendId: "s1" });
  expect(run.locating).toBe(true);
  done();
  await vi.waitFor(() => expect(run.locating).toBe(false), { timeout: 30_000 });
});
