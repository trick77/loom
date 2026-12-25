// @vitest-environment node
import { describe, expect, it } from "vitest";

import { formatTimeAgo } from "./timeago";

const now = new Date("2026-06-04T18:00:00Z");
const ago = (ms: number) => new Date(now.getTime() - ms).toISOString();

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

describe("formatTimeAgo", () => {
  it("formats minutes, hours, yesterday and days", () => {
    expect(formatTimeAgo(ago(5_000), now)).toBe("just now");
    expect(formatTimeAgo(ago(MIN), now)).toBe("1 minute ago");
    expect(formatTimeAgo(ago(3 * HOUR), now)).toBe("3 hours ago");
    // 24-48h is yesterday, not "1 day ago".
    expect(formatTimeAgo(ago(25 * HOUR), now)).toBe("yesterday");
    expect(formatTimeAgo(ago(2 * DAY), now)).toBe("2 days ago");
  });

  it("returns empty string for invalid input", () => {
    expect(formatTimeAgo("not-a-date", now)).toBe("");
  });
});
