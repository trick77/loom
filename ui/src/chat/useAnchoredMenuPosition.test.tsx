import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { useAnchoredMenuPosition } from "./useAnchoredMenuPosition";

// jsdom lays nothing out: rects and the menu's size come from data attributes,
// the viewport is 800x600, and animation frames run only when flushed.
type Rect = { top: number; bottom: number; left: number; right: number };

function Harness({
  open = true,
  rect,
  size = { w: 168, h: 200 },
  scroller,
}: {
  open?: boolean;
  rect: Rect;
  size?: { w: number; h: number };
  scroller?: Rect;
}) {
  const anchorRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const style = useAnchoredMenuPosition(open, anchorRef, menuRef);
  const anchor = (
    <button
      ref={anchorRef}
      data-testid="anchor"
      data-top={rect.top}
      data-bottom={rect.bottom}
      data-left={rect.left}
      data-right={rect.right}
      type="button"
    />
  );
  return (
    <>
      {scroller === undefined ? (
        anchor
      ) : (
        <div
          style={{ overflowY: "auto" }}
          data-top={scroller.top}
          data-bottom={scroller.bottom}
          data-left={scroller.left}
          data-right={scroller.right}
        >
          {anchor}
        </div>
      )}
      <div
        ref={menuRef}
        data-testid="menu"
        data-w={size.w}
        data-h={size.h}
        style={style}
      />
    </>
  );
}

const row = { top: 100, bottom: 124, left: 250, right: 274 };

let frames: Map<number, FrameRequestCallback>;
let nextFrame: number;

function flushFrame() {
  const pending = [...frames.values()];
  frames.clear();
  act(() => {
    for (const callback of pending) callback(0);
  });
}

function menuStyle() {
  return screen.getByTestId("menu").style;
}

function moveAnchor(rect: Partial<Rect>) {
  const anchor = screen.getByTestId("anchor");
  for (const [key, value] of Object.entries(rect)) {
    anchor.dataset[key] = String(value);
  }
}

beforeEach(() => {
  frames = new Map();
  nextFrame = 1;
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    const id = nextFrame++;
    frames.set(id, callback);
    return id;
  });
  vi.stubGlobal(
    "cancelAnimationFrame",
    vi.fn((id: number) => {
      frames.delete(id);
    }),
  );
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(600);
  Object.defineProperty(HTMLElement.prototype, "offsetWidth", {
    configurable: true,
    get(this: HTMLElement) {
      return Number(this.dataset.w ?? 0);
    },
  });
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get(this: HTMLElement) {
      return Number(this.dataset.h ?? 0);
    },
  });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(
    function (this: HTMLElement) {
      const top = Number(this.dataset.top ?? 0);
      const bottom = Number(this.dataset.bottom ?? 0);
      const left = Number(this.dataset.left ?? 0);
      const right = Number(this.dataset.right ?? 0);
      return {
        top,
        bottom,
        left,
        right,
        width: right - left,
        height: bottom - top,
      } as DOMRect;
    },
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  delete (HTMLElement.prototype as { offsetWidth?: unknown }).offsetWidth;
  delete (HTMLElement.prototype as { offsetHeight?: unknown }).offsetHeight;
});

describe("useAnchoredMenuPosition", () => {
  test("opens below the anchor, right edges aligned", () => {
    render(<Harness rect={row} />);
    const style = menuStyle();
    expect(style.position).toBe("fixed");
    expect(style.top).toBe("128px");
    expect(style.left).toBe("106px");
    expect(style.visibility).toBe("");
  });

  test("flips above when it fits only there", () => {
    render(<Harness rect={{ ...row, top: 500, bottom: 524 }} />);
    expect(menuStyle().top).toBe("296px");
  });

  test("follows the anchor on the next frame without any event", () => {
    render(<Harness rect={row} />);
    moveAnchor({ top: 40, bottom: 64 });
    flushFrame();
    expect(menuStyle().top).toBe("68px");
  });

  test("hides while the anchor is scrolled out of its scroll container", () => {
    render(
      <Harness
        rect={row}
        scroller={{ top: 50, bottom: 400, left: 0, right: 280 }}
      />,
    );
    expect(menuStyle().visibility).toBe("");
    moveAnchor({ top: 30, bottom: 54 });
    flushFrame();
    expect(menuStyle().visibility).toBe("hidden");
    expect(menuStyle().pointerEvents).toBe("none");
    moveAnchor({ top: 380, bottom: 404 });
    flushFrame();
    expect(menuStyle().visibility).toBe("");
    moveAnchor({ top: 410, bottom: 434 });
    flushFrame();
    expect(menuStyle().visibility).toBe("hidden");
  });

  test("closing cancels the frame and stops measuring", () => {
    const { rerender } = render(<Harness rect={row} />);
    rerender(<Harness open={false} rect={row} />);
    expect(cancelAnimationFrame).toHaveBeenCalled();
    expect(frames.size).toBe(0);
    expect(menuStyle().position).toBe("");
    const rects = vi.mocked(HTMLElement.prototype.getBoundingClientRect);
    const calls = rects.mock.calls.length;
    moveAnchor({ top: 40, bottom: 64 });
    flushFrame();
    expect(rects.mock.calls.length).toBe(calls);
  });
});
