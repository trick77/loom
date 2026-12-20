import { act, renderHook } from "@testing-library/react";
import { expect, test, vi } from "vitest";

import {
  deleteArtifact,
  deleteDocument,
  DOCUMENT_MAX_ATTACHMENTS_PER_MESSAGE,
  indexDocument,
  uploadDocument,
  uploadImageAttachment,
} from "../api";
import {
  composerAttachmentFromArtifact,
  composerAttachmentFromMessageAttachment,
  createComposerAttachment,
  deleteUploadedAttachment,
  type ComposerAttachment,
  useDocumentAttachments,
} from "./useDocumentAttachments";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    deleteArtifact: vi.fn(),
    deleteDocument: vi.fn(),
    indexDocument: vi.fn(),
    listDocuments: vi.fn(),
    uploadDocument: vi.fn(),
    uploadImageAttachment: vi.fn(),
  };
});

function file(name: string): File {
  return new File(["hello"], name, { type: "text/plain" });
}

test("limits pending composer attachments to the per-message maximum", () => {
  const { result } = renderHook(() => useDocumentAttachments({}));

  act(() => {
    result.current.handleAttachFiles(
      Array.from(
        { length: DOCUMENT_MAX_ATTACHMENTS_PER_MESSAGE - 1 },
        (_, index) => file(`seed-${index}.txt`),
      ),
    );
  });
  act(() => {
    result.current.handleAttachFiles([
      file("extra-1.txt"),
      file("extra-2.txt"),
      file("extra-3.txt"),
    ]);
  });

  expect(result.current.attachments).toHaveLength(
    DOCUMENT_MAX_ATTACHMENTS_PER_MESSAGE,
  );
  expect(
    result.current.attachments[result.current.attachments.length - 1]?.filename,
  ).toBe("extra-1.txt");
  expect(result.current.attachNote).toBe(
    `You can attach up to ${DOCUMENT_MAX_ATTACHMENTS_PER_MESSAGE} files per message.`,
  );
});

test("uploadExistingAttachments awaits the document upload so its id is set before resolving", async () => {
  // Regression: a document attached on a new chat was uploaded fire-and-forget,
  // so the caller collected documentAttachmentIds before its id existed — the
  // model never saw the doc and it wasn't persisted. The flush must await the
  // upload so documentId is patched in before it resolves.
  vi.mocked(uploadDocument).mockResolvedValue({
    id: "doc_x",
    filename: "brief.txt",
    mimeType: "text/plain",
    sizeBytes: 5,
    status: "pending",
    createdAt: "2026-06-14T00:00:00Z",
  });
  vi.mocked(indexDocument).mockResolvedValue({
    id: "doc_x",
    filename: "brief.txt",
    mimeType: "text/plain",
    sizeBytes: 5,
    status: "embedded",
    createdAt: "2026-06-14T00:00:00Z",
  });
  const { result } = renderHook(() => useDocumentAttachments({}));
  const attachment = createComposerAttachment(file("brief.txt"), "queued");
  const patches: Record<string, Partial<ComposerAttachment>> = {};
  const onStatus = (id: string, patch: Partial<ComposerAttachment>) => {
    patches[id] = { ...patches[id], ...patch };
  };

  await act(async () => {
    await result.current.uploadExistingAttachments(
      [attachment],
      { threadId: "t1" },
      onStatus,
    );
  });

  expect(patches[attachment.id]?.documentId).toBe("doc_x");
  expect(patches[attachment.id]?.status).toBe("ready");
});

test("re-attached/rehydrated attachments are NOT marked composer-uploaded (data-loss guard)", () => {
  const reAttached = composerAttachmentFromArtifact({
    id: "art-1",
    displayFilename: "gen.png",
    mimeType: "image/png",
    sizeBytes: 1,
    downloadUrl: "/api/artifacts/art-1/download",
  });
  const rehydrated = composerAttachmentFromMessageAttachment({
    kind: "image",
    artifactId: "art-2",
    filename: "p.png",
    mimeType: "image/png",
    sizeBytes: 1,
    downloadUrl: "/api/artifacts/art-2/download",
  });
  expect(reAttached.uploadedByComposer).toBeUndefined();
  expect(rehydrated.uploadedByComposer).toBeUndefined();
});

