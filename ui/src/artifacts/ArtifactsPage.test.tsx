import "@testing-library/jest-dom/vitest";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { ArtifactsPage } from "./ArtifactsPage";
import * as api from "../api";
import type { Artifact, ArtifactSummary, Page } from "../api";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return {
    ...actual,
    deleteArtifact: vi.fn(),
    downloadArtifact: vi.fn(),
    getArtifactSummary: vi.fn(),
    listArtifacts: vi.fn(),
  };
});

const listArtifactsMock = vi.mocked(api.listArtifacts);
const summaryMock = vi.mocked(api.getArtifactSummary);
const deleteArtifactMock = vi.mocked(api.deleteArtifact);
const downloadArtifactMock = vi.mocked(api.downloadArtifact);

// Captures the live IntersectionObserver callbacks so tests can simulate the
// sentinel scrolling into view and triggering a "load more".
let intersectionCallbacks: Array<
  (entries: Array<{ isIntersecting: boolean }>) => void
> = [];

class MockIntersectionObserver {
  constructor(callback: (entries: Array<{ isIntersecting: boolean }>) => void) {
    intersectionCallbacks.push(callback);
  }
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

function triggerIntersection() {
  for (const callback of intersectionCallbacks) {
    callback([{ isIntersecting: true }]);
  }
}

function page(
  items: Artifact[],
  nextCursor: string | null = null,
): Page<Artifact> {
  return { items, nextCursor };
}

function summary(
  olderCount = 0,
  months: ArtifactSummary["months"] = [],
): ArtifactSummary {
  return { olderCount, months };
}

// Relative to "now" so the row's relative-time label ("… ago") is deterministic
// regardless of when the suite runs.
const recentIso = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString();

function artifact(overrides: Partial<Artifact>): Artifact {
  return {
    id: "art_file",
    threadId: "thread_1",
    displayFilename: "quarterly-board-update.pdf",
    mimeType: "application/pdf",
    sizeBytes: 1_400_000,
    modifiedAt: recentIso,
    downloadUrl: "/api/artifacts/art_file/download",
    ...overrides,
  };
}

const robot = artifact({
  id: "art_image",
  displayFilename: "robot.png",
  mimeType: "image/png",
  sizeBytes: 842 * 1024,
  downloadUrl: "/api/artifacts/art_image/download",
  thumbnailUrl: "/api/artifacts/art_image/thumbnail",
});

// A non-PDF, non-image file: it downloads on click (the preview modal is
// reserved for images and PDFs).
const textFile = artifact({
  id: "art_text",
  displayFilename: "notes.txt",
  mimeType: "text/plain",
  downloadUrl: "/api/artifacts/art_text/download",
});

function pageProps() {
  return {
    onOpenSidebar: vi.fn(),
    onSessionExpired: vi.fn(),
    onUseInThread: vi.fn(),
    onOpenThread: vi.fn(),
  };
}

function renderPage() {
  const props = pageProps();
  const view = render(<ArtifactsPage {...props} />);
  return { ...props, rerender: view.rerender, props };
}

// Pins the clock (Date only: timers stay real for the search debounce and
// findBy polling) to local midday, so no zone moves "now" to another day.
const now = new Date(2026, 10, 25, 12, 0, 0);
function pinClock() {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(now);
}

function daysAgo(days: number, hour = 10): string {
  return new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() - days,
    hour,
  ).toISOString();
}

const iso = (y: number, m: number, d = 1) => new Date(y, m, d).toISOString();

// A tile names its file twice (hover overlay, touch caption): find it by its
// button instead of its text.
const findRobotTile = () =>
  screen.findByRole("button", { name: "Preview robot.png" });

