import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { MessageMetrics } from "./MessageMetrics";
import type { Message } from "./api";
import { resetModelInfoForTest } from "./api/model";

afterEach(() => {
  vi.unstubAllGlobals();
  resetModelInfoForTest();
});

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

test("names the answering model when the thread can switch models", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        model: "fast",
        displayName: "Fast Model",
        contextWindow: 1000,
        slots: [
          {
            key: "standard",
            model: "fast",
            displayName: "Fast Model",
            contextWindow: 1000,
          },
          {
            key: "deep",
            model: "deep",
            displayName: "Deep Model",
            contextWindow: 2000,
          },
        ],
      }),
    }),
  );
  render(
    <MessageMetrics
      message={assistant({
        model: "deep",
        durationMs: 5000,
        completionTokens: 500,
      })}
    />,
  );
  expect(await screen.findByText("Deep Model")).toBeInTheDocument();
});

test("shows the context % against the window /api/model reports", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ model: "some-model", contextWindow: 200_000 }),
    }),
  );
  render(
    <MessageMetrics
      message={assistant({
        durationMs: 5000,
        completionTokens: 500,
        contextTokens: 50_000,
      })}
    />,
  );
  // 50 000 / 200 000 = 25 %: the denominator is the backend's, not a UI constant.
  expect(await screen.findByText(/25\s%$/)).toBeInTheDocument();
});
