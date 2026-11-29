import { useEffect, useRef, useState, type RefObject } from "react";
import { useTranslation } from "react-i18next";

import type { Citation } from "../api";
import type { DisplayMap } from "./sourcePills";
import { Icon } from "./Icon";
import { hostOf, SourceFavicon } from "./SourceFavicon";
import { useEscapeKey } from "./useEscapeKey";

// How many sources render above the "More" divider.
const PRIMARY_COUNT = 4;

// SourcesSidebar is the right-side drawer listing the web sources that informed an
// answer, each with its favicon, site, title and the snippet it delivered. It is a
// full-screen sheet on mobile and a fixed drawer on desktop (mirrors Sidebar.tsx),
// closes on the X / backdrop / Escape, and mounts only while open so favicons load
// on demand.
export function SourcesSidebar({
  open,
  sources,
  more,
  display,
  selected,
  selectionNonce,
  onHoverSource,
  onClose,
}: {
  open: boolean;
  sources: Citation[];
  /**
   * Entry sources the answer did not cite. They follow the cited list under a
   * divider, unnumbered: found for this answer, but no sentence names them.
   */
  more?: Citation[];
  /** Persisted index -> the number shown in the prose. Absent = not cited. */
  display?: DisplayMap;
  /** Display numbers the reader pinned by clicking a marker in the answer. */
  selected?: ReadonlySet<number>;
  /**
   * Bumped on every marker click. The selection alone cannot drive the scroll:
   * clicking the same marker twice leaves it unchanged, and the second click would
   * silently do nothing after the reader had scrolled away.
   */
  selectionNonce?: number;
  /** Reports the row under the cursor, so its markers light up in the prose. */
  onHoverSource?(number?: number): void;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const firstSelected = useRef<HTMLAnchorElement | null>(null);

  useEscapeKey(onClose, { active: open });

  // A selected source can sit below the "More" divider and start off-screen, so the
  // click has to bring it into view. "nearest" keeps a source that is already visible
  // exactly where it is rather than yanking the list to centre it.
  useEffect(() => {
    if (!open) return;
    firstSelected.current?.scrollIntoView({ block: "nearest" });
  }, [open, selectionNonce]);

  if (!open || (sources.length === 0 && (more?.length ?? 0) === 0)) return null;
  const extra = more ?? [];
  const primary = sources.slice(0, PRIMARY_COUNT);
  const rest = sources.slice(PRIMARY_COUNT);
  // Resolved once for the whole list rather than per row: the answer is the same
  // for every card, and asking it per card re-scans `sources` each time.
  const scrollTarget = firstSelectedSource(sources, display, selected);

  return (
    <>
      <div
        className="ui-drawer-backdrop fixed inset-0 z-40 bg-black/50"
        onClick={onClose}
        aria-hidden="true"
      />
      <aside
        role="dialog"
        aria-modal="true"
        aria-label={t("citations.sources")}
        className="ui-drawer fixed inset-y-0 right-0 z-50 flex w-full max-w-full flex-col border-l border-[#343432] bg-[#1c1b18] md:w-[400px] md:max-w-[92vw]"
      >
        <div className="flex items-center justify-between border-b border-[#343432] px-4 py-3">
          <h3 className="font-serif text-[1.15rem] font-medium text-[#f3f0e8]">
            {t("citations.sources")}
          </h3>
          <button
            type="button"
            onClick={onClose}
            aria-label={t("citations.close")}
            className="grid h-8 w-8 place-items-center rounded-md text-[#aaa79e] transition-colors hover:bg-[#2a2a28] hover:text-[#f3f0e8]"
          >
            <Icon name="close" size="18px" />
          </button>
        </div>
        <div className="ui-sidebar-scroll min-h-0 flex-1 overflow-y-auto px-2 py-2">
          {extra.length > 0 ? (
            // With more finds the cited list is one piece: the "More" divider
            // exists only to shorten a list of equals, and the cited cards open
            // this list, so nothing comes between them.
            <>
              {sources.map((source, index) => (
                <SourceCard
                  key={cardKey(source, index)}
                  citation={source}
                  number={display?.get(source.index ?? 0)}
                  selected={selected}
                  scrollRef={
                    source === scrollTarget ? firstSelected : undefined
                  }
                  onHoverSource={onHoverSource}
                />
              ))}
              <Divider label={t("citations.moreFinds")} />
              {extra.map((source, index) => (
                <SourceCard
                  key={`more-${cardKey(source, index)}`}
                  citation={source}
                  selected={selected}
                  onHoverSource={onHoverSource}
                />
              ))}
            </>
          ) : (
            <>
              {primary.map((source, index) => (
                <SourceCard
                  key={cardKey(source, index)}
                  citation={source}
                  number={display?.get(source.index ?? 0)}
                  selected={selected}
                  scrollRef={
                    source === scrollTarget ? firstSelected : undefined
                  }
                  onHoverSource={onHoverSource}
                />
              ))}
              {rest.length > 0 && <Divider label={t("citations.more")} />}
              {rest.map((source, index) => (
                <SourceCard
                  key={cardKey(source, PRIMARY_COUNT + index)}
                  citation={source}
                  number={display?.get(source.index ?? 0)}
                  selected={selected}
                  scrollRef={
                    source === scrollTarget ? firstSelected : undefined
                  }
                  onHoverSource={onHoverSource}
                />
              ))}
            </>
          )}
        </div>
      </aside>
    </>
  );
}

// sourceImageURL routes a source's preview image through the backend proxy.
export function sourceImageURL(imageURL: string): string {
  return `/api/source-image?u=${encodeURIComponent(imageURL)}`;
}

// Divider separates two groups of source cards. One markup for both labels, so a
// "More finds" section reads exactly like the "More" one it replaces here.
function Divider({ label }: { label: string }) {
  return (
    <div className="my-1.5 flex items-center gap-2 px-3 text-[0.8rem] font-semibold text-[#858178]">
      <span>{label}</span>
      <span className="h-px flex-1 bg-[#2b2a27]" />
    </div>
  );
}

// SourcePreview is a source's preview image in a card: a video thumbnail
// keeps its wide frame, a square one (album art) is shown square instead of
// cropped. The shape is read from the loaded image.
function SourcePreview({ image }: { image: string }) {
  const [square, setSquare] = useState(false);
  return (
    // Fetched by the backend like favicons: the image host never sees the
    // reader.
    <img
      src={sourceImageURL(image)}
      alt=""
      loading="lazy"
      onLoad={(event) => {
        const { naturalWidth: w, naturalHeight: h } = event.currentTarget;
        setSquare(w > 0 && h > 0 && Math.abs(w - h) <= Math.max(w, h) * 0.05);
      }}
      // An image the proxy could not fetch disappears instead of leaving a
      // broken-image box in the card.
      onError={(event) => {
        event.currentTarget.hidden = true;
      }}
      className={`mt-1 shrink-0 rounded-md object-cover ${square ? "h-[54px] w-[54px]" : "h-[54px] w-24"}`}
    />
  );
}

function cardKey(citation: Citation, index: number): string {
  return `${citation.index ?? index}-${citation.url ?? ""}`;
}

// firstSelectedSource returns the topmost selected source, the one the list scrolls
// to. A run of markers selects several sources at once and they can straddle the
// "More" divider; scrolling to the first keeps the reading order of the list, and the
// others follow it downward.
function firstSelectedSource(
  sources: Citation[],
  display: DisplayMap | undefined,
  selected: ReadonlySet<number> | undefined,
): Citation | undefined {
  if (selected === undefined || selected.size === 0) return undefined;
  return sources.find((source) => {
    const number = display?.get(source.index ?? 0);
    return number !== undefined && selected.has(number);
  });
}

// number is the reader-facing citation number, taken from the display map rather
// than the row's position: while an answer streams the list also carries sources
// that have not been cited yet, and those have no number at all. Using the position
// would hand them one, pointing at a marker that does not exist in the prose.
function SourceCard({
  citation,
  number,
  selected,
  scrollRef,
  onHoverSource,
}: {
  citation: Citation;
  number?: number;
  selected?: ReadonlySet<number>;
  scrollRef?: RefObject<HTMLAnchorElement | null>;
  onHoverSource?(number?: number): void;
}) {
  const host = hostOf(citation.url);
  const site = citation.filename !== "" ? citation.filename : host;
  const title =
    citation.title !== undefined && citation.title.trim() !== ""
      ? citation.title
      : (citation.url ?? "");
  // Pinned and hovered are deliberately different looks. Sharing one would make the
  // cursor destroy the selection it passes over — the reason a hover-clears-selection
  // rule looks necessary at all — so hover stays the transient wash it already was,
  // and the selection gets its own accent rail, which the two states then stack.
  const isSelected = number !== undefined && selected?.has(number) === true;
  return (
    <a
      ref={scrollRef}
      href={citation.url}
      target="_blank"
      rel="noreferrer noopener"
      onMouseEnter={() => onHoverSource?.(number)}
      onMouseLeave={() => onHoverSource?.(undefined)}
      onFocus={() => onHoverSource?.(number)}
      onBlur={() => onHoverSource?.(undefined)}
      aria-current={isSelected ? "true" : undefined}
      className={`ui-source-card flex gap-3 rounded-[10px] px-3 py-2.5 no-underline transition-colors ${
        isSelected ? "ui-source-card-selected" : ""
      }`}
    >
      <div className="min-w-0 flex-1">
        <div className="mb-1 flex items-center gap-2 text-[13px] text-[#8a887f]">
          {/* Same plate, family, weight and tabular figures as the inline marker it
            pairs with — but not its superscript rise: here the number is a row
            element, not a marker riding a text baseline. */}
          {number !== undefined && (
            <span className="ui-source-number">{number}</span>
          )}
          <span className="truncate">{site}</span>
        </div>
        <p className="mb-1 flex items-center gap-2 text-[15px] leading-snug font-semibold text-[#f3f0e8]">
          <span>{title}</span>
          <SourceFavicon citation={citation} size={16} />
        </p>
        {citation.snippet !== undefined && citation.snippet !== "" && (
          <p
            className="text-[13px] leading-5 text-[#8a887f]"
            style={{
              display: "-webkit-box",
              WebkitLineClamp: 2,
              WebkitBoxOrient: "vertical",
              overflow: "hidden",
            }}
          >
            {citation.snippet}
          </p>
        )}
      </div>
      {citation.image !== undefined && citation.image !== "" && (
        <SourcePreview image={citation.image} />
      )}
    </a>
  );
}
