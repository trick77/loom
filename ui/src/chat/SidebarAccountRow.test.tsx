import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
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

test("account menu closes on a press outside the sidebar", async () => {
  vi.stubGlobal("fetch", signedInFetch());
  render(<App />);
  const row = await screen.findByRole("button", { name: /account menu/i });

  fireEvent.click(row);
  expect(row).toHaveAttribute("aria-expanded", "true");

  // The main area is outside the sidebar.
  fireEvent.pointerDown(document.body);
  expect(row).toHaveAttribute("aria-expanded", "false");
});

test("a press in the language flyout keeps the menu open", async () => {
  vi.stubGlobal("fetch", signedInFetch());
  render(<App />);
  const row = await screen.findByRole("button", { name: /account menu/i });

  fireEvent.click(row);
  fireEvent.click(screen.getByRole("menuitem", { name: "Language" }));
  // The flyout is portalled to body, so it is not inside the sidebar's DOM.
  fireEvent.pointerDown(
    screen.getByRole("menuitemradio", { name: "English (US)" }),
  );
  expect(row).toHaveAttribute("aria-expanded", "true");
});
