import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Citation } from "../api";
import { ProseMarkdown } from "./messages";
import {
  PillHighlightProvider,
  SourcesOpenerProvider,
  webSourceMap,
  type PillHighlight,
} from "./sourcePills";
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

describe("webSourceMap", () => {
  it("collects web citations (url + index) and ignores RAG doc citations", () => {
    const citations: Citation[] = [
      { documentId: "d1", filename: "guide.pdf", snippet: "x", score: 0.9 },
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
    const map = webSourceMap(citations);
    expect(map?.size).toBe(2);
    expect(map?.get(1)).toEqual({
      url: "https://truefoundry.com",
      label: "Truefoundry",
    });
    expect(map?.get(2)?.label).toBe("Modal");
  });

  it("returns undefined when there are no web citations", () => {
    expect(
      webSourceMap([
        { documentId: "d1", filename: "a.pdf", snippet: "", score: 0.5 },
      ]),
    ).toBeUndefined();
    expect(webSourceMap([])).toBeUndefined();
    expect(webSourceMap(undefined)).toBeUndefined();
  });

  // The same map feeds the entry-link rewrite, which needs to know which sources
  // are entry links.
  it("carries the entry flag of an entry-link source", () => {
    const map = webSourceMap([
      {
        documentId: "",
        filename: "Song — Band",
        snippet: "",
        score: 0,
        url: "https://music.example/song/1",
        index: 3,
        entry: true,
      },
    ]);

    expect(map?.get(3)?.entry).toBe(true);
  });
});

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
    // The marker shows a bare number now — the plate delimits it, so the brackets
    // are gone — and the site name moved to the accessible label.
    expect(first).toHaveTextContent("1");
    expect(screen.getByRole("link", { name: "Modal" })).toHaveTextContent("2");
  });

  it("numbers by citation order, not by the persisted index", () => {
    // Modal is [2] to the model but is cited first, so the reader sees 1.
    renderProse("Modal first [2]. Truefoundry second [1].", citations);

    expect(screen.getByRole("link", { name: "Modal" })).toHaveTextContent("1");
    expect(screen.getByRole("link", { name: "Truefoundry" })).toHaveTextContent(
      "2",
    );
  });

  // The model writes "deploys models [1]", and only "[1]" is replaced — without
  // trimming, the space in front survives and the marker floats away from the word
  // it backs.
  it("trims the space between a word and its marker", () => {
    const { container } = renderProse(
      "TrueFoundry deploys models [1] and Modal runs Python [2].",
      citations,
    );

    expect(container.textContent).toContain("models1");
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

  it("moves punctuation in front of a whole run of markers", () => {
    const { container } = renderProse("Both vendors agree [1][2].", citations);

    expect(container.textContent).toContain("agree.12");
  });

  it("leaves punctuation alone when a marker in the run is unknown", () => {
    const { container } = renderProse("An out-of-range marker [7].", citations);

    expect(container.textContent).toContain("[7].");
  });

  // A period leaves the top half of its advance empty, so the marker's normal left
  // margin reads as a hole; "!" and "?" fill that space themselves.
  it("tightens a marker that follows a period or comma", () => {
    const { container } = renderProse(
      "Models are cheap [1], and serving is not [2].",
      citations,
    );

    const pills = container.querySelectorAll(".ui-source-pill");
    expect(pills).toHaveLength(2);
    for (const pill of pills) expect(pill).toHaveClass("ui-source-pill-tight");
  });

  it("does not tighten after an exclamation or question mark", () => {
    const { container } = renderProse(
      "Cheap, really [1]! But is it [2]?",
      citations,
    );

    for (const pill of container.querySelectorAll(".ui-source-pill"))
      expect(pill).not.toHaveClass("ui-source-pill-tight");
  });

  it("does not tighten a marker that follows a word", () => {
    const { container } = renderProse(
      "TrueFoundry deploys models [1] and Modal runs Python [2] daily.",
      citations,
    );

    for (const pill of container.querySelectorAll(".ui-source-pill"))
      expect(pill).not.toHaveClass("ui-source-pill-tight");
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

  // Two markers standing apart back different claims, so each answers for itself.
  it("hands over one source for a marker that stands alone", () => {
    const onOpen = vi.fn();
    const content = "Modal runs Python [2] and TrueFoundry deploys [1].";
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

    fireEvent.click(screen.getByRole("button", { name: "Truefoundry" }));
    expect(onOpen).toHaveBeenCalledWith([2]);
  });
  it("leaves unknown markers as literal text", () => {
    renderProse("An out-of-range marker [7] stays as text.", citations);

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText(/\[7\]/)).toBeInTheDocument();
  });

  it("does not create pills when no source map is provided", () => {
    render(<ProseMarkdown>{"Plain answer with a [1] marker."}</ProseMarkdown>);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText(/\[1\]/)).toBeInTheDocument();
  });

  // Adjacent multi-digit markers used to need brackets so "[12][13]" could not read
  // as "1213". The numerals are bare again, but each sits on its own plate, so the
  // delimiting is visual: what the DOM must guarantee is two separate elements, each
  // carrying its own whole number.
  it("keeps adjacent multi-digit markers legible", () => {
    const many: Citation[] = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13].map(
      (index) => ({
        documentId: "",
        filename: `Site${index}`,
        snippet: "",
        score: 0,
        url: `https://site${index}.com`,
        index,
      }),
    );
    const lead = Array.from(
      { length: 11 },
      (_, i) => `Claim ${i}. [${i + 1}]`,
    ).join(" ");

    const { container } = renderProse(`${lead} Finally [12][13].`, many);

    const twelve = screen.getByRole("link", { name: "Site12" });
    const thirteen = screen.getByRole("link", { name: "Site13" });
    expect(twelve).toHaveTextContent(/^12$/);
    expect(thirteen).toHaveTextContent(/^13$/);
    // Two elements, not one run of text: nothing in the DOM can read as "1213".
    expect(twelve).not.toBe(thirteen);
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(13);
  });

  // Adjacency was tracked across text nodes, but markdown splits "[1]**bold**[2]"
  // into three of them. The second marker then looked like it abutted the first,
  // and a same-source repeat was silently deleted.
  it("keeps both markers when an element separates them", () => {
    renderProse("Claim.[1]**bold**[2] tail.", citations);

    expect(screen.getAllByRole("link")).toHaveLength(2);
  });

  it("keeps a repeat of one source separated by an element", () => {
    renderProse("Claim.[1]**bold**[1] tail.", citations);

    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      2,
    );
  });

  it("keeps a repeat across paragraphs", () => {
    renderProse("First para ends.[1]\n\n[1] Second para.", citations);

    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      2,
    );
  });

  it("keeps a repeat across list items", () => {
    renderProse("- Point one.[1]\n- [1] Point two.", citations);

    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      2,
    );
  });

  it("collapses an immediately repeated same-source marker", () => {
    renderProse("Repeated cite [1][1] here.", citations);

    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      1,
    );
  });

  it("keeps a repeat that backs a separate claim later in the answer", () => {
    renderProse("First claim [1]. A different claim [1].", citations);

    // Per-sentence attribution is the point, so a non-adjacent repeat stays.
    expect(screen.getAllByRole("link", { name: "Truefoundry" })).toHaveLength(
      2,
    );
  });

  // A cluster of markers is a citation list, and every numbered style prints one
  // ascending. The model emits them in whatever order it recalled the sources, so
  // "[3][1]" arrives and used to render as "3 1".
  describe("ordering within a run", () => {
    const three: Citation[] = [1, 2, 3].map((index) => ({
      documentId: "",
      filename: `Site${index}`,
      snippet: "",
      score: 0,
      url: `https://site${index}.com`,
      index,
    }));
    // Cites 1, 2, 3 in order first, so display number == persisted index and the
    // recap's expected order is unambiguous.
    const lead = "A [1]. B [2]. C [3].";

    function shownNumbers(container: HTMLElement): string[] {
      return [...container.querySelectorAll(".ui-source-pill")].map(
        (pill) => pill.textContent ?? "",
      );
    }

    it("sorts an out-of-order run ascending", () => {
      const { container } = renderProse(`${lead} Recap [3][1].`, three);

      expect(shownNumbers(container)).toEqual(["1", "2", "3", "1", "3"]);
    });

    it("sorts a run whose markers are separated by spaces", () => {
      const { container } = renderProse(`${lead} Recap [3] [1].`, three);

      expect(shownNumbers(container)).toEqual(["1", "2", "3", "1", "3"]);
    });

    it("collapses a repeat inside a reordered run", () => {
      const { container } = renderProse(`${lead} Recap [3][1][3].`, three);

      expect(shownNumbers(container)).toEqual(["1", "2", "3", "1", "3"]);
    });

    // Sorting is per cluster: markers that back different claims keep the order of
    // the claims they follow.
    it("does not reorder markers separated by prose", () => {
      const { container } = renderProse(
        `${lead} C again [3] and A again [1].`,
        three,
      );

      expect(shownNumbers(container)).toEqual(["1", "2", "3", "3", "1"]);
    });

    // An unknown marker stays literal text and breaks the run in two, exactly as it
    // blocks punctuation hoisting.
    it("does not sort across an unknown marker", () => {
      const { container } = renderProse(`${lead} Recap [3][9][1].`, three);

      expect(shownNumbers(container)).toEqual(["1", "2", "3", "3", "1"]);
      expect(container.textContent).toContain("[9]");
    });
  });

  // The old per-message cap of 3 existed because label pills were visually heavy.
  // Markers are numerals now, and measurement showed no end-clustering, so every
  // cited source renders — dropping them would be deleting attribution.
  it("renders every cited source, with no cap", () => {
    const many: Citation[] = [1, 2, 3, 4, 5].map((index) => ({
      documentId: "",
      filename: `Site${index}`,
      snippet: "",
      score: 0,
      url: `https://site${index}.com`,
      index,
    }));

    renderProse("A well-cited answer [1][2][3][4][5].", many);

    expect(screen.getAllByRole("link")).toHaveLength(5);
    expect(screen.getByRole("link", { name: "Site5" })).toHaveTextContent("5");
  });
});

