import { afterEach, expect, test, vi } from "vitest";

import { browserTimezone } from "./schedules";
import {
  coarsePoint,
  dropLocated,
  getToday,
  locateHere,
  PlaceNotFoundError,
  setLocation,
} from "./today";

afterEach(() => {
  vi.unstubAllGlobals();
});

function stubFetch(response: Response) {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

test("getToday sends the browser's timezone; a short answer shows nothing", async () => {
  const fetchMock = stubFetch(Response.json({ date: "2026-11-09" }));
  await expect(getToday()).resolves.toEqual({
    date: "2026-11-09",
    day: "today",
    location: null,
    locationCredit: null,
    askLocation: false,
    canLocate: false,
    sun: null,
    weather: null,
    air: null,
    warning: null,
    tonight: null,
    runs: [],
    ideas: [],
    commute: null,
    refreshAt: null,
  });
  // One plain URL for every screen: no compact flag.
  expect(fetchMock).toHaveBeenCalledWith("/api/today", {
    headers: { "X-Loom-Timezone": browserTimezone() },
  });
});

const dayRange = { high: 12, low: 4, code: 3, precipitationProbability: 40 };

test("getToday keeps a full answer and survives a null one", async () => {
  const full = {
    date: "2026-11-10",
    day: "tomorrow",
    location: { name: "Baden", kind: "located" },
    locationCredit: { text: "© OpenStreetMap", url: "https://osm.example/" },
    askLocation: false,
    canLocate: true,
    sun: {
      rise: "07:27",
      set: "16:56",
      dayMinutes: 569,
      polar: "",
      progress: null,
    },
    weather: {
      now: null,
      day: dayRange,
      hours: [],
      details: {
        feelsLike: null,
        humidity: null,
        wind: 30,
        gusts: 55,
        windDirection: 260,
        uvMax: 1,
        precipitationSum: 0,
        sunshineHours: 2,
      },
      rain: [{ time: "06:00", precipitation: 0, probability: 5 }],
      outlook: [
        {
          date: "2026-11-11",
          high: 8,
          low: 1,
          code: 3,
          precipitationProbability: null,
        },
      ],
    },
    air: {
      aqi: 64,
      level: "poor",
      max: true,
      pollen: [{ kind: "grass", level: "low" }],
      hours: [
        { time: "06:00", aqi: 40 },
        { time: "07:00", aqi: null },
      ],
    },
    warning: { kind: "rain", from: "10:00", day: "tomorrow", chance: 80 },
    tonight: { kind: "rain", from: "20:00", day: "today", chance: 90 },
    runs: [{ id: "n1", threadId: null, title: "t", body: "b", createdAt: "x" }],
    ideas: [],
    commute: {
      day: "2026-11-09",
      leg: "back",
      road: "A14",
      towards: "Rotkreuz",
      level: "slow",
      speed: 55,
      normal: 98,
      usual: true,
      from: "Buchrain",
      to: "Gisikon-Root",
      incident: null,
    },
    refreshAt: "2026-11-10T00:00:00+01:00",
  };
  stubFetch(Response.json(full));
  await expect(getToday()).resolves.toEqual(full);
  // An older server's tonight past midnight falls while everyone sleeps.
  stubFetch(
    Response.json({
      ...full,
      tonight: { kind: "rain", from: "02:00", day: "tomorrow" },
    }),
  );
  await expect(getToday()).resolves.toMatchObject({ tonight: null });
  stubFetch(Response.json(null));
  await expect(getToday()).resolves.toMatchObject({
    date: "",
    day: "today",
    runs: [],
  });
});

test("setLocation posts the place and returns it", async () => {
  const place = { name: "Zürich", kind: "home" };
  const fetchMock = stubFetch(Response.json({ place }));
  await expect(setLocation("Zürich")).resolves.toEqual({ place });
  expect(fetchMock).toHaveBeenCalledWith("/api/me/location", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ place: "Zürich" }),
  });
});

test("setLocation tells an unknown place apart", async () => {
  stubFetch(Response.json({ code: "not_found" }, { status: 422 }));
  await expect(setLocation("Atlantis")).rejects.toBeInstanceOf(
    PlaceNotFoundError,
  );
});

test("coarsePoint rounds a position to about a kilometre", () => {
  expect(coarsePoint(47.477123, -8.308519)).toEqual({
    latitude: 47.48,
    longitude: -8.31,
  });
});

test("locateHere sends the point and returns the town kept", async () => {
  const answer = {
    place: { name: "Baden", kind: "located" },
    attribution: { text: "© OpenStreetMap", url: "https://osm.example/" },
  };
  const fetchMock = stubFetch(Response.json(answer));
  await expect(
    locateHere({ latitude: 47.48, longitude: 8.31 }),
  ).resolves.toEqual(answer);
  expect(fetchMock).toHaveBeenCalledWith("/api/me/location:locate", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ latitude: 47.48, longitude: 8.31 }),
  });
});

test("dropLocated deletes the located town", async () => {
  const fetchMock = stubFetch(new Response(null, { status: 204 }));
  await expect(dropLocated()).resolves.toBeUndefined();
  expect(fetchMock).toHaveBeenCalledWith("/api/me/location:locate", {
    method: "DELETE",
  });
});
