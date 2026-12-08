import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

// Later enter effects add their class here: each must switch off under
// reduced motion and must not keep a fill mode.
const ENTER_CLASSES = [
  "ui-pop-in",
  "ui-pop-fade",
  "ui-scrim-in",
  "ui-dialog-in",
  "ui-swap-in",
  "ui-disclose-in",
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

  it("settles an opened disclosure with opacity and transform only, without a fill mode", () => {
    const keyframes = blockBodies(css, /@keyframes\s+ui-disclose-in\s*\{/g);
    expect(keyframes).toHaveLength(1);
    // A height or margin here would animate the transcript's layout, not just
    // the revealed box.
    const declared = [...keyframes[0].matchAll(/([\w-]+)\s*:/g)].map(
      ([, property]) => property,
    );
    expect(declared).toEqual(["opacity", "transform"]);
    for (const body of [...keyframes, ...ruleBodies(".ui-disclose-in")]) {
      expect(body).not.toMatch(/\b(forwards|both)\b/);
    }
  });
});

describe("pressed buttons", () => {
  const PRESSED = 'button:not(:disabled):not([aria-disabled="true"]):active';

  it("dims without scaling", () => {
    const bodies = ruleBodies(PRESSED);
    expect(bodies).toHaveLength(1);
    expect(bodies[0]).toMatch(/filter:\s*brightness\(0\.9\)/);
    expect(bodies[0]).not.toMatch(/\b(transform|scale)\s*:/);
    // On touch :active starts on every scroll, not on a press.
    const hover = blockBodies(css, /@media\s*\(hover:\s*hover\)\s*\{/g);
    expect(hover.some((body) => body.includes(PRESSED))).toBe(true);
  });

  it("has no other :active rule that transforms or scales", () => {
    const activeRules = [...css.matchAll(/([^{}]*:active[^{}]*)\{([^{}]*)\}/g)];
    expect(activeRules.length).toBeGreaterThan(0);
    for (const [, , declarations] of activeRules) {
      expect(declarations).not.toMatch(/\b(transform|scale)\s*:/);
    }
  });

  // transitionProperties returns the transition-property list of the rule that
  // starts at the match, trimmed per property.
  function transitionProperties(inSource: string, selector: string): string[] {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const bodies = blockBodies(inSource, new RegExp(`${escaped}\\s*\\{`, "g"));
    expect(bodies).toHaveLength(1);
    const declared = bodies[0].match(/transition-property:\s*([^;]*);/);
    expect(declared).not.toBeNull();
    return declared![1].split(",").map((part) => part.trim());
  }

  it("appends filter to Tailwind's own transition-colors property list", async () => {
    // Compiled here, not copied: a Tailwind update that changes the utility
    // must not leave the companion rule behind.
    const { compile } = await import("tailwindcss");
    // The test already reads src/index.css relative to ui/, so ui/ is cwd.
    const base = resolve(process.cwd(), "node_modules/tailwindcss");
    const compiler = await compile("@tailwind utilities;", { base });
    const tailwind = transitionProperties(
      compiler.build(["transition-colors"]),
      ".transition-colors",
    );

    const properties = transitionProperties(css, "button.transition-colors");
    // Appended last, so the utility's own transitions keep their order.
    expect(properties).toEqual([...tailwind, "filter"]);
  });

  it("keeps the transition-colors companion unlayered", () => {
    const layers = blockBodies(css, /@layer\s+\w+\s*\{/g);
    expect(layers.length).toBeGreaterThan(0);
    for (const body of layers) {
      expect(body).not.toContain("button.transition-colors");
    }
  });
});
