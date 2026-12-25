// @vitest-environment node
import { expect, test } from "vitest";

import i18n from "../i18n";
import type { TodaySun } from "../api/today";
import { formatDay, formatDuration } from "./format";
import { sunPoint } from "./SunCard";
import {
  conditionFor,
  conditionLabelKey,
  isNightAt,
  isNightNow,
  warningKey,
} from "./weatherCodes";

const sun: TodaySun = {
  rise: "07:25",
  set: "16:58",
  dayMinutes: 573,
  polar: "",
  progress: 0.4,
};

test("conditionFor groups the WMO codes", () => {
  expect(conditionFor(0)).toBe("clear");
  expect(conditionFor(2)).toBe("partly");
  expect(conditionFor(45)).toBe("fog");
  expect(conditionFor(61)).toBe("rain");
  expect(conditionFor(71)).toBe("snow");
  expect(conditionFor(95)).toBe("storm");
});

test("a clear night is not sunny", () => {
  expect(conditionLabelKey("clear", false)).toBe("today.conditions.sunny");
  expect(conditionLabelKey("clear", true)).toBe("today.conditions.clear");
});

test("night is outside sunrise..sunset, or the polar night", () => {
  expect(isNightAt("12:00", sun)).toBe(false);
  expect(isNightAt("21:00", sun)).toBe(true);
  expect(isNightAt("12:00", { ...sun, polar: "night" })).toBe(true);
  expect(isNightNow(sun)).toBe(false);
  expect(isNightNow({ ...sun, progress: 1.2 })).toBe(true);
});

test("a warning names its day only where the heading does not", () => {
  const rain = (day: "today" | "tomorrow") =>
    ({ kind: "rain", from: "21:00", day, chance: 90 }) as const;
  expect(warningKey("today", rain("today"))).toBe("today.warning.rain");
  expect(warningKey("today", rain("tomorrow"))).toBe(
    "today.warningTomorrow.rain",
  );
  expect(warningKey("tomorrow", rain("tomorrow"))).toBe("today.warning.rain");
  // Tonight's on tomorrow's tile (a server that still sends it there) is
  // named, never read as tomorrow's.
  expect(warningKey("tomorrow", rain("today"))).toBe(
    "today.warningTonight.rain",
  );
});

test("sunPoint walks the arc from rise to set", () => {
  expect(sunPoint(0)).toEqual({ x: 20, y: 74 });
  expect(sunPoint(0.5)).toEqual({ x: 110, y: 12 });
  expect(sunPoint(1)).toEqual({ x: 200, y: 74 });
});

test("format helpers", () => {
  const t = i18n.getFixedT("en");
  expect(formatDuration(573, t)).toBe("9 h 33 min");
  expect(formatDuration(45, t)).toBe("45 min");
  expect(formatDay("2026-11-09", "en")).toBe("Monday, November 9");
});
