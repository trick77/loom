import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import * as api from "../api";
import type { Project } from "../api";
import { todayFixture } from "../test/today";
import { StartPanel } from "./StartPanel";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return {
    ...actual,
    getToday: vi.fn(),
    setLocation: vi.fn(),
    markNotificationRead: vi.fn(),
    markAllNotificationsRead: vi.fn(),
  };
});

// The composer and the window drop zone have their own tests; here they only
// take up their place.
vi.mock("./Composer", () => ({
  Composer: () => <div data-testid="composer" />,
}));
vi.mock("./WindowFileDrop", () => ({ WindowFileDrop: () => null }));

const onOpenThread = vi.fn();
const onSelectProject = vi.fn();

function renderStart(
  overrides: Partial<{
    draft: string;
    attachments: [];
    projects: Project[];
    selectedProject: Project | null;
  }> = {},
) {
  return render(
    <StartPanel
      userID="u1"
      displayName="Jan"
      draft={overrides.draft ?? ""}
      sendError=""
      attachments={overrides.attachments ?? []}
      attachNote=""
      onOpenSidebar={vi.fn()}
      onDraftChange={vi.fn()}
      pastedTexts={[]}
      onAddPastedText={vi.fn()}
      onRemovePastedText={vi.fn()}
      onSend={vi.fn()}
      onStop={vi.fn()}
      onAttachFiles={vi.fn()}
      onAttachError={vi.fn()}
      onRemoveAttachment={vi.fn()}
      onEnterIncognito={vi.fn()}
      onOpenThread={onOpenThread}
      projects={overrides.projects ?? []}
      selectedProject={overrides.selectedProject ?? null}
      onSelectProject={onSelectProject}
      onCreateProject={vi.fn()}
      onSessionExpired={vi.fn()}
    />,
  );
}

const starters = () =>
  screen.queryByRole("list", { name: "Prompt categories" });

let events: string[] = [];
const record = (event: Event) => events.push(event.type);

beforeEach(() => {
  vi.mocked(api.getToday).mockReset();
  vi.mocked(api.markNotificationRead).mockReset().mockResolvedValue();
  vi.mocked(api.markAllNotificationsRead).mockReset().mockResolvedValue();
  onOpenThread.mockReset();
  onSelectProject.mockReset();
  events = [];
  window.addEventListener(api.NOTIFICATIONS_CHANGED, record);
  window.addEventListener(api.THREAD_NEWS_CHANGED, record);
});

afterEach(() => {
  window.removeEventListener(api.NOTIFICATIONS_CHANGED, record);
  window.removeEventListener(api.THREAD_NEWS_CHANGED, record);
});

describe("greeting", () => {
  const lastSeen = () => localStorage.getItem("loom.greeting.lastSeen.u1");
  const greeting = () => screen.getByRole("heading", { level: 2 }).textContent;

  beforeEach(() => {
    localStorage.clear();
    vi.mocked(api.getToday).mockRejectedValue(new Error("down"));
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  test("names the user on the first start screen of the day only", () => {
    const first = renderStart();
    expect(greeting()).toContain("Jan");
    expect(lastSeen()).not.toBeNull();
    first.unmount();

    renderStart();
    expect(greeting()).not.toContain("Jan");
  });
});

test("shows the starters when today failed to load", async () => {
  vi.mocked(api.getToday).mockRejectedValue(new Error("down"));
  renderStart();
  await waitFor(() => expect(starters()).toBeInTheDocument());
  expect(screen.queryByRole("region")).toBeNull();
});

test("weather or news take the starters' place", async () => {
  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ runs: [] }));
  const { unmount } = renderStart();
  expect(
    await screen.findByRole("region", { name: /^Today · / }),
  ).toBeInTheDocument();
  expect(starters()).toBeNull();
  unmount();

  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ weather: null }));
  renderStart();
  expect(
    await screen.findByRole("region", { name: /New from your schedules/ }),
  ).toBeInTheDocument();
  expect(starters()).toBeNull();
});

