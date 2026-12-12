import { afterEach, expect, test, vi } from "vitest";
import {
  deleteThread,
  downloadArtifact,
  streamMessage,
  uploadImageAttachment,
  updateThread,
} from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
});

test("uploadImageAttachment maps chat attachment limit errors", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(new Response("{}", { status: 409 })),
  );

  await expect(
    uploadImageAttachment(
      new File(["png"], "screenshot.png", { type: "image/png" }),
    ),
  ).rejects.toThrow("A thread can have up to 10 attached files.");
});

test("updateThread patches the thread title", async () => {
  const updated = {
    id: "t1",
    title: "Renamed chat",
    starred: false,
    createdAt: "2026-05-30T00:00:00Z",
    updatedAt: "2026-05-30T00:00:01Z",
  };
  const fetchMock = vi.fn().mockResolvedValue(Response.json(updated));
  vi.stubGlobal("fetch", fetchMock);

  await expect(updateThread("t1", { title: "Renamed chat" })).resolves.toEqual(
    updated,
  );
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1", {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ title: "Renamed chat" }),
  });
});

test("streamMessage sends image attachment ids", async () => {
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(new TextEncoder().encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  const fetchMock = vi.fn().mockResolvedValue(new Response(body));
  vi.stubGlobal("fetch", fetchMock);

  await streamMessage(
    "t1",
    "describe this",
    {
      onUserMessage: vi.fn(),
      onDelta: vi.fn(),
      onAssistantMessage: vi.fn(),
      onThread: vi.fn(),
    },
    undefined,
    { imageAttachmentIds: ["art_image"] },
  );

  expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1/messages:stream", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Loom-Timezone": Intl.DateTimeFormat().resolvedOptions().timeZone,
    },
    body: JSON.stringify({
      content: "describe this",
      imageAttachmentIds: ["art_image"],
    }),
    // the stall watch's own signal, which it aborts on proof of a proxy
    signal: expect.any(AbortSignal),
  });
});

test("deleteThread deletes a thread", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(deleteThread("t1")).resolves.toBeUndefined();
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1", {
    method: "DELETE",
  });
});

test("streamMessage parses tool events", async () => {
  const body = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: tool_call\ndata: {"id":"call_1","name":"search__web","arguments":"{}"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: tool_result\ndata: {"id":"call_1","name":"search__web","content":"result"}\n\n',
        ),
      );
      controller.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(new Response(body, { status: 200 })),
  );
  const events: string[] = [];

  await streamMessage("t1", "Hi", {
    onUserMessage: () => undefined,
    onDelta: () => undefined,
    onAssistantMessage: () => undefined,
    onThread: () => undefined,
    onToolCall: (event) => events.push(`call:${event.name}`),
    onToolResult: (event) => events.push(`result:${event.content}`),
  });

  expect(events).toEqual(["call:search__web", "result:result"]);
});

test("downloadArtifact fetches the artifact blob", async () => {
  const blob = new Blob(["hello"], { type: "text/plain" });
  // Mock the response shape downloadArtifact relies on directly. Constructing a
  // real Response from a Blob calls blob.stream(), which jsdom's Blob lacks on
  // Node 22 (the CI runtime), so the test must not depend on it.
  const fetchMock = vi.fn().mockResolvedValue({
    status: 200,
    ok: true,
    blob: () => Promise.resolve(blob),
  });
  vi.stubGlobal("fetch", fetchMock);

  await expect(
    downloadArtifact("/api/artifacts/art_1/download"),
  ).resolves.toBeInstanceOf(Blob);
  expect(fetchMock).toHaveBeenCalledWith("/api/artifacts/art_1/download");
});

test("streamMessage's fetch aborts with the caller's signal", async () => {
  const controller = new AbortController();
  let sent: AbortSignal | undefined;
  const fetchMock = vi.fn((_url: string, init?: RequestInit) => {
    sent = init?.signal ?? undefined;
    return new Promise<Response>((_, reject) =>
      sent?.addEventListener("abort", () =>
        reject(new DOMException("aborted", "AbortError")),
      ),
    );
  });
  vi.stubGlobal("fetch", fetchMock);

  const streamed = streamMessage(
    "t1",
    "Hi",
    {
      onUserMessage: () => undefined,
      onDelta: () => undefined,
      onAssistantMessage: () => undefined,
      onThread: () => undefined,
    },
    controller.signal,
  );
  controller.abort();
  await expect(streamed).rejects.toMatchObject({ name: "AbortError" });
  expect(sent?.aborted).toBe(true);
});
