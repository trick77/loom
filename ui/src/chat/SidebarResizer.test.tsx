import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render } from "@testing-library/react";
import {
  SIDEBAR_DEFAULT,
  SIDEBAR_MAX,
  SIDEBAR_MIN,
  SidebarResizer,
  clampSidebar,
  storedSidebarWidth,
} from "./SidebarResizer";

const handle = () =>
  document.querySelector(".ui-sidebar-resizer") as HTMLElement;
const pref = () =>
  document.documentElement.style.getPropertyValue("--ui-sidebar-pref");
const stored = () => localStorage.getItem("loom:sidebar-width");
const valuenow = () => Number(handle().getAttribute("aria-valuenow"));

/** Press on the handle at the current border, so a move to x yields a width of x. */
const grab = (h: HTMLElement, pointerId = 1, pointerType = "mouse") =>
  fireEvent.pointerDown(h, {
    pointerId,
    pointerType,
    button: 0,
    clientX: valuenow(),
  });

/** jsdom reports 1024 by default; the clamp keys on 40vw, so tests set it. */
function withViewport(width: number) {
  Object.defineProperty(document.documentElement, "clientWidth", {
    configurable: true,
    value: width,
  });
}

beforeEach(() => {
  localStorage.clear();
  withViewport(1600); // 40vw = 640, so the 520 max is the binding cap
  document.documentElement.style.removeProperty("--ui-sidebar-pref");
});
afterEach(() => {
  cleanup();
  document.body.classList.remove("resizing");
  vi.restoreAllMocks();
});

describe("clampSidebar", () => {
  it("holds the bounds and rounds", () => {
    expect(clampSidebar(400)).toBe(400);
    expect(clampSidebar(20)).toBe(SIDEBAR_MIN);
    expect(clampSidebar(9999)).toBe(SIDEBAR_MAX);
    expect(clampSidebar(362.6)).toBe(363);
  });
});

describe("storedSidebarWidth", () => {
  it("falls back to the default when nothing usable is stored", () => {
    expect(storedSidebarWidth()).toBe(SIDEBAR_DEFAULT);
    localStorage.setItem("loom:sidebar-width", "wide please");
    expect(storedSidebarWidth()).toBe(SIDEBAR_DEFAULT);
  });
});

describe("SidebarResizer", () => {
  it("widens and narrows with the arrow keys, and persists", () => {
    render(<SidebarResizer />);
    fireEvent.keyDown(handle(), { key: "ArrowRight" });
    expect(pref()).toBe(SIDEBAR_DEFAULT + 16 + "px");
    expect(stored()).toBe(String(SIDEBAR_DEFAULT + 16));

    fireEvent.keyDown(handle(), { key: "ArrowLeft" });
    expect(pref()).toBe(SIDEBAR_DEFAULT + "px");
    expect(stored()).toBe(String(SIDEBAR_DEFAULT));
  });

  it("resets to the default on Home", () => {
    localStorage.setItem("loom:sidebar-width", "480");
    render(<SidebarResizer />);
    fireEvent.keyDown(handle(), { key: "Home" });
    expect(valuenow()).toBe(SIDEBAR_DEFAULT);
    expect(stored()).toBe(String(SIDEBAR_DEFAULT));
  });

  it("resizes on a pointer drag and stores once, on release", () => {
    render(<SidebarResizer />);
    const h = handle();
    grab(h);
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    expect(pref()).toBe("420px");
    expect(stored()).toBeNull(); // nothing written mid-drag

    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(420);
    expect(stored()).toBe("420");
    expect(document.body.classList.contains("resizing")).toBe(false);
  });

  // Regression from ../transmission-ui: performance.now() is milliseconds since
  // load, so comparing against a 0 sentinel swallowed the first drag as a double tap.
  it("drags on the first interaction after load", () => {
    vi.spyOn(performance, "now").mockReturnValue(120);
    render(<SidebarResizer />);
    const h = handle();
    grab(h, 1, "touch");
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(420);
  });

  // Regression: pointerup used to commit the width captured when the drag began.
  it("commits the last dragged width, not the width at pointerdown", () => {
    render(<SidebarResizer />);
    const h = handle();
    grab(h);
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 470 });
    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(470);
    expect(stored()).toBe("470");
  });

  it("resets on a touch double tap", () => {
    const clock = vi.spyOn(performance, "now");
    localStorage.setItem("loom:sidebar-width", "480");
    render(<SidebarResizer />);
    const h = handle();
    clock.mockReturnValue(1000);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "touch" });
    fireEvent.pointerUp(h, { pointerId: 1 });
    clock.mockReturnValue(1200);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "touch" });
    expect(valuenow()).toBe(SIDEBAR_DEFAULT);
    expect(stored()).toBe(String(SIDEBAR_DEFAULT));
  });

  // The reset is the tablet's only way back to the default, so it is a TOUCH
  // gesture. A mouse has the arrow keys and Home, and letting it reset meant an
  // ordinary double-click near the border threw a stored width away: the strip
  // straddles the border, so the click need not even be aimed at the handle.
  it("does not reset on a mouse double-click", () => {
    const clock = vi.spyOn(performance, "now");
    localStorage.setItem("loom:sidebar-width", "480");
    render(<SidebarResizer />);
    const h = handle();

    clock.mockReturnValue(1000);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "mouse", button: 0 });
    fireEvent.pointerUp(h, { pointerId: 1 });
    clock.mockReturnValue(1100); // well inside the tap window
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "mouse", button: 0 });
    fireEvent.pointerUp(h, { pointerId: 1 });

    expect(valuenow()).toBe(480); // the sidebar width survives the double-click
    expect(localStorage.getItem("loom:sidebar-width")).toBe("480");
  });

  // Review finding: a drag on a capped viewport threw the wider preference away.
  // The first fix kept storage but still painted the capped number, which left two
  // live widths for one preference — storage said 520, the paint said 445, and a
  // collapse/expand swapped between them. Assert all three move together.
  it("grows the preference from a capped drag, in storage and in the paint", () => {
    withViewport(1100); // 40vw = 440; the stored 520 is held back on screen
    localStorage.setItem("loom:sidebar-width", "520");
    render(<SidebarResizer />);
    const h = handle();

    fireEvent.pointerDown(h, {
      pointerId: 1,
      pointerType: "mouse",
      button: 0,
      clientX: 440,
    });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 465 }); // +25
    fireEvent.pointerUp(h, { pointerId: 1 });

    // 520 + 25 runs into the 520 max, so the preference stays 520 — and crucially
    // is NOT cut down to the 440 the viewport was showing.
    expect(stored()).toBe(String(SIDEBAR_MAX));
    expect(pref()).toBe(SIDEBAR_MAX + "px"); // one number, not two
    // The separator sits at the capped edge, so that is what it announces:
    // saying 520 would describe a sidebar that is not on screen.
    expect(valuenow()).toBe(440);
  });

  // Regression: the handle was moved to 1px inside the border to stop it covering
  // the scrollbar, which put 9 of its 10px over the content. A double-click 2px
  // past the border then hit the double-tap branch and silently reset a stored
  // width to the default. The strip has to stay mostly on the sidebar's side.
  it("keeps all but a few pixels of the strip off the content", () => {
    render(<SidebarResizer />);
    const left = handle().style.left;
    // calc(var(--ui-sidebar-w) - Npx): N is how far the strip reaches back over the
    // sidebar, and 10px wide means 10 - N hangs over the content.
    const inset = Number(/-\s*(\d+)px/.exec(left)?.[1]);
    expect(inset).toBeGreaterThanOrEqual(7); // at most 3px over the content
  });
});
