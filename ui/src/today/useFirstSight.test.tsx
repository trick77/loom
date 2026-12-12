import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import {
  REVEAL_MS,
  SEEN,
  TileEntry,
  useFirstSight,
  useReveal,
} from "./useFirstSight";

// The observer is the test's: it says when the element comes into view.
let report: ((entries: Partial<IntersectionObserverEntry>[]) => void) | null;
let observers: number;

beforeEach(() => {
  report = null;
  observers = 0;
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      constructor(
        callback: (entries: Partial<IntersectionObserverEntry>[]) => void,
      ) {
        report = callback;
        observers++;
      }
      observe() {}
      disconnect() {
        report = null;
      }
    },
  );
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function inView(ratio: number) {
  act(() =>
    report?.([{ isIntersecting: ratio > 0, intersectionRatio: ratio }]),
  );
}

function Probe() {
  const { ref, seen } = useFirstSight<HTMLDivElement>();
  return <div data-seen={seen ? "yes" : "no"} data-testid="probe" ref={ref} />;
}

const probe = () => screen.getByTestId("probe");

test("seen once enough of it is in view, and only once", () => {
  render(<Probe />);
  expect(probe()).toHaveAttribute("data-seen", "no");
  inView(SEEN / 2);
  expect(probe()).toHaveAttribute("data-seen", "no");
  inView(SEEN);
  expect(probe()).toHaveAttribute("data-seen", "yes");
  // Done: the observer let go, no new one.
  expect(report).toBeNull();
  expect(observers).toBe(1);
});

test("without an observer it counts as seen at once", () => {
  vi.stubGlobal("IntersectionObserver", undefined);
  render(<Probe />);
  expect(probe()).toHaveAttribute("data-seen", "yes");
});

test("seen while its tile still enters, it waits until the tile stands", () => {
  vi.useFakeTimers();
  render(
    <TileEntry settle={300}>
      <Probe />
    </TileEntry>,
  );
  vi.advanceTimersByTime(100);
  inView(1);
  expect(probe()).toHaveAttribute("data-seen", "no");
  act(() => vi.advanceTimersByTime(199));
  expect(probe()).toHaveAttribute("data-seen", "no");
  act(() => vi.advanceTimersByTime(1));
  expect(probe()).toHaveAttribute("data-seen", "yes");
});

function Card() {
  return <div data-testid="card" {...useReveal<HTMLDivElement>()} />;
}

test("a card's parts wait until it is seen, run, then are done", () => {
  vi.useFakeTimers();
  render(<Card />);
  const card = screen.getByTestId("card");
  expect(card).toHaveAttribute("data-reveal", "wait");
  inView(1);
  expect(card).toHaveAttribute("data-reveal", "run");
  act(() => vi.advanceTimersByTime(REVEAL_MS));
  expect(card).toHaveAttribute("data-reveal", "done");
});