beforeEach(() => {
  intersectionCallbacks = [];
  vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
  // PdfLightbox turns the fetched blob into a `blob:` object URL; jsdom doesn't
  // implement these, so provide no-op stubs.
  URL.createObjectURL = vi.fn(() => "blob:mock");
  URL.revokeObjectURL = vi.fn();
  listArtifactsMock.mockResolvedValue(page([robot, artifact({})]));
  summaryMock.mockResolvedValue(summary());
  deleteArtifactMock.mockResolvedValue(undefined);
  downloadArtifactMock.mockResolvedValue(
    new Blob(["image-bytes"], { type: "image/png" }),
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

test("the default view asks for the last 30 days in one request", async () => {
  pinClock();
  renderPage();

  expect(
    await screen.findByRole("heading", { name: "Artifacts" }),
  ).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Last 30 days" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await screen.findByText("quarterly-board-update.pdf");
  const since = iso(2026, 9, 26);
  expect(listArtifactsMock).toHaveBeenCalledTimes(1);
  expect(listArtifactsMock).toHaveBeenCalledWith({
    type: "all",
    since,
    limit: 500,
    cursor: null,
  });
  expect(summaryMock).toHaveBeenCalledWith({ since, type: "all" });
});

test("the window groups into today, this week and this month", async () => {
  pinClock();
  listArtifactsMock.mockResolvedValue(
    page([
      artifact({
        id: "a",
        displayFilename: "today.txt",
        modifiedAt: daysAgo(0),
      }),
      artifact({
        id: "b",
        displayFilename: "week.txt",
        modifiedAt: daysAgo(3),
      }),
      artifact({
        id: "c",
        displayFilename: "old.txt",
        modifiedAt: daysAgo(20),
      }),
      artifact({
        id: "d",
        displayFilename: "older.txt",
        modifiedAt: daysAgo(29),
      }),
    ]),
  );
  renderPage();

  const today = await screen.findByRole("region", { name: "Today" });
  const week = screen.getByRole("region", { name: "This week" });
  const month = screen.getByRole("region", { name: "This month" });
  expect(within(today).getByText("today.txt")).toBeInTheDocument();
  expect(within(week).getByText("week.txt")).toBeInTheDocument();
  expect(within(month).getByText("old.txt")).toBeInTheDocument();
  expect(within(month).getByText("older.txt")).toBeInTheDocument();
  expect(within(month).getByText("2 artifacts")).toBeInTheDocument();
});

test("images render as tiles before the file rows", async () => {
  listArtifactsMock.mockResolvedValue(page([textFile, robot]));
  renderPage();

  const tileButton = await screen.findByRole("button", {
    name: "Preview robot.png",
  });
  const tile = tileButton.closest("li");
  // The thumbnail uses the small thumbnail endpoint.
  expect(
    within(tile!).getByRole("img", { name: "robot.png thumbnail" }),
  ).toHaveAttribute("src", "/api/artifacts/art_image/thumbnail");

  const row = screen.getByRole("button", { name: "Download notes.txt" });
  // Tiles come first, even though the server sent the file first.
  expect(
    tile!.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
});

test("search spans all time, ungrouped, and clearing it returns to the period", async () => {
  pinClock();
  listArtifactsMock.mockResolvedValue(
    page([
      artifact({ displayFilename: "today.txt", modifiedAt: daysAgo(0) }),
      artifact({
        id: "x",
        displayFilename: "ancient.txt",
        modifiedAt: iso(2019, 1),
      }),
    ]),
  );
  renderPage();
  await screen.findByRole("region", { name: "Today" });

  const box = screen.getByRole("textbox", {
    name: "Search file names and chats",
  });
  fireEvent.change(box, { target: { value: "robot" } });
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith({
      type: "all",
      search: "robot",
      limit: 200,
      cursor: null,
    });
  });
  await screen.findByText("ancient.txt");
  expect(screen.queryByRole("heading", { level: 2 })).toBeNull();

  fireEvent.change(box, { target: { value: "" } });
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith({
      type: "all",
      since: iso(2026, 9, 26),
      limit: 500,
      cursor: null,
    });
  });
  expect(
    await screen.findByRole("region", { name: "Today" }),
  ).toBeInTheDocument();
});

test("a year or a month period lists by calendar month", async () => {
  pinClock();
  summaryMock.mockResolvedValue(
    summary(3, [
      { month: "2026-11", count: 2 },
      { month: "2025-12", count: 2 },
      { month: "2025-10", count: 1 },
    ]),
  );
  listArtifactsMock.mockImplementation(async (params) => {
    if (params?.since === iso(2025, 0, 1))
      return page([
        artifact({
          id: "dec",
          displayFilename: "dec.txt",
          modifiedAt: iso(2025, 11, 20),
        }),
        artifact({
          id: "oct",
          displayFilename: "oct.txt",
          modifiedAt: iso(2025, 9, 3),
        }),
      ]);
    return page([]);
  });
  renderPage();

  fireEvent.click(await screen.findByRole("button", { name: "2025" }));
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith({
      type: "all",
      since: iso(2025, 0, 1),
      until: iso(2026, 0, 1),
      limit: 200,
      cursor: null,
    });
  });
  const december = await screen.findByRole("region", {
    name: "December 2025",
  });
  expect(within(december).getByText("dec.txt")).toBeInTheDocument();

  const picker = screen.getByRole("combobox", { name: "Pick month" });
  fireEvent.change(picker, { target: { value: "2025-10" } });
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        since: iso(2025, 9, 1),
        until: iso(2025, 10, 1),
      }),
    );
  });
});

