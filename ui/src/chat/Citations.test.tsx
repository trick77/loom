import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import type { ComponentProps } from "react";

import {
  combineLikeSources,
  dedupeByDomain,
  MessageCitations,
} from "./Citations";
import type { Citation } from "../api";

// The backend sets filename to the registrable-domain label (its main label via
// the public-suffix list, e.g. "Github"); dedupeByDomain keys on it. Callers may
// omit label to exercise the empty-label fallback.
const webSource = (url: string, index: number, label = ""): Citation => ({
  documentId: "",
  filename: label,
  snippet: "",
  score: 0,
  url,
  index,
});

describe("dedupeByDomain", () => {
  it("groups by site, not by a source's own per-item label", () => {
    const peeq = (url: string, index: number, label: string): Citation => ({
      ...webSource(url, index, label),
      site: "Peeq",
    });
    const deduped = dedupeByDomain([
      peeq("https://peeq.example/video/a", 1, "peeq · Bike Physics"),
      peeq("https://peeq.example/video/b", 2, "peeq · Kitchen Lab"),
      webSource("https://github.com/x", 3, "Github"),
    ]);
    expect(deduped.map((s) => s.index)).toEqual([1, 3]);
  });

  it("collapses subdomains of one site (same registrable-domain label) to one, preserving first-seen order", () => {
    const sources = [
      webSource("https://github.com/torvalds", 1, "Github"),
      webSource("https://docs.github.com/en/actions", 2, "Github"),
      webSource("https://gist.github.com/abc", 3, "Github"),
      webSource("https://modal.com/docs", 4, "Modal"),
    ];
    const deduped = dedupeByDomain(sources);
    expect(deduped.map((s) => s.url)).toEqual([
      "https://github.com/torvalds",
      "https://modal.com/docs",
    ]);
  });

  it("treats labels case-insensitively", () => {
    const deduped = dedupeByDomain([
      webSource("https://example.com/a", 1, "Example"),
      webSource("https://www.example.com/b", 2, "example"),
    ]);
    expect(deduped).toHaveLength(1);
  });

  it("keeps different registrable domains that share a first label separate", () => {
    // Two distinct sites whose backend labels differ are not merged.
    const deduped = dedupeByDomain([
      webSource("https://modal.com/a", 1, "Modal"),
      webSource("https://truefoundry.com/b", 2, "Truefoundry"),
    ]);
    expect(deduped).toHaveLength(2);
  });

  it("falls back to host/url and does not collapse sources with an empty label", () => {
    const deduped = dedupeByDomain([
      webSource("https://198.51.100.7/a", 1),
      webSource("https://203.0.113.9/b", 2),
      webSource("not a url", 3),
    ]);
    expect(deduped).toHaveLength(3);
  });
});

describe("combineLikeSources", () => {
  it("groups chunks by filename, counts references, and keeps the best snippet", () => {
    const sources: Citation[] = [
      { documentId: "d1", filename: "guide.pdf", snippet: "low", score: 0.2 },
      { documentId: "d1", filename: "guide.pdf", snippet: "high", score: 0.9 },
      { documentId: "d2", filename: "notes.md", snippet: "only", score: 0.5 },
    ];
    const combined = combineLikeSources(sources);
    expect(combined).toHaveLength(2);
    // Sorted by best score: guide.pdf (0.9) first.
    expect(combined[0].filename).toBe("guide.pdf");
    expect(combined[0].references).toBe(2);
    expect(combined[0].bestSnippet).toBe("high");
    expect(combined[1].filename).toBe("notes.md");
    expect(combined[1].references).toBe(1);
  });
});

