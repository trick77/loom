import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import type { Message } from "../api";
import { MessageBubble, ProseMarkdown } from "./messages";
import type { ComposerAttachment } from "./useDocumentAttachments";

test("renders sent attachments above the user message text", () => {
  const message: Message & { attachments: ComposerAttachment[] } = {
    id: "m1",
    threadId: "t1",
    role: "user",
    content: "Summarize this document",
    createdAt: "2026-06-14T00:00:00Z",
    attachments: [
      {
        id: "att-1",
        filename: "briefing.pdf",
        mimeType: "application/pdf",
        sizeBytes: 2048,
        status: "ready",
      },
    ],
  };

  render(
    <MessageBubble message={message} retryMessage={null} onRetry={vi.fn()} />,
  );

  const attachment = screen.getByText("briefing.pdf");
  const text = screen.getByText("Summarize this document");

  expect(attachment).toBeInTheDocument();
  expect(text).toBeInTheDocument();
  expect(
    attachment.compareDocumentPosition(text) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

test("renders a fenced SVG response inline as a sandboxed image with download and lightbox", () => {
  let svgBlob: Blob | undefined;
  const createObjectURL = vi.fn((blob: Blob) => {
    svgBlob = blob;
    return "blob:svg-preview";
  });
  vi.stubGlobal("URL", { ...URL, createObjectURL, revokeObjectURL: vi.fn() });

  const message: Message = {
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content:
      '```svg\n<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>\n```',
    createdAt: "2026-06-14T00:00:00Z",
  };

  render(
    <MessageBubble message={message} retryMessage={null} onRetry={vi.fn()} />,
  );

  // The SVG renders via an <img> blob URL (secure-image mode) — not inline DOM —
  // and the blob is typed image/svg+xml so the browser will actually paint it.
  const preview = document.querySelector('img[src="blob:svg-preview"]');
  expect(preview).toBeInTheDocument();
  expect(svgBlob?.type).toBe("image/svg+xml");
  expect(
    screen.getByRole("button", { name: "Download SVG response" }),
  ).toBeInTheDocument();

  // Clicking the preview opens the shared lightbox.
  fireEvent.click(screen.getByRole("button", { name: "Preview SVG response" }));
  expect(
    screen.getByRole("dialog", { name: "Preview SVG response" }),
  ).toBeInTheDocument();
});

// Regression: MessageBubble derived the Sources row from the citation *numbering*,
// which drops anything without an index. Document citations only started carrying
// one recently, so a pure-RAG answer persisted before that lost its whole Sources
// row — chips, excerpt count and snippet reveal all gone.
test("shows document sources for a message persisted before documents were numbered", () => {
  const message: Message = {
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content: "Revenue rose sharply last quarter.",
    createdAt: "2026-06-14T00:00:00Z",
    citations: [
      { documentId: "d1", filename: "report.pdf", snippet: "low", score: 0.4 },
      {
        documentId: "d1",
        filename: "report.pdf",
        snippet: "high",
        score: 0.95,
      },
    ],
  };

  render(
    <MessageBubble message={message} retryMessage={null} onRetry={vi.fn()} />,
  );

  expect(screen.getByText("report.pdf")).toBeInTheDocument();
  expect(screen.getByText("2 excerpts")).toBeInTheDocument();
});

// The tests below cover the wiring between an inline citation marker and the
// Sources drawer, which lives in MessageBubble and is invisible to the unit tests of
// either half: sourcePills only reports the click, SourcesSidebar only renders what
// it is handed.
function assistantWithCitations(): Message {
  const url = (host: string) => `https://${host}.example`;
  return {
    id: "a1",
    threadId: "t1",
    role: "assistant",
    content: "Alpha claims this [1]. Beta and gamma back that [2][3].",
    createdAt: "2026-06-14T00:00:00Z",
    citations: [1, 2, 3].map((index) => ({
      documentId: "",
      filename: ["Alpha", "Beta", "Gamma"][index - 1],
      snippet: `snippet ${index}`,
      score: 0.9,
      url: url(["alpha", "beta", "gamma"][index - 1]),
      index,
      title: `Title ${index}`,
    })),
  };
}

// The card of a source, found by the number it shows — the same number as the marker.
function selectedNumbers(): string[] {
  return [...document.querySelectorAll(".ui-source-card-selected")].map(
    (card) => card.querySelector(".ui-source-number")?.textContent ?? "",
  );
}

// Two clicks are two questions, not one growing one — so the second replaces the
// first rather than adding to it. Nothing about the mouse clears a selection; only
// another click or closing the drawer does.
test("a marker click opens the drawer pinned; a second click replaces the selection", () => {
  render(
    <MessageBubble
      message={assistantWithCitations()}
      retryMessage={null}
      onRetry={vi.fn()}
    />,
  );

  fireEvent.click(screen.getByRole("button", { name: "Alpha" }));
  expect(screen.getByRole("dialog")).toBeInTheDocument();
  expect(selectedNumbers()).toEqual(["1"]);

  // Beta and Gamma stand together, so they are one citation: clicking either pins
  // both, and Alpha is dropped.
  fireEvent.click(screen.getByRole("button", { name: "Beta" }));
  expect(selectedNumbers()).toEqual(["2", "3"]);
});

// A share has no drawer — MessageCitations is not rendered — so the markers must keep
// their outbound links. Providing the opener there anyway turns every marker into a
// button that reports a click nobody listens for: nothing opens, and the reader's only
// route to the source is taken away.
//
// The message below is hand-built with citations, which the real public snapshot never
// carries (buildShareSnapshot drops them), so a shared answer currently renders its
// markers as literal "[n]" text instead. This covers the publicView branch for the day
// the snapshot does carry web sources; it is not a reproduction of today's share page.
test("renders citation markers as outbound links in the public share view", () => {
  render(
    <MessageBubble
      message={assistantWithCitations()}
      retryMessage={null}
      onRetry={vi.fn()}
      publicView
    />,
  );

  const marker = screen.getByRole("link", { name: "Alpha" });
  expect(marker).toHaveAttribute("href", "https://alpha.example");
  expect(marker).toHaveAttribute("target", "_blank");
  expect(
    screen.queryByRole("button", { name: "Alpha" }),
  ).not.toBeInTheDocument();
});

const LONG_URL =
  "https://docs.example.com/guides/v2/streaming/markdown-links?utm_source=x";

test("a streaming link whose URL is still open shows the URL compacted", () => {
  const { container } = render(
    <ProseMarkdown streaming>{`See [link](${LONG_URL}`}</ProseMarkdown>,
  );
  expect(container).toHaveTextContent("docs.example.com/…/markdown-links");
  expect(container).not.toHaveTextContent("https://docs.example.com");
});

test("a URL label pointing elsewhere is never compacted", () => {
  render(
    <ProseMarkdown>{`[https://mybank.example.com/account/login/security/verify](https://evil.example)`}</ProseMarkdown>,
  );
  const link = screen.getByRole("link", {
    name: "https://mybank.example.com/account/login/security/verify",
  });
  expect(link).toHaveAttribute("href", "https://evil.example");
  expect(link).not.toHaveAttribute("title");
});

test("a sent message with an idea's passage: a chip back to the idea, the passage apart from the user's words", () => {
  const message = {
    id: "m1",
    threadId: "t1",
    role: "user",
    content: "Vibe Kanban\n\nWhy: lab week\n\nVibe Kanban is a board.",
    createdAt: "2026-06-14T00:00:00Z",
    pastedTexts: [
      {
        text: "Vibe Kanban is a board.",
        lineCount: 1,
        outside: true,
        ideaId: "i1",
        ideaTitle: "Vibe Kanban",
        source: "Tech news",
      },
    ],
  } as Message;
  render(
    <MessageBubble message={message} retryMessage={null} onRetry={vi.fn()} />,
  );
  expect(screen.getByTestId("passage-card")).toHaveTextContent(
    "Vibe Kanban is a board.",
  );
  expect(screen.getByText(/Why: lab week/)).not.toHaveTextContent(
    "Vibe Kanban is a board.",
  );
  const pushed = vi.spyOn(window.history, "pushState");
  fireEvent.click(
    screen.getByRole("button", { name: "From idea: Vibe Kanban" }),
  );
  expect(pushed).toHaveBeenCalledWith({}, "", "/ideas/i1");
  pushed.mockRestore();
  window.history.replaceState({}, "", "/");
});

test("a shared message shows no chip to an idea", () => {
  const message = {
    id: "m1",
    threadId: "t1",
    role: "user",
    content: "x\n\npage",
    createdAt: "2026-06-14T00:00:00Z",
    pastedTexts: [{ text: "page", lineCount: 1, outside: true, ideaId: "i1" }],
  } as Message;
  render(<MessageBubble message={message} retryMessage={null} publicView />);
  expect(screen.queryByRole("button", { name: /From idea/ })).toBeNull();
});

test("shows a chart where the answer places it, an unplaced one below", () => {
  const chart = (id: string, name: string) => ({
    id,
    displayFilename: name,
    mimeType: "image/png",
    sizeBytes: 2048,
    downloadUrl: `/api/artifacts/${id}/download`,
    width: 1600,
    height: 1000,
  });
  const message: Message = {
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content: "",
    createdAt: "2026-06-14T00:00:00Z",
    contentBlocks: [
      { type: "artifact", artifact: chart("a1", "hr_profile_7.png") },
      { type: "artifact", artifact: chart("a2", "fitness_fatigue_7.png") },
      {
        type: "text",
        content:
          "Heart rate first.\n\n![Heart rate](hr_profile_7.png)\n\nThen the splits.",
      },
    ],
  };
  render(<MessageBubble message={message} retryMessage={null} publicView />);
  const first = screen.getByText("Heart rate first.");
  const placed = screen.getByText("hr_profile_7.png");
  const then = screen.getByText("Then the splits.");
  const below = screen.getByText("fitness_fatigue_7.png");
  const follows = (a: Element, b: Element) =>
    (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
  expect(follows(first, placed)).toBe(true);
  expect(follows(placed, then)).toBe(true);
  expect(follows(then, below)).toBe(true);
  expect(screen.queryByText(/!\[Heart rate\]/)).toBeNull();
});
