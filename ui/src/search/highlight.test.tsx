import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import { cleanResultText, highlightTerms, renderSnippet } from "./highlight";

describe("cleanResultText", () => {
  test("strips bold, italic, inline-code, and strikethrough markers", () => {
    expect(
      cleanResultText("a **bold** and *italic* and `code` and ~~gone~~"),
    ).toBe("a bold and italic and code and gone");
  });

  test("keeps link text, drops the URL", () => {
    expect(cleanResultText("see [the docs](https://example.com/x) now")).toBe(
      "see the docs now",
    );
  });

  // Regression: space-isolated operators and inline punctuation must pass through
  // unchanged — only markers that TOUCH text (markdown) are stripped.
  test("keeps space-isolated operators and inline punctuation", () => {
    for (const s of [
      "2 * 3",
      "a > b",
      "rust - lang notes",
      "__init__ method",
      "the backend_start column at 02:24:50 on 2026-04-03",
    ]) {
      expect(cleanResultText(s)).toBe(s);
    }
  });
});

describe("renderSnippet", () => {
  test("bolds the « » match and strips surrounding markdown noise", () => {
    const { container } = render(
      <>{renderSnippet("…use **«VPC»** endpoints…")}</>,
    );
    const strong = container.querySelector("strong");
    expect(strong).toHaveTextContent("VPC");
    // The ** markers around the match are gone; a short lead (under budget) is kept.
    expect(container.textContent).toBe("…use VPC endpoints…");
  });

  test("trims a long centred lead to a bounded amount, keeping the match mid-line", () => {
    // FTS centres the match; an over-long lead would clip the highlight off the
    // truncated single-line subline, so the lead is capped (not dropped).
    const centred =
      "…and only after all of that is in place do we finally configure the «ingress» controller for traffic…";
    const { container } = render(<>{renderSnippet(centred)}</>);
    expect(container.querySelector("strong")).toHaveTextContent("ingress");
    expect(container.textContent).toBe(
      "…do we finally configure the ingress controller for traffic…",
    );
  });
});

describe("highlightTerms", () => {
  test("falls back to the raw title when cleaning empties it", () => {
    render(<div data-testid="t">{highlightTerms("💬", "x")}</div>);
    expect(screen.getByTestId("t")).toHaveTextContent("💬");
  });
});
