/// <reference types="node" />
import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, test, vi } from "vitest";
import App from "./App";
import { GeneratedArtifactCard } from "./chat/GeneratedArtifactCard";
import { possibleGreetings } from "./chat/threadUtils";
import { escapeRegExp } from "./search/highlight";
import { makeSchedule } from "./test/schedules";

beforeEach(() => {
  window.history.replaceState({}, "", "/");
  Object.defineProperty(window, "localStorage", {
    configurable: true,
    value: memoryStorage(),
  });
});

let restoreURLObjectMethods: (() => void) | null = null;

afterEach(() => {
  restoreURLObjectMethods?.();
  restoreURLObjectMethods = null;
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function stubURLObjectMethods(
  createObjectURL: (blob: Blob | MediaSource) => string,
  revokeObjectURL: (url: string) => void,
) {
  const originalCreateObjectURL = URL.createObjectURL;
  const originalRevokeObjectURL = URL.revokeObjectURL;
  Object.defineProperty(URL, "createObjectURL", {
    configurable: true,
    value: createObjectURL,
  });
  Object.defineProperty(URL, "revokeObjectURL", {
    configurable: true,
    value: revokeObjectURL,
  });
  restoreURLObjectMethods = () => {
    Object.defineProperty(URL, "createObjectURL", {
      configurable: true,
      value: originalCreateObjectURL,
    });
    Object.defineProperty(URL, "revokeObjectURL", {
      configurable: true,
      value: originalRevokeObjectURL,
    });
  };
}

function memoryStorage(): Storage {
  const values = new Map<string, string>();
  return {
    get length() {
      return values.size;
    },
    clear() {
      values.clear();
    },
    getItem(key: string) {
      return values.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(values.keys())[index] ?? null;
    },
    removeItem(key: string) {
      values.delete(key);
    },
    setItem(key: string, value: string) {
      values.set(key, value);
    },
  };
}

test("renders signed-out screen when /api/me returns 401", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(new Response("", { status: 401 })),
  );

  render(<App />);

  expect(await screen.findByRole("link", { name: /sign in/i })).toHaveAttribute(
    "href",
    "/api/auth/login",
  );
  expect(screen.getByText("Loom")).toBeInTheDocument();
});

test("renders authenticated shell for signed-in users", async () => {
  vi.stubGlobal("fetch", basicSignedInFetch());

  render(<App />);

  expect(
    await screen.findByRole("button", { name: /new thread/i }),
  ).toBeInTheDocument();
  expect(await screen.findByText(greetingPattern("Jan"))).toBeInTheDocument();
  expect(screen.getByText("Jan")).toBeInTheDocument();
  expect(screen.getByText("Unlimited Plan")).toBeInTheDocument();
  expect(screen.queryByText("user")).not.toBeInTheDocument();
  expect(window.location.pathname).toBe("/new");
});

test("seeds the browser locale into a profile that has no language yet", async () => {
  // basicSignedInFetch returns /api/me with no responseLanguage; the jsdom
  // navigator locale resolves to `en`, so the profile is seeded with `en`.
  const fetchMock = basicSignedInFetch();
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);

  await screen.findByRole("button", { name: /new thread/i });
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/me",
      expect.objectContaining({
        method: "PATCH",
        body: JSON.stringify({ responseLanguage: "en" }),
      }),
    ),
  );
});

test("opens the artifact library from the sidebar, and a chat from it", async () => {
  const thread = threadFixture();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me") {
        return Response.json({
          id: "u1",
          username: "jan",
          role: "user",
          displayName: "Jan",
        });
      }
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [thread], nextCursor: null });
      if (url === "/api/threads/t1")
        return Response.json({ thread, messages: [] });
      if (isArtifactListURL(url)) {
        return Response.json({
          items: [
            {
              id: "art_1",
              threadId: "t1",
              threadTitle: "Existing chat",
              displayFilename: "notes.txt",
              mimeType: "text/plain",
              sizeBytes: 1024,
              modifiedAt: new Date().toISOString(),
              downloadUrl: "/api/artifacts/art_1/download",
            },
          ],
          nextCursor: null,
        });
      }
      if (url.startsWith("/api/artifacts/summary?"))
        return Response.json({ olderCount: 0, months: [] });
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);

  fireEvent.click(await screen.findByRole("button", { name: "Artifacts" }));

  expect(
    await screen.findByRole("heading", { name: "Artifacts" }),
  ).toBeInTheDocument();
  expect(await screen.findByText("notes.txt")).toBeInTheDocument();
  expect(window.location.pathname).toBe("/artifacts");

  fireEvent.click(
    screen.getByRole("button", { name: "Open chat Existing chat" }),
  );
  await waitFor(() => expect(window.location.pathname).toBe("/thread/t1"));
});

// isArtifactListURL matches the Artifacts page's list request, whatever its
// window bounds (they follow the clock).
function isArtifactListURL(url: string): boolean {
  return url.startsWith("/api/artifacts?");
}

test("the sidebar opens memory, ideas and schedules, a schedule row its page", async () => {
  const signedIn = basicSignedInFetch();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === "/api/schedules")
        return Response.json([makeSchedule()]);
      return signedIn(input);
    }),
  );

  render(<App />);

  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  expect(window.location.pathname).toBe("/memory");
  fireEvent.click(screen.getByRole("button", { name: "Ideas" }));
  expect(window.location.pathname).toBe("/ideas");
  fireEvent.click(screen.getByRole("button", { name: "Schedules" }));
  expect(window.location.pathname).toBe("/schedules");

  fireEvent.click(await screen.findByText("Cinema scout"));
  expect(window.location.pathname).toBe("/schedules/s1");
});

test("declares the SVG, both PWA rasters and one maskable icon in the manifest", () => {
  const manifest = JSON.parse(
    readFileSync("public/site.webmanifest", "utf8"),
  ) as { icons?: { src?: string; type?: string; purpose?: string }[] };
  const icons = manifest.icons ?? [];

  // An earlier version of this test allowed ONLY SVG entries, on the reasoning
  // that a PNG here gives browsers a raster to prefer for the tab. The rasters
  // are back because an install needs them: Android has no SVG path for the
  // launcher icon, and it CROPS a maskable one to the central 80% circle. The
  // mark runs to 96% of its tile, so a dedicated 46% source (ui/icons/
  // icon-maskable.svg) is what makes that safe — it did not exist before, which
  // is why dropping the rasters looked free at the time. Do not re-delete them.
  expect(icons.map((i) => i.src)).toEqual([
    "/icon.svg",
    "/icon-192.png",
    "/icon-512.png",
    "/icon-maskable-512.png",
  ]);
  expect(icons.filter((i) => i.purpose === "maskable")).toHaveLength(1);
  for (const icon of icons) {
    expect(icon.type).toBe(
      icon.src?.endsWith(".svg") ? "image/svg+xml" : "image/png",
    );
  }
});

test("renders admin user list for admin users", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me") {
        return Response.json({
          id: "u1",
          username: "jan",
          role: "admin",
          displayName: "Jan",
        });
      }
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/admin/users") {
        return Response.json([
          { id: "u2", username: "sam", role: "user", displayName: "Sam" },
        ]);
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);

  fireEvent.click(await screen.findByRole("button", { name: /admin/i }));

  expect(await screen.findByText("Sam")).toBeInTheDocument();
});

test("loads projects and recent threads after sign in", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me") {
        return Response.json({
          id: "u1",
          username: "jan",
          role: "user",
          displayName: "Jan",
        });
      }
      if (url === "/api/projects") {
        return Response.json([
          {
            id: "p1",
            name: "School",
            description: "",
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
        ]);
      }
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "Algebra",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);

  expect(await screen.findByText("School")).toBeInTheDocument();
  expect(screen.getByText("Algebra")).toBeInTheDocument();
});

test("shows chat data load errors", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return new Response("", { status: 500 });
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);

  expect(
    await screen.findByText("Thread data failed to load."),
  ).toBeInTheDocument();
});

test("loads a project detail page and creates new chats inside the project", async () => {
  window.history.replaceState({}, "", "/projects/p1");
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(
        new TextEncoder().encode(
          'event: thread\ndata: {"id":"t-project-new","projectId":"p1","title":"Project brief","starred":false,"createdAt":"2026-05-30T00:00:00Z","updatedAt":"2026-05-30T00:00:01Z"}\n\n' +
            'event: assistant_message\ndata: {"id":"m1","threadId":"t-project-new","role":"assistant","content":"Done","createdAt":"2026-05-30T00:00:01Z"}\n\n' +
            "event: done\ndata: {}\n\n",
        ),
      );
      controller.close();
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([projectFixture()]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads?projectId=p1&limit=1000") {
        return Response.json({
          items: [
            {
              ...threadFixture(),
              id: "t-project",
              title: "Project chat",
              projectId: "p1",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads" && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as { title?: string };
        return Response.json({
          id: "t-project-new",
          projectId: "p1",
          title: body.title ?? "New thread",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        });
      }
      if (
        url === "/api/threads/t-project-new/messages:stream" &&
        init?.method === "POST"
      ) {
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);

  expect(
    await screen.findByRole("heading", { name: "Research" }),
  ).toBeInTheDocument();
  expect(
    await screen.findByRole("button", { name: /Project chat/ }),
  ).toBeInTheDocument();
  expect(screen.queryByText("Files")).not.toBeInTheDocument();
  expect(window.location.pathname).toBe("/projects/p1");
  const projectComposer = screen.getByPlaceholderText(
    "How can I help you today?",
  );
  expect(projectComposer).toHaveFocus();
  fireEvent.change(projectComposer, {
    target: { value: "Draft a brief" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));

  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ projectId: "p1", title: "Draft a brief" }),
      }),
    ),
  );
  await waitFor(() =>
    expect(window.location.pathname).toBe("/thread/t-project-new"),
  );
});

