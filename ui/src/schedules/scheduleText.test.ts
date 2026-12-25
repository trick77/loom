// @vitest-environment node
import type { TFunction } from "i18next";
import { expect, test } from "vitest";

import {
  describeCron,
  formatDuration,
  formatRunDate,
  formatTokens,
  slotText,
} from "./scheduleText";

// fakeT echoes the key and the `times` option; TFunction's overloads take
// no plain lambda, hence the cast.
const fakeT = ((key: string, options?: { times?: string }) =>
  `${key}${options?.times ?? ""}`) as unknown as TFunction;

const words = {
  daily: "Daily",
  weekdays: "Monday to Friday",
  weekly: (day: string) => `Weekly on ${day}`,
  days: (days: string) => `On ${days}`,
  monthly: (days: string) => `Monthly on the ${days}`,
  inMonths: (months: string) => `in ${months}`,
  at: (times: string) => `at ${times}`,
};

test("describeCron reads the common shapes", () => {
  expect(describeCron("37 14 * * 4", "en", words)).toBe(
    "Weekly on Thursday at 14:37",
  );
  expect(describeCron("52 7 * * 1-5", "en", words)).toBe(
    "Monday to Friday at 07:52",
  );
  expect(describeCron("5 19 * * *", "en", words)).toBe("Daily at 19:05");
  expect(describeCron("14 10 4,19 * *", "en", words)).toBe(
    "Monthly on the 4 and 19 at 10:14",
  );
});

test("describeCron leaves other shapes to the server's summary", () => {
  expect(describeCron("*/30 9 * * *", "en", words)).toBeNull();
  expect(slotText("0 9 1 * 1", "On cron 0 9 1 * 1", "en", fakeT)).toBe(
    "On cron 0 9 1 * 1",
  );
  expect(slotText("0 9 * * *", "x", "en", fakeT)).toBe(
    "schedules.slot.daily schedules.slot.at09:00",
  );
});

test("formatRunDate shows the time on the schedule's clock", () => {
  expect(formatRunDate("2026-10-29T13:37:00Z", "en-GB", "Europe/Zurich")).toBe(
    "Thu 29 Oct, 14:37",
  );
});

test("formatTokens and formatDuration", () => {
  expect(formatTokens(41_000)).toBe("41k");
  expect(formatTokens(1_200_000)).toBe("1.2M");
  expect(formatDuration(108_000)).toBe("1m 48s");
});
