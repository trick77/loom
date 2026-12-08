// The one-shot enter animations of index.css.
export const ENTER_ANIMATIONS: ReadonlySet<string> = new Set([
  "ui-pop-in",
  "ui-fade-in",
  "ui-dialog-in",
  "ui-disclose-in",
]);

// A CSS animation restarts when its element is re-inserted, and React moves
// the rows of a keyed list by re-inserting them: an open row menu would enter
// again whenever the list re-sorts under it. Once an enter animation ended,
// the element drops it for good; a fresh mount is a new node and animates again.
export function settleEnterAnimations(root: Document = document): () => void {
  const settle = (event: Event) => {
    const { target } = event;
    if (!ENTER_ANIMATIONS.has((event as AnimationEvent).animationName)) return;
    if (target instanceof HTMLElement || target instanceof SVGElement) {
      target.style.animation = "none";
    }
  };
  root.addEventListener("animationend", settle);
  return () => root.removeEventListener("animationend", settle);
}