test("a failed start-screen upload keeps the picked project with the draft", async () => {
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([projectFixture()]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST")
        return Response.json({
          id: "t1",
          projectId: "p1",
          title: "Summarize this",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        });
      if (url === "/api/documents/upload" && init?.method === "POST")
        return new Response("boom", { status: 500 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(await screen.findByRole("option", { name: "Research" }));
  const textbox = screen.getByPlaceholderText("How can I help you today?");
  const fileInput = textbox
    .closest("form")
    ?.querySelector('input[type="file"]');
  if (fileInput === null || fileInput === undefined)
    throw new Error("file input missing");
  fireEvent.change(fileInput, {
    target: {
      files: [new File(["notes"], "notes.txt", { type: "text/plain" })],
    },
  });
  fireEvent.change(textbox, { target: { value: "Summarize this" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  await waitFor(() =>
    expect(screen.getByText(/failed to upload/i)).toBeInTheDocument(),
  );
  expect(screen.getByText("notes.txt")).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Remove Research" }),
  ).toBeInTheDocument();
});

test("a project picked while the last chat is being created stays picked", async () => {
  let releaseCreate: () => void = () => {};
  const created = new Promise<void>((resolve) => {
    releaseCreate = resolve;
  });
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new TextEncoder().encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects")
        return Response.json([
          projectFixture(),
          { ...projectFixture(), id: "p2", name: "Trip", description: "" },
        ]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") {
        await created;
        return Response.json({
          id: "t-first",
          projectId: "p1",
          title: "First",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        });
      }
      if (url === "/api/threads/t-first/messages:stream")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(await screen.findByRole("option", { name: "Research" }));
  fireEvent.change(screen.getByPlaceholderText("How can I help you today?"), {
    target: { value: "First" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads",
      expect.objectContaining({ method: "POST" }),
    ),
  );

  // The start screen stays usable while the thread is created: pick the next.
  fireEvent.click(screen.getByRole("button", { name: "Remove Research" }));
  fireEvent.click(screen.getByRole("button", { name: "Project" }));
  fireEvent.click(screen.getByRole("option", { name: "Trip" }));
  releaseCreate();

  await waitFor(() => expect(window.location.pathname).toBe("/thread/t-first"));
  fireEvent.click(screen.getAllByRole("button", { name: "New thread" })[0]);
  expect(
    await screen.findByRole("button", { name: "Remove Trip" }),
  ).toBeInTheDocument();
});

test("a start-screen chat's thread event stays out of another project's page", async () => {
  let streamController: ReadableStreamDefaultController<Uint8Array> | null =
    null;
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController = controller;
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects")
        return Response.json([
          projectFixture(),
          { ...projectFixture(), id: "p2", name: "Trip", description: "" },
        ]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads?projectId=p2&limit=1000")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST")
        return Response.json({
          id: "t-p1",
          projectId: "p1",
          title: "Draft a brief",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        });
      if (url === "/api/threads/t-p1/messages:stream")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(await screen.findByRole("option", { name: "Research" }));
  fireEvent.change(screen.getByPlaceholderText("How can I help you today?"), {
    target: { value: "Draft a brief" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  await waitFor(() => expect(window.location.pathname).toBe("/thread/t-p1"));

  // Open another project's page while the answer still streams.
  fireEvent.click(screen.getByRole("button", { name: "Trip" }));
  await screen.findByRole("heading", { name: "Trip" });

  // The event renames the thread, so its landing shows in the sidebar.
  await act(async () => {
    streamController?.enqueue(
      new TextEncoder().encode(
        'event: thread\ndata: {"id":"t-p1","projectId":"p1","title":"Brief drafted","starred":false,"createdAt":"2026-05-30T00:00:00Z","updatedAt":"2026-05-30T00:00:01Z"}\n\n' +
          "event: done\ndata: {}\n\n",
      ),
    );
    streamController?.close();
  });
  await screen.findByRole("button", { name: /Brief drafted/ });

  // Only the sidebar's recents row: the thread is Research's, not Trip's.
  expect(screen.getAllByRole("button", { name: /Brief drafted/ })).toHaveLength(
    1,
  );
});

test("starts a new chat in the project picked under the start composer", async () => {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(
        new TextEncoder().encode(
          'event: assistant_message\ndata: {"id":"m1","threadId":"t-picked","role":"assistant","content":"Done","createdAt":"2026-05-30T00:00:01Z"}\n\n' +
            "event: done\ndata: {}\n\n",
        ),
      );
      controller.close();
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([projectFixture()]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") {
        return Response.json({
          id: "t-picked",
          projectId: "p1",
          title: "Draft a brief",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        });
      }
      if (
        url === "/api/threads/t-picked/messages:stream" &&
        init?.method === "POST"
      ) {
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);

  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(await screen.findByRole("option", { name: "Research" }));
  expect(
    screen.getByRole("button", { name: "Remove Research" }),
  ).toBeInTheDocument();
  fireEvent.change(screen.getByPlaceholderText("How can I help you today?"), {
    target: { value: "Draft a brief" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));

  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ projectId: "p1", title: "Draft a brief" }),
      }),
    ),
  );
  await waitFor(() =>
    expect(window.location.pathname).toBe("/thread/t-picked"),
  );

  // The pick held for that one chat: the next starts without a project.
  fireEvent.click(screen.getAllByRole("button", { name: "New thread" })[0]);
  expect(
    await screen.findByRole("button", { name: "Project" }),
  ).toBeInTheDocument();
});

test("a project made from the start picker is picked, not opened", async () => {
  const created = {
    ...projectFixture(),
    id: "p2",
    name: "Trip",
    description: "",
  };
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects" && init?.method === "POST")
        return Response.json(created);
      if (url === "/api/projects") return Response.json([projectFixture()]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);

  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(screen.getByRole("option", { name: "New project" }));
  const dialog = await screen.findByRole("dialog", { name: /project/i });
  fireEvent.change(within(dialog).getAllByRole("textbox")[0], {
    target: { value: "Trip" },
  });
  fireEvent.submit(within(dialog).getAllByRole("textbox")[0].closest("form")!);

  expect(
    await screen.findByRole("button", { name: "Remove Trip" }),
  ).toBeInTheDocument();
  expect(window.location.pathname).toBe("/new");
});

test("a send on a thread that is still loading starts no new thread", async () => {
  window.history.replaceState({}, "", "/thread/t1");
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1") return new Promise<Response>(() => {});
      if (url === "/api/threads" && init?.method === "POST")
        return Response.json(
          { ...threadFixture(), id: "t2", title: "Hello" },
          { status: 201 },
        );
      return new Promise<Response>(() => {});
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  const composer = await screen.findByPlaceholderText("Write a message...");
  fireEvent.change(composer, { target: { value: "Hello" } });
  fireEvent.keyDown(composer, { key: "Enter" });

  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(fetchMock).not.toHaveBeenCalledWith(
    "/api/threads",
    expect.objectContaining({ method: "POST" }),
  );
  expect(window.location.pathname).toBe("/thread/t1");
});

test("adds a single chat to a project from the chat actions menu", async () => {
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([projectFixture()]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1") {
        if (init?.method === "PATCH")
          return Response.json({ ...threadFixture(), projectId: "p1" });
        return Response.json({ thread: threadFixture(), messages: [] });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Open thread actions" }),
  );
  fireEvent.click(
    await screen.findByRole("menuitem", { name: "Add to project" }),
  );
  const picker = await screen.findByRole("dialog", { name: "Add to project" });
  expect(picker).toHaveClass("ui-dialog-in");
  expect(picker.parentElement).toHaveClass("ui-scrim-in");
  fireEvent.click(within(picker).getByRole("button", { name: "Research" }));

  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1",
      expect.objectContaining({
        method: "PATCH",
        body: JSON.stringify({ projectId: "p1" }),
      }),
    ),
  );
  expect(
    screen.queryByRole("dialog", { name: "Add to project" }),
  ).not.toBeInTheDocument();
});

test("new chat navigation does not create a thread or sidebar entry", async () => {
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, _init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({
          items: [
            { ...threadFixture(), id: "existing", title: "Existing chat" },
          ],
          nextCursor: null,
        });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  const button = await screen.findByRole("button", { name: /new thread/i });
  fireEvent.click(button);
  fireEvent.click(button);

  expect(await screen.findByText(greetingPattern("jan"))).toBeInTheDocument();
  expect(window.location.pathname).toBe("/new");
  expect(
    await screen.findByRole("button", { name: "Existing chat" }),
  ).toBeInTheDocument();
  expect(
    fetchMock.mock.calls.filter(
      ([url, init]) =>
        String(url) === "/api/threads" && init?.method === "POST",
    ),
  ).toHaveLength(0);
});

test("shows the prompt optimistically before the server echoes the user_message", async () => {
  // Buffering proxies (e.g. corporate networks) can hold the whole SSE response until
  // the end, delaying the `user_message` event. The prompt must still appear on send.
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            id: "t1",
            title: "New thread",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          }),
          { status: 201 },
        );
      }
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.change(
    await screen.findByPlaceholderText("How can I help you today?"),
    {
      target: { value: "Ping with nothing streamed back yet" },
    },
  );
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  // The prompt is rendered without ANY SSE event being delivered — proving the bubble
  // is optimistic and not gated on the server's first event.
  expect(
    await screen.findByText("Ping with nothing streamed back yet"),
  ).toBeInTheDocument();

  // When the delayed user_message finally arrives, it reconciles in place — still
  // exactly one bubble, no duplicate.
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Ping with nothing streamed back yet","createdAt":"2026-05-30T00:00:00Z"}\n\n',
    ),
  );
  await waitFor(() =>
    expect(
      screen.getAllByText("Ping with nothing streamed back yet"),
    ).toHaveLength(1),
  );

  streamController.current?.close();
});

