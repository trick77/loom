import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { Citation } from "../api";
import { SourceFavicon } from "./SourceFavicon";

function web(extra: Partial<Citation>): Citation {
  return {
    documentId: "",
    filename: "Modal",
    snippet: "",
    score: 0,
    url: "https://modal.com",
    ...extra,
  };
}

describe("SourceFavicon", () => {
  it("requests the backend-resolved site icon for the source's page url", () => {
    const { container } = render(<SourceFavicon citation={web({})} />);
    const img = container.querySelector("img")!;
    expect(img.getAttribute("src")).toBe(
      `/api/favicon?u=${encodeURIComponent("https://modal.com")}`,
    );
  });

  it("falls back to a letter avatar when the icon fails to load", () => {
    const { container } = render(<SourceFavicon citation={web({})} />);
    fireEvent.error(container.querySelector("img")!);
    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByText("M")).toBeInTheDocument();
  });
});
