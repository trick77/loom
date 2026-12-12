import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import type { Today, TodayWeather } from "../api";
import { todayFixture, tomorrowFixture } from "../test/today";
import { airCurve, compassKey, tempColor, uvLevelKey } from "./WeatherCards";
import { STEP_MS } from "./useTileClock";
import { WeatherTiles } from "./WeatherTile";

function show(today: Today, weather: Partial<TodayWeather> = {}) {
  return render(
    <WeatherTiles today={today} weather={{ ...today.weather!, ...weather }} />,
  );
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

// left is the sky's course (now, rain, the days ahead), right the
// conditions (sun, details, air).
const left = () => screen.getByRole("region", { name: "Weather" });
const right = () => screen.getByRole("region", { name: "Conditions" });
const cardName = (tile = left()) => within(tile).getByTestId("card-name");
const track = (tile = left()) => within(tile).getByTestId("carousel-track");
const next = (tile = left()) =>
  fireEvent.click(within(tile).getByRole("button", { name: "Next card" }));
const open = (name: string) =>
  fireEvent.click(screen.getByRole("button", { name }));
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms));
// The card in view: the only slide not hidden.
const shown = (tile = left()) => {
  const slides = within(tile).getAllByRole("group");
  expect(slides).toHaveLength(1);
  return slides[0];
};

test("the tiles open on now and the sun, the other cards out of view", () => {
  show(todayFixture());
  expect(cardName()).toHaveTextContent("Now");
  expect(shown()).toHaveAccessibleName("Now, 1 of 3");
  expect(within(shown()).getByText("10°")).toBeInTheDocument();
  expect(cardName(right())).toHaveTextContent("Sun");
  expect(within(shown(right())).getByText("07:25")).toBeInTheDocument();
  // The rest are rendered beside it, inert: the tallest sets the height.
  const all = within(left()).getAllByRole("group", { hidden: true });
  expect(all).toHaveLength(3);
  for (const slide of all.slice(1)) {
    expect(slide).toHaveAttribute("aria-hidden", "true");
    expect(slide).toHaveAttribute("inert");
  }
});

test("details: the wind leads, the rest in a strip", () => {
  show(todayFixture());
  next(right());
  expect(cardName(right())).toHaveTextContent("Details");
  const card = shown(right());
  const hero = within(card).getByTestId("details-hero");
  expect(hero).toHaveTextContent("12km/h");
  expect(hero).toHaveTextContent("Wind from the southwest");
  expect(hero).toHaveTextContent("Gusts up to 28 km/h");
  for (const [label, value] of [
    ["Feels like", "7°"],
    ["Humidity", "81%"],
    ["UV index", "2"],
  ]) {
    const item = within(card).getByTitle(label);
    expect(within(item).getByRole("definition")).toHaveTextContent(value);
  }
});

test("tomorrow's details are its day's: the strongest wind, no air now", () => {
  show(tomorrowFixture());
  expect(cardName()).toHaveTextContent("Overview");
  next(right());
  const card = shown(right());
  expect(within(card).queryByTitle("Feels like")).toBeNull();
  const hero = within(card).getByTestId("details-hero");
  expect(hero).toHaveTextContent("30km/h");
  expect(hero).toHaveTextContent("Strongest wind, from the west");
});

test("rain: the amount leads, bars hour by hour", () => {
  show(todayFixture());
  open("Rain");
  expect(cardName()).toHaveTextContent("Rain");
  const card = shown();
  expect(within(card).getByTestId("rain-summary")).toHaveTextContent(
    "2.1mmup to 70% likelyheaviest at 19:00",
  );
  const hours = within(
    within(card).getByRole("list", { name: "Rain by hour" }),
  ).getAllByRole("listitem");
  expect(hours).toHaveLength(12);
  expect(hours[9]).toHaveAccessibleName("17:00 · 0.4 mm · 70%");
});

test("rain: dry needs no amount and a low chance", () => {
  const summary = (rain: TodayWeather["rain"]) => {
    const { unmount } = show(todayFixture(), { details: null, rain });
    next();
    const text = screen.getByTestId("rain-summary").textContent;
    unmount();
    return text;
  };
  const hours = todayFixture().weather!.rain!;
  // No amount, unlikely: dry, with the next rainy day from the outlook.
  const dry = hours.map((h) => ({ ...h, precipitation: 0, probability: 5 }));
  expect(summary(dry)).toBe("DryNo rain expectednext rain Wed 80%");
  // No amount but likely (another model said so): never "no rain".
  expect(summary(hours.map((h) => ({ ...h, precipitation: 0 })))).toBe(
    "70%chance of rainlikeliest at 17:00",
  );
});

test("a new shown day starts over on the first card", () => {
  const { rerender } = show(todayFixture());
  next();
  next();
  next(right());
  expect(cardName()).toHaveTextContent("Next days");
  expect(cardName(right())).toHaveTextContent("Details");
  const tomorrow = tomorrowFixture();
  rerender(<WeatherTiles today={tomorrow} weather={tomorrow.weather!} />);
  expect(cardName()).toHaveTextContent("Overview");
  expect(cardName(right())).toHaveTextContent("Sun");
});

