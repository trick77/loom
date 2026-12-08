import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { resetModelInfoForTest } from "../api/model";
import { UNSUPPORTED_FILE_MESSAGE } from "./attachmentFiles";
import { Composer } from "./Composer";
import {
  PASTE_AS_ATTACHMENT_LINE_THRESHOLD,
  PASTE_AS_ATTACHMENT_THRESHOLD,
} from "./pastedText";
import type { ComposerAttachment } from "./useDocumentAttachments";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  resetModelInfoForTest();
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
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
    />,
  );
  expect(await screen.findByText("Some Model")).toBeInTheDocument();
});

test("reports unsupported picker files instead of silently ignoring them", () => {
  const onAttachFiles = vi.fn();
  const onAttachError = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={onAttachFiles}
      onAttachError={onAttachError}
    />,
  );

  const composer = screen.getByRole("textbox").closest("form");
  expect(composer).not.toBeNull();
  const input = composer!.querySelector('input[type="file"]');
  expect(input).not.toBeNull();

  const zip = new File(["binary"], "archive.zip", { type: "application/zip" });
  fireEvent.change(input!, { target: { files: [zip] } });

  expect(onAttachFiles).not.toHaveBeenCalled();
  expect(onAttachError).toHaveBeenCalledWith(
    "Unsupported file type. Use PDF, DOCX, PPTX, XLSX, TXT, MD, CSV, JSON, HTML, PNG, JPG, WEBP, or GIF.",
  );
});

test("attaches supported picker files and reports unsupported companions", () => {
  const onAttachFiles = vi.fn();
  const onAttachError = vi.fn();
  const note = new File(["hello"], "notes.txt", { type: "text/plain" });
  const unsupported = new File(["binary"], "installer.exe", {
    type: "application/octet-stream",
  });
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={onAttachFiles}
      onAttachError={onAttachError}
    />,
  );

  const composer = screen.getByRole("textbox").closest("form");
  expect(composer).not.toBeNull();
  const input = composer!.querySelector('input[type="file"]');
  expect(input).not.toBeNull();

  fireEvent.change(input!, {
    target: {
      files: [note, unsupported],
    },
  });

  expect(onAttachFiles).toHaveBeenCalledWith([note]);
  expect(onAttachError).toHaveBeenCalledWith(
    "Unsupported file type. Use PDF, DOCX, PPTX, XLSX, TXT, MD, CSV, JSON, HTML, PNG, JPG, WEBP, or GIF.",
  );
});

test("focuses the textarea and moves the caret to the end when focusSignal changes", () => {
  function renderComposer(focusSignal: number) {
    return (
      <Composer
        variant="thread"
        draft="retry me"
        focusSignal={focusSignal}
        isSending={false}
        placeholder="Write a message..."
        onDraftChange={() => undefined}
        onSend={() => undefined}
        onStop={() => undefined}
      />
    );
  }
  const { rerender } = render(renderComposer(0));
  const textarea = screen.getByRole("textbox") as HTMLTextAreaElement;
  // Mount does not steal focus (signal unchanged from its initial value).
  expect(textarea).not.toHaveFocus();

  rerender(renderComposer(1));
  expect(textarea).toHaveFocus();
  expect(textarea.selectionStart).toBe("retry me".length);
  expect(textarea.selectionEnd).toBe("retry me".length);
});

test("renders uploading attachment previews inside the composer", () => {
  const attachments: ComposerAttachment[] = [
    {
      id: "att-1",
      filename: "quarterly-report.pdf",
      mimeType: "application/pdf",
      sizeBytes: 1024 * 120,
      status: "uploading",
    },
  ];

  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      attachments={attachments}
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={vi.fn()}
      onRemoveAttachment={() => undefined}
    />,
  );

  expect(screen.getByText("quarterly-report.pdf")).toBeInTheDocument();
  expect(screen.getByText("PDF")).toBeInTheDocument();
  expect(screen.getByText("Uploading...")).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Remove quarterly-report.pdf" }),
  ).toBeInTheDocument();
});

