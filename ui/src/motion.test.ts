import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

// Later enter effects add their class here: each must switch off under
// reduced motion and must not keep a fill mode.
const ENTER_CLASSES = [
  "ui-pop-in",
  "ui-pop-fade",
  "ui-scrim-in",
  "ui-dialog-in",
];

const css = readFileSync("src/index.css", "utf8");

// blockBody returns the body of every block whose header starts at a match,
// counting braces so a rule nested inside the block does not cut it short.
function blockBodies(source: string, header: RegExp): string[] {
  const bodies: string[] = [];
  for (const match of source.matchAll(header)) {
    let depth = 1;
    let index = (match.index ?? 0) + match[0].length;
    const start = index;
    while (index < source.length && depth > 0) {
      if (source[index] === "{") depth++;
      else if (source[index] === "}") depth--;
      index++;
    }
    bodies.push(source.slice(start, index - 1));
  }
  return bodies;
}

function ruleBodies(selector: string): string[] {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return blockBodies(css, new RegExp(`${escaped}\\s*\\{`, "g"));
}

describe("enter effects", () => {
  it.each(ENTER_CLASSES)(
    "%s is switched off under prefers-reduced-motion",
    (className) => {
      const reduced = blockBodies(
        css,
        /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{/g,
      );
      const switchedOff = reduced.some((body) =>
        [...body.matchAll(/([^{}]+)\{([^}]*)\}/g)].some(
          ([, selectors, declarations]) =>
            selectors.includes(`.${className}`) &&
            /animation:\s*none/.test(declarations),
        ),
      );
      expect(switchedOff).toBe(true);
    },
  );

  it("has no fill mode on the pop-in keyframes or its class rules", () => {
    const keyframes = blockBodies(css, /@keyframes\s+ui-pop-in\s*\{/g);
    expect(keyframes).toHaveLength(1);
    for (const body of [...keyframes, ...ruleBodies(".ui-pop-in")]) {
      expect(body).not.toMatch(/\b(forwards|both)\b/);
    }
  });

  it("grows the dialog with transform only, without a fade or fill mode", () => {
    const keyframes = blockBodies(css, /@keyframes\s+ui-dialog-in\s*\{/g);
    expect(keyframes).toHaveLength(1);
    expect(keyframes[0]).toMatch(/transform\s*:/);
    expect(keyframes[0]).not.toMatch(/opacity\s*:/);
    for (const body of [...keyframes, ...ruleBodies(".ui-dialog-in")]) {
      expect(body).not.toMatch(/opacity\s*:/);
      expect(body).not.toMatch(/\b(forwards|both)\b/);
    }
  });
});