test("outlook: the days after the shown one, as columns", () => {
  show(todayFixture());
  open("Next days");
  expect(cardName()).toHaveTextContent("Next days");
  const days = within(
    within(shown()).getByRole("list", { name: "Next days" }),
  ).getAllByRole("listitem");
  expect(days).toHaveLength(5);
  expect(days[0]).toHaveTextContent("Tue");
  expect(days[0]).toHaveTextContent("40%");
  expect(days[0]).toHaveTextContent("12°");
  // An unlikely rain is left out.
  expect(days[3]).not.toHaveTextContent("%");
});

test("air: the index leads, its curve, the pollen by load class", () => {
  show(todayFixture());
  open("Air & pollen");
  expect(cardName(right())).toHaveTextContent("Air & pollen");
  const card = shown(right());
  expect(within(card).getByTestId("air-quality")).toHaveTextContent(
    "18EAQIAir goodup to 31 at 16:00",
  );
  const pollen = within(
    within(card).getByRole("list", { name: "Pollen" }),
  ).getAllByRole("listitem");
  expect(pollen.map((li) => li.textContent)).toEqual([
    "Birch moderate",
    "Grass high",
  ]);
});

test("the air's curve: gaps break it, bands bound its height", () => {
  const curve = airCurve(todayFixture().air!.hours, 264, 38);
  // 20:00 has no index: two runs.
  expect(curve.runs).toHaveLength(2);
  // The peak (31) is fair: the scale runs to its band's top, 40, with the
  // good/fair line at 20.
  expect(curve.top).toBe(40);
  expect(curve.lines).toEqual([20]);
  expect(curve.peak).toEqual({ time: "16:00", aqi: 31 });
});

test("arrow keys and swipes turn the cards, within their ends", () => {
  show(todayFixture());
  fireEvent.keyDown(left(), { key: "ArrowLeft" });
  expect(cardName()).toHaveTextContent("Now");
  fireEvent.keyDown(left(), { key: "ArrowRight" });
  expect(cardName()).toHaveTextContent("Rain");
  // A swipe to the left turns on, one to the right back.
  const swipe = (dx: number, dy = 0) => {
    fireEvent.pointerDown(track(), { clientX: 200, clientY: 100 });
    fireEvent.pointerUp(track(), { clientX: 200 + dx, clientY: 100 + dy });
  };
  swipe(-80);
  expect(cardName()).toHaveTextContent("Next days");
  swipe(80);
  expect(cardName()).toHaveTextContent("Rain");
  // Mostly up and down (a scroll): no turn.
  swipe(-60, 90);
  expect(cardName()).toHaveTextContent("Rain");
});

test("a click on a tile turns it on, from the last on to the first", () => {
  show(todayFixture());
  fireEvent.click(track(right()));
  expect(cardName(right())).toHaveTextContent("Details");
  expect(cardName()).toHaveTextContent("Now");
  fireEvent.click(track(right()));
  expect(cardName(right())).toHaveTextContent("Air & pollen");
  fireEvent.click(track(right()));
  expect(cardName(right())).toHaveTextContent("Sun");
});

test("the tiles turn in turn: left at 15 s, right at 30 s, each card 30 s", () => {
  vi.useFakeTimers();
  show(todayFixture());
  expect(STEP_MS).toBe(15_000);
  wait(14_999);
  expect(cardName()).toHaveTextContent("Now");
  wait(1);
  expect(cardName()).toHaveTextContent("Rain");
  expect(cardName(right())).toHaveTextContent("Sun");
  wait(15_000);
  expect(cardName()).toHaveTextContent("Rain");
  expect(cardName(right())).toHaveTextContent("Details");
});

test("a mouse over either tile holds both", () => {
  vi.useFakeTimers();
  show(todayFixture());
  fireEvent.pointerEnter(right(), { pointerType: "mouse" });
  wait(60_000);
  expect(cardName()).toHaveTextContent("Now");
  expect(cardName(right())).toHaveTextContent("Sun");
  fireEvent.pointerLeave(right(), { pointerType: "mouse" });
  wait(15_000);
  expect(cardName()).toHaveTextContent("Rain");
});

test("a hidden page turns nothing", () => {
  vi.useFakeTimers();
  show(todayFixture());
  vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  act(() => {
    document.dispatchEvent(new Event("visibilitychange"));
  });
  wait(60_000);
  expect(cardName()).toHaveTextContent("Now");
  expect(cardName(right())).toHaveTextContent("Sun");
  vi.restoreAllMocks();
});

test("a wind's direction, the UV's band and a temperature's color", () => {
  expect(compassKey(350)).toBe("n");
  expect(compassKey(230)).toBe("sw");
  expect(uvLevelKey(2.4)).toBe("low");
  expect(uvLevelKey(7)).toBe("high");
  expect(tempColor(10)).toBe(
    "color-mix(in oklab, var(--color-sun) 50%, var(--color-cold))",
  );
});
