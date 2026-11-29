import type { Citation } from "../api";

// The backend stamps every source with a stable [n] — documents first, then web
// pages continuing the same sequence — and that is the number the model sees and
// emits. It is a poor *display* number: the model typically cites 4 of 10 gathered
// sources, so an answer can open with [3] while sources it never used sit on top.
//
// assignDisplayNumbers derives a presentation numbering from the answer text:
// 1, 2, 3… in the order the model first cites each source. The persisted
// citation.index is never mutated — it is the model's contract, the number stamped
// into the tool output it reads — so nothing in the DB or backend changes and
// historical messages renumber correctly with no migration.
//
// The mapping is append-only: a display number, once assigned, never changes as
// more text arrives. That is what makes it safe to run against a partial answer
// mid-stream — pills never reshuffle, they only get appended to.
//
// This module answers only "what number does each cited source show?". Which
// sources appear under the answer is MessageCitations' job — it needs the full
// citation list (every RAG chunk, not one per document) to count excerpts.

export type DisplayNumbering = {
  // persisted citation.index -> display number
  display: ReadonlyMap<number, number>;
};

// A bracket directly followed by a link destination — "(http://", "(https://" or
// "(<" — is a markdown link's text: "[7](https://…)". The renderer turns that into
// <a>, and the pill plugin never pills text inside <a>. Skipping it here keeps the
// two agreeing on what is a citation, for the same reason as SKIP_TAGS below, and
// the backend reads citations by the same definition. Without a destination the
// renderer keeps the text: "[3](2024 reissue)" stays prose, still gets its pill, so
// it must still consume a display number.
const MARKER = /\[(\d+)\](?!\((?:https?:\/\/|<))/g;
// Code regions, in the order they must be removed. Markers inside code are array
// indices (arr[0], argv[2]), not citations. This has to agree with the pill
// plugin's SKIP_TAGS (code/pre) or the two disagree about what is a citation:
// a marker counted here but not pilled still consumes a display number, so the
// genuinely cited source renders under the wrong one. Indented blocks are handled
// by stripCode itself (a nested list item is indented just as far), and ~~~ fences
// are code, which markdown also renders as <pre>/<code>.
const CODE_REGIONS: RegExp[] = [
  /```[\s\S]*?(?:```|$)/g, // ``` fence (closed or still streaming)
  /~~~[\s\S]*?(?:~~~|$)/g, // ~~~ fence
  /(`+)[^\n]*?\1/g, // inline span, any backtick run length
  /`+[^\n]*$/gm, // unclosed inline span (mid-stream)
];

// A line indented four spaces (or a tab) is an indented code block — unless its
// content opens with a list marker, which makes it a nested list item. That item
// is prose: blanking it would drop the footnote of a link in it, and number
// nothing while the pill plugin still pills the marker.
const INDENTED_CODE = /^(?: {4}|\t)[^\n]*$/gm;
const LIST_ITEM = /^\s*(?:[-*+]|\d+[.)])[ \t]/;

// stripCode blanks out code regions, replacing each with spaces of the same length
// so the surrounding text keeps its offsets. Only marker *order* is used today,
// but preserving position keeps the function honest if that changes.
function stripCode(content: string): string {
  let out = content.replace(INDENTED_CODE, (line) =>
    LIST_ITEM.test(line) ? line : " ".repeat(line.length),
  );
  for (const region of CODE_REGIONS) {
    out = out.replace(region, (match) => " ".repeat(match.length));
  }
  return out;
}

// indexCitations maps each [n] to a representative citation. First wins per index:
// several RAG chunks of one document share its marker, and any of them identifies
// the source for numbering purposes.
function indexCitations(citations: Citation[]): Map<number, Citation> {
  const byIndex = new Map<number, Citation>();
  for (const citation of citations) {
    if (typeof citation.index !== "number" || citation.index <= 0) continue;
    if (!byIndex.has(citation.index)) byIndex.set(citation.index, citation);
  }
  return byIndex;
}

// The numbering of an answer that cites nothing. One shared, read-only instance:
// the map is a prop of every prose block, so a fresh empty one per call would
// re-parse markdown that has not changed.
const NO_NUMBERING: DisplayNumbering = Object.freeze({
  display: new Map<number, number>(),
});

function sameDisplay(
  a: ReadonlyMap<number, number>,
  b: ReadonlyMap<number, number>,
): boolean {
  if (a.size !== b.size) return false;
  for (const [index, shown] of a) {
    if (b.get(index) !== shown) return false;
  }
  return true;
}

