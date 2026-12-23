import {
  type RefObject,
  useCallback,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";

import { dropLocated, type Attribution } from "../api";
import { AuthExpiredError } from "../api/http";
import type { TodayLocation } from "../api/today";
import { useEscapeKey } from "../chat/useEscapeKey";
import { useOutsideRefPointerDown } from "../chat/useOutsidePointerDown";
import { LocateButton } from "./LocateButton";
import { canGeolocate } from "../geolocation";
import { useLocate, type LocateFailure } from "./useLocate";
import { PinIcon } from "./WeatherIcon";

const failureText: Record<LocateFailure, string> = {
  denied: "today.location.chipDenied",
  failed: "today.location.chipFailed",
  noTown: "today.location.chipNoTown",
  retry: "today.location.chipRetry",
};

// placePopover keeps the popover inside the viewport. The compact one is
// centered under its chip, the header one flush with the chip's right edge;
// either is shifted sideways where that would leave the viewport (the chip can
// sit at the end of the sun line, or wrap alone to the left of the heading).
// The class positions the box, so the shift is a margin, and the growing origin
// moves with it: the popover still unfolds from the point under its chip.
function placePopover(
  anchor: RefObject<HTMLDivElement | null>,
  popover: RefObject<HTMLDivElement | null>,
  compact: boolean,
) {
  const anchorEl = anchor.current;
  const popoverEl = popover.current;
  if (anchorEl === null || popoverEl === null) return;
  const width = popoverEl.offsetWidth;
  const viewport = document.documentElement.clientWidth;
  const margin = 16;
  const rect = anchorEl.getBoundingClientRect();
  // The left edge the class gives the box.
  const natural = compact
    ? rect.left + rect.width / 2 - width / 2
    : rect.right - width;
  const room = viewport - margin - width;
  const clamped =
    room < margin ? margin : Math.min(Math.max(natural, margin), room);
  const shift = clamped - natural;
  if (compact) {
    popoverEl.style.marginLeft = shift === 0 ? "" : `${shift}px`;
    popoverEl.style.marginRight = "";
    popoverEl.style.transformOrigin =
      shift === 0 ? "" : `calc(50% - ${shift}px) top`;
  } else {
    // A negative right margin moves the right-aligned box to the right.
    popoverEl.style.marginRight = shift === 0 ? "" : `${-shift}px`;
    popoverEl.style.marginLeft = "";
    popoverEl.style.transformOrigin =
      shift === 0 ? "" : `calc(100% - ${shift}px) top`;
  }
}

// LocationChip names the place the weather is for. A click says where loom
// got it; the browser's position can replace a place from memory (stale or
// wrong, maybe) without a chat, and be dropped again.
export function LocationChip({
  location,
  credit = null,
  canLocate = false,
  compact = false,
  onChanged,
  onSessionExpired,
}: {
  location: TodayLocation;
  credit?: Attribution | null;
  canLocate?: boolean;
  compact?: boolean;
  /** The place changed: reload the section. */
  onChanged(): void;
  onSessionExpired(): void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const dialogId = useId();
  const { locating, failure, locate, clearFailure } =
    useLocate(onSessionExpired);
  const [dropping, setDropping] = useState(false);
  const [dropFailed, setDropFailed] = useState(false);
  // A failure belongs to the popover it happened in: reopened, it is gone.
  const close = useCallback(() => {
    setOpen(false);
    clearFailure();
    setDropFailed(false);
  }, [clearFailure]);
  useOutsideRefPointerDown(open, ref, close);
  useEscapeKey(close, { active: open });
  const located = location.kind === "located";
  const offerLocate = canLocate && canGeolocate();
  const error =
    failure !== null
      ? t(failureText[failure])
      : dropFailed
        ? t("today.location.dropFailed")
        : "";

  // The popover is placed after every render while open, not only when it
  // opens: a reload changes what stands next to the chip (a longer place, a
  // "Tomorrow" label) and reflows its line, so the old shift would no longer
  // fit. The margins move the absolutely placed box, and the element has no
  // style prop, so a rerender leaves them alone.
  useLayoutEffect(() => {
    if (!open) return;
    placePopover(ref, popoverRef, compact);
  });

  useLayoutEffect(() => {
    if (!open) return;
    const place = () => placePopover(ref, popoverRef, compact);
    window.addEventListener("resize", place);
    return () => window.removeEventListener("resize", place);
  }, [open, compact]);

  async function takeCurrent() {
    setDropFailed(false);
    if ((await locate()) === null) return;
    setOpen(false);
    onChanged();
  }

  async function drop() {
    if (dropping) return;
    setDropping(true);
    setDropFailed(false);
    clearFailure();
    try {
      await dropLocated();
      setOpen(false);
      onChanged();
    } catch (err) {
      if (err instanceof AuthExpiredError) onSessionExpired();
      else setDropFailed(true);
    } finally {
      setDropping(false);
    }
  }

  return (
    <div ref={ref} className="relative">
      <button
        aria-controls={open ? dialogId : undefined}
        aria-expanded={open}
        aria-haspopup="dialog"
        className={`ui-control-text flex items-center gap-1.5 rounded-full text-[13px] transition-colors hover:bg-raised ${
          compact
            ? "h-8 px-2 text-muted"
            : "h-[30px] border border-border px-2.5 text-ink-warm"
        }`}
        onClick={() => (open ? close() : setOpen(true))}
        type="button"
      >
        <PinIcon />
        {/* The place only: where loom got it from is the popover's to say. */}
        {location.name}
      </button>
      {open && (
        <div
          aria-label={t("today.location.title")}
          className={`absolute top-[38px] z-10 flex ${
            // Centered under the compact chip, flush right under the header
            // chip; the effect shifts either one back inside the viewport.
            compact
              ? "left-1/2 -translate-x-1/2 origin-top"
              : "right-0 origin-top-right"
          } w-[min(320px,calc(100vw-32px))] flex-col gap-2.5 rounded-2xl border border-[rgba(226,225,218,0.15)] bg-active p-4 text-sm text-ink-warm shadow-[0_12px_32px_rgba(0,0,0,0.4)] ui-pop-in`}
          id={dialogId}
          ref={popoverRef}
          role="dialog"
        >
          <div className="font-medium text-ink">
            {t("today.location.title")}
          </div>
          <p className="text-ink-dim">
            {t(
              located
                ? "today.location.located"
                : location.kind === "current"
                  ? "today.location.current"
                  : "today.location.home",
              { name: location.name },
            )}{" "}
            {t(
              located
                ? "today.location.locatedNote"
                : offerLocate
                  ? "today.location.changeLocate"
                  : "today.location.change",
            )}
          </p>
          {located && credit !== null && credit.text !== "" && (
            <div className="text-xs text-muted">
              {credit.url ? (
                <a
                  className="underline-offset-2 hover:underline"
                  href={credit.url}
                  rel="noreferrer"
                  target="_blank"
                >
                  {credit.text}
                </a>
              ) : (
                credit.text
              )}
            </div>
          )}
          {(offerLocate || located) && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              {offerLocate && (
                <LocateButton
                  disabled={dropping}
                  locating={locating}
                  onClick={() => void takeCurrent()}
                />
              )}
              {located && (
                <button
                  className="ui-control-text h-8 rounded-lg bg-[rgba(255,255,255,0.1)] px-3 text-[13px] text-ink transition-colors hover:bg-[rgba(255,255,255,0.16)] disabled:opacity-50"
                  disabled={dropping || locating}
                  onClick={() => void drop()}
                  type="button"
                >
                  {t("today.location.backToMemories")}
                </button>
              )}
            </div>
          )}
          {error !== "" && (
            <div className="text-[13px] text-danger" role="alert">
              {error}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