test("sends a deferred new-chat image with the first prompt and shows the prompt as the initial chat title", async () => {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"What is this image?","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_delta\ndata: {"content":"It is a small PNG."}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"It is a small PNG.","createdAt":"2026-05-30T00:00:01Z"}\n\n',
        ),
      );
      controller.close();
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as { title?: string };
        return Response.json(
          {
            id: "t1",
            title: body.title ?? "New thread",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          { status: 201 },
        );
      }
      if (url === "/api/artifacts/images/upload" && init?.method === "POST") {
        return Response.json({
          id: "art_image",
          threadId: "t1",
          displayFilename: "tiny.png",
          mimeType: "image/png",
          sizeBytes: 68,
          createdAt: "2026-05-30T00:00:00Z",
          downloadUrl: "/api/artifacts/art_image/download",
        });
      }
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);
  stubURLObjectMethods(
    () => "blob:tiny",
    () => undefined,
  );

  render(<App />);
  const textbox = await screen.findByPlaceholderText(
    "How can I help you today?",
  );
  const composer = textbox.closest("form");
  const fileInput = composer?.querySelector('input[type="file"]');
  if (fileInput === null || fileInput === undefined)
    throw new Error("file input missing");
  fireEvent.change(fileInput, {
    target: {
      files: [new File(["png"], "tiny.png", { type: "image/png" })],
    },
  });
  fireEvent.change(textbox, { target: { value: "What is this image?" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  expect(fetchMock).toHaveBeenCalledWith(
    "/api/threads",
    expect.objectContaining({
      method: "POST",
      body: JSON.stringify({ title: "What is this image?" }),
    }),
  );
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stream",
      expect.objectContaining({
        method: "POST",
        body: sendBody({
          content: "What is this image?",
          imageAttachmentIds: ["art_image"],
        }),
      }),
    ),
  );
  expect(fetchMock).toHaveBeenCalledWith(
    "/api/artifacts/images/upload",
    expect.objectContaining({ method: "POST" }),
  );
  // Once sent, the image renders from its stable artifact download URL (not the
  // ephemeral composer blob, which is revoked when the start screen is left).
  expect(
    document.querySelector('img[src="/api/artifacts/art_image/download"]'),
  ).toBeInTheDocument();
  expect(screen.queryByText("tiny.png")).not.toBeInTheDocument();
  expect(
    screen.queryByText("Files must be 25 MB or smaller."),
  ).not.toBeInTheDocument();
  expect(screen.queryByText("Attached tiny.png.")).not.toBeInTheDocument();
  expect(
    await screen.findByRole("button", { name: "What is this image?" }),
  ).toBeInTheDocument();
});

test('"Use in thread" references an existing artifact without re-uploading it', async () => {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Describe this","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"A robot.","createdAt":"2026-05-30T00:00:01Z"}\n\n',
        ),
      );
      controller.close();
    },
  });
  let imageUploadCalls = 0;
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({
          id: "u1",
          username: "jan",
          role: "user",
          displayName: "Jan",
        });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (isArtifactListURL(url)) {
        return Response.json({
          items: [
            {
              id: "art_1",
              threadId: "t0",
              displayFilename: "robot.png",
              mimeType: "image/png",
              sizeBytes: 1024,
              modifiedAt: "2026-06-10T12:00:00Z",
              downloadUrl: "/api/artifacts/art_1/download",
            },
          ],
          nextCursor: null,
        });
      }
      if (url.startsWith("/api/artifacts/summary?"))
        return Response.json({ olderCount: 0, months: [] });
      if (url === "/api/threads" && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as { title?: string };
        return Response.json(
          {
            id: "t1",
            title: body.title ?? "New thread",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          { status: 201 },
        );
      }
      if (url === "/api/artifacts/images/upload" && init?.method === "POST") {
        // The artifact already exists; re-uploading here would duplicate it. This
        // path must never be hit for a "Use in thread" hand-off.
        imageUploadCalls += 1;
        throw new Error("artifact was re-uploaded (duplicated)");
      }
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);

  // Open the library and pick "Use in thread" on the existing image artifact.
  fireEvent.click(await screen.findByRole("button", { name: "Artifacts" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Actions for robot.png" }),
  );
  fireEvent.click(
    await screen.findByRole("menuitem", { name: "Use in thread" }),
  );

  // Lands on the new-chat composer with the artifact pre-attached (preview points
  // at the existing download URL, not a freshly uploaded one).
  const textbox = await screen.findByPlaceholderText(
    "How can I help you today?",
  );
  expect(window.location.pathname).toBe("/new");
  expect(
    document.querySelector('img[src="/api/artifacts/art_1/download"]'),
  ).toBeInTheDocument();

  fireEvent.change(textbox, { target: { value: "Describe this" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  // The send references the existing artifact id; no upload call is made.
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stream",
      expect.objectContaining({
        method: "POST",
        body: sendBody({
          content: "Describe this",
          imageAttachmentIds: ["art_1"],
        }),
      }),
    ),
  );
  expect(imageUploadCalls).toBe(0);
  expect(fetchMock).not.toHaveBeenCalledWith(
    "/api/artifacts/images/upload",
    expect.anything(),
  );
});

test("active sidebar chat shows actions menu with locked entries", async () => {
  vi.stubGlobal(
    "fetch",
    chatThreadFetch(null, [
      { id: "m1", role: "assistant", content: "Earlier answer" },
    ]),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Open thread actions" }),
  );

  expect(
    await screen.findByRole("menu", { name: "Thread actions" }),
  ).toBeInTheDocument();
  expect(screen.getByRole("menuitem", { name: /^Star$/ })).toBeInTheDocument();
  expect(screen.getByRole("menuitem", { name: "Rename" })).toBeInTheDocument();
  expect(
    screen.getByRole("menuitem", { name: "Add to project" }),
  ).toBeDisabled();
  expect(screen.getByRole("menuitem", { name: "Delete" })).toBeInTheDocument();
});

test("stars and unstars a chat from the sidebar action menu and closes the menu", async () => {
  let starred = false;
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({
          items: [{ ...threadFixture(), starred }],
          nextCursor: null,
        });
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: { ...threadFixture(), starred },
          messages: [],
        });
      }
      if (url === "/api/threads/t1/star" && init?.method === "POST") {
        starred = true;
        return Response.json({ ...threadFixture(), starred: true });
      }
      if (url === "/api/threads/t1/unstar" && init?.method === "POST") {
        starred = false;
        return Response.json({ ...threadFixture(), starred: false });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  const sidebar = screen.getByRole("complementary");
  fireEvent.click(
    within(sidebar).getByRole("button", { name: "Open thread actions" }),
  );
  fireEvent.click(await screen.findByRole("menuitem", { name: "Star" }));
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1/star", {
      method: "POST",
    }),
  );
  expect(
    screen.queryByRole("menu", { name: "Thread actions" }),
  ).not.toBeInTheDocument();

  fireEvent.click(
    screen.getAllByRole("button", { name: "Open thread actions" })[0],
  );
  fireEvent.click(await screen.findByRole("menuitem", { name: "Unstar" }));
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1/unstar", {
      method: "POST",
    }),
  );
  expect(
    screen.queryByRole("menu", { name: "Thread actions" }),
  ).not.toBeInTheDocument();
});

test("renames a chat from the sidebar menu", async () => {
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [{ ...threadFixture(), title: "Existing chat" }],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1" && init?.method === "PATCH") {
        return Response.json({ ...threadFixture(), title: "Renamed chat" });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: { ...threadFixture(), title: "Existing chat" },
          messages: [],
        });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Open thread actions" }),
  );
  fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));

  expect(
    await screen.findByRole("dialog", { name: "Rename thread" }),
  ).toBeInTheDocument();
  const input = await screen.findByRole("textbox", { name: "Thread title" });
  expect(input).toHaveValue("Existing chat");
  fireEvent.change(input, { target: { value: "Renamed chat" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));

  expect(
    await screen.findByRole("button", { name: "Renamed chat" }),
  ).toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledWith(
    "/api/threads/t1",
    expect.objectContaining({
      method: "PATCH",
      body: JSON.stringify({ title: "Renamed chat" }),
    }),
  );
});

test("deletes the active chat from the sidebar menu after confirmation", async () => {
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [{ ...threadFixture(), title: "Existing chat" }],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1" && init?.method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: { ...threadFixture(), title: "Existing chat" },
          messages: [],
        });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Open thread actions" }),
  );
  fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

  const threadDialog = await screen.findByRole("dialog", {
    name: "Delete thread",
  });
  expect(threadDialog).toHaveClass("ui-dialog-in");
  expect(threadDialog.parentElement).toHaveClass("ui-scrim-in");
  expect(
    screen.getByText("Are you sure you want to delete this thread?"),
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Delete" }));

  await waitFor(() => expect(window.location.pathname).toBe("/new"));
  expect(
    screen.queryByRole("button", { name: "Existing chat" }),
  ).not.toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledWith("/api/threads/t1", {
    method: "DELETE",
  });
});

test("renders streamed assistant response", async () => {
  const stream = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode('event: assistant_delta\ndata: {"content":"Hel"}\n\n'),
      );
      controller.enqueue(
        encoder.encode('event: assistant_delta\ndata: {"content":"lo"}\n\n'),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Hello","createdAt":"2026-05-30T00:00:01Z"}\n\n',
        ),
      );
      controller.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "Existing chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  expect(await screen.findByText("Hello")).toBeInTheDocument();
});

// The thread title runs after assistant_message went out; its cost reaches the
// open thread as a message_cost event, and the Σ must show it without a reload.
test("updates the thread cost live from a message_cost event", async () => {
  const stream = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n' +
            'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Hello","createdAt":"2026-05-30T00:00:01Z","durationMs":2000,"completionTokens":100,"costNanoUsd":10000000}\n\n' +
            'event: message_cost\ndata: {"id":"m2","costNanoUsd":1000000000}\n\n' +
            "event: done\ndata: {}\n\n",
        ),
      );
      controller.close();
    },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/model")
        return Response.json({ model: "m", contextWindow: 1_000_000 });
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "Existing chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  // $0.01 on assistant_message, $1.00 once the settled cost arrived.
  expect(await screen.findByText(/Σ\s\$1\.00$/)).toBeInTheDocument();
});

test("turns the send button into a stop button while the assistant is running", async () => {
  const fetchMock = stoppingChatFetch();
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));

  const stopButton = await screen.findByRole("button", {
    name: "Stop response",
  });
  expect(stopButton).toBeEnabled();
  expect(stopButton).toHaveClass("bg-[#3a3a37]");
  expect(stopButton).not.toHaveClass("bg-accent");

  fireEvent.click(stopButton);

  await waitFor(() => {
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringMatching(
        /^\/api\/threads\/t1\/messages:stop\?source=stop_button&sendId=send-/,
      ),
      expect.objectContaining({ method: "POST" }),
    );
  });
  await waitFor(() => {
    expect(screen.getByRole("button", { name: "Send message" })).toBeDisabled();
  });
});

