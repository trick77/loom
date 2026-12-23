import { afterEach, beforeEach, expect, test, vi } from "vitest";

import type * as Position from "./position";
import { answerPositionRequest, locateHeaders } from "./position";

const getCurrentPosition = vi.fn();
const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("isSecureContext", true);
  Object.defineProperty(navigator, "geolocation", {
    configurable: true,
    value: { getCurrentPosition },
  });
  fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  Reflect.deleteProperty(navigator, "geolocation");
  vi.unstubAllGlobals();
  vi.resetAllMocks();
});

const sentBody = () => JSON.parse(fetchMock.mock.calls[0][1].body as string);

test("answers its own send's request once, rounded to three decimals", async () => {
  getCurrentPosition.mockImplementation((ok: PositionCallback) =>
    ok({
      coords: { latitude: 47.0521234, longitude: 8.3009876 },
    } as GeolocationPosition),
  );
  expect(locateHeaders("send-1")).toEqual({ "X-Loom-Locate": "1" });

  await answerPositionRequest("t 1", { id: "r1", sendId: "send-1" });

  expect(fetchMock.mock.calls[0][0]).toBe(
    "/api/threads/t%201/messages:position",
  );
  expect(sentBody()).toEqual({
    requestId: "r1",
    latitude: 47.052,
    longitude: 8.301,
  });
  // A replay of the turn's events asks nobody again.
  expect(answerPositionRequest("t 1", { id: "r1", sendId: "send-1" })).toBe(
    null,
  );
  expect(getCurrentPosition).toHaveBeenCalledTimes(1);
});

test("a refusal is an answer too", async () => {
  getCurrentPosition.mockImplementation(
    (_: PositionCallback, fail: PositionErrorCallback) =>
      fail({ code: 1 } as GeolocationPositionError),
  );
  locateHeaders("send-2");
  await answerPositionRequest("t1", { id: "r2", sendId: "send-2" });
  expect(sentBody()).toEqual({ requestId: "r2", failed: true });
});

test("another device's send is not answered here", () => {
  expect(answerPositionRequest("t1", { id: "r3", sendId: "phone" })).toBe(null);
  expect(getCurrentPosition).not.toHaveBeenCalled();
});

test("a page that cannot locate does not say it can", () => {
  expect(locateHeaders(undefined)).toEqual({});
  vi.stubGlobal("isSecureContext", false);
  expect(locateHeaders("send-4")).toEqual({});
});

test("a reloaded tab still answers for what it sent", async () => {
  getCurrentPosition.mockImplementation(
    (_: PositionCallback, fail: PositionErrorCallback) =>
      fail({ code: 1 } as GeolocationPositionError),
  );
  locateHeaders("send-5");
  vi.resetModules();
  const reloaded = await vi.importActual<typeof Position>("./position");
  await reloaded.answerPositionRequest("t1", { id: "r5", sendId: "send-5" });
  expect(sentBody()).toEqual({ requestId: "r5", failed: true });
});