test("the footer names older artifacts and jumps to their newest year", async () => {
  pinClock();
  summaryMock.mockResolvedValue(
    summary(4, [
      { month: "2026-11", count: 2 },
      { month: "2025-03", count: 4 },
    ]),
  );
  renderPage();
  expect(
    await screen.findByText(
      "4 older artifacts are not loaded. Find them via search or a period.",
    ),
  ).toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Show 2025" }));
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        since: iso(2025, 0, 1),
        until: iso(2026, 0, 1),
      }),
    );
  });
});

test("empty states tell the recent window, no artifacts and no match apart", async () => {
  pinClock();
  listArtifactsMock.mockResolvedValue(page([]));
  summaryMock.mockResolvedValue(summary(2, [{ month: "2024-02", count: 2 }]));
  const { unmount } = render(<ArtifactsPage {...pageProps()} />);
  expect(
    await screen.findByText(
      "Nothing in the last 30 days. Older artifacts are reachable via search or a period.",
    ),
  ).toBeInTheDocument();
  unmount();

  summaryMock.mockResolvedValue(summary());
  render(<ArtifactsPage {...pageProps()} />);
  expect(await screen.findByText("No artifacts yet.")).toBeInTheDocument();

  fireEvent.change(
    screen.getByRole("textbox", { name: "Search file names and chats" }),
    { target: { value: "zzz" } },
  );
  expect(
    await screen.findByText("No artifacts match your search."),
  ).toBeInTheDocument();
});

test("a delete drops the item and refreshes the summary", async () => {
  listArtifactsMock.mockResolvedValue(page([robot, textFile]));
  renderPage();
  await screen.findByText("notes.txt");
  await waitFor(() => expect(summaryMock).toHaveBeenCalledTimes(1));

  fireEvent.click(
    screen.getByRole("button", { name: "Actions for notes.txt" }),
  );
  fireEvent.click(screen.getByRole("menuitem", { name: "Delete" }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

  await waitFor(() => {
    expect(screen.queryByText("notes.txt")).toBeNull();
  });
  expect(deleteArtifactMock).toHaveBeenCalledWith("art_text");
  await waitFor(() => expect(summaryMock).toHaveBeenCalledTimes(2));
  expect(listArtifactsMock).toHaveBeenCalledTimes(1);
});

test("the window start stays put across re-renders (no refetch loop)", async () => {
  pinClock();
  const { rerender, props } = renderPage();
  await findRobotTile();
  vi.setSystemTime(new Date(2026, 10, 26, 12));
  rerender(<ArtifactsPage {...props} onOpenSidebar={vi.fn()} />);
  rerender(<ArtifactsPage {...props} onUseInThread={vi.fn()} />);
  await findRobotTile();
  expect(listArtifactsMock).toHaveBeenCalledTimes(1);
  expect(summaryMock).toHaveBeenCalledTimes(1);
});

test("a failed list says so; an expired session signs out", async () => {
  listArtifactsMock.mockRejectedValue(new Error("boom"));
  const first = render(<ArtifactsPage {...pageProps()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Artifacts failed to load.",
  );
  first.unmount();

  listArtifactsMock.mockRejectedValue(new api.AuthExpiredError());
  const { onSessionExpired } = renderPage();
  await waitFor(() => expect(onSessionExpired).toHaveBeenCalled());
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a tile opens the full image; a plain file row downloads", async () => {
  listArtifactsMock.mockResolvedValue(page([robot, textFile]));
  renderPage();

  fireEvent.click(
    await screen.findByRole("button", { name: "Preview robot.png" }),
  );
  const dialog = await screen.findByRole("dialog", {
    name: "Preview robot.png",
  });
  expect(
    within(dialog).getByRole("img", { name: "robot.png" }),
  ).toHaveAttribute("src", "/api/artifacts/art_image/download");
  expect(downloadArtifactMock).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: /close/i }));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Download notes.txt" }));
  await waitFor(() => {
    expect(downloadArtifactMock).toHaveBeenCalledWith(
      "/api/artifacts/art_text/download",
    );
  });
});