// `previous` is the numbering of the last call for the same answer. It is handed
// back, same identity, when the text grew without citing a new source — which
// mid-stream is nearly every delta.
export function assignDisplayNumbers(
  content: string,
  citations?: Citation[],
  previous?: DisplayNumbering,
): DisplayNumbering {
  if (citations === undefined || citations.length === 0) return NO_NUMBERING;

  const byIndex = indexCitations(citations);
  if (byIndex.size === 0) return NO_NUMBERING;

  const display = new Map<number, number>();
  // Entry links carry no [n] marker in the model's text; citeEntryLinks turns
  // each linked title into one, so the same walk numbers them in text order.
  const text = stripCode(
    citeEntryLinks(citeSourceURLs(content, byIndex), byIndex),
  );
  MARKER.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = MARKER.exec(text)) !== null) {
    const index = Number(match[1]);
    // An unknown marker (out of range, or a source not yet delivered) consumes no
    // display number — it stays inert text and cannot shift the numbering.
    if (!byIndex.has(index) || display.has(index)) continue;
    display.set(index, display.size + 1);
  }
  if (display.size === 0) return NO_NUMBERING;
  if (previous !== undefined && sameDisplay(previous.display, display))
    return previous;
  return { display };
}

// stableDisplayNumbers returns an assignDisplayNumbers that feeds each result
// into the next call, for a caller that numbers the same growing answer over and
// over (the live turn).
export function stableDisplayNumbers(): (
  content: string,
  citations?: Citation[],
) => DisplayNumbering {
  let previous: DisplayNumbering | undefined;
  return (content, citations) => {
    previous = assignDisplayNumbers(content, citations, previous);
    return previous;
  };
}

// A bracket holding nothing but URLs: "[https://a]", "[<https://a>, https://b]".
// Not an image ("![…]"), an escaped bracket, a link's text ("[…](…)", or nested
// in one: "[see [https://a]](…)") or a reference definition ("[…]: …").
const BRACKETED = /(?<![!\\])\[([^[\]\n]+)\](?![(:\]])/g;
const URL_PART = /^<?(https?:\/\/[^\s<>]+?)>?[.,;:]*$/;

type Linked = { url?: string };
type Page = { index: number; params: URLSearchParams };
type URLIndex = { exact: Map<string, number>; pages: Map<string, Page[]> };

// splitURL separates a URL's page (origin and path, no trailing slash) from its
// query. The fragment is dropped.
function splitURL(
  raw: string,
): { page: string; params: URLSearchParams } | undefined {
  try {
    const url = new URL(raw);
    return {
      page: url.origin + url.pathname.replace(/\/+$/, ""),
      params: url.searchParams,
    };
  } catch {
    return undefined;
  }
}

function indexURLs(sources: ReadonlyMap<number, Linked>): URLIndex {
  const exact = new Map<string, number>();
  const pages = new Map<string, Page[]>();
  for (const [index, source] of sources) {
    const url = source.url?.trim();
    if (url === undefined || url === "") continue;
    if (!exact.has(url)) exact.set(url, index);
    const parts = splitURL(url);
    if (parts === undefined) continue;
    const list = pages.get(parts.page) ?? [];
    list.push({ index, params: parts.params });
    pages.set(parts.page, list);
  }
  return { exact, pages };
}

// lookupURL resolves a URL the model copied. Past an exact match, it accepts a
// copy that dropped query parameters (a timestamp "?t=42") but never one that
// changed or added one: "watch?v=B" is not the source "watch?v=A". A copy that
// fits several sources (two moments of one video) is ambiguous and stays as written.
function lookupURL(urls: URLIndex, url: string): number | undefined {
  const exact = urls.exact.get(url);
  if (exact !== undefined) return exact;
  const parts = splitURL(url);
  if (parts === undefined) return undefined;
  const fits = new Set<number>();
  for (const page of urls.pages.get(parts.page) ?? []) {
    let subset = true;
    for (const [key, value] of parts.params) {
      if (!page.params.getAll(key).includes(value)) subset = false;
    }
    if (subset) fits.add(page.index);
  }
  return fits.size === 1 ? [...fits][0] : undefined;
}

