import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import * as api from "../api";
import { AuthExpiredError } from "../api/http";
import { makeIdea } from "../test/ideas";
import { todayFixture, tomorrowFixture } from "../test/today";
import { TodaySection } from "./TodaySection";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return {
    ...actual,
    setLocation: vi.fn(),
    locateHere: vi.fn(),
    dropLocated: vi.fn(),
  };
});

// stubGeolocation gives the browser a position, or fails it with code (1
// denied, 2 unavailable, 3 timeout).
function stubGeolocation(code?: number) {
  const getCurrentPosition = vi.fn(
    (
      ok: (p: { coords: { latitude: number; longitude: number } }) => void,
      fail: (e: { code: number }) => void,
      _options?: PositionOptions,
    ) => {
      if (code) fail({ code });
      else ok({ coords: { latitude: 47.477123, longitude: 8.308519 } });
    },
  );
  Object.defineProperty(navigator, "geolocation", {
    value: { getCurrentPosition },
    configurable: true,
  });
  return getCurrentPosition;
}

afterEach(() => {
  Reflect.deleteProperty(navigator, "geolocation");
});

const askOnly = {
  weather: null,
  sun: null,
  location: null,
  runs: [],
  askLocation: true,
};

const handlers = {
  onOpenThread: vi.fn(),
  onMarkRead: vi.fn(),
  onMarkAllRead: vi.fn(),
  onReload: vi.fn(),
  onSessionExpired: vi.fn(),
};

function show(overrides: Partial<api.Today> = {}) {
  return render(<TodaySection today={todayFixture(overrides)} {...handlers} />);
}

function showTomorrow(overrides: Partial<api.Today> = {}) {
  return render(
    <TodaySection today={tomorrowFixture(overrides)} {...handlers} />,
  );
}

const hourItems = () =>
  within(screen.getByRole("list", { name: "Next hours" })).getAllByRole(
    "listitem",
  );