test("a tile's menu closes on Escape and offers rename", async () => {
  const renameMock = vi.spyOn(api, "renameArtifact").mockResolvedValue();
  listArtifactsMock.mockResolvedValue(page([robot]));
  renderPage();
  const actions = await screen.findByRole("button", {
    name: "Actions for robot.png",
  });

  fireEvent.click(actions);
  fireEvent.keyDown(document, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(actions);
  fireEvent.click(screen.getByRole("menuitem", { name: "Rename" }));
  const input = await screen.findByRole("textbox", {
    name: "Artifact filename",
  });
  fireEvent.change(input, { target: { value: "android" } });
  fireEvent.submit(input.closest("form")!);
  expect(
    await screen.findByRole("button", { name: "Preview android.png" }),
  ).toBeInTheDocument();
  expect(renameMock).toHaveBeenCalledWith("art_image", "android.png");
  renameMock.mockRestore();
});

test('offers "Use in thread" for an image artifact and reports the chosen artifact', async () => {
  const props = renderPage();
  await screen.findByText("quarterly-board-update.pdf");

  fireEvent.click(
    screen.getByRole("button", { name: "Actions for robot.png" }),
  );
  const useInThread = screen.getByRole("menuitem", { name: "Use in thread" });
  fireEvent.click(useInThread);
  expect(props.onUseInThread).toHaveBeenCalledWith(
    expect.objectContaining({ id: "art_image" }),
  );
});

test("a cleared search never comes back when typing resumes", async () => {
  renderPage();
  const box = await screen.findByRole("textbox", {
    name: "Search file names and chats",
  });
  fireEvent.change(box, { target: { value: "robot" } });
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({ search: "robot" }),
    );
  });
  // Cleared, then typed again before the debounce caught up with the clear.
  fireEvent.change(box, { target: { value: "" } });
  fireEvent.change(box, { target: { value: "x" } });
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({ search: "x" }),
    );
  });
  const searches = listArtifactsMock.mock.calls.filter(
    ([params]) => params?.search === "robot",
  );
  expect(searches).toHaveLength(1);
});

test("a tab shown again on a later day moves the window", async () => {
  pinClock();
  renderPage();
  await findRobotTile();
  await waitFor(() => expect(summaryMock).toHaveBeenCalledTimes(1));

  const visibility = vi
    .spyOn(document, "visibilityState", "get")
    .mockReturnValue("visible");
  vi.setSystemTime(new Date(2026, 10, 26, 9, 0));
  document.dispatchEvent(new Event("visibilitychange"));
  await waitFor(() => {
    expect(listArtifactsMock).toHaveBeenLastCalledWith({
      type: "all",
      since: iso(2026, 9, 27),
      limit: 500,
      cursor: null,
    });
  });
  expect(listArtifactsMock).toHaveBeenCalledTimes(2);
  visibility.mockRestore();
});

// More than one request holds the window: a later page must not put its tiles
// above rows on screen, and the older note waits for the window's end.
test("a recent window in pages appends below and notes older ones at its end", async () => {
  pinClock();
  summaryMock.mockResolvedValue(summary(4, [{ month: "2025-03", count: 4 }]));
  const late = {
    ...robot,
    id: "art_late",
    displayFilename: "late.png",
    modifiedAt: daysAgo(0, 8),
    downloadUrl: "/api/artifacts/art_late/download",
  };
  listArtifactsMock.mockImplementation(async (params) =>
    params?.cursor === "c1"
      ? page([late])
      : page([{ ...textFile, modifiedAt: daysAgo(0, 9) }], "c1"),
  );
  renderPage();
  const row = (await screen.findByText("notes.txt")).closest("li")!;
  await waitFor(() => expect(summaryMock).toHaveBeenCalled());
  expect(screen.queryByText(/not loaded/)).toBeNull();

  triggerIntersection();
  const lateTile = (
    await screen.findByRole("button", { name: "Preview late.png" })
  ).closest("li")!;
  // Both in Today, the late tile below the row, also now that all is in.
  const today = screen.getByRole("region", { name: "Today" });
  expect(today).toContainElement(lateTile);
  expect(
    row.compareDocumentPosition(lateTile) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
  expect(listArtifactsMock).toHaveBeenLastCalledWith(
    expect.objectContaining({ cursor: "c1" }),
  );
  expect(
    await screen.findByText(
      "4 older artifacts are not loaded. Find them via search or a period.",
    ),
  ).toBeInTheDocument();
});
