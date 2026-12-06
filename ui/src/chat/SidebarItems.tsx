import { type ReactNode, type RefObject, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";

import type { Project, Thread } from "../api";
import {
  AnchoredMenu,
  menuDeleteItemClass,
  menuIconClass,
  menuItemClass,
  ThreadActionsMenu,
  TrashMenuIcon,
} from "../ThreadActionsMenu";
import { ArchiveIcon } from "../projects/ProjectActionsMenu";
import { Icon } from "./Icon";
import type { SidebarIconName } from "./types";
import { useOutsideRefPointerDown } from "./useOutsidePointerDown";

export function SidebarPrimaryItem({
  icon,
  label,
  collapsed = false,
  active = false,
  count,
  onClick,
}: {
  icon: SidebarIconName;
  label: string;
  collapsed?: boolean;
  active?: boolean;
  /** A trailing count (open ideas); hidden at 0 and in the collapsed rail. */
  count?: number;
  onClick?(): void;
}) {
  const className = `flex h-[26px] w-full items-center rounded-md px-1.5 text-left text-[#c7c5bd] ${
    collapsed ? "justify-center" : "gap-2.5"
  } ${active ? "bg-[#111110]" : ""} ${onClick !== undefined ? "transition-colors hover:bg-[#2a2a28]" : ""}`;
  const content = (
    <>
      <SidebarIcon name={icon} />
      {!collapsed && <span className="truncate">{label}</span>}
      {!collapsed && count !== undefined && count > 0 && (
        <span className="ml-auto pr-1 text-[12px] tabular-nums text-[#8f8b82]">
          {count}
        </span>
      )}
    </>
  );
  if (onClick === undefined) {
    return <div className={className}>{content}</div>;
  }
  return (
    <button
      type="button"
      className={className}
      onClick={onClick}
      aria-label={label}
    >
      {content}
    </button>
  );
}

function SidebarIcon({ name }: { name: SidebarIconName }) {
  const className = "h-[21px] w-[21px] shrink-0 text-[#f0eee7]";
  if (name === "threads") {
    return <Icon name="messages" size="21px" className={className} />;
  }
  if (name === "projects") {
    return <Icon name="archive" size="21px" className={className} />;
  }
  if (name === "artifacts") {
    return <Icon name="artifact" size="21px" className={className} />;
  }
  if (name === "memory") {
    return <Icon name="memory" size="21px" className={className} />;
  }
  if (name === "schedules") {
    return <Icon name="clock" size="21px" className={className} />;
  }
  if (name === "ideas") {
    return <Icon name="bulb" size="21px" className={className} />;
  }
  return null;
}

export function SidebarSection({
  title,
  threads,
  activeThreadID,
  openThreadMenuID,
  onSelect,
  onDelete,
  onRename,
  onAddToProject,
  onStarChange,
  onToggleMenu,
  onCloseMenu,
  leading,
}: {
  title: string;
  threads: Thread[];
  activeThreadID: string | null;
  openThreadMenuID: string | null;
  onSelect(threadID: string): void;
  onDelete(thread: Thread): void;
  onRename(thread: Thread): void;
  onAddToProject?(thread: Thread): void;
  onStarChange(thread: Thread, starred: boolean, menuKey: string): void;
  onToggleMenu(menuKey: string): void;
  onCloseMenu(): void;
  leading?: ReactNode;
}) {
  return (
    <section className="mt-5">
      <div className="ui-meta-text mb-2 px-1.5 text-[#97958c]">{title}</div>
      <div className="space-y-0">
        {leading}
        {threads.map((thread) => (
          <SidebarThreadItem
            key={thread.id}
            menuKey={`${title}:${thread.id}`}
            thread={thread}
            active={activeThreadID === thread.id}
            menuOpen={openThreadMenuID === `${title}:${thread.id}`}
            onSelect={onSelect}
            onDelete={onDelete}
            onRename={onRename}
            onAddToProject={onAddToProject}
            onStarChange={onStarChange}
            onToggleMenu={onToggleMenu}
            onCloseMenu={onCloseMenu}
          />
        ))}
      </div>
    </section>
  );
}

function SidebarThreadItem({
  menuKey,
  thread,
  active,
  menuOpen,
  onSelect,
  onDelete,
  onRename,
  onAddToProject,
  onStarChange,
  onToggleMenu,
  onCloseMenu,
}: {
  menuKey: string;
  thread: Thread;
  active: boolean;
  menuOpen: boolean;
  onSelect(threadID: string): void;
  onDelete(thread: Thread): void;
  onRename(thread: Thread): void;
  onAddToProject?(thread: Thread): void;
  onStarChange(thread: Thread, starred: boolean, menuKey: string): void;
  onToggleMenu(menuKey: string): void;
  onCloseMenu(): void;
}) {
  const { t } = useTranslation();
  const itemRef = useRef<HTMLDivElement | null>(null);
  const buttonRef = useRef<HTMLButtonElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  // The menu is portalled out of the row: a press inside it is not outside.
  const insideRefs = useMemo(() => [itemRef, menuRef], []);

  useOutsideRefPointerDown(menuOpen, insideRefs, onCloseMenu);

  return (
    <div ref={itemRef} className="relative">
      <div
        className={`group flex h-7 w-full items-center rounded-md py-0 pl-1.5 pr-1 text-left transition-colors ${
          active ? "bg-[#10100f] text-white" : "hover:bg-[#2a2a28]"
        }`}
      >
        <button
          className="relative min-w-0 flex-1 overflow-hidden text-left"
          onClick={() => onSelect(thread.id)}
          type="button"
        >
          <span
            className={`flex items-center gap-1.5 whitespace-nowrap ${active ? "pr-7" : ""}`}
          >
            <span className={active ? "" : "truncate"}>{thread.title}</span>
            {/* The bell's dot: news about this thread is unread. */}
            {thread.scheduleUnread && (
              <span
                role="img"
                aria-label={t("notifications.threadUnread")}
                className="h-2 w-2 shrink-0 rounded-full bg-[#c9a25f]"
              />
            )}
            {/* The clock marks a run thread the user has not replied in. */}
            {thread.scheduleId && !thread.scheduleReplied && (
              <Icon
                name="clock"
                size="13px"
                className="shrink-0 text-[#8f8b82]"
                label={t("sidebar.schedules")}
              />
            )}
          </span>
          {active && (
            <span
              className="pointer-events-none absolute inset-y-0 right-0 w-9 bg-gradient-to-r from-transparent to-[#10100f]"
              aria-hidden="true"
            />
          )}
        </button>
        <button
          ref={buttonRef}
          aria-expanded={menuOpen}
          aria-label={t("sidebar.openThreadActions")}
          // Keep inactive rows visually quiet while preserving keyboard access
          // to the thread actions.
          className={`grid h-6 w-6 shrink-0 place-items-center rounded-md text-[#d8d4ca] transition-colors hover:bg-[#2a2a28] hover:text-white ${
            active || menuOpen
              ? ""
              : "invisible group-hover:visible group-focus-within:visible [@media(hover:none)]:visible"
          }`}
          onClick={(event) => {
            event.stopPropagation();
            onToggleMenu(menuKey);
          }}
          type="button"
        >
          <Icon name="moreVertical" size="18px" />
        </button>
      </div>
      {menuOpen && (
        <ThreadActionsMenu
          menuKey={menuKey}
          thread={thread}
          anchorRef={buttonRef}
          menuRef={menuRef}
          onDelete={onDelete}
          onRename={onRename}
          onAddToProject={onAddToProject}
          onStarChange={onStarChange}
        />
      )}
    </div>
  );
}

export function SidebarProjectItem({
  menuKey,
  project,
  active,
  menuOpen,
  onNavigate,
  onStarChange,
  onEdit,
  onArchive,
  onDelete,
  onToggleMenu,
  onCloseMenu,
}: {
  menuKey: string;
  project: Project;
  active: boolean;
  menuOpen: boolean;
  onNavigate(project: Project): void;
  onStarChange(project: Project, starred: boolean, menuKey: string): void;
  onEdit(project: Project): void;
  onArchive(project: Project): void;
  onDelete(project: Project): void;
  onToggleMenu(menuKey: string): void;
  onCloseMenu(): void;
}) {
  const { t } = useTranslation();
  const itemRef = useRef<HTMLDivElement | null>(null);
  const buttonRef = useRef<HTMLButtonElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  // The menu is portalled out of the row: a press inside it is not outside.
  const insideRefs = useMemo(() => [itemRef, menuRef], []);

  useOutsideRefPointerDown(menuOpen, insideRefs, onCloseMenu);

  return (
    <div ref={itemRef} className="relative">
      <div
        className={`group flex h-7 w-full items-center rounded-md py-0 pl-1.5 pr-1 text-left transition-colors ${
          active ? "bg-[#111110] text-white" : "hover:bg-[#2a2a28]"
        }`}
      >
        <button
          className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden text-left"
          onClick={() => onNavigate(project)}
          type="button"
        >
          {project.starred && (
            <span
              className="grid h-[21px] w-[21px] shrink-0 place-items-center text-[#97958c]"
              aria-hidden="true"
            >
              <Icon name="archive" size="21px" />
            </span>
          )}
          <span className="min-w-0 flex-1 truncate whitespace-nowrap">
            {project.name}
          </span>
        </button>
        <button
          ref={buttonRef}
          aria-expanded={menuOpen}
          aria-label={t("sidebar.openProjectActions")}
          // Keep inactive rows visually quiet while preserving keyboard access
          // to the project actions.
          className={`grid h-6 w-6 shrink-0 place-items-center rounded-md text-[#d8d4ca] transition-colors hover:bg-[#2a2a28] hover:text-white ${
            active || menuOpen
              ? ""
              : "invisible group-hover:visible group-focus-within:visible [@media(hover:none)]:visible"
          }`}
          onClick={(event) => {
            event.stopPropagation();
            onToggleMenu(menuKey);
          }}
          type="button"
        >
          <Icon name="moreVertical" size="18px" />
        </button>
      </div>
      {menuOpen && (
        <ProjectSidebarMenu
          project={project}
          anchorRef={buttonRef}
          menuRef={menuRef}
          onStarChange={(target, starred) =>
            onStarChange(target, starred, menuKey)
          }
          onEdit={onEdit}
          onArchive={onArchive}
          onDelete={onDelete}
        />
      )}
    </div>
  );
}

function ProjectSidebarMenu({
  project,
  anchorRef,
  menuRef,
  onStarChange,
  onEdit,
  onArchive,
  onDelete,
}: {
  project: Project;
  anchorRef: RefObject<HTMLElement | null>;
  menuRef: RefObject<HTMLDivElement | null>;
  onStarChange(project: Project, starred: boolean): void;
  onEdit(project: Project): void;
  onArchive(project: Project): void;
  onDelete(project: Project): void;
}) {
  const { t } = useTranslation();
  return (
    <AnchoredMenu
      anchorRef={anchorRef}
      menuRef={menuRef}
      label={t("sidebar.projectActions")}
      widthClass="w-[155px]"
    >
      <button
        className={`${menuItemClass} text-[#f3f0e8]`}
        role="menuitem"
        type="button"
        onClick={() => onStarChange(project, !project.starred)}
      >
        <span
          className={`${menuIconClass} text-[19px] leading-none`}
          aria-hidden="true"
        >
          <Icon name={project.starred ? "starOff" : "star"} size="19px" />
        </span>
        {project.starred ? t("sidebar.unstar") : t("sidebar.star")}
      </button>
      <button
        className={`${menuItemClass} text-[#f3f0e8]`}
        role="menuitem"
        type="button"
        onClick={() => onEdit(project)}
      >
        <span
          className={`${menuIconClass} text-[19px] leading-none`}
          aria-hidden="true"
        >
          <Icon name="edit" size="19px" />
        </span>
        {t("sidebar.editDetails")}
      </button>
      <div className="mx-[14px] my-[5px] h-px bg-[#454540]" role="separator" />
      <button
        className={`${menuItemClass} text-[#f3f0e8]`}
        role="menuitem"
        type="button"
        onClick={() => onArchive(project)}
      >
        <ArchiveIcon />
        {t("sidebar.archive")}
      </button>
      <button
        className={menuDeleteItemClass}
        role="menuitem"
        type="button"
        onClick={() => onDelete(project)}
      >
        <TrashMenuIcon />
        {t("common.delete")}
      </button>
    </AnchoredMenu>
  );
}