test("shows a thumbnail for previewable image attachments", () => {
  vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:image-preview");
  const attachments: ComposerAttachment[] = [
    {
      id: "att-1",
      filename: "screenshot.png",
      mimeType: "image/png",
      sizeBytes: 1024,
      status: "queued",
      previewUrl: URL.createObjectURL(
        new File(["png"], "screenshot.png", { type: "image/png" }),
      ),
    },
  ];

  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      attachments={attachments}
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={vi.fn()}
      onRemoveAttachment={() => undefined}
    />,
  );

  expect(
    document.querySelector('img[src="blob:image-preview"]'),
  ).toBeInTheDocument();
  // The image thumbnail carries its type as a pill badge overlaid inside the
  // image — identical to how it renders once sent, so the two read the same end
  // to end. The filename text card is dropped for images (it could be clipped).
  expect(screen.getByText("PNG")).toBeInTheDocument();
  expect(screen.queryByText("screenshot.png")).not.toBeInTheDocument();
});

test("keeps attachment previews above the draft text area", () => {
  const attachments: ComposerAttachment[] = [
    {
      id: "att-1",
      filename: "diagram.pdf",
      mimeType: "application/pdf",
      sizeBytes: 1024,
      status: "ready",
    },
  ];

  render(
    <Composer
      variant="thread"
      draft={"Long draft\n".repeat(60)}
      isSending={false}
      placeholder="Write a message..."
      attachments={attachments}
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={vi.fn()}
      onRemoveAttachment={() => undefined}
    />,
  );

  const attachment = screen.getByText("diagram.pdf");
  const textbox = screen.getByRole("textbox");
  const attachmentStrip = screen.getByLabelText("Message attachments");

  expect(
    attachment.compareDocumentPosition(textbox) &
      Node.DOCUMENT_POSITION_FOLLOWING,
  ).not.toBe(0);
  expect(attachmentStrip).toHaveClass("flex-none", "overflow-y-auto");
});

test("removes an attachment preview before send", () => {
  const onRemoveAttachment = vi.fn();
  const attachments: ComposerAttachment[] = [
    {
      id: "att-1",
      filename: "notes.txt",
      mimeType: "text/plain",
      sizeBytes: 18,
      status: "ready",
    },
  ];

  render(
    <Composer
      variant="start"
      draft=""
      isSending={false}
      placeholder="How can I help you today?"
      attachments={attachments}
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={vi.fn()}
      onRemoveAttachment={onRemoveAttachment}
    />,
  );

  fireEvent.click(screen.getByRole("button", { name: "Remove notes.txt" }));

  expect(onRemoveAttachment).toHaveBeenCalledWith("att-1");
});

test("collapses an oversized paste into a pasted-text chip", () => {
  const onAddPastedText = vi.fn();
  const onDraftChange = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={onDraftChange}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={onAddPastedText}
    />,
  );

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
  render(
    <Composer
      variant="thread"
      draft="old draft"
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={onDraftChange}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={onAddPastedText}
    />,
  );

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

test("collapses a tall paste that exceeds the line threshold under the char limit", () => {
  const onAddPastedText = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={onAddPastedText}
    />,
  );

  // Many short lines: well under the character limit, but past the line threshold.
  const text = "x\n".repeat(PASTE_AS_ATTACHMENT_LINE_THRESHOLD + 1);
  expect(text.length).toBeLessThanOrEqual(PASTE_AS_ATTACHMENT_THRESHOLD);
  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => text },
  });

  expect(notCancelled).toBe(false);
  expect(onAddPastedText).toHaveBeenCalledWith(text);
});

test("leaves a paste at the threshold inline", () => {
  const onAddPastedText = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={onAddPastedText}
    />,
  );

  const text = "A".repeat(PASTE_AS_ATTACHMENT_THRESHOLD);
  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => text },
  });

  // Default paste proceeds (not cancelled) and no chip is created.
  expect(notCancelled).toBe(true);
  expect(onAddPastedText).not.toHaveBeenCalled();
});