beforeEach(() => {
  for (const handler of Object.values(handlers)) handler.mockReset();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

test("today shows the weather and sun tiles", () => {
  show();
  const section = screen.getByRole("region", {
    name: "Today · Monday, November 9",
  });
  expect(
    within(section).getByRole("button", { name: "Zürich" }),
  ).toBeInTheDocument();
  expect(within(section).getByText("10°")).toBeInTheDocument();
  expect(
    within(section).getByText("H 11° · L 3° · Rain 10%"),
  ).toBeInTheDocument();
  expect(hourItems()).toHaveLength(5);
  expect(within(section).getByText("07:25")).toBeInTheDocument();
  expect(within(section).getByText("16:58")).toBeInTheDocument();
  expect(
    within(section).getByText("Day length 9 h 33 min"),
  ).toBeInTheDocument();
  expect(
    within(section).getByRole("img", {
      name: "Sun position: 6 h 41 min of daylight left",
    }),
  ).toBeInTheDocument();
});

test("from the evening on, tomorrow: its range, sky and sun times", () => {
  showTomorrow();
  const section = screen.getByRole("region", {
    name: "Tomorrow · Tuesday, November 10",
  });
  expect(within(section).getByTestId("day-range")).toHaveTextContent(
    "12° / 4°",
  );
  expect(
    within(section).getByRole("img", { name: "Cloudy" }),
  ).toBeInTheDocument();
  expect(within(section).getByText("Rain 40%")).toBeInTheDocument();
  expect(hourItems()[0]).toHaveTextContent("06:00");
  // No "now" tomorrow: the arc has no sun on it.
  expect(within(section).queryByTestId("sun-dot")).toBeNull();
});

test("a warning stands out in the tile", () => {
  show({
    warning: { kind: "rain", from: "17:00", day: "today", chance: 80 },
  });
  expect(screen.getByTestId("weather-warning")).toHaveTextContent(
    "Rain from 17:00",
  );
});

test("in the evening tonight's warning is a pill above tomorrow", () => {
  showTomorrow({
    tonight: { kind: "rain", from: "21:00", day: "today", chance: 100 },
    warning: { kind: "rain", from: "06:00", day: "tomorrow", chance: 90 },
  });
  const pill = screen.getByTestId("tonight-warning");
  expect(pill).toHaveTextContent("Rain tonight from 21:00 100%");
  const tile = screen.getByTestId("weather-warning");
  expect(tile).toHaveTextContent("Rain from 06:00");
  expect(tile).not.toHaveTextContent("21:00");
});

test("the place chip explains the memory; without locating, the chat changes it", () => {
  show();
  fireEvent.click(screen.getByRole("button", { name: "Zürich" }));
  const dialog = screen.getByRole("dialog", {
    name: "Location for weather and sun",
  });
  expect(dialog).toHaveTextContent(
    "Known location from your memories: Zürich.",
  );
  expect(dialog).toHaveTextContent("I'm in Lisbon this week");
  fireEvent.keyDown(window, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("a place from memory gives way to the current location, without chat", async () => {
  const position = stubGeolocation();
  vi.mocked(api.locateHere).mockResolvedValue({
    place: { name: "Baden", kind: "located" },
    attribution: { text: "© OpenStreetMap", url: "https://osm.example/" },
  });
  show({ canLocate: true });
  fireEvent.click(screen.getByRole("button", { name: "Zürich" }));
  const dialog = screen.getByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: "Use my current location" }),
  );
  await waitFor(() => expect(handlers.onReload).toHaveBeenCalledOnce());
  // Asked only on the click, coarse: a town is all that is needed; the
  // position leaves the browser rounded to about a kilometre.
  expect(position).toHaveBeenCalledOnce();
  expect(position.mock.calls[0][2]).toMatchObject({
    enableHighAccuracy: false,
  });
  expect(api.locateHere).toHaveBeenCalledWith({
    latitude: 47.48,
    longitude: 8.31,
  });
  expect(api.setLocation).not.toHaveBeenCalled();
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("a located place shows its credit and goes back to the memories", async () => {
  vi.mocked(api.dropLocated).mockRejectedValueOnce(new Error("boom"));
  vi.mocked(api.dropLocated).mockResolvedValueOnce(undefined);
  show({
    location: { name: "Baden", kind: "located" },
    locationCredit: {
      text: "Place names © OpenStreetMap contributors",
      url: "https://www.openstreetmap.org/copyright",
    },
  });
  fireEvent.click(screen.getByRole("button", { name: "Baden" }));
  const dialog = screen.getByRole("dialog");
  expect(dialog).toHaveTextContent("Set from your current location: Baden.");
  expect(
    within(dialog).getByRole("link", {
      name: "Place names © OpenStreetMap contributors",
    }),
  ).toHaveAttribute("href", "https://www.openstreetmap.org/copyright");
  const back = within(dialog).getByRole("button", { name: "Back to memories" });
  fireEvent.click(back);
  expect(await within(dialog).findByRole("alert")).toHaveTextContent(
    "Couldn't go back to your memories. Try again.",
  );
  expect(handlers.onReload).not.toHaveBeenCalled();
  fireEvent.click(back);
  await waitFor(() => expect(handlers.onReload).toHaveBeenCalledOnce());
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("an expired session signs out, it is no map provider to retry", async () => {
  stubGeolocation();
  vi.mocked(api.locateHere).mockRejectedValueOnce(new AuthExpiredError());
  show({ canLocate: true });
  fireEvent.click(screen.getByRole("button", { name: "Zürich" }));
  fireEvent.click(
    screen.getByRole("button", { name: "Use my current location" }),
  );
  await waitFor(() => expect(handlers.onSessionExpired).toHaveBeenCalledOnce());
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a second click while locating asks once", async () => {
  stubGeolocation();
  let answer: (town: api.LocatedTown) => void = () => {};
  vi.mocked(api.locateHere).mockImplementationOnce(
    () => new Promise((resolve) => (answer = resolve)),
  );
  show({ ...askOnly, canLocate: true });
  const button = screen.getByRole("button", {
    name: "Use my current location",
  });
  // Both before React renders the disabled button.
  act(() => {
    button.click();
    button.click();
  });
  await waitFor(() => expect(api.locateHere).toHaveBeenCalledOnce());
  await act(async () => {
    answer({
      place: { name: "Baden", kind: "located" },
      attribution: { text: "© OpenStreetMap" },
    });
  });
  await waitFor(() => expect(handlers.onReload).toHaveBeenCalledOnce());
  expect(api.locateHere).toHaveBeenCalledOnce();
});

test("without weather the sun times show alone", () => {
  show({ weather: null, runs: [] });
  const group = screen.getByRole("group", { name: "Today" });
  expect(group).toHaveTextContent("Sunrise 07:25");
  expect(group).toHaveTextContent("Sunset 16:58");
});

test("without anything to show the section is empty", () => {
  const { container } = show({ weather: null, sun: null, runs: [] });
  expect(container).toBeEmptyDOMElement();
});

test("unread runs open their thread or are marked read", () => {
  show();
  const news = screen.getByRole("region", { name: /New from your schedules/ });
  expect(within(news).getByTestId("news-count")).toHaveTextContent("2");
  const cards = within(news).getAllByRole("article");
  expect(cards).toHaveLength(2);
  expect(cards[0]).toHaveTextContent("Tech briefing");
  // A run whose thread is gone has nothing to open.
  expect(
    within(cards[1]).queryByRole("button", { name: "Flats in Zürich" }),
  ).toBeNull();
  fireEvent.click(
    within(cards[0]).getByRole("button", { name: "Tech briefing" }),
  );
  expect(handlers.onOpenThread).toHaveBeenCalledWith("th1");
  fireEvent.click(
    within(cards[1]).getByRole("button", { name: "Mark as read" }),
  );
  expect(handlers.onMarkRead).toHaveBeenCalledWith("n2");
  fireEvent.click(
    within(news).getByRole("button", { name: "Mark all as read" }),
  );
  expect(handlers.onMarkAllRead).toHaveBeenCalledWith(["n1", "n2"]);
});

test("asks where the user lives and saves the place", async () => {
  vi.mocked(api.setLocation).mockResolvedValue({
    place: { name: "Munich", kind: "home" },
  });
  show(askOnly);
  const input = screen.getByLabelText(
    "Which place should I show the weather and sun times for?",
  );
  const save = screen.getByRole("button", { name: "Save" });
  expect(save).toBeDisabled();
  fireEvent.change(input, { target: { value: "  Munich " } });
  fireEvent.click(save);
  await waitFor(() => expect(handlers.onReload).toHaveBeenCalledOnce());
  expect(api.setLocation).toHaveBeenCalledWith("Munich");
});

test("a denied location is said so; typing still works", async () => {
  stubGeolocation(1);
  show({ ...askOnly, canLocate: true });
  fireEvent.click(
    screen.getByRole("button", { name: "Use my current location" }),
  );
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Location access was denied. Type the place instead.",
  );
  expect(api.locateHere).not.toHaveBeenCalled();
  expect(screen.getByRole("textbox")).toHaveValue("");
});

const ideaActions = {
  onStartThread: vi.fn(),
  onOpenIdea: vi.fn(),
  onHide: vi.fn(),
  onDone: vi.fn(),
};

test("follow-ups sit above the schedule news: due date, reason, and what to do with each", () => {
  const due = new Date();
  due.setDate(due.getDate() + 7);
  const dueOn = `${due.getFullYear()}-${String(due.getMonth() + 1).padStart(2, "0")}-${String(due.getDate()).padStart(2, "0")}`;
  const idea = makeIdea({ id: "i1", dueOn, remindOn: null });
  render(
    <TodaySection
      today={todayFixture({ ideas: [idea] })}
      {...handlers}
      ideaActions={ideaActions}
    />,
  );
  const section = screen.getByRole("region", { name: /Follow-up/ });
  const card = within(section).getByRole("article");
  expect(card).toHaveTextContent(idea.title);
  expect(card).toHaveTextContent(/due in 7 days · /);
  fireEvent.click(
    within(card).getByRole("button", { name: "Start a thread about it" }),
  );
  expect(ideaActions.onStartThread).toHaveBeenCalledWith(idea);
  fireEvent.click(within(card).getByRole("button", { name: "Open idea" }));
  expect(ideaActions.onOpenIdea).toHaveBeenCalledWith("i1");
  fireEvent.click(within(card).getByRole("button", { name: "Hide" }));
  expect(ideaActions.onHide).toHaveBeenCalledWith("i1");
  fireEvent.click(within(card).getByRole("button", { name: "Mark as done" }));
  expect(ideaActions.onDone).toHaveBeenCalledWith("i1");
});

test("follow-ups alone keep the section; without actions they are not shown", () => {
  const today = { weather: null, sun: null, runs: [], ideas: [makeIdea()] };
  const { container, unmount } = render(
    <TodaySection
      today={todayFixture(today)}
      {...handlers}
      ideaActions={ideaActions}
    />,
  );
  expect(container).not.toBeEmptyDOMElement();
  unmount();
  expect(show(today).container).toBeEmptyDOMElement();
});
