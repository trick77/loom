import {
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useEffect,
  useLayoutEffect,
  useRef,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";

import type { Thread } from "./api";
import { Icon } from "./chat/Icon";
import { useAnchoredMenuPosition } from "./chat/useAnchoredMenuPosition";
import { useMenuPlacement } from "./chat/useMenuPlacement";

// Standard menu entry: inset with rounded corners so the hover highlight floats
// inside the menu (matching menuDeleteItemClass). The grey hover fill is baked in
// here — every menu entry inherits it automatically, so you can't add a new entry
// that forgets the hover. `enabled:hover:` keeps disabled entries flat. Each entry
// only adds its own text color. NOTE: the hover relies on the `:enabled` pseudo,
// which only matches form elements — menu entries must stay `<button>`s.
export const menuItemClass =
  "mx-1 flex min-h-[30px] w-[calc(100%-0.5rem)] items-start gap-2.5 rounded-md px-3 py-1 text-left transition-colors enabled:hover:bg-[#3f3f3a]";
export const menuIconClass =
  "grid h-[21px] w-[21px] shrink-0 place-items-center";
// Destructive menu entry: muted red by default, solid red highlight on hover
// (inset with rounded corners, white text/icon). Shared by every Delete menu.
// Colors match claude.ai's delete entry exactly: resting text is its --danger-000
// token = rgb(236,126,126) = #ec7e7e, hover fill is its --danger fill token =
// rgb(208,59,59) = #d03b3b.
export const menuDeleteItemClass =
  "mx-1 flex min-h-[30px] w-[calc(100%-0.5rem)] items-start gap-2.5 rounded-md px-3 py-1 text-left text-[#ec7e7e] transition-colors hover:bg-[#d03b3b] hover:text-white";

// Shared modal action buttons, matching claude.ai's confirm dialog exactly so
// every delete/remove modal looks identical. Danger fill is the same #d03b3b red
// as menuDeleteItemClass (claude's --danger fill), lightening to #e34948 on hover
// (claude's --danger-hover). Cancel is a translucent-white "secondary" button
// (claude's fill-secondary: white/10 -> white/14 on hover).
export const modalDangerButtonClass =
  "h-8 rounded-md bg-[#d03b3b] px-3.5 text-sm font-medium text-white transition-colors hover:bg-[#e34948] disabled:opacity-50";
export const modalCancelButtonClass =
  "h-8 rounded-md bg-[rgba(255,255,255,0.10)] px-3.5 text-sm font-medium text-[#f3f0e8] transition-colors hover:bg-[rgba(255,255,255,0.14)]";

const menuPanelClass =
  "overflow-hidden rounded-[10px] border border-[#454540] bg-[#363632] py-1 shadow-[0_18px_32px_rgba(0,0,0,0.38)]";

const focusableItem = '[role="menuitem"]:not([disabled])';

// AnchoredMenu renders a menu into document.body, fixed next to its anchor
// button, so an overflow-clipped ancestor (the sidebar's scroll nav and its
// overflow-hidden aside) cannot cut it off. z-[55]: above the mobile drawer
// (z-50), below the search overlay (z-[60]). menuRef lets the caller count the
// menu as inside its row for outside-click handling.
//
// Living at the end of body, it is out of the anchor's tab order: focus moves
// to the first item once visible, Tab wraps inside, and focus returns to the
// anchor when the menu closes.
export function AnchoredMenu({
  anchorRef,
  menuRef,
  label,
  widthClass,
  children,
}: {
  anchorRef: RefObject<HTMLElement | null>;
  menuRef?: RefObject<HTMLDivElement | null>;
  label: string;
  widthClass: string;
  children: ReactNode;
}) {
  const localRef = useRef<HTMLDivElement>(null);
  const ref = menuRef ?? localRef;
  const style = useAnchoredMenuPosition(true, anchorRef, ref);
  const hidden = style?.visibility === "hidden";
  const focusedRef = useRef(false);

  // A hidden element cannot take focus: wait for the first visible placement.
  useEffect(() => {
    if (hidden || focusedRef.current) return;
    focusedRef.current = true;
    ref.current
      ?.querySelector<HTMLElement>(focusableItem)
      ?.focus({ preventScroll: true });
  }, [hidden, ref]);

  // Layout cleanup runs while the menu is still in the document.
  useLayoutEffect(() => {
    const menu = ref.current;
    const anchor = anchorRef.current;
    return () => {
      if (menu?.contains(document.activeElement))
        anchor?.focus({ preventScroll: true });
    };
  }, [anchorRef, ref]);

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== "Tab") return;
    const items = Array.from(
      event.currentTarget.querySelectorAll<HTMLElement>(focusableItem),
    );
    if (items.length === 0) return;
    const first = items[0];
    const last = items[items.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  return createPortal(
    <div
      ref={ref}
      aria-label={label}
      className={`ui-sidebar-text fixed z-[55] ${widthClass} ${menuPanelClass} ui-pop-fade`}
      role="menu"
      style={style}
      onKeyDown={handleKeyDown}
    >
      {children}
    </div>,
    document.body,
  );
}

// The thread header offsets this menu by its own width (ThreadPanel's
// `left-[max(0px,calc(100%-168px))]`): change both numbers together.
function PlacedMenu({
  label,
  className,
  children,
}: {
  label: string;
  className: string;
  children: ReactNode;
}) {
  const { menuRef, dropUp, verticalClass } = useMenuPlacement();
  return (
    <div
      ref={menuRef}
      aria-label={label}
      className={`ui-sidebar-text absolute z-20 ${dropUp ? "origin-bottom" : "origin-top"} ${verticalClass} w-[168px] ${menuPanelClass} ${className} ui-pop-in`}
      role="menu"
    >
      {children}
    </div>
  );
}

// ThreadActionsMenu with anchorRef is portalled and placed next to the anchor
// (the sidebar rows); without it, it is absolutely positioned in its relative
// parent via className (the thread header).
export function ThreadActionsMenu({
  menuKey,
  thread,
  className = "left-[174px]",
  anchorRef,
  menuRef,
  onSelect,
  onDelete,
  onRename,
  onShare,
  onAddToProject,
  onRemoveFromProject,
  onStarChange,
}: {
  menuKey: string;
  thread: Thread;
  className?: string;
  anchorRef?: RefObject<HTMLElement | null>;
  menuRef?: RefObject<HTMLDivElement | null>;
  onSelect?(thread: Thread): void;
  onDelete(thread: Thread): void;
  onRename(thread: Thread): void;
  onShare?(thread: Thread): void;
  onAddToProject?(thread: Thread): void;
  onRemoveFromProject?(thread: Thread): void;
  onStarChange(thread: Thread, starred: boolean, menuKey: string): void;
}) {
  const { t } = useTranslation();
  const items = (
    <ThreadActionsItems
      menuKey={menuKey}
      thread={thread}
      onSelect={onSelect}
      onDelete={onDelete}
      onRename={onRename}
      onShare={onShare}
      onAddToProject={onAddToProject}
      onRemoveFromProject={onRemoveFromProject}
      onStarChange={onStarChange}
    />
  );
  if (anchorRef !== undefined) {
    return (
      <AnchoredMenu
        anchorRef={anchorRef}
        menuRef={menuRef}
        label={t("thread.actions")}
        widthClass="w-[168px]"
      >
        {items}
      </AnchoredMenu>
    );
  }
  return (
    <PlacedMenu label={t("thread.actions")} className={className}>
      {items}
    </PlacedMenu>
  );
}

function ThreadActionsItems({
  menuKey,
  thread,
  onSelect,
  onDelete,
  onRename,
  onShare,
  onAddToProject,
  onRemoveFromProject,
  onStarChange,
}: {
  menuKey: string;
  thread: Thread;
  onSelect?(thread: Thread): void;
  onDelete(thread: Thread): void;
  onRename(thread: Thread): void;
  onShare?(thread: Thread): void;
  onAddToProject?(thread: Thread): void;
  onRemoveFromProject?(thread: Thread): void;
  onStarChange(thread: Thread, starred: boolean, menuKey: string): void;
}) {
  const { t } = useTranslation();
  const hasProject =
    thread.projectId !== undefined && thread.projectId !== null;
  return (
    <>
      {onSelect !== undefined && (
        <>
          <button
            className={`${menuItemClass} text-[#f3f0e8]`}
            role="menuitem"
            type="button"
            onClick={() => onSelect(thread)}
          >
            <CheckMenuIcon />
            {t("thread.select")}
          </button>
          <MenuSeparator />
        </>
      )}
      <button
        className={`${menuItemClass} text-[#f3f0e8]`}
        role="menuitem"
        type="button"
        onClick={() => onStarChange(thread, !thread.starred, menuKey)}
      >
        <span
          className={`${menuIconClass} text-[19px] leading-none`}
          aria-hidden="true"
        >
          <Icon name={thread.starred ? "starOff" : "star"} size="19px" />
        </span>
        {thread.starred ? t("thread.unstar") : t("thread.star")}
      </button>
      <button
        className={`${menuItemClass} text-[#f3f0e8]`}
        role="menuitem"
        type="button"
        onClick={() => onRename(thread)}
      >
        <span
          className={`${menuIconClass} text-[19px] leading-none`}
          aria-hidden="true"
        >
          <Icon name="edit" size="19px" />
        </span>
        {t("thread.rename")}
      </button>
      {onShare !== undefined && (
        <button
          className={`${menuItemClass} text-[#f3f0e8]`}
          role="menuitem"
          type="button"
          onClick={() => onShare(thread)}
        >
          <span
            className={`${menuIconClass} text-[19px] leading-none`}
            aria-hidden="true"
          >
            <Icon name="upload" size="19px" />
          </span>
          {t("thread.share")}
        </button>
      )}
      {hasProject ? (
        <button
          className={`${menuItemClass} text-[#f3f0e8] disabled:cursor-default disabled:opacity-100`}
          disabled={onRemoveFromProject === undefined}
          role="menuitem"
          type="button"
          onClick={() => onRemoveFromProject?.(thread)}
        >
          <ProjectMenuIcon />
          {t("thread.removeFromProject")}
        </button>
      ) : (
        <button
          className={`${menuItemClass} text-[#f3f0e8] disabled:cursor-default disabled:opacity-100`}
          disabled={onAddToProject === undefined}
          role="menuitem"
          type="button"
          onClick={() => onAddToProject?.(thread)}
        >
          <ProjectMenuIcon />
          {t("thread.addToProject")}
        </button>
      )}
      <MenuSeparator />
      <button
        className={menuDeleteItemClass}
        role="menuitem"
        type="button"
        onClick={() => onDelete(thread)}
      >
        <TrashMenuIcon />
        {t("common.delete")}
      </button>
    </>
  );
}

export function TrashMenuIcon() {
  return (
    <span
      className={`${menuIconClass} text-[19px] leading-none`}
      aria-hidden="true"
    >
      <Icon name="trash" size="19px" />
    </span>
  );
}

function MenuSeparator() {
  return (
    <div className="mx-[14px] my-[5px] h-px bg-[#4a4741]" role="separator" />
  );
}

function CheckMenuIcon() {
  return (
    <svg
      className={menuIconClass}
      viewBox="0 0 24 24"
      aria-hidden="true"
      fill="none"
    >
      <path
        d="M5 12.5l4 4 10-10"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function ProjectMenuIcon() {
  return (
    <span
      className={`${menuIconClass} text-[19px] leading-none`}
      aria-hidden="true"
    >
      <Icon name="archive" size="19px" />
    </span>
  );
}