describe("pill highlighting", () => {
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
  const content = "Modal runs Python [2] and again here [2], plus [1].";

  function renderHighlighted(highlight: PillHighlight) {
    return render(
      <PillHighlightProvider highlight={highlight}>
        <ProseMarkdown
          sources={webSourceMap(citations)}
          display={assignDisplayNumbers(content, citations).display}
        >
          {content}
        </ProseMarkdown>
      </PillHighlightProvider>,
    );
  }

  it("marks every pill of a pinned source, and leaves the others alone", () => {
    const { container } = renderHighlighted({ selected: new Set([1]) });

    const pills = [...container.querySelectorAll(".ui-source-pill")];
    expect(pills.map((pill) => pill.textContent)).toEqual(["1", "1", "2"]);
    expect(pills[0]).toHaveClass("ui-source-pill-active");
    expect(pills[1]).toHaveClass("ui-source-pill-active");
    expect(pills[2]).not.toHaveClass("ui-source-pill-active");
  });

  // One source usually backs several sentences: hovering its row in the drawer has to
  // light up all of them, which is what makes the panel read as wired to the answer.
  it("links every pill of the source hovered in the drawer", () => {
    const { container } = renderHighlighted({
      selected: new Set(),
      hovered: 1,
    });

    const pills = [...container.querySelectorAll(".ui-source-pill")];
    expect(pills[0]).toHaveClass("ui-source-pill-linked");
    expect(pills[1]).toHaveClass("ui-source-pill-linked");
    expect(pills[2]).not.toHaveClass("ui-source-pill-linked");
  });

  // The whole point of giving the two states separate looks: hovering cannot appear
  // to have cleared a pin, so nothing has to be reset when the cursor moves.
  it("shows pinned and hovered at once on the same pill", () => {
    const { container } = renderHighlighted({
      selected: new Set([1]),
      hovered: 1,
    });

    const pill = container.querySelector(".ui-source-pill");
    expect(pill).toHaveClass("ui-source-pill-active");
    expect(pill).toHaveClass("ui-source-pill-linked");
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

  it("matches the URL without its timestamp and splits a bracketed list", () => {
    const other: Citation = { ...video, url: "https://b.example/x", index: 3 };
    const { container } = renderProse(
      "Both agree [https://peeq.example/video/abc, <https://b.example/x>].",
      [video, other],
    );
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(2);
    expect(container).not.toHaveTextContent("https://");
  });

  it("leaves unknown URLs, links and code alone", () => {
    const { container } = renderProse(
      "See [https://other.example] and [docs](https://peeq.example/video/abc?t=42) and `[https://peeq.example/video/abc?t=42]`.",
      [video],
    );
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(0);
    expect(container).toHaveTextContent("[https://other.example]");
    expect(container.querySelector("code")).toHaveTextContent(
      "[https://peeq.example/video/abc?t=42]",
    );
  });

  it("never cites a URL whose query names another page", () => {
    const watch: Citation = {
      ...video,
      url: "https://tube.example/watch?v=A",
    };
    const { container } = renderProse(
      "Claim [https://tube.example/watch?v=B].",
      [watch],
    );
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(0);
  });

  it("leaves a page two sources share ambiguous", () => {
    const later: Citation = {
      ...video,
      url: "https://peeq.example/video/abc?t=99",
      index: 3,
    };
    const { container } = renderProse(
      "Claim [https://peeq.example/video/abc].",
      [video, later],
    );
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(0);
  });

  it("keeps a comma inside a URL and skips one nested in link text", () => {
    const ids: Citation = {
      ...video,
      url: "https://a.example/x?ids=1,2",
      index: 4,
    };
    const { container } = renderProse(
      "One [https://a.example/x?ids=1,2]. Two [see [https://a.example/x?ids=1,2]](https://b.example).",
      [ids],
    );
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(1);
  });
});

// An entry-link server returns each entry as its own source and the answer names
// it as a link, not a marker. The footnote comes from the link, so it renders right
// after it and opens the drawer like any other pill.
describe("entry links", () => {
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

  it("renders the link and its pill right after it", () => {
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

  it("renders no pill when the source is not an entry link", () => {
    const { container } = renderProse(content, [{ ...song, entry: undefined }]);

    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(0);
    expect(screen.getByRole("link", { name: "Song — Band" })).toHaveAttribute(
      "href",
      U,
    );
  });

  // A nested list item is indented like an indented code block; its link is prose
  // and gets its pill like any other.
  it("renders the link and its pill in a nested list item", () => {
    const nested = `- Album X\n    - [Song — Band](${U}) · Album Y`;
    const { container } = render(
      <SourcesOpenerProvider onOpen={vi.fn()}>
        <ProseMarkdown
          sources={webSourceMap([song])}
          display={assignDisplayNumbers(nested, [song]).display}
        >
          {nested}
        </ProseMarkdown>
      </SourcesOpenerProvider>,
    );

    const link = screen.getByRole("link", { name: "Song — Band" });
    expect(link).toHaveAttribute("href", U);
    const pill = screen.getByRole("button", { name: "Song — Band" });
    expect(pill).toHaveTextContent("1");
    expect(container.querySelectorAll(".ui-source-pill")).toHaveLength(1);
    expect(link.nextElementSibling).toBe(pill);
  });
});
