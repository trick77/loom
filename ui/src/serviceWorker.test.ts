// @vitest-environment node
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { runInNewContext } from "node:vm";
import { expect, test, vi } from "vitest";

// boot runs public/sw.js against a fake worker scope.
function boot() {
  const listeners: Record<string, (event: unknown) => void> = {};
  const showNotification = vi.fn().mockResolvedValue(undefined);
  const openWindow = vi.fn().mockResolvedValue(undefined);
  const self = {
    addEventListener: (type: string, fn: (event: unknown) => void) => {
      listeners[type] = fn;
    },
    registration: { showNotification },
    clients: { matchAll: vi.fn().mockResolvedValue([]), openWindow },
    location: { origin: "https://loom.example" },
  };
  runInNewContext(readFileSync(resolve("public/sw.js"), "utf8"), { self, URL });
  return { listeners, showNotification, openWindow };
}

// deliver pushes a payload and returns the notification it showed.
function deliver(sw: ReturnType<typeof boot>, payload: object) {
  sw.listeners.push({ data: { json: () => payload }, waitUntil: vi.fn() });
  return sw.showNotification.mock.calls[0][1] as {
    requireInteraction: boolean;
    data: object;
  };
}

async function click(sw: ReturnType<typeof boot>, data: object) {
  const close = vi.fn();
  let work: Promise<unknown> = Promise.resolve();
  sw.listeners.notificationclick({
    notification: { close, data },
    waitUntil: (p: Promise<unknown>) => {
      work = p;
    },
  });
  await work;
  expect(close).toHaveBeenCalled();
}

test("a sticky push stays until clicked, and the click opens nothing", async () => {
  const sw = boot();
  const shown = deliver(sw, { title: "Accident", url: "/", sticky: true });
  expect(shown.requireInteraction).toBe(true);
  await click(sw, shown.data);
  expect(sw.openWindow).not.toHaveBeenCalled();
});

test("any other push opens its page", async () => {
  const sw = boot();
  const shown = deliver(sw, { title: "Run", url: "/thread/t1" });
  expect(shown.requireInteraction).toBe(false);
  await click(sw, shown.data);
  expect(sw.openWindow).toHaveBeenCalledWith("https://loom.example/thread/t1");
});