// queueingChatFetch serves a thread whose answer stays open until the test
// pushes more events, and records what was queued.
function queueingChatFetch(stopQueued: unknown[] = []) {
  const encoder = new TextEncoder();
  let controller: ReadableStreamDefaultController<Uint8Array> | null = null;
  const queued: { content: string; clientMessageId: string }[] = [];
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1")
        return Response.json({ thread: threadFixture(), messages: [] });
      if (url === "/api/threads/t1/messages:attach")
        return new Response(null, { status: 204 });
      if (url === "/api/threads/t1/messages:queue" && init?.method === "POST") {
        queued.push(JSON.parse(String(init.body)));
        return new Response(null, { status: 202 });
      }
      if (url.startsWith("/api/threads/t1/messages:stop")) {
        controller?.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
        controller?.close();
        return Response.json({ queued: stopQueued });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        const stream = new ReadableStream<Uint8Array>({
          start(c) {
            controller = c;
            c.enqueue(
              encoder.encode(
                'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
              ),
            );
          },
        });
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  const push = (event: string, data: unknown) =>
    controller?.enqueue(
      encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`),
    );
  const end = () => {
    push("done", {});
    controller?.close();
  };
  return { fetchMock, queued, push, end };
}

async function sendThenQueue(second: string) {
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  const input = await screen.findByPlaceholderText(/message/i);
  fireEvent.change(input, { target: { value: "Hi" } });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  await screen.findByRole("button", { name: "Stop response" });
  fireEvent.change(input, { target: { value: second } });
  fireEvent.click(screen.getByRole("button", { name: "Queue message" }));
}

test("a message sent while the answer streams is queued, then picked up", async () => {
  const chat = queueingChatFetch();
  vi.stubGlobal("fetch", chat.fetchMock);

  await sendThenQueue("And then?");

  const queuedList = await screen.findByRole("list", { name: "Queued" });
  expect(within(queuedList).getByText("And then?")).toBeInTheDocument();
  await waitFor(() => expect(chat.queued).toHaveLength(1));
  const sendId = chat.queued[0].clientMessageId;
  expect(chat.queued[0].content).toBe("And then?");

  // The turn picks it up at a tool boundary: the answer so far settles as a
  // segment, then the queued message arrives as sent.
  chat.push("assistant_segment", {
    id: "s1",
    threadId: "t1",
    role: "assistant",
    content: "Looked it up.",
    createdAt: "2026-05-30T00:00:01Z",
  });
  chat.push("user_message", {
    id: "m2",
    threadId: "t1",
    role: "user",
    content: "And then?",
    clientMessageId: sendId,
    createdAt: "2026-05-30T00:00:02Z",
  });
  chat.push("assistant_message", {
    id: "a1",
    threadId: "t1",
    role: "assistant",
    content: "Both answered.",
    createdAt: "2026-05-30T00:00:03Z",
  });
  chat.end();

  await screen.findByText("Both answered.");
  expect(
    screen.queryByRole("list", { name: "Queued" }),
  ).not.toBeInTheDocument();
  const transcript = screen.getByRole("region", { name: /transcript/i });
  const texts = within(transcript)
    .getAllByText(/^(Hi|Looked it up\.|And then\?|Both answered\.)$/)
    .map((node) => node.textContent);
  expect(texts).toEqual(["Hi", "Looked it up.", "And then?", "Both answered."]);
});

test("a failed follow-up turn neither restores the answered send nor loses the queue", async () => {
  const chat = queueingChatFetch();
  vi.stubGlobal("fetch", chat.fetchMock);

  await sendThenQueue("And then?");
  await waitFor(() => expect(chat.queued).toHaveLength(1));
  chat.push("assistant_message", {
    id: "a1",
    threadId: "t1",
    role: "assistant",
    content: "First answer.",
    createdAt: "2026-05-30T00:00:01Z",
  });
  // The server could not start the follow-up and hands the message back.
  chat.push("queue_returned", {
    queued: [
      {
        id: "q1",
        threadId: "t1",
        content: "And then?",
        pastedTexts: [],
        clientMessageId: chat.queued[0].clientMessageId,
        createdAt: "2026-05-30T00:00:02Z",
      },
    ],
  });
  chat.push("error", { error: "upstream down" });
  chat.end();

  await screen.findByText("upstream down");
  expect(screen.getByText("First answer.")).toBeInTheDocument();
  expect(screen.getByPlaceholderText(/message/i)).toHaveValue("And then?");
  expect(
    screen.queryByRole("list", { name: "Queued" }),
  ).not.toBeInTheDocument();
});

test("stopping hands the queued messages back to the composer", async () => {
  const chat = queueingChatFetch([
    {
      id: "q1",
      threadId: "t1",
      content: "Never mind",
      pastedTexts: [],
      clientMessageId: "send-x",
      createdAt: "2026-05-30T00:00:00Z",
    },
  ]);
  vi.stubGlobal("fetch", chat.fetchMock);

  await sendThenQueue("Never mind");
  await waitFor(() => expect(chat.queued).toHaveLength(1));
  fireEvent.click(screen.getByRole("button", { name: "Stop response" }));

  await waitFor(() =>
    expect(screen.getByPlaceholderText(/message/i)).toHaveValue("Never mind"),
  );
  expect(
    screen.queryByRole("list", { name: "Queued" }),
  ).not.toBeInTheDocument();
});

test("Escape stops the active assistant response", async () => {
  const fetchMock = stoppingChatFetch();
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));

  await screen.findByRole("button", { name: "Stop response" });
  fireEvent.keyDown(window, { key: "Escape" });

  await waitFor(() => {
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringMatching(
        /^\/api\/threads\/t1\/messages:stop\?source=escape&sendId=send-/,
      ),
      expect.objectContaining({ method: "POST" }),
    );
  });
});

test("a stop before any answer text is not reported as a dropped connection", async () => {
  // The server's cancel branch returns without a terminal event, so the stream
  // body simply ends once the stop request lands, before the client aborts.
  let stopped = false;
  let closeStream: (() => void) | null = null;
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1")
        return Response.json({ thread: threadFixture(), messages: [] });
      if (
        url.startsWith("/api/threads/t1/messages:stop") &&
        init?.method === "POST"
      ) {
        stopped = true;
        closeStream?.();
        // The closed body is observed before the stop response makes it back
        // over the network, so the run's catch runs before the client aborts.
        await new Promise((resolve) => setTimeout(resolve, 50));
        return new Response("", { status: 204 });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              new TextEncoder().encode(
                'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
              ),
            );
            if (stopped) controller.close();
            else closeStream = () => controller.close();
          },
        });
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  fireEvent.click(await screen.findByRole("button", { name: "Stop response" }));

  await waitFor(() => {
    expect(
      screen.queryByRole("button", { name: "Stop response" }),
    ).not.toBeInTheDocument();
  });
  expect(screen.queryByText(/connection dropped/i)).not.toBeInTheDocument();
});

test("a stop before the server registered the stream drops the fetch at once", async () => {
  const inner = stoppingChatFetch();
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).startsWith("/api/threads/t1/messages:stop"))
        return Response.json({ error: "no active stream" }, { status: 409 });
      return inner(input, init);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  fireEvent.click(await screen.findByRole("button", { name: "Stop response" }));

  await waitFor(() => {
    expect(
      screen.queryByRole("button", { name: "Stop response" }),
    ).not.toBeInTheDocument();
  });
});

test("a stopped answer stays on screen once the server has saved it", async () => {
  // The stop endpoint answers 204 as soon as it cancels; the server persists
  // the partial afterwards and only then sends assistant_message and done.
  let finishStream: (() => void) | null = null;
  const encoder = new TextEncoder();
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1")
        return Response.json({ thread: threadFixture(), messages: [] });
      if (
        url.startsWith("/api/threads/t1/messages:stop") &&
        init?.method === "POST"
      ) {
        setTimeout(() => finishStream?.(), 30);
        return new Response(null, { status: 204 });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              encoder.encode(
                'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n' +
                  'event: assistant_delta\ndata: {"content":"Partial answer"}\n\n',
              ),
            );
            finishStream = () => {
              controller.enqueue(
                encoder.encode(
                  'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Partial answer","createdAt":"2026-05-30T00:00:01Z"}\n\n' +
                    "event: done\ndata: {}\n\n",
                ),
              );
              controller.close();
            };
            init.signal?.addEventListener("abort", () => {
              controller.error(new DOMException("Aborted", "AbortError"));
            });
          },
        });
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send message" }));
  await screen.findByText("Partial answer");
  fireEvent.click(screen.getByRole("button", { name: "Stop response" }));

  await waitFor(() => {
    expect(
      screen.queryByRole("button", { name: "Stop response" }),
    ).not.toBeInTheDocument();
  });
  expect(screen.getByText("Partial answer")).toBeInTheDocument();
});

test("renders artifact card from streamed artifact event", async () => {
  const artifact = {
    id: "art_1",
    displayFilename: "notes.md",
    mimeType: "text/markdown; charset=utf-8",
    sizeBytes: 7,
    downloadUrl: "/api/artifacts/art_1/download",
  };
  const stream = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"make file","createdAt":"2026-06-03T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          `event: artifact\ndata: ${JSON.stringify(artifact)}\n\n`,
        ),
      );
      controller.enqueue(
        encoder.encode(
          `event: assistant_message\ndata: ${JSON.stringify({
            id: "m2",
            threadId: "t1",
            role: "assistant",
            content: "Created notes.md.",
            artifacts: [artifact],
            createdAt: "2026-06-03T00:00:01Z",
          })}\n\n`,
        ),
      );
      controller.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "make file" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  expect(await screen.findByText("notes.md")).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Download notes.md" }),
  ).toBeInTheDocument();
});

// The 144px thumbnail stretched to the card blurred charts: the card shows
// the original, a lazy plain image load (cached, never a blob fetch).
test("a sized image card shows the original; a giant one keeps its thumbnail", () => {
  const chart = {
    id: "art_1",
    displayFilename: "chart.png",
    mimeType: "image/png",
    sizeBytes: 12,
    downloadUrl: "/api/artifacts/art_1/download",
    thumbnailUrl: "/api/artifacts/art_1/thumbnail",
  };
  const { rerender } = render(
    <GeneratedArtifactCard artifact={{ ...chart, width: 1200, height: 630 }} />,
  );
  const img = screen.getByRole("img", { name: "chart.png" });
  expect(img).toHaveAttribute("src", "/api/artifacts/art_1/download");
  expect(img).toHaveAttribute("loading", "lazy");

  // 12000 x 12000 would stall the tab if decoded inline on scroll.
  rerender(
    <GeneratedArtifactCard
      artifact={{ ...chart, width: 12000, height: 12000 }}
    />,
  );
  expect(screen.getByRole("img", { name: "chart.png" })).toHaveAttribute(
    "src",
    "/api/artifacts/art_1/thumbnail",
  );

  // Past the server's own limit there is no thumbnail: no inline image, the
  // card still opens the lightbox.
  rerender(
    <GeneratedArtifactCard
      artifact={{
        ...chart,
        width: 12000,
        height: 12000,
        thumbnailUrl: undefined,
      }}
    />,
  );
  expect(screen.queryByRole("img", { name: "chart.png" })).toBeNull();
  expect(
    screen.getByRole("button", { name: "Preview chart.png" }),
  ).toBeInTheDocument();
});

test("clicking an image artifact opens a lightbox preview in the browser", async () => {
  const fetchMock = vi.fn(async () => {
    throw new Error("unexpected fetch");
  });
  vi.stubGlobal("fetch", fetchMock);

  render(
    <GeneratedArtifactCard
      artifact={{
        id: "art_1",
        displayFilename: "robot.png",
        mimeType: "image/png",
        sizeBytes: 12,
        downloadUrl: "/api/artifacts/art_1/download",
        thumbnailUrl: "/api/artifacts/art_1/thumbnail",
      }}
    />,
  );

  fireEvent.click(screen.getByRole("img", { name: "robot.png" }));

  // The lightbox overlay shows the full image straight from its URL: no
  // download and no host open call.
  const dialog = await screen.findByRole("dialog", {
    name: "Preview robot.png",
  });
  expect(dialog).toHaveClass("ui-scrim-in");
  expect(dialog.querySelector(".ui-dialog-in")).toBeNull();
  expect(
    within(dialog).getByRole("img", { name: "robot.png" }),
  ).toHaveAttribute("src", "/api/artifacts/art_1/download");
  expect(fetchMock).not.toHaveBeenCalled();

  // The close button dismisses the lightbox.
  fireEvent.click(
    within(dialog).getByRole("button", { name: "Close preview" }),
  );
  await waitFor(() => {
    expect(
      screen.queryByRole("dialog", { name: "Preview robot.png" }),
    ).not.toBeInTheDocument();
  });

  // Escape also closes it.
  fireEvent.click(screen.getByRole("img", { name: "robot.png" }));
  await screen.findByRole("dialog", { name: "Preview robot.png" });
  fireEvent.keyDown(window, { key: "Escape" });
  await waitFor(() => {
    expect(
      screen.queryByRole("dialog", { name: "Preview robot.png" }),
    ).not.toBeInTheDocument();
  });
});

test("restores persisted activity trace when reopening a chat", async () => {
  vi.stubGlobal(
    "fetch",
    chatThreadFetch(null, [
      {
        id: "m1",
        role: "user",
        content: "Search Lume",
      },
      {
        id: "m2",
        role: "assistant",
        content: "I found Lume.",
        activityTrace: [
          {
            id: "reasoning-1",
            type: "reasoning",
            content: "I should search current sources.",
            status: "done",
          },
          {
            id: "call_1",
            type: "tool",
            name: "search__web",
            status: "done",
            rawArguments: '{"query":"agentgateway kgateway"}',
            rawOutput:
              '{"results":[{"title":"Agentgateway","url":"https://agentgateway.dev","snippet":"Next generation proxy"}]}',
          },
        ],
      },
    ]),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));

  expect(await screen.findByText("I found Lume.")).toBeInTheDocument();
  const toggle = screen.getByRole("button", { name: /show activity/i });
  expect(
    screen.queryByText("I should search current sources."),
  ).not.toBeInTheDocument();

  fireEvent.click(toggle);

  expect(
    await screen.findByText("I should search current sources."),
  ).toBeInTheDocument();
  expect(screen.getByText("Agentgateway kgateway")).toBeInTheDocument();
  expect(screen.getByText("Agentgateway")).toBeInTheDocument();
  // The reasoning row shows the clock timeline node.
  expect(document.querySelector(".ui-activity-clock-icon")).not.toBeNull();
});

test("keeps active activity trace visible while assistant text is streaming", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
      controller.enqueue(
        new TextEncoder().encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_reasoning_delta\ndata: {"content":"I checked the source first."}\n\n',
    ),
  );
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_reasoning_title\ndata: {"id":"reasoning-1","title":"Checking the source"}\n\n',
    ),
  );
  const trace = await screen.findByRole("status", {
    name: /loom activity trace/i,
  });
  // The title opens the window; the body is shown without a click and the abstract
  // shimmers while still working.
  expect(
    await screen.findByText("I checked the source first."),
  ).toBeInTheDocument();
  expect(
    within(trace).getByRole("button", { name: /hide activity/i }),
  ).toBeInTheDocument();
  expect(document.querySelector(".ui-thinking-label-active")?.textContent).toBe(
    "Checking the source",
  );

  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":"Hel"}\n\n',
    ),
  );

  expect(await screen.findByText("Hel")).toBeInTheDocument();
  // The answer has started: the window collapses on its own, the abstract stops
  // shimmering, the tail dots clear, and the reasoning body hides behind the toggle.
  expect(
    await within(trace).findByRole("button", { name: /show activity/i }),
  ).toBeInTheDocument();
  expect(
    within(trace).queryByRole("button", { name: /hide activity/i }),
  ).not.toBeInTheDocument();
  await waitFor(() =>
    expect(
      within(trace).queryByText("I checked the source first."),
    ).not.toBeInTheDocument(),
  );
  await waitFor(() =>
    expect(document.querySelector(".ui-thinking-label-active")).toBeNull(),
  );
  await waitFor(() =>
    expect(document.querySelector(".ui-working-dots")).toBeNull(),
  );
  // Reasoning rows use the clock node — no per-row completion checkmark mid-stream.
  expect(
    document.querySelector(".ui-activity-trace-icon-reasoning-complete"),
  ).toBeNull();

  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Hello.","reasoningContent":"I checked the source first.","createdAt":"2026-05-30T00:00:01Z"}\n\n',
    ),
  );
  streamController.current?.enqueue(
    new TextEncoder().encode("event: done\ndata: {}\n\n"),
  );
  streamController.current?.close();

  expect(await screen.findByText("Hello.")).toBeInTheDocument();
  // The result is in: the thinking window collapses itself once the turn completes.
  const completedToggle = await screen.findByRole("button", {
    name: /show activity/i,
  });
  await waitFor(() =>
    expect(
      screen.queryByText("I checked the source first."),
    ).not.toBeInTheDocument(),
  );
  // Expanding the completed trace still reveals the clock timeline node and the Done cap.
  fireEvent.click(completedToggle);
  expect(screen.getByText("I checked the source first.")).toBeInTheDocument();
  expect(document.querySelector(".ui-activity-clock-icon")).not.toBeNull();
  expect(screen.getByText("Done")).toBeInTheDocument();
});

test("keeps the transcript pinned while an assistant response streams at the bottom", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
      controller.enqueue(
        new TextEncoder().encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  await screen.findByText("Hi");
  const transcript = screen.getByRole("region", {
    name: /conversation transcript/i,
  });
  let scrollHeight = 1000;
  let scrollTop = 900;
  Object.defineProperties(transcript, {
    clientHeight: { configurable: true, value: 100 },
    scrollHeight: {
      configurable: true,
      get: () => scrollHeight,
    },
    scrollTop: {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value;
      },
    },
  });

  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":"Hel"}\n\n',
    ),
  );
  await screen.findByText("Hel");
  await waitFor(() => expect(scrollTop).toBe(1000));

  scrollHeight = 1200;
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":"lo"}\n\n',
    ),
  );
  await screen.findByText("Hello");
  await waitFor(() => expect(scrollTop).toBe(1200));
});

function mcpStreamFetch(streamBody: string) {
  const stream = new ReadableStream({
    start(controller) {
      controller.enqueue(new TextEncoder().encode(streamBody));
      controller.close();
    },
  });
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/me")
      return Response.json({ id: "u1", username: "jan", role: "user" });
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30") {
      return Response.json({
        items: [
          {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
        ],
        nextCursor: null,
      });
    }
    if (url === "/api/threads/t1") {
      return Response.json({
        thread: {
          id: "t1",
          title: "Existing chat",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        },
        messages: [],
      });
    }
    if (url === "/api/threads/t1/messages:stream" && init?.method === "POST") {
      return new Response(stream, { status: 200 });
    }
    throw new Error(`unexpected fetch ${url}`);
  });
}

function chatThreadFetch(
  stream: ReadableStream<Uint8Array> | null,
  messages: Array<{
    id: string;
    role: "assistant" | "user";
    content: string;
    activityTrace?: unknown[];
    artifacts?: Array<{
      id: string;
      displayFilename: string;
      mimeType: string;
      sizeBytes: number;
      downloadUrl: string;
    }>;
  }> = [],
) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/me")
      return Response.json({ id: "u1", username: "jan", role: "user" });
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30") {
      return Response.json({
        items: [
          {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
        ],
        nextCursor: null,
      });
    }
    if (url === "/api/threads/t1") {
      return Response.json({
        thread: {
          id: "t1",
          title: "Existing chat",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        },
        messages: messages.map((message, index) => ({
          ...message,
          threadId: "t1",
          createdAt: `2026-05-30T00:00:0${index}Z`,
        })),
      });
    }
    if (
      url === "/api/threads/t1/messages:stream" &&
      init?.method === "POST" &&
      stream !== null
    ) {
      return new Response(stream, { status: 200 });
    }
    throw new Error(`unexpected fetch ${url}`);
  });
}

// stoppingChatFetch streams a turn that runs until stopped. A stop ends it the
// way the server does: the stream closes with done.
function stoppingChatFetch() {
  let endStream: (() => void) | null = null;
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/me")
      return Response.json({ id: "u1", username: "jan", role: "user" });
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30")
      return Response.json({ items: [threadFixture()], nextCursor: null });
    if (url === "/api/threads/t1")
      return Response.json({ thread: threadFixture(), messages: [] });
    if (
      url.startsWith("/api/threads/t1/messages:stop") &&
      init?.method === "POST"
    ) {
      endStream?.();
      return new Response("", { status: 204 });
    }
    if (url === "/api/threads/t1/messages:stream" && init?.method === "POST") {
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          const encoder = new TextEncoder();
          controller.enqueue(
            encoder.encode(
              'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
            ),
          );
          endStream = () => {
            controller.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
            controller.close();
          };
          init.signal?.addEventListener("abort", () => {
            controller.error(new DOMException("Aborted", "AbortError"));
          });
        },
      });
      return new Response(stream, { status: 200 });
    }
    throw new Error(`unexpected fetch ${url}`);
  });
}

function persistedMarkdownChatFetch() {
  const retryStreamBody =
    'event: assistant_message\ndata: {"id":"m4","threadId":"t1","role":"assistant","content":"Retried","createdAt":"2026-05-30T00:00:03Z"}\n\n' +
    "event: done\ndata: {}\n\n";
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/me")
      return Response.json({ id: "u1", username: "jan", role: "user" });
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30") {
      return Response.json({
        items: [
          {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
        ],
        nextCursor: null,
      });
    }
    if (url === "/api/threads/t1") {
      return Response.json({
        thread: {
          id: "t1",
          title: "Existing chat",
          starred: false,
          createdAt: "2026-05-30T00:00:00Z",
          updatedAt: "2026-05-30T00:00:00Z",
        },
        messages: [
          {
            id: "m1",
            threadId: "t1",
            role: "user",
            content: "Make a short report",
            createdAt: "2026-05-30T00:00:00Z",
          },
          {
            id: "m2",
            threadId: "t1",
            role: "assistant",
            content: "# Overview\n\nA **short** report.",
            createdAt: "2026-05-30T00:00:01Z",
          },
        ],
      });
    }
    if (url === "/api/threads/t1/messages:stream" && init?.method === "POST") {
      return new Response(
        new ReadableStream({
          start(controller) {
            controller.enqueue(new TextEncoder().encode(retryStreamBody));
            controller.close();
          },
        }),
        { status: 200 },
      );
    }
    throw new Error(`unexpected fetch ${url}`);
  });
}

function assistantEventForContent(content: string) {
  return `event: assistant_message\ndata: ${JSON.stringify({
    id: "m2",
    threadId: "t1",
    role: "assistant",
    content,
    createdAt: "2026-05-30T00:00:01Z",
  })}\n\n`;
}

async function sendMessageInExistingChat() {
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));
}

test("renders assistant markdown without rendering raw HTML", async () => {
  const content =
    "# Overview\\n\\nA **classic** film.\\n\\n- AI\\n- Control\\n\\n<div>raw html</div>";
  const event =
    `event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"${content}","createdAt":"2026-05-30T00:00:01Z"}\n\n` +
    "event: done\ndata: {}\n\n";
  vi.stubGlobal("fetch", mcpStreamFetch(event));

  await sendMessageInExistingChat();

  expect(
    await screen.findByRole("heading", { name: "Overview" }),
  ).toBeInTheDocument();
  expect(screen.getByText("classic").tagName).toBe("STRONG");
  expect(screen.getByRole("list")).toBeInTheDocument();
  expect(screen.getByText(/<div>raw html<\/div>/)).toBeInTheDocument();
  expect(document.querySelector(".ui-markdown div")).toBeNull();
  expect(
    screen.getByRole("button", { name: "Copy response" }),
  ).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Download response" }),
  ).not.toBeInTheDocument();
});

test("shows copy and retry actions for saved markdown assistant responses", async () => {
  const fetchMock = persistedMarkdownChatFetch();
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));

  expect(
    await screen.findByRole("heading", { name: "Overview" }),
  ).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Copy response" }),
  ).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Retry response" }),
  ).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Download response" }),
  ).not.toBeInTheDocument();
});

test("copying a markdown assistant response writes rendered plain text", async () => {
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("fetch", persistedMarkdownChatFetch());

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(await screen.findByRole("button", { name: "Copy response" }));

  expect(writeText).toHaveBeenCalledWith("Overview\n\nA short report.");
});

test("retrying a markdown assistant response loads the previous user message into the composer", async () => {
  const fetchMock = persistedMarkdownChatFetch();
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Retry response" }),
  );

  // Retry now populates the composer for manual editing instead of re-sending.
  const composer = (await screen.findByPlaceholderText(
    "Write a message...",
  )) as HTMLTextAreaElement;
  expect(composer.value).toBe("Make a short report");
  expect(fetchMock).not.toHaveBeenCalledWith(
    "/api/threads/t1/messages:stream",
    expect.objectContaining({ method: "POST" }),
  );
});

test("user message actions copy and retry the selected prompt", async () => {
  const writeText = vi.fn();
  const fetchMock = persistedMarkdownChatFetch();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.click(await screen.findByRole("button", { name: "Copy message" }));
  fireEvent.click(await screen.findByRole("button", { name: "Retry message" }));

  expect(writeText).toHaveBeenCalledWith("Make a short report");
  // Retry loads the prompt into the composer rather than re-sending it.
  const composer = (await screen.findByPlaceholderText(
    "Write a message...",
  )) as HTMLTextAreaElement;
  expect(composer.value).toBe("Make a short report");
  expect(fetchMock).not.toHaveBeenCalledWith(
    "/api/threads/t1/messages:stream",
    expect.objectContaining({ method: "POST" }),
  );
});

test("shows fenced file-like assistant output as a dedicated download response", async () => {
  const content =
    "```html\n<!doctype html>\n<html><body><h1>Report</h1></body></html>\n```";
  vi.stubGlobal(
    "fetch",
    mcpStreamFetch(
      assistantEventForContent(content) + "event: done\ndata: {}\n\n",
    ),
  );

  await sendMessageInExistingChat();

  expect(await screen.findByText("HTML response")).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Download HTML response" }),
  ).toBeInTheDocument();
  expect(screen.queryByText(/doctype html/i)).not.toBeInTheDocument();
  expect(
    screen.queryByRole("heading", { name: "Report" }),
  ).not.toBeInTheDocument();
});

test("does not render partial streamed HTML artifact content inline", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const encoder = new TextEncoder();
  const content =
    "```html\n<!doctype html>\n<html><body><h1>Report</h1></body></html>\n```";
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_delta\ndata: {"content":"```html\\n<!doctype html>\\n<html>"}\n\n',
        ),
      );
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  await sendMessageInExistingChat();

  expect(await screen.findByText("HTML response")).toBeInTheDocument();
  expect(
    screen.getByText(/Receiving file\.\.\. \d+\.\d KB received/),
  ).toBeInTheDocument();
  expect(screen.queryByText(/doctype html/i)).not.toBeInTheDocument();

  streamController.current?.enqueue(
    encoder.encode(
      `event: assistant_message\ndata: ${JSON.stringify({
        id: "m2",
        threadId: "t1",
        role: "assistant",
        content,
        createdAt: "2026-05-30T00:00:01Z",
      })}\n\n`,
    ),
  );
  streamController.current?.enqueue(
    encoder.encode("event: done\ndata: {}\n\n"),
  );
  streamController.current?.close();

  expect(
    await screen.findByRole("button", { name: "Download HTML response" }),
  ).toBeInTheDocument();
  expect(screen.queryByText(/Receiving file/)).not.toBeInTheDocument();
  expect(screen.queryByText(/doctype html/i)).not.toBeInTheDocument();
});

