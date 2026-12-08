import { useState, type CSSProperties } from "react";
import { useTranslation } from "react-i18next";

import type { Citation } from "../api";
import type { DisplayMap } from "./sourcePills";
import { ProductCards } from "./ProductCards";
import { hostOf, SourceFavicon } from "./SourceFavicon";
import { sourceImageURL, SourcesSidebar } from "./SourcesSidebar";

type CombinedSource = {
  filename: string;
  references: number;
  bestSnippet: string;
  bestScore: number;
  full: boolean;
  // The [n] marker the answer cites this document by. Chunks of one document all
  // share it, so the first is representative. Undefined for older messages, whose
  // document citations were stored before documents were numbered.
  index?: number;
};

// combineLikeSources groups per-chunk citations by document (filename), mirroring
// AnythingLLM: one chip per document with a reference count, keeping the
// highest-scoring snippet for the detail view. A document injected in full is
// flagged so the chip reads "full document" rather than an excerpt count.
export function combineLikeSources(sources: Citation[]): CombinedSource[] {
  const byFile = new Map<string, CombinedSource>();
  for (const source of sources) {
    const existing = byFile.get(source.filename);
    if (existing) {
      existing.references += 1;
      existing.full = existing.full || source.full === true;
      if (source.score > existing.bestScore) {
        existing.bestScore = source.score;
        existing.bestSnippet = source.snippet;
      }
    } else {
      byFile.set(source.filename, {
        filename: source.filename,
        references: 1,
        bestSnippet: source.snippet,
        bestScore: source.score,
        full: source.full === true,
        index: source.index,
      });
    }
  }
  return [...byFile.values()].sort((a, b) => b.bestScore - a.bestScore);
}

// isWebSource reports whether a citation is a web-search source (carries a URL)
// rather than a RAG document chunk.
function isWebSource(citation: Citation): boolean {
  return typeof citation.url === "string" && citation.url !== "";
}

function hasImage(citation: Citation): boolean {
  return typeof citation.image === "string" && citation.image !== "";
}

// SourcePicture is a source's own picture (album art, a video thumbnail) in
// the pile, through the backend's image proxy. One that fails to load falls
// back to the site's favicon.
function SourcePicture({
  citation,
  className,
  style,
}: {
  citation: Citation;
  className: string;
  style: CSSProperties;
}) {
  const [failed, setFailed] = useState(false);
  if (failed) {
    return (
      <SourceFavicon
        citation={citation}
        size={18}
        className={className}
        style={style}
      />
    );
  }
  return (
    <img
      src={sourceImageURL(citation.image ?? "")}
      alt=""
      loading="lazy"
      width={18}
      height={18}
      onError={() => setFailed(true)}
      className={`h-[18px] w-[18px] shrink-0 rounded-[4px] object-cover ${className}`}
      style={style}
    />
  );
}

// combineWebSources deduplicates web citations by URL, so the "Sources" row lists
// each distinct page once, and orders them the way the answer cites them.
//
// Uncited web sources are dropped: the model searched them and moved on, and
// listing them would imply an attribution the prose never makes. When the answer
// cites nothing at all — around half of them — the whole gathered set is shown
// instead, so the row never collapses to nothing and the user can still see what
// was searched.
//
// Entry sources are the exception: an entry-link server returns its entries for
// this answer, so the ones the answer linked are cited, and the ones it did not
// are still finds the reader may want. Those go in `more`, listed unnumbered
// under a divider; plain web sources the answer passed over are dropped as before.
//
// Documents are NOT filtered this way (see MessageCitations): the user uploaded
// them, so they stay visible whether or not a sentence happened to cite one.
function combineWebSources(
  sources: Citation[],
  display?: DisplayMap,
): { cited: Citation[]; more: Citation[] } {
  const seen = new Set<string>();
  const unique: Citation[] = [];
  for (const source of sources) {
    if (source.url === undefined || seen.has(source.url)) continue;
    seen.add(source.url);
    unique.push(source);
  }
  const cited = unique.filter((s) => display?.get(s.index ?? 0) !== undefined);
  if (cited.length === 0) return { cited: unique, more: [] };
  const more = unique.filter(
    (s) => display?.get(s.index ?? 0) === undefined && s.entry === true,
  );
  return {
    cited: cited.sort(
      (a, b) =>
        (display?.get(a.index ?? 0) ?? 0) - (display?.get(b.index ?? 0) ?? 0),
    ),
    more,
  };
}

