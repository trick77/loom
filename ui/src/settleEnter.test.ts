import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it } from "vitest";
import { ENTER_ANIMATIONS, settleEnterAnimations } from "./settleEnter";

// The classes that carry an enter animation in index.css, paired with none:
// only the animation name of their class rule matters here.
const ENTER_CLASSES = [
  "ui-pop-in",
  "ui-pop-fade",
  "ui-scrim-in",
  "ui-dialog-in",
  "ui-swap-in",
  "ui-disclose-in",
];

let cleanup: (() => void) | undefined;

afterEach(() => {
  cleanup?.();
  cleanup = undefined;
  document.body.replaceChildren();
});

function appendElement(): HTMLElement {
  const element = document.createElement("div");
  document.body.append(element);
  return element;
}

function fireAnimationEnd(target: Element, animationName: string): void {
  const event = new Event("animationend", { bubbles: true });
  Object.defineProperty(event, "animationName", { value: animationName });
  target.dispatchEvent(event);
}

describe("settleEnterAnimations", () => {
  it("drops an enter animation once it ended", () => {
    cleanup = settleEnterAnimations();
    const element = appendElement();

    fireAnimationEnd(element, "ui-pop-in");

    expect(element.style.animation).toBe("none");
  });

  it.each([...ENTER_ANIMATIONS])("drops %s once it ended", (animationName) => {
    cleanup = settleEnterAnimations();
    const element = appendElement();

    fireAnimationEnd(element, animationName);

    expect(element.style.animation).toBe("none");
  });

  it("drops an enter animation of an SVG element", () => {
    cleanup = settleEnterAnimations();
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "g");
    document.body.append(svg);

    fireAnimationEnd(svg, "ui-pop-in");

    expect(svg.style.animation).toBe("none");
  });

  it.each(["ui-working-bounce", "prompt-rise-in"])(
    "leaves %s alone",
    (animationName) => {
      cleanup = settleEnterAnimations();
      const element = appendElement();
      element.style.animation = `${animationName} 1s`;

      fireAnimationEnd(element, animationName);

      expect(element.style.animation).toContain(animationName);
    },
  );

  it("settles nothing after the returned cleanup ran", () => {
    cleanup = settleEnterAnimations();
    cleanup();
    const element = appendElement();

    fireAnimationEnd(element, "ui-pop-in");

    expect(element.style.animation).toBe("");
  });
});

describe("ENTER_ANIMATIONS", () => {
  // Strip comments so a commented-out rule never counts as a declaration.
  const css = readFileSync("src/index.css", "utf8").replace(
    /\/\*[\s\S]*?\*\//g,
    "",
  );

  it("names exactly the animations of the enter classes in index.css", () => {
    const declared = new Set<string>();
    for (const [, selectors, declarations] of css.matchAll(
      /([^{}]+)\{([^{}]*)\}/g,
    )) {
      for (const className of ENTER_CLASSES) {
        if (!selectors.includes(`.${className}`)) continue;
        const animation = declarations.match(/animation:\s*([^;]+);/);
        if (!animation) continue;
        const name = animation[1].trim().split(/\s+/)[0];
        // The reduced-motion block switches the whole group off.
        if (name === "none") continue;
        declared.add(name);
      }
    }

    expect([...declared].sort()).toEqual([...ENTER_ANIMATIONS].sort());
  });
});
