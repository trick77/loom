import { afterEach, expect, test } from "vitest";

import { readGreetingVisit, rememberGreetingVisit } from "./greetingVisit";

afterEach(() => {
  localStorage.clear();
});

const morning = new Date(2026, 10, 10, 7, 30, 0);

test("a browser that never saw loom counts as the first visit of the day", () => {
  expect(readGreetingVisit("u1", morning)).toEqual({
    firstToday: true,
    awayDays: null,
  });
});

test("a second start screen on the same day is not the first", () => {
  rememberGreetingVisit("u1", morning);
  expect(readGreetingVisit("u1", new Date(2026, 10, 10, 22, 0, 0))).toEqual({
    firstToday: false,
    awayDays: 0,
  });
});

test("the greeting day runs to 05:00, so midnight doesn't greet a night owl twice", () => {
  rememberGreetingVisit("u1", new Date(2026, 10, 10, 23, 40, 0));
  expect(readGreetingVisit("u1", new Date(2026, 10, 11, 0, 10, 0))).toEqual({
    firstToday: false,
    awayDays: 0,
  });
  expect(readGreetingVisit("u1", new Date(2026, 10, 11, 5, 0, 0))).toEqual({
    firstToday: true,
    awayDays: 1,
  });
});

test("counts greeting days away, not 24h periods", () => {
  rememberGreetingVisit("u1", new Date(2026, 10, 3, 23, 50, 0));
  expect(readGreetingVisit("u1", new Date(2026, 10, 10, 5, 10, 0))).toEqual({
    firstToday: true,
    awayDays: 7,
  });
});

test("each user on a shared browser keeps their own visit", () => {
  rememberGreetingVisit("u1", morning);
  expect(readGreetingVisit("u2", morning)).toEqual({
    firstToday: true,
    awayDays: null,
  });
});