// citeSourceURLs rewrites a bracketed URL of one of the answer's sources into
// that source's [n] marker. Told by a tool to cite the links it gave, the model
// once wrote "[https://…]" where the marker belongs, and the raw link stayed in
// the prose. A bracket stays as written unless every URL in it is a known
// source, and code is never touched. Numbering, pills and the copied text all
// read the rewritten text, so they agree.
export function citeSourceURLs(
  content: string,
  sources?: ReadonlyMap<number, Linked>,
): string {
  if (sources === undefined || sources.size === 0) return content;
  if (!/\[\s*<?https?:\/\//.test(content)) return content;
  const urls = indexURLs(sources);
  if (urls.exact.size === 0) return content;
  // Matched on the code-blanked copy, which keeps every offset, then cut from
  // the original.
  const masked = stripCode(content);
  let out = "";
  let last = 0;
  BRACKETED.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = BRACKETED.exec(masked)) !== null) {
    const markers = bracketMarkers(match[1], urls);
    if (markers === null) continue;
    out += content.slice(last, match.index) + markers;
    last = match.index + match[0].length;
  }
  return last === 0 ? content : out + content.slice(last);
}

// bracketMarkers reads the bracket as one URL first, so a comma inside a URL
// ("?ids=1,2") does not split it, then as a list.
function bracketMarkers(inner: string, urls: URLIndex): string | null {
  const whole = markerOf(inner.trim(), urls);
  if (whole !== null) return whole;
  const parts = inner.split(/[\s,;]+/).filter((part) => part !== "");
  if (parts.length < 2) return null;
  let markers = "";
  for (const part of parts) {
    const marker = markerOf(part, urls);
    if (marker === null) return null;
    markers += marker;
  }
  return markers;
}

function markerOf(part: string, urls: URLIndex): string | null {
  const url = URL_PART.exec(part)?.[1];
  const index = url === undefined ? undefined : lookupURL(urls, url);
  return index === undefined ? null : `[${index}]`;
}

// EntryLinked is what citeEntryLinks needs to know of a source: an entry-link
// server returns its entries as sources of their own, and the answer links each
// entry's title instead of writing a [n] marker.
export type EntryLinked = { url?: string; entry?: boolean };

// A markdown link as the renderer reads it: the text in brackets (escaped
// brackets and one level of balanced unescaped brackets allowed), a destination
// either bare — with one level of balanced parentheses — or in angle brackets, an
// optional quoted title, then the closing parenthesis. The lookbehind keeps images
// out ("![…]" is no link) and escape sequences ("\[…]" stays text). A destination
// with a space and no angle brackets is no link either — markdown keeps it as
// prose — and a link that is not closed yet (mid-stream) does not match.
const ENTRY_LINK =
  /(?<![!\\])\[(?:[^[\]\\\n]|\\.|\[(?:[^[\]\\\n]|\\.)*\])*\]\((?:<([^<>\n]*)>|((?:[^()\s\\]|\\.|\([^()\s\\]*\))+))(?:\s+(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'))?\s*\)/g;

// citeEntryLinks appends the [n] marker after every markdown link whose
// destination is the URL of an entry source. The renderer, the pill plugin and
// the numbering all read the rewritten text, so they agree on where the footnote
// stands. Matching is exact string equality, deliberately not lookupURL: a track
// URL is its album page plus a query, and the album link must not take the
// track's footnote. Code is never touched; the scan runs on the code-blanked
// copy, which keeps every offset, and cuts from the original.
export function citeEntryLinks(
  content: string,
  sources?: ReadonlyMap<number, EntryLinked>,
): string {
  if (sources === undefined || sources.size === 0) return content;
  if (!content.includes("](")) return content;
  const entryURLs = new Map<string, number>();
  for (const [index, source] of sources) {
    if (source.entry !== true) continue;
    const url = source.url?.trim();
    if (url === undefined || url === "") continue;
    if (!entryURLs.has(url)) entryURLs.set(url, index);
  }
  if (entryURLs.size === 0) return content;
  const masked = stripCode(content);
  let out = "";
  let last = 0;
  ENTRY_LINK.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = ENTRY_LINK.exec(masked)) !== null) {
    const destination = (match[1] ?? match[2] ?? "").trim();
    const index = entryURLs.get(destination);
    if (index === undefined) continue;
    const end = match.index + match[0].length;
    // A marker glued to what follows would change it: "[3](Live)" is a link and
    // "[3][x]" a reference, so a link that runs straight into those (or a colon)
    // stays without a footnote.
    const next = content[end];
    if (next === "(" || next === "[" || next === ":") continue;
    // Already footnoted here: a rewrite that runs twice must not stack markers.
    const existing = /^[ \t]*\[(\d+)\]/.exec(content.slice(end));
    if (existing !== null && existing[1] === String(index)) continue;
    out += content.slice(last, end) + ` [${index}]`;
    last = end;
  }
  return last === 0 ? content : out + content.slice(last);
}
