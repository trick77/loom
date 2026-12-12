import { afterEach, describe, expect, test, vi } from "vitest";
import {
  deleteDocument,
  indexDocument,
  listDocuments,
  uploadDocument,
  uploadImageAttachment,
} from "./documents";

afterEach(() => {
  vi.unstubAllGlobals();
});

const document = {
  id: "doc_1",
  filename: "notes.pdf",
  mimeType: "application/pdf",
  sizeBytes: 1024,
  indexed: false,
  createdAt: "2026-06-01T00:00:00Z",
};

const image = {
  id: "art_1",
  displayFilename: "screenshot.png",
  mimeType: "image/png",
  sizeBytes: 42,
  downloadUrl: "/api/artifacts/art_1/download",
};

function stubFetch(response: unknown) {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function pdf() {
  return new File(["%PDF"], "notes.pdf", { type: "application/pdf" });
}

function png() {
  return new File(["png"], "screenshot.png", { type: "image/png" });
}

describe("uploadDocument", () => {
  test("posts the file with thread and project ids as multipart form data", async () => {
    const fetchMock = stubFetch(Response.json(document));

    await expect(
      uploadDocument(pdf(), { threadId: "t1", projectId: "p1" }),
    ).resolves.toEqual(document);

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/documents/upload");
    expect(init.method).toBe("POST");
    const form = init.body as FormData;
    expect(form.get("file")).toBeInstanceOf(File);
    expect(form.get("threadId")).toBe("t1");
    expect(form.get("projectId")).toBe("p1");
  });
});

describe("uploadImageAttachment", () => {
  test("posts the image to the image upload endpoint", async () => {
    const fetchMock = stubFetch(Response.json(image));

    await expect(uploadImageAttachment(png())).resolves.toEqual(image);

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/artifacts/images/upload");
    expect(init.method).toBe("POST");
    expect((init.body as FormData).get("file")).toBeInstanceOf(File);
  });

  test("maps 415 to an unsupported image format error", async () => {
    stubFetch(new Response("", { status: 415 }));

    await expect(uploadImageAttachment(png())).rejects.toThrow(
      "Unsupported image format",
    );
  });
});

test("listDocuments encodes the project id filter", async () => {
  const fetchMock = stubFetch(Response.json({ items: [document] }));

  await expect(listDocuments("p 1/x")).resolves.toEqual([document]);

  expect(fetchMock).toHaveBeenCalledWith("/api/documents?projectId=p%201%2Fx");
});

test("indexDocument posts to the index endpoint and returns the document", async () => {
  const fetchMock = stubFetch(Response.json({ ...document, indexed: true }));

  await expect(indexDocument("doc 1")).resolves.toEqual({
    ...document,
    indexed: true,
  });
  expect(fetchMock).toHaveBeenCalledWith("/api/documents/doc%201/index", {
    method: "POST",
  });
});

test("deleteDocument deletes the document", async () => {
  const fetchMock = stubFetch(new Response(null, { status: 204 }));

  await expect(deleteDocument("doc 1")).resolves.toBeUndefined();
  expect(fetchMock).toHaveBeenCalledWith("/api/documents/doc%201", {
    method: "DELETE",
  });
});