test("downloads fenced generated data without markdown fences", async () => {
  const objectURL = "blob:ui-response";
  let downloadedBlob: Blob | undefined;
  const createObjectURL = vi.fn((blob: Blob) => {
    downloadedBlob = blob;
    return objectURL;
  });
  const revokeObjectURL = vi.fn();
  vi.stubGlobal("URL", { ...URL, createObjectURL, revokeObjectURL });
  // CSV renders inline below 16 KB, so use a payload above the threshold to exercise download.
  const rows = Array.from({ length: 4000 }, (_, index) => `Ada,${index}`).join(
    "\n",
  );
  const body = `name,score\n${rows}`;
  const content = "```csv\n" + body + "\n```";
  vi.stubGlobal(
    "fetch",
    mcpStreamFetch(
      assistantEventForContent(content) + "event: done\ndata: {}\n\n",
    ),
  );

  await sendMessageInExistingChat();
  fireEvent.click(
    await screen.findByRole("button", { name: "Download CSV response" }),
  );

  expect(createObjectURL).toHaveBeenCalledTimes(1);
  // The URL is revoked on the next tick so the download is not cancelled.
  await waitFor(() => expect(revokeObjectURL).toHaveBeenCalledWith(objectURL));
  const blob = downloadedBlob;
  expect(blob).toBeInstanceOf(Blob);
  if (blob === undefined) throw new Error("expected download blob");
  await expect(blob.text()).resolves.toBe(body);
});