test("deleteUploadedAttachment leaves a re-attached artifact untouched (data-loss guard)", () => {
  vi.mocked(deleteArtifact).mockClear();
  vi.mocked(deleteDocument).mockClear();
  // A re-attached generated image: carries an artifactId but no uploadedByComposer.
  deleteUploadedAttachment({
    id: "a",
    filename: "gen.png",
    mimeType: "image/png",
    sizeBytes: 1,
    status: "ready",
    artifactId: "art-keep",
  });
  expect(deleteArtifact).not.toHaveBeenCalled();
  expect(deleteDocument).not.toHaveBeenCalled();
});

test("removeAttachment deletes a composer-uploaded image server-side", async () => {
  vi.mocked(deleteArtifact).mockClear().mockResolvedValue(undefined);
  vi.mocked(uploadImageAttachment).mockResolvedValue({
    id: "art_up",
    displayFilename: "p.png",
    mimeType: "image/png",
    sizeBytes: 3,
    downloadUrl: "/api/artifacts/art_up/download",
  });
  // Vitest's own createObjectURL cannot read jsdom >= 31.3 Blobs; the preview URL is not under test.
  const createObjectURL = vi
    .spyOn(URL, "createObjectURL")
    .mockReturnValue("blob:preview");
  const { result } = renderHook(() =>
    useDocumentAttachments({ threadId: "t1" }),
  );

  await act(async () => {
    result.current.handleAttachFiles([
      new File(["png"], "p.png", { type: "image/png" }),
    ]);
  });
  createObjectURL.mockRestore();
  const uploaded = result.current.attachments[0];
  expect(uploaded?.artifactId).toBe("art_up");
  expect(uploaded?.uploadedByComposer).toBe(true);

  act(() => {
    result.current.removeAttachment(uploaded.id);
  });

  expect(result.current.attachments).toHaveLength(0);
  expect(deleteArtifact).toHaveBeenCalledWith("art_up");
});

test("staged attachments do not follow the user to another thread", () => {
  // Nothing resets the module mocks between tests in this file, and an earlier one
  // deletes an attachment — clear so the assertions below mean what they say.
  vi.clearAllMocks();
  const { result, rerender } = renderHook(
    ({ threadId }: { threadId: string }) =>
      useDocumentAttachments({ threadId }),
    { initialProps: { threadId: "t1" } },
  );

  act(() => {
    result.current.handleAttachFiles([file("notes.txt")]);
  });
  expect(result.current.attachments).toHaveLength(1);

  // The hosting panel is not remounted on a thread switch, so the hook has to
  // scope the staged files itself — otherwise they bind to the next thread on send.
  rerender({ threadId: "t2" });
  expect(result.current.attachments).toHaveLength(0);

  act(() => {
    result.current.handleAttachFiles([file("other.txt")]);
  });
  expect(result.current.attachments).toHaveLength(1);
  expect(result.current.attachments[0]?.filename).toBe("other.txt");

  // A re-render that does not change the thread leaves the staging alone.
  rerender({ threadId: "t2" });
  expect(result.current.attachments).toHaveLength(1);

  // Going back finds the first thread's file still staged — it was set aside, not
  // thrown away, so nothing was silently deleted or left orphaned server-side.
  rerender({ threadId: "t1" });
  expect(result.current.attachments).toHaveLength(1);
  expect(result.current.attachments[0]?.filename).toBe("notes.txt");
  expect(deleteDocument).not.toHaveBeenCalled();
  expect(deleteArtifact).not.toHaveBeenCalled();
});

test("removing a chip mid-upload aborts the request and deletes a late-arriving upload", async () => {
  let resolveUpload: (doc: {
    id: string;
    artifactId: string;
  }) => void = () => {};
  let signal: AbortSignal | undefined;
  vi.mocked(uploadDocument).mockImplementation(
    (_file, opts) =>
      new Promise((resolve) => {
        signal = opts?.signal;
        resolveUpload = resolve as typeof resolveUpload;
      }),
  );
  const { result } = renderHook(() =>
    useDocumentAttachments({ threadId: "t1" }),
  );
  act(() => {
    result.current.handleAttachFiles([file("slow.txt")]);
  });
  const id = result.current.attachments[0]?.id;
  if (id === undefined) throw new Error("attachment missing");

  act(() => {
    result.current.removeAttachment(id);
  });
  expect(signal?.aborted).toBe(true);
  expect(result.current.attachments).toHaveLength(0);

  // The server finished the upload before the abort landed: clean it up.
  await act(async () => {
    resolveUpload({ id: "d-late", artifactId: "a-late" });
    await Promise.resolve();
  });
  expect(deleteDocument).toHaveBeenCalledWith("d-late");
});
