import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { useCopyFeedback } from "./useCopyFeedback";

const writeText = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  writeText.mockReset().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

test("reports copied, then returns to idle after the reset delay", async () => {
  const hook = renderHook(() => useCopyFeedback(1500));
  expect(hook.result.current.status).toBe("idle");

  let ok = false;
  await act(async () => {
    ok = await hook.result.current.copy("hello");
  });
  expect(ok).toBe(true);
  expect(writeText).toHaveBeenCalledWith("hello");
  expect(hook.result.current.status).toBe("copied");

  act(() => vi.advanceTimersByTime(1499));
  expect(hook.result.current.status).toBe("copied");
  act(() => vi.advanceTimersByTime(1));
  expect(hook.result.current.status).toBe("idle");
});

test("remembers which of several targets was copied", async () => {
  const hook = renderHook(() => useCopyFeedback<string>(1500));
  await act(async () => void (await hook.result.current.copy("url", "s1")));

  expect(hook.result.current.copiedKey).toBe("s1");
  act(() => vi.advanceTimersByTime(1500));
  expect(hook.result.current.copiedKey).toBeNull();
});

test("a rejected write returns false and leaves the feedback alone", async () => {
  writeText.mockRejectedValue(new Error("denied"));
  const hook = renderHook(() => useCopyFeedback(1500));

  let ok = true;
  await act(async () => {
    ok = await hook.result.current.copy("hello");
  });

  expect(ok).toBe(false);
  expect(hook.result.current.status).toBe("idle");
  expect(vi.getTimerCount()).toBe(0);
});

test("can show the failure for the same delay", async () => {
  writeText.mockRejectedValue(new Error("denied"));
  const hook = renderHook(() => useCopyFeedback(1200, { showFailure: true }));

  await act(async () => void (await hook.result.current.copy("hello")));
  expect(hook.result.current.status).toBe("failed");

  act(() => vi.advanceTimersByTime(1200));
  expect(hook.result.current.status).toBe("idle");
});