// dedupeByDomain keeps the first web source per registrable domain so the favicon
// pile shows one icon per distinct site — pages from different subdomains of the
// same site (github.com, docs.github.com, gist.github.com) share a favicon and
// would otherwise render as visual duplicates. Keying on hostname alone doesn't
// collapse those, so we dedupe on the backend-computed site name (`site`, the
// registrable domain's main label via the public-suffix list, e.g. "Github") —
// the correct grouping level. It is not `filename`: a structured source may label
// itself per item ("peeq · Bike Physics", "peeq · Kitchen Lab") on one site.
// Citations stored before `site` existed fall back to `filename`. Sources with no
// site name (an IP or bare public-suffix host the backend couldn't label) fall
// back to their hostname and then their (already URL-unique) url, so they are
// neither merged together nor dropped. Input order (citation order) is kept.
export function dedupeByDomain(sources: Citation[]): Citation[] {
  const seen = new Set<string>();
  const unique: Citation[] = [];
  for (const source of sources) {
    const key =
      (source.site ?? source.filename).trim().toLowerCase() ||
      hostOf(source.url) ||
      source.url;
    if (key === undefined || key === "" || seen.has(key)) continue;
    seen.add(key);
    unique.push(source);
  }
  return unique;
}

// MessageCitations renders the sources that informed an assistant answer as a
// "Sources" row of chips. Document sources reveal their matched snippet on click;
// web sources link out to the page.
export function MessageCitations({
  citations,
  display,
  sourcesOpen: controlledOpen,
  onSourcesOpenChange,
  selected,
  selectionNonce,
  onHoverSource,
}: {
  citations?: Citation[];
  /** Persisted index -> the number shown in the prose. Absent = not cited. */
  display?: DisplayMap;
  /** Display numbers pinned by a marker click; see SourcesSidebar. */
  selected?: ReadonlySet<number>;
  selectionNonce?: number;
  onHoverSource?(number?: number): void;
  /**
   * Drawer state, when the caller owns it — an inline citation marker opens the
   * same drawer as the footer row, and the marker is rendered far away inside the
   * prose. Left undefined, the row keeps its own state.
   */
  sourcesOpen?: boolean;
  onSourcesOpenChange?(open: boolean): void;
}) {
  const { t } = useTranslation();
  const [openFile, setOpenFile] = useState<string | null>(null);
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  const sourcesOpen = controlledOpen ?? uncontrolledOpen;
  const setSourcesOpen = (open: boolean) => {
    setUncontrolledOpen(open);
    onSourcesOpenChange?.(open);
  };
  if (citations === undefined || citations.length === 0) return null;
  // combineLikeSources gets EVERY document chunk, not one per document: counting
  // excerpts and picking the best-scoring snippet are its whole job, and both are
  // unreachable if the list has already been collapsed to one entry per [n].
  const combined = combineLikeSources(citations.filter((c) => !isWebSource(c)));
  const { cited: webSources, more } = combineWebSources(
    citations.filter(isWebSource),
    display,
  );
  // The pile is a visual summary: a source with its own picture (album art, a
  // video thumbnail) shows that picture, one per source, since every cover is
  // different; the rest collapse to one favicon per site. The sidebar still
  // lists every distinct page from `webSources`.
  // In citation order, so a site cited first is never pushed out by a run of
  // covers.
  const faviconSources = new Set(
    dedupeByDomain(webSources.filter((s) => !hasImage(s))),
  );
  const pile = webSources
    .filter((s) => hasImage(s) || faviconSources.has(s))
    .map((source) => ({ source, picture: hasImage(source) }))
    .slice(0, 10);
  if (combined.length === 0 && webSources.length === 0 && more.length === 0)
    return null;
  const open = combined.find((source) => source.filename === openFile) ?? null;

  return (
    <div className="ui-meta-text mt-1 space-y-2 text-[#9a8f7e]">
      <ProductCards sources={webSources} display={display} />
      <div className="flex flex-wrap items-center gap-2">
        {webSources.length + more.length > 0 ? (
          <button
            type="button"
            onClick={() => setSourcesOpen(true)}
            className="group inline-flex items-center gap-2 rounded-full py-0.5 pr-1 transition-colors"
            aria-haspopup="dialog"
            aria-expanded={sourcesOpen}
          >
            {/* pl-[3px] offsets the leftmost favicon's 3px ring so the icons' visible
                edge lines up with the prose and action row above. `isolate` keeps the
                favicons' per-icon z-index (used only to overlap within the pile) from
                leaking into the transcript's stacking context and painting over the
                sticky composer while scrolling. */}
            <span className="isolate flex items-center pl-[3px]">
              {pile.map(({ source, picture }, index, shown) =>
                picture ? (
                  <SourcePicture
                    key={`pic-${source.index}-${source.url}`}
                    citation={source}
                    className={`relative ring-[3px] ring-[#1a1917] ${index > 0 ? "-ml-[3px]" : ""}`}
                    style={{ zIndex: shown.length - index }}
                  />
                ) : (
                  <SourceFavicon
                    key={`fav-${source.index}-${source.url}`}
                    citation={source}
                    size={18}
                    className={`relative ring-[3px] ring-[#1a1917] ${index > 0 ? "-ml-[3px]" : ""}`}
                    style={{ zIndex: shown.length - index }}
                  />
                ),
              )}
            </span>
            <span className="text-[#858178] transition-colors group-hover:text-[#d8d4ca]">
              {t("citations.sources")}
            </span>
          </button>
        ) : (
          <span className="text-[#858178]">{t("citations.sources")}</span>
        )}
        {combined.map((source) => {
          // Pulled out of the JSX so the lookup is a statement: it reads better
          // than repeating the map access twice, and it is attributable to a test.
          const number = display?.get(source.index ?? 0);
          return (
            <button
              key={source.filename}
              type="button"
              className="inline-flex items-center gap-1 rounded-ui border border-[#4b4a46] bg-[#2a2a28] px-2 py-0.5 text-[#d8d4ca] transition-colors hover:bg-[#343432]"
              onClick={() =>
                setOpenFile(
                  openFile === source.filename ? null : source.filename,
                )
              }
              title={
                source.full
                  ? t("citations.tooltipFull", { filename: source.filename })
                  : t("citations.tooltipMatches", {
                      filename: source.filename,
                      count: source.references,
                    })
              }
            >
              {number !== undefined && (
                <span className="tabular-nums text-[#8a887f]">{number}</span>
              )}
              <span className="max-w-[180px] truncate">{source.filename}</span>
              {source.full ? (
                <span className="text-[#858178]">
                  {t("citations.fullDocument")}
                </span>
              ) : (
                source.references > 1 && (
                  <span className="text-[#858178]">
                    {t("citations.excerpts", { count: source.references })}
                  </span>
                )
              )}
            </button>
          );
        })}
      </div>
      {open !== null && (
        <div
          key={open.filename}
          className="rounded-ui border border-[#4b4a46] bg-[#222220] px-3 py-2 text-[#c8c4ba] ui-disclose-in"
        >
          <div className="mb-1 flex items-center justify-between">
            <span className="truncate text-[#e8e4da]">{open.filename}</span>
            <span className="text-[#858178]">
              {open.full
                ? t("citations.fullDocument")
                : t("citations.relevance", {
                    percent: (open.bestScore * 100).toFixed(0),
                  })}
            </span>
          </div>
          <p className="whitespace-pre-wrap">{open.bestSnippet}</p>
        </div>
      )}
      <SourcesSidebar
        open={sourcesOpen}
        sources={webSources}
        more={more}
        display={display}
        selected={selected}
        selectionNonce={selectionNonce}
        onHoverSource={onHoverSource}
        onClose={() => setSourcesOpen(false)}
      />
    </div>
  );
}
