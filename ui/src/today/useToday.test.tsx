import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import * as api from "../api";
import { makeIdea } from "../test/ideas";
import { todayFixture } from "../test/today";
import { RETRY_MS, useToday } from "./useToday";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return { ...actual, getToday: vi.fn(), updateIdea: vi.fn() };
});

const idea = makeIdea({ id: "i1" });

beforeEach(() => {
  vi.mocked(api.getToday).mockResolvedValue(todayFixture({ ideas: [idea] }));
});

afterEach(() => {
  vi.clearAllMocks();
});

async function ready() {
  const hook = renderHook(() => useToday());
  await waitFor(() => expect(hook.result.current.state.status).toBe("ready"));
  return hook;
}

const shownIdeas = (state: ReturnType<typeof useToday>["state"]) =>
  state.status === "ready" ? state.today.ideas : [];

test("a hidden follow-up leaves at once, is saved, and tells the app", async () => {
  vi.mocked(api.updateIdea).mockResolvedValue(idea);
  const changed = vi.fn();
  window.addEventListener(api.IDEAS_CHANGED, changed);
  const { result } = await ready();
  expect(shownIdeas(result.current.state)).toHaveLength(1);
  act(() =>
    result.current.settleIdea("i1", { remindDismissed: true }, vi.fn()),
  );
  expect(shownIdeas(result.current.state)).toHaveLength(0);
  expect(api.updateIdea).toHaveBeenCalledWith("i1", { remindDismissed: true });
  await waitFor(() => expect(changed).toHaveBeenCalled());
  window.removeEventListener(api.IDEAS_CHANGED, changed);
  // One reload once saved (not one more for its own announcement): the
  // next follow-up moves up; the id is let go after it.
  await waitFor(() => expect(api.getToday).toHaveBeenCalledTimes(2));
  expect(api.getToday).toHaveBeenCalledTimes(2);
});

test("a failed change brings the card back; an expired session signs out", async () => {
  vi.mocked(api.updateIdea).mockRejectedValue(new api.AuthExpiredError());
  const expired = vi.fn();
  const { result } = await ready();
  act(() => result.current.settleIdea("i1", { done: true }, expired));
  await waitFor(() => expect(shownIdeas(result.current.state)).toHaveLength(1));
  expect(expired).toHaveBeenCalled();
});

test("a failed refresh is tried again, and so is one already due", async () => {
  vi.useFakeTimers();
  try {
    const due = (ms: number) =>
      todayFixture({ refreshAt: new Date(Date.now() + ms).toISOString() });
    vi.mocked(api.getToday)
      .mockResolvedValueOnce(due(120_000))
      .mockRejectedValueOnce(new Error("offline"))
      .mockImplementation(() => Promise.resolve(due(-1_000)));
    renderHook(() => useToday());
    const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    await pass(1);
    expect(api.getToday).toHaveBeenCalledTimes(1);
    await pass(120_000); // the refresh fails
    expect(api.getToday).toHaveBeenCalledTimes(2);
    await pass(RETRY_MS);
    expect(api.getToday).toHaveBeenCalledTimes(3);
    await pass(RETRY_MS); // that answer was due before it came
    expect(api.getToday).toHaveBeenCalledTimes(4);
  } finally {
    vi.useRealTimers();
  }
});

test("an idea changed elsewhere reloads the follow-ups", async () => {
  await ready();
  act(() => {
    window.dispatchEvent(new Event(api.IDEAS_CHANGED));
  });
  await waitFor(() => expect(api.getToday).toHaveBeenCalledTimes(2));
});
