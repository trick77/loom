import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { afterEach, expect, test, vi } from "vitest";

import { resetModelInfoForTest } from "../api/model";
import { Composer } from "./Composer";
import { PASTE_AS_ATTACHMENT_THRESHOLD } from "./pastedText";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  resetModelInfoForTest();
});

function composer(props: Partial<ComponentProps<typeof Composer>> = {}) {
  return (
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      {...props}
    />
  );
}

// A touch keyboard has no Shift+Enter to break a line with.
test("Enter sends with a mouse and breaks the line on a touch device", () => {
  const onSend = vi.fn();
  const { unmount } = render(composer({ draft: "hello", onSend }));
  expect(fireEvent.keyDown(screen.getByRole("textbox"), { key: "Enter" })).toBe(
    false,
  );
  expect(onSend).toHaveBeenCalledTimes(1);
  unmount();

  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(pointer: coarse)",
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  render(composer({ draft: "hello", onSend }));
  // Not prevented: the browser breaks the line.
  expect(fireEvent.keyDown(screen.getByRole("textbox"), { key: "Enter" })).toBe(
    true,
  );
  expect(onSend).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  expect(onSend).toHaveBeenCalledTimes(2);

  // A tablet with a keyboard attached still counts as touch.
  const textarea = screen.getByRole("textbox");
  fireEvent.keyDown(textarea, { key: "Enter", metaKey: true });
  fireEvent.keyDown(textarea, { key: "Enter", ctrlKey: true });
  expect(onSend).toHaveBeenCalledTimes(4);
});

// The label is the configured model's display name from /api/model (its
// llmwire profile), not a name baked into the UI.
test("labels the composer with the model's display name from /api/model", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        model: "some-model",
        displayName: "Some Model",
        contextWindow: 128000,
      }),
    }),
  );
  render(composer());
  expect(await screen.findByText("Some Model")).toBeInTheDocument();
});

test("attaches supported picker files and reports unsupported companions", () => {
  const onAttachFiles = vi.fn();
  const onAttachError = vi.fn();
  const note = new File(["hello"], "notes.txt", { type: "text/plain" });
  const unsupported = new File(["binary"], "installer.exe", {
    type: "application/octet-stream",
  });
  render(composer({ onAttachFiles, onAttachError }));

  const input = screen
    .getByRole("textbox")
    .closest("form")!
    .querySelector('input[type="file"]');
  fireEvent.change(input!, { target: { files: [note, unsupported] } });

  expect(onAttachFiles).toHaveBeenCalledWith([note]);
  expect(onAttachError).toHaveBeenCalledWith(
    "Unsupported file type. Use PDF, DOCX, PPTX, XLSX, TXT, MD, CSV, JSON, HTML, PNG, JPG, WEBP, or GIF.",
  );
});

test("focuses the textarea and moves the caret to the end when focusSignal changes", () => {
  const { rerender } = render(composer({ draft: "retry me", focusSignal: 0 }));
  const textarea = screen.getByRole("textbox") as HTMLTextAreaElement;
  // Mount does not steal focus (signal unchanged from its initial value).
  expect(textarea).not.toHaveFocus();

  rerender(composer({ draft: "retry me", focusSignal: 1 }));
  expect(textarea).toHaveFocus();
  expect(textarea.selectionStart).toBe("retry me".length);
  expect(textarea.selectionEnd).toBe("retry me".length);
});

test("shows an uploading attachment and removes it before send", () => {
  const onRemoveAttachment = vi.fn();
  render(
    composer({
      attachments: [
        {
          id: "att-1",
          filename: "quarterly-report.pdf",
          mimeType: "application/pdf",
          sizeBytes: 1024 * 120,
          status: "uploading",
        },
      ],
      onAttachFiles: vi.fn(),
      onRemoveAttachment,
    }),
  );

  expect(screen.getByText("quarterly-report.pdf")).toBeInTheDocument();
  expect(screen.getByText("Uploading...")).toBeInTheDocument();
  fireEvent.click(
    screen.getByRole("button", { name: "Remove quarterly-report.pdf" }),
  );
  expect(onRemoveAttachment).toHaveBeenCalledWith("att-1");
});

test("collapses an oversized paste into a pasted-text chip", () => {
  const onAddPastedText = vi.fn();
  const onDraftChange = vi.fn();
  render(composer({ onDraftChange, onAddPastedText }));

  const text = "A".repeat(PASTE_AS_ATTACHMENT_THRESHOLD + 1);
  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => text },
  });

  // preventDefault was called, so the browser's inline insertion is suppressed.
  expect(notCancelled).toBe(false);
  expect(onAddPastedText).toHaveBeenCalledWith(text);
  expect(onDraftChange).not.toHaveBeenCalled();
});

