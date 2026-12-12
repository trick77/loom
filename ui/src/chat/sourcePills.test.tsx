import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Citation } from "../api";
import { ProseMarkdown } from "./messages";
import { SourcesOpenerProvider, webSourceMap } from "./sourcePills";
import { assignDisplayNumbers } from "./sourceNumbering";

// The pill plugin needs both the [n] -> source map and the persisted-index ->
// display-number map; in the app both come off the same citation list.
function renderProse(content: string, citations: Citation[]) {
  return render(
    <ProseMarkdown
      sources={webSourceMap(citations)}
      display={assignDisplayNumbers(content, citations).display}
    >
      {content}
    </ProseMarkdown>,
  );
}

describe("ProseMarkdown inline source pills", () => {
  const citations: Citation[] = [
    {
      documentId: "",
      filename: "Truefoundry",
      snippet: "",
      score: 0,
      url: "https://truefoundry.com",
      index: 1,
    },
    {
      documentId: "",
      filename: "Modal",
      snippet: "",
      score: 0,
      url: "https://modal.com",
      index: 2,
    },
  ];

  it("renders the display number, linked, with the site name as its label", () => {
    renderProse(
      "TrueFoundry deploys models [1]. Modal runs Python [2].",
      citations,
    );

    const first = screen.getByRole("link", { name: "Truefoundry" });
    expect(first).toHaveAttribute("href", "https://truefoundry.com");
    expect(first).toHaveAttribute("target", "_blank");
    expect(first).toHaveTextContent("1");
    expect(screen.getByRole("link", { name: "Modal" })).toHaveTextContent("2");
  });

  // The model writes "benchmarks [2]." — without hoisting, the marker lands between
  // the last word and the full stop and the sentence reads as unfinished.
  it("moves clause punctuation in front of the marker", () => {
    const { container } = renderProse(
      "TrueFoundry deploys models [1]. Modal runs Python [2], reliably.",
      citations,
    );

    expect(container.textContent).toContain("models.1");
    expect(container.textContent).toContain("Python,2");
  });

  // A citation's destination is the source list, not a new tab: the drawer holds
  // every source with its title and snippet, and losing the answer to a page load
  // is the wrong trade for one click.
  it("opens the sources drawer instead of navigating, when one exists", () => {
    const onOpen = vi.fn();
    render(
      <SourcesOpenerProvider onOpen={onOpen}>
        <ProseMarkdown
          sources={webSourceMap(citations)}
          display={
            assignDisplayNumbers("Modal runs Python [2].", citations).display
          }
        >
          {"Modal runs Python [2]."}
        </ProseMarkdown>
      </SourcesOpenerProvider>,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Modal" }));

    // The display number is handed over so the drawer can scroll to that source.
    expect(onOpen).toHaveBeenCalledWith([1]);
  });

  // A run is one citation to the reader — "…and schedules.¹²" backs a single claim
  // with two sources — so clicking either plate has to select both, or the drawer
  // looks like it lost one of them.
  it("hands over every source of a run, whichever plate is clicked", () => {
    const onOpen = vi.fn();
    const content = "Both back this [2][1].";
    render(
      <SourcesOpenerProvider onOpen={onOpen}>
        <ProseMarkdown
          sources={webSourceMap(citations)}
          display={assignDisplayNumbers(content, citations).display}
        >
          {content}
        </ProseMarkdown>
      </SourcesOpenerProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Modal" }));
    expect(onOpen).toHaveBeenCalledWith([1, 2]);

    fireEvent.click(screen.getByRole("button", { name: "Truefoundry" }));
    expect(onOpen).toHaveBeenLastCalledWith([1, 2]);
  });

  it("leaves unknown markers as literal text", () => {
    renderProse("An out-of-range marker [7] stays as text.", citations);

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText(/\[7\]/)).toBeInTheDocument();
  });

  // Adjacency was tracked across text nodes, but markdown splits "[1]**bold**[2]"
  // into three of them. The second marker then looked like it abutted the first,
  // and a same-source repeat was silently deleted.
  it("keeps a repeat of one source separated by an element", () => {
    renderProse("Claim.[1]**bold**[1] tail.", citations);

    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      2,
    );
  });
});

// The model once cited "[https://…]" where the marker belongs. A bracketed URL of
// a source of this answer renders as that source's pill, never as a raw link.
describe("bracketed source URLs", () => {
  const video: Citation = {
    documentId: "",
    filename: "peeq · Chan",
    snippet: "",
    score: 0,
    url: "https://peeq.example/video/abc?t=42",
    index: 2,
  };

  it("renders a bracketed source URL as its pill", () => {
    const { container } = renderProse(
      "Spend fell 78% [https://peeq.example/video/abc?t=42].",
      [video],
    );
    const pills = container.querySelectorAll(".ui-source-pill");
    expect(pills).toHaveLength(1);
    expect(pills[0]).toHaveTextContent("1");
    expect(container).not.toHaveTextContent("https://");
  });
});

// An entry-link server returns each entry as its own source and the answer names
// it as a link, not a marker. The footnote comes from the link, so it renders right
// after it and opens the drawer like any other pill.
describe("entry links", () => {
  it("renders the link and its pill right after it", () => {
    const U = "https://music.example/song/1";
    const song: Citation = {
      documentId: "",
      filename: "Song — Band",
      snippet: "",
      score: 0,
      url: U,
      index: 3,
      entry: true,
    };
    const content = `- [Song — Band](${U}) · Album`;
    const onOpen = vi.fn();
    const { container } = render(
      <SourcesOpenerProvider onOpen={onOpen}>
        <ProseMarkdown
          sources={webSourceMap([song])}
          display={assignDisplayNumbers(content, [song]).display}
        >
          {content}
        </ProseMarkdown>
      </SourcesOpenerProvider>,
    );

    const link = screen.getByRole("link", { name: "Song — Band" });
    expect(link).toHaveAttribute("href", U);
    const pill = screen.getByRole("button", { name: "Song — Band" });
    expect(pill).toHaveTextContent("1");
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(1);
    expect(link.nextElementSibling).toBe(pill);

    fireEvent.click(pill);
    expect(onOpen).toHaveBeenCalledWith([1]);
  });
});
