import { describe, expect, it } from "vitest";

import { normalizeMathDelimiters } from "./mathDelimiters";

describe("normalizeMathDelimiters", () => {
  it("converts inline \\(...\\) to $$...$$", () => {
    expect(normalizeMathDelimiters("the value \\(x^2\\) grows")).toBe(
      "the value $$x^2$$ grows",
    );
  });

  // Every placeholder becomes `$$` in the final pass, so an unstripped pair would
  // open and close a span and hide the text between them.
  it("strips stray placeholder control characters from the input", () => {
    expect(normalizeMathDelimiters("a\u0001b and c\u0002d")).toBe("ab and cd");
  });

  // An unclosed `\[` still gets paired with a later `\]` by the inline branch, as it always
  // has. That stays harmless because inline `$$` cannot span a blank line, so it simply
  // fails to parse and the prose remains readable — see the render test. What must not
  // happen is the block branch claiming it: a `$$` fence *does* span blank lines, so it
  // would swallow the paragraphs into the formula and lose them.
  it("does not fence an unclosed \\[ that runs past a paragraph break", () => {
    const src = "\\[a\n\npara one\n\npara two \\[b\\]";
    expect(normalizeMathDelimiters(src)).not.toContain("$$\n");
  });

  // DISPLAY_BLOCK's anchors match at a `\r`, so the CRLF twin reaches the block branch.
  it("does not fence an unclosed \\[ across a CRLF paragraph break", () => {
    const src = "\\[a\r\n\r\npara one\r\n\r\npara two \\[b\\]";
    expect(normalizeMathDelimiters(src)).not.toContain("$$\n");
  });

  // Masking replaces a code block with a one-line sentinel, hiding its blank lines.
  it("does not fence a body whose blank line is hidden inside a code block", () => {
    const src = "\\[a\n```js\nx\n\ny\n```\nmore prose\nend\\]";
    expect(normalizeMathDelimiters(src)).not.toContain("$$\n");
  });

  // A bare dollar at either edge of the body merges into that delimiter's run and
  // stops the span closing.
  it("escapes a bare dollar at either edge of a formula body", () => {
    expect(normalizeMathDelimiters("cost \\($x\\) total")).toBe(
      "cost $$\\$x$$ total",
    );
    expect(normalizeMathDelimiters("cost \\(x$\\) total")).toBe(
      "cost $$x\\$ $$ total",
    );
  });

  it("converts display \\[...\\] to a $$ fence", () => {
    expect(normalizeMathDelimiters("\\[g(x) = \\frac{a}{b}\\]")).toBe(
      "$$\ng(x) = \\frac{a}{b}\n$$",
    );
  });

  it("keeps the fence indented with its line, for a formula inside a list item", () => {
    expect(normalizeMathDelimiters("- item\n\n  \\[a + b\\]")).toBe(
      "- item\n\n  $$\n  a + b\n  $$",
    );
  });

  // A `$$...$$` one-liner standing alone is the shape models emit most often for display
  // math, and micromark reads it as *inline* math wherever it sits. Inline means textstyle,
  // where KaTeX shrinks a fraction's numerator and denominator to script size and a nested
  // fraction to scriptscript — small enough to be unreadable. It gets the same promotion to
  // a fence that `\[...\]` on its own line already gets.
  it("fences a $$...$$ one-liner standing on its own line, not one mid-sentence", () => {
    expect(normalizeMathDelimiters("$$v = \\frac{a}{1+\\frac{b}{c}}$$")).toBe(
      "$$\nv = \\frac{a}{1+\\frac{b}{c}}\n$$",
    );
    expect(normalizeMathDelimiters("so $$a + b$$ follows")).toBe(
      "so $$a + b$$ follows",
    );
  });

  it("escapes an amount abutting the end of a formula", () => {
    expect(normalizeMathDelimiters("cost \\(x\\)$5 total")).toBe(
      "cost $$x$$\\$5 total",
    );
  });

  it("leaves currency amounts in prose untouched", () => {
    const src =
      "the most bearish ($63) and most bullish ($800) targets, at ~$1.77T";
    expect(normalizeMathDelimiters(src)).toBe(src);
  });

  it("does not touch delimiters inside inline code or a fenced code block", () => {
    const inline = "use `\\(x\\)` for inline math";
    expect(normalizeMathDelimiters(inline)).toBe(inline);
    const fenced = "```latex\n\\[ a \\]\n```";
    expect(normalizeMathDelimiters(fenced)).toBe(fenced);
  });
});