test("drops the selected draft text when a large paste replaces a selection", () => {
  const onAddPastedText = vi.fn();
  const onDraftChange = vi.fn();
  render(composer({ draft: "old draft", onDraftChange, onAddPastedText }));

  const textbox = screen.getByRole("textbox") as HTMLTextAreaElement;
  // Select the entire existing draft, as a "select-all then paste to replace" gesture.
  textbox.selectionStart = 0;
  textbox.selectionEnd = "old draft".length;
  const text = "A".repeat(PASTE_AS_ATTACHMENT_THRESHOLD + 1);
  fireEvent.paste(textbox, { clipboardData: { getData: () => text } });

  // The selected text is removed so it is not sent alongside the pasted block.
  expect(onDraftChange).toHaveBeenCalledWith("");
  expect(onAddPastedText).toHaveBeenCalledWith(text);
});

test("renders a pasted-text chip with a preview and badge, and removes it", () => {
  const onRemovePastedText = vi.fn();
  render(
    composer({
      onAddPastedText: vi.fn(),
      pastedTexts: [
        { id: "pasted-1", text: "first line\nsecond line", lineCount: 2 },
      ],
      onRemovePastedText,
    }),
  );

  expect(screen.getByText("Pasted")).toBeInTheDocument();
  expect(screen.getByText(/first line/)).toBeInTheDocument();
  fireEvent.click(
    screen.getByRole("button", { name: "Remove pasted text, 2 lines" }),
  );
  expect(onRemovePastedText).toHaveBeenCalledWith("pasted-1");
});

const pngFile = (name: string) =>
  new File([new Uint8Array([1])], name, { type: "image/png" });

test("attaches a pasted screenshot, synthesizing a filename for a nameless image", () => {
  const onAttachFiles = vi.fn();
  const onAddPastedText = vi.fn();
  render(composer({ onAttachFiles, onAddPastedText }));

  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => "", files: [pngFile("")] },
  });

  // The image is intercepted (native paste suppressed) and staged, not typed.
  expect(notCancelled).toBe(false);
  expect(onAddPastedText).not.toHaveBeenCalled();
  expect(onAttachFiles.mock.calls[0][0].map((f: File) => f.name)).toEqual([
    "pasted-image.png",
  ]);
});

test("preserves pasted text when the clipboard carries both text and an image rendering", () => {
  // Copying a cell range / rich content puts an image alongside text/plain; the
  // text is what the user meant, so it must not be hijacked into an attachment.
  const onAttachFiles = vi.fn();
  render(composer({ onAttachFiles, onAddPastedText: vi.fn() }));

  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: {
      getData: () => "col1\tcol2",
      files: [pngFile("image.png")],
    },
  });

  // Native text paste proceeds; the image is ignored.
  expect(notCancelled).toBe(true);
  expect(onAttachFiles).not.toHaveBeenCalled();
});

test("an idea's passage stages as its own card, with why this answer will not act", () => {
  const onRemove = vi.fn();
  render(
    composer({
      variant: "start",
      draft: "Vibe Kanban",
      pastedTexts: [
        {
          id: "p1",
          text: "Vibe Kanban is a board.",
          lineCount: 1,
          outside: true,
          ideaId: "i1",
          source: "Tech news",
        },
      ],
      onRemovePastedText: onRemove,
    }),
  );
  expect(screen.getByTestId("passage-card")).toHaveTextContent(
    "Passage from “Tech news”",
  );
  expect(
    screen.getByText(
      "With a quoted passage: this answer changes no memories or schedules.",
    ),
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Remove the passage" }));
  expect(onRemove).toHaveBeenCalledWith("p1");
});

// Measuring collapses the textarea to "auto" for a moment. WebKit clamps the
// thread's scrollTop in that forced layout, so the form keeps its height until
// the new one is set.
test("auto-grow keeps the composer's height while it measures", () => {
  const heldAtMeasure: string[] = [];
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(
    function (this: HTMLElement) {
      return this.tagName === "FORM" ? 120 : 0;
    },
  );
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(
    function (this: HTMLElement) {
      if (this.tagName !== "TEXTAREA") return 0;
      heldAtMeasure.push(this.closest("form")?.style.minHeight ?? "");
      return 80;
    },
  );
  const { rerender } = render(composer({ draft: "one", isSending: true }));
  rerender(composer({ draft: "one\ntwo", isSending: true }));
  const textarea = screen.getByPlaceholderText("Write a message...");
  expect(heldAtMeasure.length).toBeGreaterThan(0);
  expect(heldAtMeasure.every((held) => held === "120px")).toBe(true);
  expect(textarea.closest("form")?.style.minHeight).toBe("");
  expect(textarea.style.height).toBe("80px");
});
