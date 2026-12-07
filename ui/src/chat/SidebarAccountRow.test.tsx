import { afterEach, expect, test, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import App from "../App";

function signedInFetch() {
  return vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/api/me")
      return Response.json({
        id: "u1",
        username: "jan",
        role: "user",
        displayName: "Jan",
      });
    if (url === "/api/projects") return Response.json([]);
    if (url === "/api/threads?limit=30")
      return Response.json({ items: [], nextCursor: null });
    throw new Error(`unexpected fetch ${url}`);
  });
}

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.restoreAllMocks();
});

const chevron = (row: HTMLElement) =>
  row.querySelector("[data-account-chevron]");

test("account row marks itself as a menu trigger", async () => {
  vi.stubGlobal("fetch", signedInFetch());
  render(<App />);
  const row = await screen.findByRole("button", { name: /account menu/i });

  // The menu opens upwards, so the mark is an up-down chevron, not a down one.
  expect(chevron(row)).not.toBeNull();
  expect(row.className).toContain("hover:bg-[#2a2a28]");
  expect(row.className).not.toContain(" bg-[#2a2a28]");

  // While the menu is open the row keeps its highlight.
  fireEvent.click(row);
  expect(row).toHaveAttribute("aria-expanded", "true");
  expect(row.className).toContain(" bg-[#2a2a28]");
});

test("collapsed rail shows only the avatar, no chevron", async () => {
  vi.stubGlobal("fetch", signedInFetch());
  render(<App />);
  await screen.findByRole("button", { name: /new thread/i });

  fireEvent.click(screen.getByRole("button", { name: /hide sidebar/i }));
  await waitFor(() =>
    expect(
      chevron(screen.getByRole("button", { name: /account menu/i })),
    ).toBeNull(),
  );
});