describe("MessageCitations", () => {
  it("renders nothing when there are no citations", () => {
    const { container } = render(<MessageCitations citations={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("renders a deduplicated source chip per document", () => {
    const sources: Citation[] = [
      { documentId: "d1", filename: "guide.pdf", snippet: "a", score: 0.9 },
      { documentId: "d1", filename: "guide.pdf", snippet: "b", score: 0.4 },
    ];
    render(<MessageCitations citations={sources} />);
    expect(screen.getByText("Sources")).toBeInTheDocument();
    expect(screen.getByText("guide.pdf")).toBeInTheDocument();
    // Two chunks from one document => an excerpt-count badge.
    expect(screen.getByText("2 excerpts")).toBeInTheDocument();
  });

  it("labels a fully injected document 'full document' instead of an excerpt count", () => {
    const sources: Citation[] = [
      {
        documentId: "d1",
        filename: "briefing.pdf",
        snippet: "whole deck",
        score: 1,
        full: true,
      },
    ];
    render(<MessageCitations citations={sources} />);
    expect(screen.getByText("briefing.pdf")).toBeInTheDocument();
    expect(screen.getByText("full document")).toBeInTheDocument();
    expect(screen.queryByText(/excerpt/)).not.toBeInTheDocument();
  });

  it("shows a Sources button that opens the sidebar with a card per web source", () => {
    const sources: Citation[] = [
      {
        documentId: "",
        filename: "Modal",
        snippet: "Modal runs Python.",
        score: 0,
        url: "https://modal.com",
        index: 2,
        title: "Modal docs",
      },
      {
        documentId: "",
        filename: "Truefoundry",
        snippet: "Deploy on k8s.",
        score: 0,
        url: "https://truefoundry.com",
        index: 1,
        title: "TrueFoundry",
      },
      // Duplicate URL collapses to one card.
      {
        documentId: "",
        filename: "Modal",
        snippet: "",
        score: 0,
        url: "https://modal.com",
        index: 3,
      },
    ];
    // Modal is [2] to the model but cited first, so it displays as 1.
    const display = new Map([
      [2, 1],
      [1, 2],
    ]);
    render(<MessageCitations citations={sources} display={display} />);
    // Closed: the sidebar dialog is not mounted; a Sources button is shown.
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /sources/i }));
    const dialog = screen.getByRole("dialog");
    expect(dialog).toBeInTheDocument();
    // One card per distinct source, in the order given. The caller supplies the
    // list already ordered by first citation (assignDisplayNumbers); re-sorting on
    // the persisted citation.index here would restore Tavily arrival order and
    // desync the cards from the [n] markers in the prose.
    const links = within(dialog).getAllByRole("link");
    expect(links).toHaveLength(2);
    expect(links[0]).toHaveTextContent("Modal docs");
    expect(links[0]).toHaveAttribute("href", "https://modal.com");
    expect(links[1]).toHaveTextContent("TrueFoundry");
    // The number comes from the display map, matching the inline marker.
    expect(links[0]).toHaveTextContent("1");
    expect(links[1]).toHaveTextContent("2");
    expect(within(dialog).getByText("Modal runs Python.")).toBeInTheDocument();
  });

  // Regression: messages persisted before documents were numbered carry no index at
  // all. Deriving the displayed list from the numbering dropped them entirely, so a
  // pure-RAG answer from before that change lost its whole Sources row.
  it("still shows documents from messages persisted before they were numbered", () => {
    const legacy: Citation[] = [
      { documentId: "d1", filename: "report.pdf", snippet: "a", score: 0.4 },
      { documentId: "d1", filename: "report.pdf", snippet: "b", score: 0.95 },
    ];

    render(<MessageCitations citations={legacy} display={new Map()} />);

    expect(screen.getByText("report.pdf")).toBeInTheDocument();
    expect(screen.getByText("2 excerpts")).toBeInTheDocument();
  });

  // combineLikeSources counts excerpts and picks the best-scoring snippet. Both are
  // unreachable if the list is collapsed to one entry per [n] before it runs, which
  // is why MessageCitations takes the full citation list rather than the numbering.
  it("counts every chunk of a cited document and shows its best snippet", () => {
    const chunks: Citation[] = [
      {
        documentId: "d1",
        filename: "report.pdf",
        snippet: "middling",
        score: 0.4,
        index: 1,
      },
      {
        documentId: "d1",
        filename: "report.pdf",
        snippet: "the best match",
        score: 0.95,
        index: 1,
      },
      {
        documentId: "d1",
        filename: "report.pdf",
        snippet: "weakest",
        score: 0.3,
        index: 1,
      },
    ];

    render(<MessageCitations citations={chunks} display={new Map([[1, 1]])} />);

    expect(screen.getByText("3 excerpts")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /report\.pdf/ }));
    expect(screen.getByText("the best match")).toBeInTheDocument();
  });

  // Documents are numbered in the same sequence as web sources, so the chip has to
  // show its marker for the reader to match it to the [n] in the prose.
  it("shows the citation number on a document chip", () => {
    const doc: Citation = {
      documentId: "d1",
      filename: "runbook.md",
      snippet: "Retention is 45 days.",
      score: 1,
      index: 1,
      full: true,
    };

    render(<MessageCitations citations={[doc]} display={new Map([[1, 1]])} />);

    const chip = screen.getByRole("button", { name: /runbook\.md/ });
    expect(chip).toHaveTextContent("1");
    expect(chip).toHaveTextContent("runbook.md");
  });

  it("reveals the matched snippet when a document chip is clicked", () => {
    const doc: Citation = {
      documentId: "d1",
      filename: "runbook.md",
      snippet: "Retention is 45 days.",
      score: 1,
      index: 1,
    };
    render(<MessageCitations citations={[doc]} display={new Map([[1, 1]])} />);

    expect(screen.queryByText("Retention is 45 days.")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /runbook\.md/ }));
    expect(screen.getByText("Retention is 45 days.")).toBeInTheDocument();

    // Clicking the same chip again collapses it.
    fireEvent.click(screen.getByRole("button", { name: /runbook\.md/ }));
    expect(screen.queryByText("Retention is 45 days.")).not.toBeInTheDocument();
  });

  it("renders a fresh settling panel when another document is opened", () => {
    const docs: Citation[] = [
      {
        documentId: "d1",
        filename: "runbook.md",
        snippet: "Retention is 45 days.",
        score: 1,
        index: 1,
      },
      {
        documentId: "d2",
        filename: "handbook.md",
        snippet: "Escalations go to on-call.",
        score: 0.8,
        index: 2,
      },
    ];
    render(
      <MessageCitations
        citations={docs}
        display={
          new Map([
            [1, 1],
            [2, 2],
          ])
        }
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /runbook\.md/ }));
    const first = screen
      .getByText("Retention is 45 days.")
      .closest(".ui-disclose-in");
    expect(first).toHaveClass("ui-disclose-in");

    fireEvent.click(screen.getByRole("button", { name: /handbook\.md/ }));
    const second = screen
      .getByText("Escalations go to on-call.")
      .closest(".ui-disclose-in");
    expect(second).toHaveClass("ui-disclose-in");
    // A switch between documents must remount the panel, so the new content
    // settles in instead of swapping silently inside a settled box.
    expect(second).not.toBe(first);
  });

  it("omits the number on a document that was not cited", () => {
    const doc: Citation = {
      documentId: "d1",
      filename: "runbook.md",
      snippet: "x",
      score: 1,
      index: 4,
    };

    render(<MessageCitations citations={[doc]} display={new Map()} />);

    expect(
      screen.getByRole("button", { name: /runbook\.md/ }),
    ).not.toHaveTextContent("4");
  });

  // While streaming, the list also carries sources gathered but not yet cited.
  // Those have no marker in the prose, so numbering them by row position would
  // point the reader at a citation that does not exist.
  it("drops web sources the answer never cited", () => {
    const sources: Citation[] = [
      {
        documentId: "",
        filename: "Modal",
        snippet: "",
        score: 0,
        url: "https://modal.com",
        index: 2,
        title: "Modal docs",
      },
      {
        documentId: "",
        filename: "Truefoundry",
        snippet: "",
        score: 0,
        url: "https://truefoundry.com",
        index: 1,
        title: "TrueFoundry",
      },
    ];
    // Only Modal is cited. Truefoundry was gathered and passed over, so listing it
    // would imply an attribution the answer never makes.
    render(
      <MessageCitations citations={sources} display={new Map([[2, 1]])} />,
    );
    fireEvent.click(screen.getByRole("button", { name: /sources/i }));
    const links = within(screen.getByRole("dialog")).getAllByRole("link");

    expect(links).toHaveLength(1);
    expect(links[0]).toHaveTextContent("Modal docs");
    expect(links[0]).toHaveTextContent("1");
  });

  it("splits the sidebar with a More divider past the first four sources", () => {
    const sources: Citation[] = Array.from({ length: 6 }, (_, i) => ({
      documentId: "",
      filename: `Site${i + 1}`,
      snippet: "",
      score: 0,
      url: `https://site${i + 1}.com`,
      index: i + 1,
      title: `Title ${i + 1}`,
    }));
    render(<MessageCitations citations={sources} />);
    fireEvent.click(screen.getByRole("button", { name: /sources/i }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText("More")).toBeInTheDocument();
    expect(within(dialog).getAllByRole("link")).toHaveLength(6);
  });

  it("renders document chips alongside the web Sources button", () => {
    const sources: Citation[] = [
      { documentId: "d1", filename: "guide.pdf", snippet: "a", score: 0.9 },
      {
        documentId: "",
        filename: "Modal",
        snippet: "",
        score: 0,
        url: "https://modal.com",
        index: 1,
      },
    ];
    render(<MessageCitations citations={sources} />);
    expect(screen.getByText("guide.pdf")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /sources/i }),
    ).toBeInTheDocument();
  });
});