test("ignores stream events after switching threads", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
    },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "First chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
            {
              id: "t2",
              title: "Second chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "First chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (url === "/api/threads/t2") {
        return Response.json({
          thread: {
            id: "t2",
            title: "Second chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "First chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));
  fireEvent.click(await screen.findByRole("button", { name: "Second chat" }));
  const encoder = new TextEncoder();
  streamController.current?.enqueue(
    encoder.encode(
      'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Wrong thread answer","createdAt":"2026-05-30T00:00:01Z"}\n\n',
    ),
  );
  streamController.current?.close();

  expect(
    await screen.findByRole("heading", { name: "Second chat" }),
  ).toBeInTheDocument();
  expect(screen.queryByText("Wrong thread answer")).not.toBeInTheDocument();
});

test("keeps a running thread stream alive while browsing another chat", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  let streamSignalAborted = false;
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
    },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "First chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
            {
              id: "t2",
              title: "Second chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "First chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (url === "/api/threads/t2") {
        return Response.json({
          thread: {
            id: "t2",
            title: "Second chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        init.signal?.addEventListener("abort", () => {
          streamSignalAborted = true;
        });
        return new Response(stream, { status: 200 });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "First chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));
  await screen.findByRole("button", { name: "Stop response" });
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":"Already started"}\n\n',
    ),
  );
  expect(await screen.findByText("Already started")).toBeInTheDocument();

  fireEvent.click(await screen.findByRole("button", { name: "Second chat" }));

  expect(
    await screen.findByRole("heading", { name: "Second chat" }),
  ).toBeInTheDocument();
  expect(streamSignalAborted).toBe(false);
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":" while away"}\n\n',
    ),
  );
  expect(
    screen.queryByText("Already started while away"),
  ).not.toBeInTheDocument();

  fireEvent.click(await screen.findByRole("button", { name: "First chat" }));
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":" and back"}\n\n',
    ),
  );

  // Streaming-Text wird beim Rendern in Segment-<span>s aufgeteilt (Fade-in),
  // daher matcht ein Single-Node-findByText nicht mehr. Wir suchen das tiefste
  // Element, dessen gesamter Textinhalt dem erwarteten String entspricht.
  const fullStreamText = "Already started while away and back";
  expect(
    await screen.findByText((_content, element) => {
      if (element?.textContent !== fullStreamText) return false;
      return Array.from(element.children).every(
        (child) => child.textContent !== fullStreamText,
      );
    }),
  ).toBeInTheDocument();
});

