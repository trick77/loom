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
});

// An entry-link server returns each entry as a source of its own, and an answer
// usually names only a few of them. The cited ones stay numbered on top; the rest
// follow under a divider, unnumbered — they were found for this answer, so they
// stay visible, but no sentence points at them.
describe("entry sources", () => {
  function entrySource(index: number): Citation {
    return {
      documentId: "",
      filename: "Apple Music",
      snippet: "",
      score: 0,
      url: songURL(index),
      index,
      site: "Apple",
      title: `Song ${String.fromCharCode(64 + index)}`,
      entry: true,
      image: `https://img.example/${index}.jpg`,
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

  it("shows a source's preview image through the proxy", () => {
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
});
