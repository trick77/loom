import {
  type CSSProperties,
  type RefObject,
  useLayoutEffect,
  useState,
} from "react";

import { nearestScrollParent } from "./useMenuPlacement";

// Margin kept between a menu and the viewport edge, and between menu and anchor.
const EDGE = 8;
const GAP = 4;

type Placement = { top: number; left: number; hidden: boolean };

// useAnchoredMenuPosition places a menu rendered into document.body (fixed) next
// to its anchor button, so no overflow-clipped ancestor (the sidebar's scroll nav,
// its overflow-hidden aside) can cut it off. Below the anchor with right edges
// aligned if it fits, else above if that fits, else the roomier side; it never
// covers its anchor. Hidden while the anchor is scrolled out of its scroll
// container, and until first measured.
//
// A rAF loop follows the anchor while open: a row can move without any scroll
// or resize (a thread re-sorted to the top by a live update). State only
// changes when the placement does.
export function useAnchoredMenuPosition(
  open: boolean,
  anchorRef: RefObject<HTMLElement | null>,
  menuRef: RefObject<HTMLElement | null>,
): CSSProperties | undefined {
  const [pos, setPos] = useState<Placement | null>(null);

  useLayoutEffect(() => {
    if (!open) return;
    let frame = 0;
    let last: Placement | null = null;
    function tick() {
      const anchor = anchorRef.current;
      const menu = menuRef.current;
      if (anchor !== null && menu !== null) {
        const next = measure(anchor, menu);
        if (
          last === null ||
          last.top !== next.top ||
          last.left !== next.left ||
          last.hidden !== next.hidden
        ) {
          last = next;
          setPos(next);
        }
      }
      frame = requestAnimationFrame(tick);
    }
    tick();
    return () => {
      cancelAnimationFrame(frame);
      setPos(null);
    };
  }, [open, anchorRef, menuRef]);

  if (!open) return undefined;
  if (pos === null)
    return { position: "fixed", top: 0, left: 0, visibility: "hidden" };
  if (pos.hidden)
    return {
      position: "fixed",
      top: pos.top,
      left: pos.left,
      visibility: "hidden",
      pointerEvents: "none",
    };
  return { position: "fixed", top: pos.top, left: pos.left };
}

function measure(anchor: HTMLElement, menu: HTMLElement): Placement {
  const rect = anchor.getBoundingClientRect();
  const width = menu.offsetWidth;
  const height = menu.offsetHeight;

  const below = rect.bottom + GAP;
  const above = rect.top - GAP - height;
  const spaceBelow = window.innerHeight - EDGE - below;
  const spaceAbove = rect.top - GAP - EDGE;
  let top = below;
  if (height > spaceBelow) {
    if (height <= spaceAbove || spaceAbove > spaceBelow) top = above;
  }

  const left = Math.max(
    EDGE,
    Math.min(rect.right - width, window.innerWidth - EDGE - width),
  );

  // The anchor counts as scrolled away once its middle leaves the scroll box.
  const scroller = nearestScrollParent(anchor);
  let hidden = false;
  if (scroller !== null) {
    const bounds = scroller.getBoundingClientRect();
    const middle = (rect.top + rect.bottom) / 2;
    hidden = middle < bounds.top || middle > bounds.bottom;
  }
  return { top, left, hidden };
}