test("keeps an unsent draft with the chat it was typed in", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "First chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
            {
              id: "t2",
              title: "Second chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1" || url === "/api/threads/t2") {
        const id = url.endsWith("t1") ? "t1" : "t2";
        return Response.json({
          thread: {
            id,
            title: id === "t1" ? "First chat" : "Second chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "First chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "half a question" },
  });

  // Another chat gets its own empty composer …
  fireEvent.click(screen.getByRole("button", { name: "Second chat" }));
  await waitFor(() =>
    expect(screen.getByPlaceholderText(/message/i)).toHaveValue(""),
  );

  // … as does the start screen …
  fireEvent.click(screen.getByRole("button", { name: "New thread" }));
  await waitFor(() =>
    expect(
      screen.getByPlaceholderText("How can I help you today?"),
    ).toHaveValue(""),
  );

  // … and the draft is still waiting where it was typed.
  fireEvent.click(screen.getByRole("button", { name: "First chat" }));
  await waitFor(() =>
    expect(screen.getByPlaceholderText(/message/i)).toHaveValue(
      "half a question",
    ),
  );
});

test("shows the open chat's draft while the next chat is still loading", async () => {
  // The route flips the instant a sidebar entry is clicked, but the panel keeps
  // rendering the previous chat until its replacement's fetch resolves. Keying the
  // composer off the route would put the next chat's draft over the previous
  // chat's transcript — and a send in that window would post it to the wrong one.
  let releaseSecondThread: (() => void) | null = null;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "First chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
            {
              id: "t2",
              title: "Second chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "First chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (url === "/api/threads/t2") {
        // Hold the second chat's load open so the in-between state is observable.
        await new Promise<void>((resolve) => {
          releaseSecondThread = resolve;
        });
        return Response.json({
          thread: {
            id: "t2",
            title: "Second chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "First chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "belongs to the first chat" },
  });

  fireEvent.click(screen.getByRole("button", { name: "Second chat" }));
  await waitFor(() => expect(releaseSecondThread).not.toBeNull());
  // Still the first chat on screen, so still its draft.
  expect(screen.getByPlaceholderText(/message/i)).toHaveValue(
    "belongs to the first chat",
  );

  releaseSecondThread!();
  await waitFor(() =>
    expect(screen.getByPlaceholderText(/message/i)).toHaveValue(""),
  );
});

test("surfaces the server error and keeps failed activity trace visible", async () => {
  const stream = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: tool_call\ndata: {"id":"call_1","name":"search__web","arguments":"{\\"query\\":\\"agentgateway\\"}"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: tool_result\ndata: {"id":"call_1","name":"search__web","content":"tool failed: timeout"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: error\ndata: {"error":"llm is not configured"}\n\n',
        ),
      );
      controller.close();
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  expect(await screen.findByText("llm is not configured")).toBeInTheDocument();
  expect(screen.getByPlaceholderText(/message/i)).toHaveValue("Hi");
  const traceToggle = screen.getByRole("button", { name: /activity/i });
  const trace = traceToggle.closest(".ui-activity-trace");
  expect(trace).not.toBeNull();
  expect(trace?.querySelector(".ui-thinking-label-active")).toBeNull();
  // The turn has ended (the request failed), so the trace collapses itself. Wait
  // for that collapse — isSending flips and the collapse effect runs after the
  // error text renders — then open it to inspect the failed timeline.
  if (traceToggle.getAttribute("aria-expanded") === "false") {
    fireEvent.click(traceToggle);
  }
  expect(
    within(trace as HTMLElement).getByRole("button", {
      name: /hide activity/i,
    }),
  ).toBeInTheDocument();
  expect(
    within(trace as HTMLElement).getByText("Agentgateway"),
  ).toBeInTheDocument();
  expect(within(trace as HTMLElement).getByText("Failed")).toBeInTheDocument();
});

test("reveals the message action icons only after the answer settles", async () => {
  const streamController: {
    current?: ReadableStreamDefaultController<Uint8Array>;
  } = {};
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController.current = controller;
      controller.enqueue(
        new TextEncoder().encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Hi","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
    },
  });
  vi.stubGlobal("fetch", chatThreadFetch(stream));

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  // While the answer streams, none of the action icons are rendered.
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_delta\ndata: {"content":"Here is the answer."}\n\n',
    ),
  );
  expect(await screen.findByText("Here is the answer.")).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: /read aloud/i }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: /copy response/i }),
  ).not.toBeInTheDocument();

  // Once the message settles they appear together with the metrics footer.
  streamController.current?.enqueue(
    new TextEncoder().encode(
      'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"Here is the answer.","createdAt":"2026-05-30T00:00:01Z"}\n\n',
    ),
  );
  streamController.current?.enqueue(
    new TextEncoder().encode("event: done\ndata: {}\n\n"),
  );
  streamController.current?.close();

  expect(
    await screen.findByRole("button", { name: /read aloud/i }),
  ).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: /copy response/i }),
  ).toBeInTheDocument();
});

function basicSignedInFetch(user: { role?: "admin" | "user" } = {}) {
  return vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/api/me") {
      return Response.json({
        id: "u1",
        username: "jan",
        role: user.role ?? "user",
        displayName: "Jan",
      });
    }
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30")
      return Response.json({ items: [], nextCursor: null });
    throw new Error(`unexpected fetch ${url}`);
  });
}

// sendBody matches a send's JSON body: exactly these fields, plus the
// client's generated send id.
function sendBody(fields: Record<string, unknown>) {
  return {
    asymmetricMatch(body: unknown) {
      const { clientMessageId, ...rest } = JSON.parse(String(body)) as {
        clientMessageId?: unknown;
      };
      return (
        typeof clientMessageId === "string" &&
        clientMessageId.startsWith("send-") &&
        JSON.stringify(rest) === JSON.stringify(fields)
      );
    },
    toString: () => `sendBody(${JSON.stringify(fields)})`,
  };
}

function threadFixture() {
  return {
    id: "t1",
    title: "Existing chat",
    starred: false,
    createdAt: "2026-05-30T00:00:00Z",
    updatedAt: "2026-05-30T00:00:00Z",
  };
}

function projectFixture() {
  return {
    id: "p1",
    name: "Research",
    description: "Project notes",
    createdAt: "2026-05-30T00:00:00Z",
    updatedAt: "2026-05-31T00:00:00Z",
  };
}

// greetingForNow now picks at random from a time/day-aware pool. Match any string
// it could render right now for `name` — built from possibleGreetings so the two
// stay in lockstep. Evaluated at call time, so it honours a stubbed Date.
function greetingPattern(name: string) {
  const options = possibleGreetings(name).map(escapeRegExp).join("|");
  return new RegExp(`^(${options})$`);
}

test("a newer shell error replaces a failed turn's error on that thread", async () => {
  // A failed turn's error is pinned to its own thread and has no dismissal of its
  // own, so without the newest-wins rule it would shadow every later failure there.
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30") {
        return Response.json({
          items: [
            {
              id: "t1",
              title: "Existing chat",
              starred: false,
              createdAt: "2026-05-30T00:00:00Z",
              updatedAt: "2026-05-30T00:00:00Z",
            },
          ],
          nextCursor: null,
        });
      }
      if (url === "/api/threads/t1") {
        return Response.json({
          thread: {
            id: "t1",
            title: "Existing chat",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          messages: [],
        });
      }
      if (
        url === "/api/threads/t1/messages:stream" &&
        init?.method === "POST"
      ) {
        return Response.json({ error: "the turn blew up" }, { status: 500 });
      }
      if (url === "/api/threads/t1/star" && init?.method === "POST") {
        return Response.json(
          { error: "could not star the chat" },
          { status: 500 },
        );
      }
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Existing chat" }));
  fireEvent.change(await screen.findByPlaceholderText(/message/i), {
    target: { value: "Hi" },
  });
  fireEvent.click(screen.getByRole("button", { name: /send/i }));

  const turnError = await screen.findByText(/the turn blew up/i);
  expect(turnError).toBeInTheDocument();

  // Now a shell failure on the same thread: it must win, not be swallowed.
  const sidebar = screen.getByRole("complementary");
  fireEvent.click(
    within(sidebar).getByRole("button", { name: "Open thread actions" }),
  );
  fireEvent.click(await screen.findByRole("menuitem", { name: "Star" }));

  await waitFor(() =>
    expect(screen.queryByText(/the turn blew up/i)).toBeNull(),
  );
  expect(screen.getByText(/thread failed to update/i)).toBeInTheDocument();
});

