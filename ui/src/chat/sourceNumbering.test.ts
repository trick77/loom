import { describe, expect, it } from "vitest";

import type { Citation } from "../api";
import {
  assignDisplayNumbers,
  citeEntryLinks,
  stableDisplayNumbers,
  type EntryLinked,
} from "./sourceNumbering";

function web(index: number, host: string): Citation {
  return {
    documentId: "",
    filename: host,
    snippet: "",
    score: 0,
    url: `https://${host}/page`,
    index,
  };
}

const SOURCES = [
  web(1, "reddit.com"),
  web(2, "kubernetes.io"),
  web(3, "truefoundry.com"),
];

describe("assignDisplayNumbers", () => {
  it("numbers sources by first citation, not by discovery order", () => {
    const { display } = assignDisplayNumbers(
      "Scheduler changed [3]. The API shifted [2].",
      SOURCES,
    );

    expect(display.get(3)).toBe(1);
    expect(display.get(2)).toBe(2);
  });

  it("gives no number to a source the answer never cites", () => {
    const { display } = assignDisplayNumbers("Only this one [2].", SOURCES);

    expect(display.get(2)).toBe(1);
    expect(display.has(1)).toBe(false);
    expect(display.has(3)).toBe(false);
  });

  // The property that makes this safe to run against a partial answer: growing the
  // text can only append, never renumber what is already on screen.
  it("is append-only as the streamed text grows", () => {
    const full = "First [3]. Then [1]. Finally [2].";
    let previous: ReadonlyMap<number, number> = new Map<number, number>();

    for (let i = 1; i <= full.length; i++) {
      const { display } = assignDisplayNumbers(full.slice(0, i), SOURCES);
      for (const [index, number] of previous) {
        expect(display.get(index)).toBe(number);
      }
      previous = display;
    }

    expect(previous.get(3)).toBe(1);
    expect(previous.get(1)).toBe(2);
    expect(previous.get(2)).toBe(3);
  });

  // A marker counted here but skipped by the pill plugin still consumes a display
  // number, so the genuinely cited source renders under the wrong one. The two
  // must agree on what counts as code.
  it("ignores markers inside fenced and inline code", () => {
    const content = [
      "Prose.",
      "```js",
      "const x = arr[3];",
      "```",
      "Inline `argv[2]` too.",
      "Real claim [1].",
    ].join("\n");

    const { display } = assignDisplayNumbers(content, SOURCES);

    expect(display.get(1)).toBe(1);
    expect(display.has(2)).toBe(false);
    expect(display.has(3)).toBe(false);
  });

  // An entry-link server returns each entry as its own source, and the answer
  // names it as a markdown link instead of writing a [n] marker. The footnote has
  // to come from the link, so both the renderer and the numbering read one rewrite.
  it("numbers a real marker and an entry link in text order", () => {
    const entry: Citation = {
      documentId: "",
      filename: "Song — Band",
      snippet: "",
      score: 0,
      url: "https://music.example/song/1",
      index: 2,
      entry: true,
    };
    const { display } = assignDisplayNumbers(
      "Cited once [4]. And [Song — Band](https://music.example/song/1).",
      [web(4, "x.example"), entry],
    );

    expect(display.get(4)).toBe(1);
    expect(display.get(2)).toBe(2);
  });

  // The map is a prop of every live prose block: a new identity re-parses the
  // markdown of text that has not changed.
  it("stableDisplayNumbers keeps the map across calls until a new citation", () => {
    const number = stableDisplayNumbers();

    const first = number("Claim [2].", SOURCES);
    expect(number("Claim [2]. More.", SOURCES).display).toBe(first.display);
    expect(number("Claim [2]. More [1].", SOURCES).display).not.toBe(
      first.display,
    );
  });
});

describe("citeEntryLinks", () => {
  const U = "https://music.example/song/1";

  function linked(
    records: { index: number; url: string; entry?: boolean }[],
  ): Map<number, EntryLinked> {
    return new Map(
      records.map((record) => [
        record.index,
        { url: record.url, entry: record.entry },
      ]),
    );
  }

  it("appends the marker after a link to an entry source", () => {
    const content = `- [Song — Band](${U}) · Album`;

    expect(
      citeEntryLinks(content, linked([{ index: 3, url: U, entry: true }])),
    ).toBe(`- [Song — Band](${U}) [3] · Album`);
  });

  it("leaves a link to a source without the entry flag alone", () => {
    const content = `- [Song — Band](${U}) · Album`;
    const sources = linked([{ index: 3, url: U }]);

    expect(citeEntryLinks(content, sources)).toBe(content);
  });

  // A track's URL carries the album page as a prefix plus a query. Exact matching
  // keeps the album link from taking the track's footnote.
  it("does not match a page that only shares the entry's URL prefix", () => {
    const content = "[Album](https://music.apple.com/ch/album/x/123)";

    expect(
      citeEntryLinks(
        content,
        linked([
          {
            index: 3,
            url: "https://music.apple.com/ch/album/x/123?i=456",
            entry: true,
          },
        ]),
      ),
    ).toBe(content);
  });

  // A marker glued to what follows would change it: "[3](Live)" is a link.
  it("appends no marker when text binds to the closing parenthesis", () => {
    const sources = linked([{ index: 3, url: U, entry: true }]);
    for (const suffix of ["(Live)", "[x]", ": note"]) {
      const content = `[Song](${U})${suffix}`;

      expect(citeEntryLinks(content, sources)).toBe(content);
    }
  });

  // A wall of brackets must not send the link regex into quadratic backtracking.
  // The "](" keeps the cheap pre-check from short-circuiting the scan. At this
  // length a quadratic scan takes 30 s or more, a linear one a few milliseconds.
  it("scans a 300 kB line of brackets quickly", () => {
    const content = `${"[".repeat(300_000)}](not-a-link)`;
    const started = performance.now();

    citeEntryLinks(content, linked([{ index: 3, url: U, entry: true }]));

    expect(performance.now() - started).toBeLessThan(2000);
  });
});
