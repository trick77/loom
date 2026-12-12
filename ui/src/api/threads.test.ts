import { afterEach, describe, expect, test, vi } from "vitest";
import { AuthExpiredError } from "./http";
import {
  bulkDeleteThreads,
  createThread,
  getThread,
  listThreadIds,
  listThreads,
  searchThreadContent,
  setThreadStarred,
  stopMessage,
  queueMessage,
  deleteQueuedMessage,
} from "./threads";

afterEach(() => {
  vi.unstubAllGlobals();
});

const thread = {
  id: "t1",
  title: "Chat",
  starred: false,
  createdAt: "2026-06-01T00:00:00Z",
  updatedAt: "2026-06-01T00:00:00Z",
};

function stubFetch(response: unknown) {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("listThreads", () => {
  test("omits the query string when no params are given", async () => {
    const fetchMock = stubFetch(
      Response.json({ items: [thread], nextCursor: null }),
    );

    await expect(listThreads()).resolves.toEqual({
      items: [thread],
      nextCursor: null,
    });
    expect(fetchMock).toHaveBeenCalledWith("/api/threads");
  });

  test("builds the full query for every parameter", async () => {
    const fetchMock = stubFetch(Response.json({ items: [] }));

    await listThreads({
      projectId: "p1",
      starred: false,
      archived: true,
      search: "vpn setup",
      limit: 25,
      cursor: "c1",
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads?projectId=p1&starred=false&archived=true&search=vpn+setup&limit=25&cursor=c1",
    );
  });

  test("throws AuthExpiredError on 401", async () => {
    stubFetch(new Response("", { status: 401 }));

    await expect(listThreads()).rejects.toBeInstanceOf(AuthExpiredError);
  });
});

test("listThreadIds requests every id when no search is given", async () => {
  const fetchMock = stubFetch(Response.json(["t1", "t2"]));

  await expect(listThreadIds()).resolves.toEqual(["t1", "t2"]);
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/ids");
});

test("searchThreadContent splits the snippet out of each returned thread", async () => {
  const fetchMock = stubFetch(
    Response.json({ items: [{ ...thread, snippet: "…vpn…" }] }),
  );

  await expect(searchThreadContent({ query: "vpn" })).resolves.toEqual([
    { thread, snippet: "…vpn…" },
  ]);
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/search?q=vpn");
});

test("createThread posts the project id and title", async () => {
  const fetchMock = stubFetch(Response.json(thread));

  await createThread({ projectId: "p1", title: "Chat" });

  expect(fetchMock).toHaveBeenCalledWith("/api/threads", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ projectId: "p1", title: "Chat" }),
  });
});

test("getThread reads the thread and encodes the id", async () => {
  const fetchMock = stubFetch(Response.json({ thread, messages: [] }));

  await expect(getThread("t 1")).resolves.toEqual({ thread, messages: [] });
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/t%201");
});

test.each([
  [true, "star"],
  [false, "unstar"],
])("setThreadStarred(%s) posts to the %s endpoint", async (starred, action) => {
  const fetchMock = stubFetch(Response.json({ ...thread, starred }));

  await expect(setThreadStarred("t1", starred)).resolves.toEqual({
    ...thread,
    starred,
  });
  expect(fetchMock).toHaveBeenCalledWith(`/api/threads/t1/${action}`, {
    method: "POST",
  });
});

test("bulkDeleteThreads posts the thread ids and returns the deleted count", async () => {
  const fetchMock = stubFetch(Response.json({ deleted: 2 }));

  await expect(bulkDeleteThreads(["t1", "t2"])).resolves.toEqual({
    deleted: 2,
  });
  expect(fetchMock).toHaveBeenCalledWith("/api/threads:delete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ threadIds: ["t1", "t2"] }),
  });
});

describe("stopMessage", () => {
  test("names the source and the send it stops", async () => {
    const fetchMock = stubFetch(new Response(null, { status: 204 }));

    await stopMessage("t1", "escape", "send-1");

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stop?source=escape&sendId=send-1",
      expect.objectContaining({ method: "POST" }),
    );
  });

  test("resolves false when no stream was registered yet", async () => {
    stubFetch(Response.json({ error: "no active stream" }, { status: 409 }));

    await expect(stopMessage("t1")).resolves.toEqual({
      stopped: false,
      queued: [],
    });
  });

  test("hands back the messages queued behind the turn", async () => {
    const queued = [
      {
        id: "q1",
        threadId: "t1",
        content: "later",
        pastedTexts: [],
        clientMessageId: "send-2",
        createdAt: "2026-01-01T00:00:00Z",
      },
    ];
    stubFetch(Response.json({ queued }));

    await expect(stopMessage("t1")).resolves.toEqual({
      stopped: true,
      queued,
    });
  });
});

describe("queueMessage", () => {
  test("posts the message with its send id", async () => {
    const fetchMock = stubFetch(new Response(null, { status: 202 }));

    await queueMessage("t1", "and then?", "send-2");

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:queue",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          content: "and then?",
          clientMessageId: "send-2",
        }),
      }),
    );
    // The turn it starts reads its date in the user's zone.
    const headers = new Headers(fetchMock.mock.calls[0][1].headers);
    expect(headers.get("X-Loom-Timezone")).toBe(
      Intl.DateTimeFormat().resolvedOptions().timeZone,
    );
  });

  test("reports a deleted queued message, and false when it is gone", async () => {
    stubFetch(new Response(null, { status: 204 }));
    await expect(deleteQueuedMessage("t1", "send-2")).resolves.toBe(true);
    stubFetch(Response.json({ error: "not found" }, { status: 404 }));
    await expect(deleteQueuedMessage("t1", "send-2")).resolves.toBe(false);
  });
});