test("shows a new thread in Recents under the user's question, then swaps in the generated title", async () => {
  // The thread event now arrives only once the answer has finished — the title is
  // generated from the answer — so the sidebar must not wait for it to show the
  // thread at all, and while it waits the row carries the user's own question
  // (the thread's stored title) rather than a "New thread" placeholder.
  let push: (chunk: string) => void = () => undefined;
  let close: () => void = () => undefined;
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const encoder = new TextEncoder();
      push = (chunk) => controller.enqueue(encoder.encode(chunk));
      close = () => controller.close();
      push(
        'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"Why is the sky blue?","createdAt":"2026-05-30T00:00:00Z"}\n\n',
      );
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST")
        return Response.json(
          {
            id: "t1",
            title: "Why is the sky blue?",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          { status: 201 },
        );
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  const textbox = await screen.findByPlaceholderText(
    "How can I help you today?",
  );
  // Only the sidebar's new-thread button carries this label before sending.
  expect(screen.getAllByText("New thread")).toHaveLength(1);

  fireEvent.change(textbox, { target: { value: "Why is the sky blue?" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  // The entry appears in Recents while the answer is still streaming, labeled with
  // the question the server stored as the thread's title. The row is a button, so
  // this does not match the same text in the header or the user's own bubble.
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Why is the sky blue?" }),
    ).toBeInTheDocument(),
  );
  // No placeholder anywhere: the only "New thread" left is the sidebar's button.
  expect(screen.getAllByText("New thread")).toHaveLength(1);

  push(
    'event: thread\ndata: {"id":"t1","title":"Blue Sky Explanation","starred":false,"createdAt":"2026-05-30T00:00:00Z","updatedAt":"2026-05-30T00:00:00Z"}\n\n',
  );
  close();

  // Sidebar entry and thread header both pick up the generated title.
  await waitFor(() =>
    expect(screen.getAllByText("Blue Sky Explanation")).toHaveLength(2),
  );
  // Swapped in place, not added alongside: the question is gone from the sidebar.
  expect(
    screen.queryByRole("button", { name: "Why is the sky blue?" }),
  ).toBeNull();
  expect(screen.getAllByText("New thread")).toHaveLength(1);
});

test("a send from the start screen does not pull the user back after they navigated away", async () => {
  let resolveCreate: (response: Response) => void = () => {};
  const created = new Promise<Response>((resolve) => {
    resolveCreate = resolve;
  });
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const encoder = new TextEncoder();
      controller.enqueue(
        encoder.encode(
          'event: user_message\ndata: {"id":"m1","threadId":"t1","role":"user","content":"What is this?","createdAt":"2026-05-30T00:00:00Z"}\n\n',
        ),
      );
      controller.enqueue(
        encoder.encode(
          'event: assistant_message\ndata: {"id":"m2","threadId":"t1","role":"assistant","content":"A thing.","createdAt":"2026-05-30T00:00:01Z"}\n\n',
        ),
      );
      controller.enqueue(encoder.encode("event: done\ndata: {}\n\n"));
      controller.close();
    },
  });
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") return created;
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return new Response(stream, { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);

  render(<App />);
  const textbox = await screen.findByPlaceholderText(
    "How can I help you today?",
  );
  fireEvent.change(textbox, { target: { value: "What is this?" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads",
      expect.objectContaining({ method: "POST" }),
    ),
  );

  // Creating the thread is still in flight; the user goes to Projects meanwhile.
  fireEvent.click(await screen.findByRole("button", { name: "Projects" }));
  expect(
    await screen.findByRole("heading", { name: "Projects" }),
  ).toBeInTheDocument();

  resolveCreate(
    Response.json(
      {
        id: "t1",
        title: "What is this?",
        starred: false,
        createdAt: "2026-05-30T00:00:00Z",
        updatedAt: "2026-05-30T00:00:00Z",
      },
      { status: 201 },
    ),
  );
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stream",
      expect.objectContaining({ method: "POST" }),
    ),
  );

  // The turn ran, the thread is in Recents, and the user was left on Projects.
  expect(
    await screen.findByRole("button", { name: "What is this?" }),
  ).toBeInTheDocument();
  expect(window.location.pathname).toBe("/projects");
  expect(screen.getByRole("heading", { name: "Projects" })).toBeInTheDocument();
});

test("a failed admin user list is shown as an error, not as a sign-out", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "admin" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/admin/users")
        return Response.json({ error: "boom" }, { status: 500 });
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: /admin/i }));

  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Users failed to load.",
  );
  expect(screen.queryByRole("link", { name: /sign in/i })).toBeNull();
});

test("an expired session on the admin user list signs out", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "admin" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/admin/users")
        return Response.json({ error: "unauthorized" }, { status: 401 });
      throw new Error(`unexpected fetch ${url}`);
    }),
  );

  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: /admin/i }));

  expect(
    await screen.findByRole("link", { name: /sign in/i }),
  ).toBeInTheDocument();
  expect(screen.queryByText("Users failed to load.")).toBeNull();
});

test("a thread send that fails before the message is stored puts its file back", async () => {
  window.history.replaceState({}, "", "/thread/t1");
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json([]);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [threadFixture()], nextCursor: null });
      if (url === "/api/threads/t1")
        return Response.json({ thread: threadFixture(), messages: [] });
      if (url === "/api/artifacts/images/upload" && init?.method === "POST")
        return Response.json({
          id: "art_image",
          threadId: "t1",
          displayFilename: "tiny.png",
          mimeType: "image/png",
          sizeBytes: 3,
          createdAt: "2026-05-30T00:00:00Z",
          downloadUrl: "/api/artifacts/art_image/download",
        });
      if (url === "/api/threads/t1/messages:stream" && init?.method === "POST")
        return Response.json({ error: "boom" }, { status: 500 });
      return new Promise<Response>(() => {});
    },
  );
  vi.stubGlobal("fetch", fetchMock);
  stubURLObjectMethods(
    () => "blob:tiny",
    () => undefined,
  );

  render(<App />);
  const textbox = await screen.findByPlaceholderText("Write a message...");
  await screen.findByRole("heading", { name: "Existing chat" });
  const fileInput = textbox
    .closest("form")
    ?.querySelector('input[type="file"]');
  if (fileInput === null || fileInput === undefined)
    throw new Error("file input missing");
  fireEvent.change(fileInput, {
    target: { files: [new File(["png"], "tiny.png", { type: "image/png" })] },
  });
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/artifacts/images/upload",
      expect.objectContaining({ method: "POST" }),
    ),
  );
  fireEvent.change(textbox, { target: { value: "What is this image?" } });
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: /send message/i }),
    ).not.toBeDisabled(),
  );
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));

  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stream",
      expect.objectContaining({ method: "POST" }),
    ),
  );
  // The draft comes back for the retry, and the file with it.
  await waitFor(() =>
    expect(screen.getByPlaceholderText("Write a message...")).toHaveValue(
      "What is this image?",
    ),
  );
  await waitFor(() =>
    expect(
      within(textbox.closest("form")!).getByTitle("tiny.png"),
    ).toBeInTheDocument(),
  );
});

// startScreenUploadFixture serves a start-screen send whose staged files upload
// to /api/documents/upload; `fail` names the files whose first upload fails.
function startScreenUploadFixture(fail: string[], projects: unknown[] = []) {
  const uploads: string[] = [];
  const createBodies: unknown[] = [];
  const failed = new Set<string>();
  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/me")
        return Response.json({ id: "u1", username: "jan", role: "user" });
      if (url === "/api/projects") return Response.json(projects);
      if (url === "/api/threads?limit=30")
        return Response.json({ items: [], nextCursor: null });
      if (url === "/api/threads" && init?.method === "POST") {
        createBodies.push(JSON.parse(String(init.body)));
        return Response.json(
          {
            id: `t${createBodies.length}`,
            title: "Summarize these",
            starred: false,
            createdAt: "2026-05-30T00:00:00Z",
            updatedAt: "2026-05-30T00:00:00Z",
          },
          { status: 201 },
        );
      }
      if (url === "/api/documents/upload" && init?.method === "POST") {
        const file = (init.body as FormData).get("file") as File;
        uploads.push(file.name);
        if (fail.includes(file.name) && !failed.has(file.name)) {
          failed.add(file.name);
          return new Response("boom", { status: 500 });
        }
        return Response.json({
          id: `doc-${file.name}`,
          artifactId: `art-${file.name}`,
          filename: file.name,
          status: "ready",
        });
      }
      if (url.endsWith("/index")) return Response.json({});
      if (url.endsWith("/messages:stream") && init?.method === "POST")
        return new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(
                new TextEncoder().encode("event: done\ndata: {}\n\n"),
              );
              controller.close();
            },
          }),
          { status: 200 },
        );
      throw new Error(`unexpected fetch ${url}`);
    },
  );
  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, uploads, createBodies };
}

async function stageAndSend(files: string[]) {
  const textbox = await screen.findByPlaceholderText(
    "How can I help you today?",
  );
  const fileInput = textbox
    .closest("form")
    ?.querySelector('input[type="file"]');
  if (fileInput === null || fileInput === undefined)
    throw new Error("file input missing");
  fireEvent.change(fileInput, {
    target: {
      files: files.map((name) => new File(["x"], name, { type: "text/plain" })),
    },
  });
  fireEvent.change(textbox, { target: { value: "Summarize these" } });
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));
  await waitFor(() =>
    expect(screen.getByText(/failed to upload/i)).toBeInTheDocument(),
  );
}

test("a resend after a failed start-screen upload goes into the same thread and uploads only what failed", async () => {
  const { fetchMock, uploads, createBodies } = startScreenUploadFixture([
    "b.txt",
  ]);
  render(<App />);
  await stageAndSend(["a.txt", "b.txt"]);
  expect(uploads).toEqual(["a.txt", "b.txt"]);

  fireEvent.click(screen.getByRole("button", { name: /send message/i }));
  await waitFor(() => expect(window.location.pathname).toBe("/thread/t1"));
  // One thread, and a.txt, which had landed, is not uploaded again.
  expect(createBodies).toHaveLength(1);
  expect(uploads).toEqual(["a.txt", "b.txt", "b.txt"]);
  await waitFor(() =>
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/threads/t1/messages:stream",
      expect.objectContaining({
        body: sendBody({
          content: "Summarize these",
          documentAttachmentIds: ["doc-a.txt", "doc-b.txt"],
        }),
      }),
    ),
  );
});

test("a resend with another project picked starts its own thread", async () => {
  const { createBodies } = startScreenUploadFixture(
    ["a.txt"],
    [projectFixture()],
  );
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "Project" }));
  fireEvent.click(await screen.findByRole("option", { name: "Research" }));
  await stageAndSend(["a.txt"]);

  // The unsent thread is Research's; without a project the resend needs its own.
  fireEvent.click(screen.getByRole("button", { name: "Remove Research" }));
  fireEvent.click(screen.getByRole("button", { name: /send message/i }));
  await waitFor(() => expect(window.location.pathname).toBe("/thread/t2"));
  expect(createBodies).toEqual([
    { projectId: "p1", title: "Summarize these" },
    { title: "Summarize these" },
  ]);
});
