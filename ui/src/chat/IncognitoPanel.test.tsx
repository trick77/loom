import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { IncognitoPanel } from "./IncognitoPanel";
import type { MessageWithActivityTrace } from "./types";

const userMessage: MessageWithActivityTrace = {
  id: "m1",
  threadId: "incognito",
  role: "user",
  content: "Compare the gateways",
  createdAt: "2026-06-28T00:00:00Z",
};

const assistantMessage: MessageWithActivityTrace = {
  id: "m2",
  threadId: "incognito",
  role: "assistant",
  content: "Here is the answer",
  contentBlocks: [{ type: "text", content: "Here is the answer" }],
  createdAt: "2026-06-28T00:00:01Z",
};

function renderPanel(
  overrides: Partial<Parameters<typeof IncognitoPanel>[0]> = {},
) {
  const props = {
    messages: [] as MessageWithActivityTrace[],
    draft: "",
    streamingBlocks: [],
    isSending: false,
    sendError: "",
    reasoningEffort: "high" as const,
    onReasoningEffortChange: vi.fn(),
    onDraftChange: vi.fn(),
    pastedTexts: [],
    onAddPastedText: vi.fn(),
    onRemovePastedText: vi.fn(),
    onSend: vi.fn(),
    onStop: vi.fn(),
    onRetry: vi.fn(),
    onExit: vi.fn(),
    ...overrides,
  };
  render(<IncognitoPanel {...props} />);
  return props;
}

describe("IncognitoPanel", () => {
  it("renders the empty start state with the greeting and no transcript", () => {
    renderPanel();

    expect(screen.getByText("Let's chat incognito")).toBeInTheDocument();
    expect(
      screen.getByPlaceholderText("Message incognito..."),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Incognito threads aren't saved, added to memory, or used to train models.",
      ),
    ).toBeInTheDocument();
    // The transcript region only exists once there is something to show.
    expect(
      screen.queryByRole("region", {
        name: "Incognito conversation transcript",
      }),
    ).not.toBeInTheDocument();
  });

  it("switches to the transcript view once messages exist", () => {
    renderPanel({ messages: [userMessage, assistantMessage] });

    expect(screen.queryByText("Let's chat incognito")).not.toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Incognito conversation transcript" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Compare the gateways")).toBeInTheDocument();
    expect(screen.getByText("Here is the answer")).toBeInTheDocument();
  });

  it("renders streaming text blocks and skips empty ones", () => {
    renderPanel({
      messages: [userMessage],
      isSending: true,
      streamingBlocks: [
        { type: "text", content: "" },
        { type: "text", content: "Partial answer" },
      ],
    });

    expect(screen.getByText("Partial answer")).toBeInTheDocument();
  });

  it("exits on Escape when idle", () => {
    const { onExit } = renderPanel();

    fireEvent.keyDown(window, { key: "Escape" });

    expect(onExit).toHaveBeenCalledOnce();
  });

  it("ignores Escape while a response is in flight", () => {
    const { onExit } = renderPanel({
      isSending: true,
      messages: [userMessage],
    });

    fireEvent.keyDown(window, { key: "Escape" });

    expect(onExit).not.toHaveBeenCalled();
  });
});
