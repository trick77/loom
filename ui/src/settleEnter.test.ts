import { afterEach, describe, expect, it } from "vitest";
import { ENTER_ANIMATIONS, settleEnterAnimations } from "./settleEnter";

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
  it.each([...ENTER_ANIMATIONS])("drops %s once it ended", (animationName) => {
    cleanup = settleEnterAnimations();
    const element = appendElement();

    fireAnimationEnd(element, animationName);

    expect(element.style.animation).toBe("none");
  });

  it("leaves other animations alone", () => {
    cleanup = settleEnterAnimations();
    const element = appendElement();
    element.style.animation = "ui-working-bounce 1s";

    fireAnimationEnd(element, "ui-working-bounce");

    expect(element.style.animation).toContain("ui-working-bounce");
  });
});