// An entry-link server returns each entry as a source of its own, and an answer
// usually names only a few of them. The cited ones stay numbered on top; the rest
// follow under a divider, unnumbered — they were found for this answer, so they
// stay visible, but no sentence points at them.
describe("entry sources", () => {
  function entrySource(index: number, extra: Partial<Citation> = {}): Citation {
    return {
      documentId: "",
      filename: "Apple Music",
      snippet: "",
      score: 0,
      url: `https://music.apple.com/ch/song/${index}`,
      index,
      site: "Apple",
      title: `Song ${String.fromCharCode(64 + index)}`,
      entry: true,
      image: `https://img.example/${index}.jpg`,
      ...extra,
    };
  }

  function songURL(index: number): string {
    return `https://music.apple.com/ch/song/${index}`;
  }

  it("lists the cited entries with numbers, the others under More finds", () => {
    const citations = [1, 2, 3, 4, 5].map((index) => entrySource(index));
    // Indexes 2 and 4 are footnoted in the prose; 1, 3 and 5 were found only.
    const display = new Map([
      [2, 1],
      [4, 2],
    ]);
    render(
      <MessageCitations citations={citations} display={display} sourcesOpen />,
    );

    const dialog = screen.getByRole("dialog");
    const links = within(dialog).getAllByRole("link");
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      songURL(2),
      songURL(4),
      songURL(1),
      songURL(3),
      songURL(5),
    ]);
    const numbers = [...dialog.querySelectorAll(".ui-source-number")].map(
      (number) => number.textContent,
    );
    expect(numbers).toEqual(["1", "2"]);

    const divider = within(dialog).getByText("More finds").closest("div");
    expect(divider?.previousElementSibling).toHaveAttribute("href", songURL(4));
    expect(divider?.nextElementSibling).toHaveAttribute("href", songURL(1));
    expect(within(dialog).queryByText("More")).not.toBeInTheDocument();

    // The pile is the cited list: two covers, not five.
    const button = screen.getByRole("button", { name: /sources/i });
    expect(
      button.querySelectorAll("img[src^='/api/source-image']"),
    ).toHaveLength(2);
  });

  it("still drops uncited plain web sources without a divider", () => {
    const citations = [1, 2, 3, 4, 5].map((index) =>
      entrySource(index, {
        entry: index === 2 || index === 4 ? true : undefined,
      }),
    );
    const display = new Map([
      [2, 1],
      [4, 2],
    ]);
    render(
      <MessageCitations citations={citations} display={display} sourcesOpen />,
    );

    const dialog = screen.getByRole("dialog");
    const links = within(dialog).getAllByRole("link");
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      songURL(2),
      songURL(4),
    ]);
    expect(within(dialog).queryByText("More finds")).not.toBeInTheDocument();
  });

  it("keeps cited web and entry sources on top, only uncited entries below", () => {
    const citations: Citation[] = [
      entrySource(1, {
        entry: undefined,
        url: "https://modal.com",
        filename: "Modal",
        site: "Modal",
        image: undefined,
      }),
      entrySource(2),
      entrySource(3),
      entrySource(4),
      entrySource(5, {
        entry: undefined,
        url: "https://truefoundry.com",
        filename: "Truefoundry",
        site: "Truefoundry",
        image: undefined,
      }),
    ];
    const display = new Map([
      [1, 1],
      [2, 2],
    ]);
    render(
      <MessageCitations citations={citations} display={display} sourcesOpen />,
    );

    const dialog = screen.getByRole("dialog");
    const links = within(dialog).getAllByRole("link");
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      "https://modal.com",
      songURL(2),
      songURL(3),
      songURL(4),
    ]);
    const numbers = [...dialog.querySelectorAll(".ui-source-number")].map(
      (number) => number.textContent,
    );
    expect(numbers).toEqual(["1", "2"]);
    expect(within(dialog).getByText("More finds")).toBeInTheDocument();
  });

  it("lists every entry in one list when the answer cites nothing", () => {
    const citations = [1, 2, 3, 4, 5, 6].map((index) => entrySource(index));
    render(<MessageCitations citations={citations} sourcesOpen />);

    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText("More")).toBeInTheDocument();
    expect(within(dialog).queryByText("More finds")).not.toBeInTheDocument();
    expect(within(dialog).getAllByRole("link")).toHaveLength(6);
    expect(dialog.querySelectorAll(".ui-source-number")).toHaveLength(0);
  });

  it("keeps all cited cards in one list and one More finds divider", () => {
    const citations = [1, 2, 3, 4, 5, 6, 7, 8].map((index) =>
      entrySource(index),
    );
    const display = new Map(
      [1, 2, 3, 4, 5, 6].map((index) => [index, index] as const),
    );
    render(
      <MessageCitations citations={citations} display={display} sourcesOpen />,
    );

    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getAllByRole("link")).toHaveLength(8);
    expect(within(dialog).queryByText("More")).not.toBeInTheDocument();
    expect(within(dialog).getAllByText("More finds")).toHaveLength(1);
  });
});