test("renders a pasted-text chip with a preview and badge, and removes it", () => {
  const onRemovePastedText = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={vi.fn()}
      pastedTexts={[
        { id: "pasted-1", text: "first line\nsecond line", lineCount: 2 },
      ]}
      onRemovePastedText={onRemovePastedText}
    />,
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
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={onAttachFiles}
      onAddPastedText={onAddPastedText}
    />,
  );

  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => "", files: [pngFile("")] },
  });

  // The image is intercepted (native paste suppressed) and staged, not typed.
  expect(notCancelled).toBe(false);
  expect(onAddPastedText).not.toHaveBeenCalled();
  expect(onAttachFiles).toHaveBeenCalledTimes(1);
  expect(onAttachFiles.mock.calls[0][0].map((f: File) => f.name)).toEqual([
    "pasted-image.png",
  ]);
});

test("preserves pasted text when the clipboard carries both text and an image rendering", () => {
  // Copying a cell range / rich content puts an image alongside text/plain; the
  // text is what the user meant, so it must not be hijacked into an attachment.
  const onAttachFiles = vi.fn();
  const onDraftChange = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={onDraftChange}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={onAttachFiles}
      onAddPastedText={vi.fn()}
    />,
  );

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

test("reports an unsupported pasted image type instead of silently ignoring it", () => {
  const onAttachFiles = vi.fn();
  const onAttachError = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAttachFiles={onAttachFiles}
      onAttachError={onAttachError}
    />,
  );

  const tiff = new File([new Uint8Array([1])], "shot.tiff", {
    type: "image/tiff",
  });
  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => "", files: [tiff] },
  });

  expect(notCancelled).toBe(false);
  expect(onAttachFiles).not.toHaveBeenCalled();
  expect(onAttachError).toHaveBeenCalledWith(UNSUPPORTED_FILE_MESSAGE);
});

test("ignores a pasted image when attachments are unavailable (incognito)", () => {
  // Incognito renders without onAttachFiles; the image branch is skipped and the
  // paste falls through to normal text handling without crashing.
  const onAddPastedText = vi.fn();
  render(
    <Composer
      variant="thread"
      draft=""
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      onAddPastedText={onAddPastedText}
    />,
  );

  const notCancelled = fireEvent.paste(screen.getByRole("textbox"), {
    clipboardData: { getData: () => "", files: [pngFile("")] },
  });

  expect(notCancelled).toBe(true);
  expect(onAddPastedText).not.toHaveBeenCalled();
});

test("an idea's passage stages as its own card, with why this answer will not act", () => {
  const onRemove = vi.fn();
  render(
    <Composer
      variant="start"
      draft="Vibe Kanban"
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
      pastedTexts={[
        {
          id: "p1",
          text: "Vibe Kanban is a board.",
          lineCount: 1,
          outside: true,
          ideaId: "i1",
          source: "Tech news",
        },
      ]}
      onRemovePastedText={onRemove}
    />,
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
  const { rerender } = render(
    <Composer
      variant="thread"
      draft="one"
      isSending
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
    />,
  );
  rerender(
    <Composer
      variant="thread"
      draft={"one\ntwo"}
      isSending
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
    />,
  );
  const textarea = screen.getByPlaceholderText("Write a message...");
  expect(heldAtMeasure.length).toBeGreaterThan(0);
  expect(heldAtMeasure.every((held) => held === "120px")).toBe(true);
  expect(textarea.closest("form")?.style.minHeight).toBe("");
  expect(textarea.style.height).toBe("80px");
});

test("grows the slash suggestions from the composer's bottom-left", () => {
  const { container } = render(
    <Composer
      variant="thread"
      draft="/"
      isSending={false}
      placeholder="Write a message..."
      onDraftChange={() => undefined}
      onSend={() => undefined}
      onStop={() => undefined}
    />,
  );

  expect(screen.getByText("/mcp")).toBeInTheDocument();
  expect(container.querySelector(".ui-pop-in")).toHaveClass(
    "origin-bottom-left",
  );
});
