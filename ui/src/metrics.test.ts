import { expect, test } from "vitest";
import {
  applyMessageCost,
  formatDuration,
  buildMetricsString,
  threadCostThrough,
  formatCostNanoUsd,
  formatMessageTime,
  hasRenderableMetrics,
  humanizeCategory,
  threadCostPrefix,
} from "./metrics";
import type { Message } from "./api";

function assistant(extra: Partial<Message>): Message {
  return {
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content: "hi",
    createdAt: "2026-05-31T14:32:00Z",
    ...extra,
  };
}

// The chat model's context window as /api/model reports it (llmwire profile).
const WINDOW = 1_000_000;

test("formatDuration shows whole seconds up to 120s, then m s above", () => {
  expect(formatDuration(250)).toBe("250ms");
  expect(formatDuration(120000)).toBe("120s");
  expect(formatDuration(121000)).toBe("2m 1s");
  expect(formatDuration(3_661_000)).toBe("1h 1m 1s");
});

test("hasRenderableMetrics requires duration and any token usage", () => {
  expect(
    hasRenderableMetrics(
      assistant({ durationMs: 2000, completionTokens: 100 }),
    ),
  ).toBe(true);
  expect(hasRenderableMetrics(assistant({ durationMs: 2000 }))).toBe(false);
});

test("buildMetricsString formats cached, reasoning and context tokens after the duration", () => {
  const line = buildMetricsString(
    assistant({
      model: "some-model",
      durationMs: 5000,
      promptTokens: 49498,
      completionTokens: 1502,
      totalTokens: 249000,
      contextTokens: 51000,
      cachedTokens: 38208,
      reasoningTokens: 205,
    }),
    undefined,
    WINDOW,
  );
  // The model name is never shown; the line starts at the duration.
  // The % comes from contextTokens (final call's model-reported total), NOT the
  // accumulated totalTokens (249000): 51000 / 1000000 = 5.1% -> "5 %"
  expect(line).toBe("5s  ·  ↑ 49 498 (38 208/c)  ·  ↓ 1 502 (205/r)  ·  5 %");
});

test("formatCostNanoUsd rounds to the cent and never shows a priced amount as free", () => {
  expect(formatCostNanoUsd(3_141_593)).toBe("$0.01");
  expect(formatCostNanoUsd(1_237_000_000)).toBe("$1.24");
  expect(formatCostNanoUsd(0)).toBe("$0.00");
});

test("buildMetricsString ends with the thread's running cost, and omits it when nothing was priced", () => {
  const priced = buildMetricsString(
    assistant({
      durationMs: 5000,
      promptTokens: 1000,
      completionTokens: 200,
      contextTokens: 51000,
      costNanoUsd: 3_141_593,
    }),
    3_141_593,
    WINDOW,
  );
  expect(priced).toBe("5s  ·  ↑ 1 000  ·  ↓ 200  ·  5 %  ·  Σ $0.01");
  const unpriced = buildMetricsString(
    assistant({ durationMs: 5000, promptTokens: 1000, completionTokens: 200 }),
  );
  expect(unpriced).toBe("5s  ·  ↑ 1 000  ·  ↓ 200");
});

test("humanizeCategory title-cases snake_case and upper-cases the URL acronym", () => {
  expect(humanizeCategory("url_lookup")).toBe("URL Lookup");
});

test("buildMetricsString omits the context % for messages without contextTokens", () => {
  // Messages persisted before contextTokens existed carry only the accumulated
  // totalTokens. Show the line without a (wrong) percentage rather than dividing
  // the inflated accumulated total by the window.
  const line = buildMetricsString(
    assistant({
      durationMs: 5000,
      promptTokens: 49498,
      completionTokens: 1502,
      totalTokens: 249000,
    }),
  );
  expect(line).toBe("5s  ·  ↑ 49 498  ·  ↓ 1 502");
});

test("buildMetricsString returns null without renderable metrics", () => {
  expect(buildMetricsString(assistant({ completionTokens: 100 }))).toBeNull();
});

test("applyMessageCost sets the settled cost on the matching message only", () => {
  const messages = [
    assistant({ id: "m1" }),
    assistant({ id: "m2", costNanoUsd: 1000 }),
  ];
  const next = applyMessageCost(messages, { id: "m2", costNanoUsd: 1110 });
  expect(next[1].costNanoUsd).toBe(1110);
  expect(next[0]).toBe(messages[0]);
  expect(messages[1].costNanoUsd).toBe(1000);
});

test("formatMessageTime renders a 24-hour HH:MM clock, and empty for an unparseable timestamp", () => {
  // TZ-independent: assert the shape, not a hardcoded local time.
  expect(formatMessageTime("2026-05-31T14:32:00Z")).toMatch(/^\d{2}:\d{2}$/);
  expect(formatMessageTime("not-a-date")).toBe("");
});

test("threadCostThrough sums the priced messages and threadCostPrefix agrees", () => {
  const messages = [
    assistant({ costNanoUsd: 10_000_000 }),
    assistant({}),
    assistant({ costNanoUsd: 25_000_000 }),
  ];
  expect(threadCostThrough(messages, 1)).toBe(10_000_000);
  expect(threadCostThrough(messages, 99)).toBe(35_000_000);
  const prefix = threadCostPrefix(messages);
  messages.forEach((_, index) => {
    expect(prefix[index]).toBe(threadCostThrough(messages, index));
  });
});