describe("SourcesSidebar selection", () => {
  const sources: Citation[] = [
    { ...webSource("https://modal.com", 2, "Modal"), title: "Modal docs" },
    {
      ...webSource("https://truefoundry.com", 1, "Truefoundry"),
      title: "TrueFoundry",
    },
  ];
  // Modal is cited first, so it shows 1; TrueFoundry shows 2.
  const display = new Map([
    [2, 1],
    [1, 2],
  ]);

  function openDrawer(props: Partial<ComponentProps<typeof MessageCitations>>) {
    return render(
      <MessageCitations
        citations={sources}
        display={display}
        sourcesOpen
        {...props}
      />,
    );
  }

  it("shows a source's preview image, and none without one", () => {
    const withImage: Citation[] = [
      {
        ...webSource("https://peeq.example/?v=abc&t=5", 1, "peeq · Chan"),
        title: "A talk",
        image: "https://i.ytimg.com/vi/abc/mqdefault.jpg",
      },
      sources[1],
    ];
    const { container } = render(
      <MessageCitations citations={withImage} sourcesOpen />,
    );
    // Proxied through the backend: the image host never sees the reader.
    const images = container.querySelectorAll(
      "aside img[src^='/api/source-image']",
    );
    expect(images).toHaveLength(1);
    expect(images[0]).toHaveAttribute(
      "src",
      `/api/source-image?u=${encodeURIComponent("https://i.ytimg.com/vi/abc/mqdefault.jpg")}`,
    );
    expect(
      within(screen.getByRole("link", { name: /A talk/ })).getByText(
        "peeq · Chan",
      ),
    ).toBeInTheDocument();

    // An image the proxy could not fetch hides instead of a broken box.
    fireEvent.error(images[0]);
    expect(images[0]).not.toBeVisible();
  });

  it("shows a square picture (album art) square, a wide one wide", () => {
    const covers: Citation[] = [
      {
        ...webSource("https://music.apple.com/ch/song/1", 1, "Apple Music"),
        title: "Song — Band",
        image: "https://img.example/cover.jpg",
      },
    ];
    const { container } = render(
      <MessageCitations citations={covers} sourcesOpen />,
    );
    const img = container.querySelector(
      "aside img[src^='/api/source-image']",
    ) as HTMLImageElement;
    expect(img).toHaveClass("w-24");
    Object.defineProperty(img, "naturalWidth", { value: 300 });
    Object.defineProperty(img, "naturalHeight", { value: 300 });
    fireEvent.load(img);
    expect(img).toHaveClass("w-[54px]");
    expect(img).not.toHaveClass("w-24");
  });

  it("puts each source's own picture in the pile, favicons for the rest", () => {
    const mixed: Citation[] = [
      {
        ...webSource("https://music.apple.com/ch/song/1", 1, "Apple Music"),
        image: "https://img.example/a.jpg",
      },
      {
        ...webSource("https://music.apple.com/ch/song/2", 2, "Apple Music"),
        image: "https://img.example/b.jpg",
      },
      webSource("https://music.apple.com/ch/song/3", 3, "Apple Music"),
      sources[1],
    ];
    const { container } = render(<MessageCitations citations={mixed} />);
    const button = screen.getByRole("button", { name: /sources/i });
    // Two covers, one each (no per-site collapse), then favicons.
    const pictures = button.querySelectorAll("img[src^='/api/source-image']");
    expect(pictures).toHaveLength(2);
    expect(pictures[0]).toHaveAttribute(
      "src",
      `/api/source-image?u=${encodeURIComponent("https://img.example/a.jpg")}`,
    );
    // A picture that fails falls back to the site's favicon.
    fireEvent.error(pictures[0]);
    expect(
      button.querySelectorAll("img[src^='/api/source-image']"),
    ).toHaveLength(1);
    expect(container).toBeTruthy();
  });

  it("keeps citation order: a site cited first is not pushed out by covers", () => {
    const many: Citation[] = [
      webSource("https://en.wikipedia.org/wiki/Queen", 1, "Wikipedia"),
      ...Array.from({ length: 12 }, (_, i) => ({
        ...webSource(
          `https://music.apple.com/ch/song/${i}`,
          i + 2,
          "Apple Music",
        ),
        image: `https://img.example/${i}.jpg`,
      })),
    ];
    render(<MessageCitations citations={many} />);
    const button = screen.getByRole("button", { name: /sources/i });
    const pile = button.querySelectorAll("span.isolate > *");
    expect(pile).toHaveLength(10);
    // Wikipedia first, as cited, then nine covers.
    expect(
      pile[0].getAttribute("src")?.startsWith("/api/source-image") ?? false,
    ).toBe(false);
    expect(
      button.querySelectorAll("img[src^='/api/source-image']"),
    ).toHaveLength(9);
  });

  it("marks only the pinned source's card", () => {
    openDrawer({ selected: new Set([1]) });

    const pinned = screen.getByRole("link", { name: /Modal docs/ });
    const other = screen.getByRole("link", { name: /TrueFoundry/ });
    expect(pinned).toHaveClass("ui-source-card-selected");
    expect(pinned).toHaveAttribute("aria-current", "true");
    expect(other).not.toHaveClass("ui-source-card-selected");
    expect(other).not.toHaveAttribute("aria-current");
  });

  // A run of markers pins several sources at once — that is the only way more than
  // one card is ever marked.
  it("marks every source of a pinned run", () => {
    openDrawer({ selected: new Set([1, 2]) });

    for (const name of [/Modal docs/, /TrueFoundry/])
      expect(screen.getByRole("link", { name })).toHaveClass(
        "ui-source-card-selected",
      );
  });

  it("reports the hovered card by its display number, and clears on leave", () => {
    const onHoverSource = vi.fn();
    openDrawer({ onHoverSource });

    const card = screen.getByRole("link", { name: /TrueFoundry/ });
    fireEvent.mouseEnter(card);
    expect(onHoverSource).toHaveBeenCalledWith(2);
    fireEvent.mouseLeave(card);
    expect(onHoverSource).toHaveBeenLastCalledWith(undefined);
  });

  // Hover writes no state: it must not disturb what a marker click pinned, which is
  // what makes clearing-on-mouse-move unnecessary.
  it("keeps a pinned card marked while another is hovered", () => {
    openDrawer({ selected: new Set([1]) });

    fireEvent.mouseEnter(screen.getByRole("link", { name: /TrueFoundry/ }));
    expect(screen.getByRole("link", { name: /Modal docs/ })).toHaveClass(
      "ui-source-card-selected",
    );
  });
});
