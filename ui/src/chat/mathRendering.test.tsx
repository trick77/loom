import "@testing-library/jest-dom/vitest";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname } from "node:path";
import { render } from "@testing-library/react";
import { expect, test } from "vitest";

import { ProseMarkdown } from "./messages";

// End-to-end proof of the render pipeline: remark-math + rehype-katex must turn LaTeX
// into KaTeX DOM (a `.katex` element), not leave the raw `$$`/`\(` delimiters as text.
// The delimiter edge cases live in mathDelimiters.test.ts.

test("renders a $$...$$ formula as KaTeX", () => {
  const { container } = render(
    <ProseMarkdown>{"$$g(x) = \\frac{x^2 - 4}{x^2 - x - 2}$$"}</ProseMarkdown>,
  );
  expect(container.querySelector(".katex")).not.toBeNull();
  expect(container.textContent).not.toContain("$$");
});

// The whole single-dollar-off approach rests on this: a `$$` run mid-line must stay
// *inline*, and only become a display block when it starts its own line. If that ever
// flips, inline math would break out into its own centred block.
test("renders mid-line $$...$$ as inline, not display, KaTeX", () => {
  const { container } = render(
    <ProseMarkdown>{"the value $$x^2$$ grows"}</ProseMarkdown>,
  );
  expect(container.querySelector(".katex")).not.toBeNull();
  expect(container.querySelector(".katex-display")).toBeNull();
});

// Regression: `\[...\]` normalised to a one-line `$$ x $$`, which micromark reads as
// inline math, so LaTeX-native display math never produced a centred block.
test("renders \\[...\\] on its own line as display KaTeX", () => {
  const { container } = render(
    <ProseMarkdown>{"\\[g(x) = \\frac{a}{b}\\]"}</ProseMarkdown>,
  );
  expect(container.querySelector(".katex-display")).not.toBeNull();
  expect(container.textContent).not.toContain("$$");
});

// The prose between an unclosed `\[` and a later `\]` must survive. A `$$` fence spans
// blank lines, so if the block branch ever claimed this the paragraphs would disappear
// into the formula.
test("keeps prose readable when a display delimiter is never closed", () => {
  const { container } = render(
    <ProseMarkdown>{"\\[a\n\npara one\n\npara two \\[b\\]"}</ProseMarkdown>,
  );
  expect(container.textContent).toContain("para one");
  expect(container.textContent).toContain("para two");
});

// Regression: an amount touching the end of a formula merged into the delimiter run, so
// neither the math nor the amount survived — the whole thing showed as raw `$$x$$$5`.
test("renders math abutting a currency amount", () => {
  const { container } = render(
    <ProseMarkdown>{"cost \\(x\\)$5 total"}</ProseMarkdown>,
  );
  expect(container.querySelector(".katex")).not.toBeNull();
  expect(container.textContent).toContain("$5 total");
  expect(container.textContent).not.toContain("$$");
});

// Regression: prose about money used to pair into an inline math span, which swallowed
// the sentence between the two amounts and re-rendered it as italic KaTeX.
test("leaves currency amounts in prose as plain text", () => {
  const prose =
    "Current price: ~$119.85 (last close), which is actually *below* the $135 IPO price from June 12.";
  const { container } = render(<ProseMarkdown>{prose}</ProseMarkdown>);
  expect(container.querySelector(".katex")).toBeNull();
  for (const fragment of ["$119.85", "$135", "below"]) {
    expect(container.textContent).toContain(fragment);
  }
});

// Regression: a `$$...$$` one-liner alone on its line — the shape models emit most often for
// display math — parsed as inline math, so KaTeX rendered it in textstyle with script-size
// fraction parts (scriptscript once nested), left-aligned and roughly half the height of the
// display form. normalizeMathDelimiters now promotes it to a fence.
test("renders a standalone $$...$$ one-liner as display KaTeX", () => {
  const { container } = render(
    <ProseMarkdown>
      {"Formula:\n\n$$v = \\frac{a}{1+\\frac{b}{c}}$$"}
    </ProseMarkdown>,
  );
  expect(container.querySelector(".katex-display")).not.toBeNull();
});

// The stylesheet markdownConfig.ts imports comes from the top-level `katex`, but the DOM is
// built by whichever katex `rehype-katex` resolves. They must stay on the same minor line:
// KaTeX 0.18 renamed the structural classes (.strut -> .katex-strut, .base -> .katex-base),
// so a 0.18 stylesheet over 0.16 markup leaves every vlist row without a strut, collapsing
// numerator, fraction bar and denominator on top of each other. jsdom applies no CSS, so no
// rendering assertion in this file can see that — this comparison is the guard.
test("KaTeX stylesheet and renderer are the same minor version", () => {
  const require_ = createRequire(import.meta.url);
  const minor = (spec: string, from?: string) => {
    const path = require_.resolve(
      spec,
      from === undefined
        ? undefined
        : { paths: [dirname(require_.resolve(from))] },
    );
    const { version } = JSON.parse(readFileSync(path, "utf8")) as {
      version: string;
    };
    return version.split(".").slice(0, 2).join(".");
  };
  expect(minor("katex/package.json", "rehype-katex")).toBe(
    minor("katex/package.json"),
  );
});