test("marking a run read removes its card and tells the bell and sidebar", async () => {
  vi.mocked(api.getToday).mockResolvedValue(todayFixture());
  renderStart();
  const news = await screen.findByRole("region", {
    name: /New from your schedules/,
  });
  vi.mocked(api.getToday).mockResolvedValue(
    todayFixture({ runs: [todayFixture().runs[1]] }),
  );
  const first = within(news).getAllByRole("article")[0];
  fireEvent.click(within(first).getByRole("button", { name: "Mark as read" }));
  expect(within(news).getAllByRole("article")).toHaveLength(1);
  expect(api.markNotificationRead).toHaveBeenCalledWith("n1");
  await waitFor(() =>
    expect(events).toEqual([
      api.NOTIFICATIONS_CHANGED,
      api.THREAD_NEWS_CHANGED,
    ]),
  );
  // Its own announcement reloads nothing: the card is already gone.
  await new Promise((r) => setTimeout(r, 20));
  expect(api.getToday).toHaveBeenCalledOnce();
  // The run left has no thread to open.
  expect(screen.queryByRole("button", { name: "Flats in Zürich" })).toBeNull();
});

test("mark all read clears the news and the starters come back", async () => {
  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ weather: null }));
  renderStart();
  const news = await screen.findByRole("region", {
    name: /New from your schedules/,
  });
  fireEvent.click(within(news).getByRole("button", { name: "Tech briefing" }));
  expect(onOpenThread).toHaveBeenCalledWith("th1");
  vi.mocked(api.getToday).mockResolvedValue(
    todayFixture({ weather: null, runs: [] }),
  );
  fireEvent.click(
    within(news).getByRole("button", { name: "Mark all as read" }),
  );
  expect(
    screen.queryByRole("region", { name: /New from your schedules/ }),
  ).toBeNull();
  // Only the runs shown, never everything the bell holds.
  expect(api.markAllNotificationsRead).not.toHaveBeenCalled();
  expect(api.markNotificationRead).toHaveBeenCalledTimes(2);
  expect(api.markNotificationRead).toHaveBeenCalledWith("n1");
  expect(api.markNotificationRead).toHaveBeenCalledWith("n2");
  await waitFor(() =>
    expect(events).toEqual([
      api.NOTIFICATIONS_CHANGED,
      api.THREAD_NEWS_CHANGED,
    ]),
  );
  expect(starters()).toBeInTheDocument();
  expect(api.getToday).toHaveBeenCalledOnce();
});

test("an older answer never overwrites a newer one", async () => {
  let resolveFirst: (today: api.Today) => void = () => {};
  vi.mocked(api.getToday).mockReturnValueOnce(
    new Promise((r) => {
      resolveFirst = r;
    }),
  );
  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ runs: [] }));
  renderStart();
  await waitFor(() => expect(api.getToday).toHaveBeenCalledOnce());
  act(() => api.announce(api.NOTIFICATIONS_CHANGED));
  await screen.findByRole("region", { name: /^Today · / });
  await act(async () => resolveFirst(todayFixture()));
  expect(screen.queryAllByRole("article")).toHaveLength(0);
});

test("a saved place reloads today with its weather", async () => {
  vi.mocked(api.getToday).mockResolvedValue(
    todayFixture({
      weather: null,
      sun: null,
      location: null,
      runs: [],
      askLocation: true,
    }),
  );
  vi.mocked(api.setLocation).mockResolvedValue({
    place: { name: "Zürich", kind: "home" },
  });
  renderStart();
  const input = await screen.findByRole("textbox");
  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ runs: [] }));
  fireEvent.change(input, { target: { value: "Zürich" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByRole("region", { name: /^Today · / }),
  ).toBeInTheDocument();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(starters()).toBeNull();
});
