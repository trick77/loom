import { memo } from "react";
import { useTranslation } from "react-i18next";

import type { Project, Thread, User } from "../api";
import i18n from "../i18n";
import { useOpenIdeasCount } from "../ideas/useOpenIdeasCount";
import { NotificationBell } from "../notifications/NotificationBell";
import { UserMenu } from "./UserMenu";
import { Icon } from "./Icon";
import type { RouteState } from "./routing";
import { insideSelector, useOutsidePointerDown } from "./useOutsidePointerDown";
import {
  SidebarPrimaryItem,
  SidebarProjectItem,
  SidebarSection,
} from "./SidebarItems";

// inAccountMenu claims the account row (trigger included) and the language
// flyout, which is portalled to body. Module scope keeps the listener stable.
const inAccountMenu = insideSelector("[data-account-menu]");

// Memoized: the shell re-renders on every keystroke and streamed token, and
// nothing the sidebar shows changes then. Every prop the shell passes must keep
// its identity across those renders for this to hold.
export const Sidebar = memo(function Sidebar({
  user,
  displayName,
  route,
  showAdmin,
  isMobile,
  sidebarCollapsed,
  railCollapsed,
  mobileSidebarOpen,
  userMenuOpen,
  loadError,
  projectsAvailable,
  starredThreads,
  recentThreads,
  starredProjects,
  unstarredProjects,
  openThreadMenuID,
  onToggleDesktopCollapsed,
  onCloseMobileSidebar,
  onToggleUserMenu,
  onCloseUserMenu,
  onOpenSettings,
  onLogout,
  onAdmin,
  onNewThread,
  onThreads,
  onArtifacts,
  onProjects,
  onMemory,
  onSchedules,
  onIdeas,
  onOpenSearch,
  onSelectThread,
  onDeleteThread,
  onRenameThread,
  onAddThreadToProject,
  onStarThread,
  onNavigateProject,
  onStarProject,
  onEditProject,
  onArchiveProject,
  onDeleteProject,
  onToggleThreadMenu,
  onCloseThreadMenu,
}: {
  user: User;
  displayName: string;
  route: RouteState;
  showAdmin: boolean;
  isMobile: boolean;
  sidebarCollapsed: boolean;
  railCollapsed: boolean;
  mobileSidebarOpen: boolean;
  userMenuOpen: boolean;
  loadError: string;
  projectsAvailable: boolean;
  starredThreads: Thread[];
  recentThreads: Thread[];
  starredProjects: Project[];
  unstarredProjects: Project[];
  openThreadMenuID: string | null;
  onToggleDesktopCollapsed(): void;
  onCloseMobileSidebar(): void;
  onToggleUserMenu(): void;
  onCloseUserMenu(): void;
  onOpenSettings(): void;
  onLogout(): void;
  onAdmin(): void;
  onNewThread(): void;
  onThreads(): void;
  onArtifacts(): void;
  onProjects(): void;
  onMemory(): void;
  onSchedules(): void;
  onIdeas(): void;
  onOpenSearch(): void;
  onSelectThread(threadID: string): void;
  onDeleteThread(thread: Thread): void;
  onRenameThread(thread: Thread): void;
  onAddThreadToProject(thread: Thread): void;
  onStarThread(thread: Thread, starred: boolean, menuKey: string): void;
  onNavigateProject(project: Project): void;
  onStarProject(project: Project, starred: boolean, menuKey: string): void;
  onEditProject(project: Project): void;
  onArchiveProject(project: Project): void;
  onDeleteProject(project: Project): void;
  onToggleThreadMenu(menuKey: string): void;
  onCloseThreadMenu(): void;
}) {
  const { t } = useTranslation();
  const openIdeas = useOpenIdeasCount();
  // A press anywhere outside the account row and its menu (flyout included)
  // dismisses it, and the press still reaches its target.
  useOutsidePointerDown(userMenuOpen, inAccountMenu, onCloseUserMenu);
  const addToProject = projectsAvailable ? onAddThreadToProject : undefined;
  return (
    <>
      <aside
        className={`ui-sidebar-text fixed inset-y-0 left-0 z-50 flex w-[300px] max-w-[85vw] min-h-0 flex-col overflow-hidden border-r border-[#343432] bg-panel pl-0.5 text-[#c7c5bd] transition-transform duration-200 ease-out md:static md:z-auto md:w-auto md:max-w-none md:translate-x-0 ${
          mobileSidebarOpen ? "translate-x-0" : "-translate-x-full"
        }`}
      >
        <div
          className={`flex h-11 items-center px-3 ${railCollapsed ? "justify-center" : "justify-between"}`}
        >
          {!railCollapsed && (
            <a
              href="/new"
              onClick={(event) => {
                // Modified clicks keep the browser's own handling (new tab).
                if (event.metaKey || event.ctrlKey || event.shiftKey) return;
                event.preventDefault();
                onNewThread();
              }}
              className="ui-wordmark font-serif font-medium text-[#f4f0e8]"
            >
              Loom
            </a>
          )}
          <div className="flex items-center gap-3 text-[#aaa79e]">
            {!railCollapsed && (
              <NotificationBell
                placement="header"
                onManageSchedules={onSchedules}
              />
            )}
            {!railCollapsed && (
              <button
                type="button"
                aria-label={t("sidebar.search")}
                onClick={onOpenSearch}
                className="grid place-items-center rounded transition-colors hover:text-white"
              >
                <Icon name="search" size="18px" />
              </button>
            )}
            <button
              type="button"
              aria-label={
                !isMobile && sidebarCollapsed
                  ? t("sidebar.showSidebar")
                  : t("sidebar.hideSidebar")
              }
              aria-expanded={isMobile ? mobileSidebarOpen : !sidebarCollapsed}
              onClick={() =>
                isMobile ? onCloseMobileSidebar() : onToggleDesktopCollapsed()
              }
              className="ui-sidebar-btn grid place-items-center rounded transition-colors hover:text-white"
            >
              <Icon name="sidebar" size="18px" className="ui-sidebar-icon" />
            </button>
          </div>
        </div>
        <nav className="ui-sidebar-scroll min-h-0 flex-1 overflow-y-auto px-2 pb-4 pt-2">
          <button
            className={`flex h-[26px] w-full items-center rounded-md px-1.5 text-left transition-colors hover:bg-[#2a2a28] ${
              railCollapsed ? "justify-center" : "gap-2.5"
            } ${route.view === "new" && !showAdmin ? "bg-[#111110]" : ""}`}
            onClick={onNewThread}
            type="button"
            aria-label={t("common.newThread")}
          >
            <span className="grid h-[20px] w-[20px] shrink-0 place-items-center rounded-full bg-[hsl(180deg_3%_19%)] text-[hsl(55deg_9%_74%)]">
              <svg
                className="h-[13px] w-[13px]"
                viewBox="0 0 24 24"
                aria-hidden="true"
                fill="none"
              >
                <path
                  d="M12 4v16M4 12h16"
                  stroke="currentColor"
                  strokeWidth="1.4"
                  strokeLinecap="round"
                />
              </svg>
            </span>
            {!railCollapsed && <span>{t("common.newThread")}</span>}
          </button>
          <SidebarPrimaryItem
            label={t("sidebar.threads")}
            icon="threads"
            collapsed={railCollapsed}
            active={route.view === "threads" && !showAdmin}
            onClick={onThreads}
          />
          <SidebarPrimaryItem
            label={t("sidebar.artifacts")}
            icon="artifacts"
            collapsed={railCollapsed}
            active={route.view === "artifacts" && !showAdmin}
            onClick={onArtifacts}
          />
          <SidebarPrimaryItem
            label={t("sidebar.projects")}
            icon="projects"
            collapsed={railCollapsed}
            active={
              (route.view === "projects" || route.view === "project") &&
              !showAdmin
            }
            onClick={onProjects}
          />
          <SidebarPrimaryItem
            label={t("sidebar.memories")}
            icon="memory"
            collapsed={railCollapsed}
            active={route.view === "memory" && !showAdmin}
            onClick={onMemory}
          />
          <SidebarPrimaryItem
            label={t("sidebar.schedules")}
            icon="schedules"
            collapsed={railCollapsed}
            active={
              (route.view === "schedules" || route.view === "schedule") &&
              !showAdmin
            }
            onClick={onSchedules}
          />
          <SidebarPrimaryItem
            label={t("sidebar.ideas")}
            icon="ideas"
            collapsed={railCollapsed}
            count={openIdeas}
            active={
              (route.view === "ideas" || route.view === "idea") && !showAdmin
            }
            onClick={onIdeas}
          />
          {railCollapsed && (
            <div className="mt-2.5 flex h-[26px] items-center justify-center text-[#f0eee7]">
              <NotificationBell
                placement="rail"
                onManageSchedules={onSchedules}
              />
            </div>
          )}
          {!railCollapsed && (
            <>
              {loadError !== "" && (
                <div className="ui-meta-text mx-1.5 mt-3 rounded-md border border-accent px-2 py-2 text-accent">
                  {loadError}
                </div>
              )}
              <SidebarSection
                title={t("sidebar.starred")}
                threads={starredThreads}
                activeThreadID={route.view === "thread" ? route.threadID : null}
                openThreadMenuID={openThreadMenuID}
                onSelect={onSelectThread}
                onDelete={onDeleteThread}
                onRename={onRenameThread}
                onAddToProject={addToProject}
                onStarChange={onStarThread}
                onToggleMenu={onToggleThreadMenu}
                onCloseMenu={onCloseThreadMenu}
                leading={starredProjects.map((project) => (
                  <SidebarProjectItem
                    key={project.id}
                    menuKey={`StarredProject:${project.id}`}
                    project={project}
                    active={
                      route.view === "project" && route.projectID === project.id
                    }
                    menuOpen={
                      openThreadMenuID === `StarredProject:${project.id}`
                    }
                    onNavigate={onNavigateProject}
                    onStarChange={onStarProject}
                    onEdit={onEditProject}
                    onArchive={onArchiveProject}
                    onDelete={onDeleteProject}
                    onToggleMenu={onToggleThreadMenu}
                    onCloseMenu={onCloseThreadMenu}
                  />
                ))}
              />
              <section className="mt-5">
                <div className="ui-meta-text mb-2 px-1.5 text-[#97958c]">
                  <span>{t("sidebar.projects")}</span>
                </div>
                <div className="space-y-0">
                  {unstarredProjects.map((project) => (
                    <SidebarProjectItem
                      key={project.id}
                      menuKey={`SidebarProject:${project.id}`}
                      project={project}
                      active={
                        route.view === "project" &&
                        route.projectID === project.id
                      }
                      menuOpen={
                        openThreadMenuID === `SidebarProject:${project.id}`
                      }
                      onNavigate={onNavigateProject}
                      onStarChange={onStarProject}
                      onEdit={onEditProject}
                      onArchive={onArchiveProject}
                      onDelete={onDeleteProject}
                      onToggleMenu={onToggleThreadMenu}
                      onCloseMenu={onCloseThreadMenu}
                    />
                  ))}
                </div>
              </section>
              <SidebarSection
                title={t("sidebar.recents")}
                threads={recentThreads}
                activeThreadID={route.view === "thread" ? route.threadID : null}
                openThreadMenuID={openThreadMenuID}
                onSelect={onSelectThread}
                onDelete={onDeleteThread}
                onRename={onRenameThread}
                onAddToProject={addToProject}
                onStarChange={onStarThread}
                onToggleMenu={onToggleThreadMenu}
                onCloseMenu={onCloseThreadMenu}
              />
              {recentThreads.length > 0 && (
                <button
                  type="button"
                  className="mt-1.5 flex h-[26px] w-full items-center gap-2.5 rounded-md px-1.5 text-left text-[#c7c5bd] transition-colors hover:bg-[#2a2a28]"
                  onClick={onThreads}
                  aria-label={t("sidebar.allThreads")}
                >
                  <Icon
                    name="allThreads"
                    size="21px"
                    className="h-[21px] w-[21px] shrink-0 text-[#f0eee7]"
                  />
                  <span className="truncate">{t("sidebar.allThreads")}</span>
                </button>
              )}
              {user.role === "admin" && (
                <button
                  className="mt-3 flex h-[26px] w-full items-center rounded-md px-1.5 text-left transition-colors hover:bg-[#2a2a28]"
                  onClick={onAdmin}
                  type="button"
                >
                  {t("sidebar.admin")}
                </button>
              )}
            </>
          )}
        </nav>
        <div
          data-account-menu=""
          className={`relative shrink-0 border-t border-[#343432] pb-2.5 pt-2 ${
            railCollapsed ? "px-1" : "px-3"
          }`}
        >
          {/* The whole row (avatar circle + name) is the menu trigger, so clicking
              the round user circle opens the account menu too - and it works while
              the rail is collapsed, where only the avatar is shown. */}
          <button
            className={`flex w-full items-center rounded-md transition-colors hover:bg-[#2a2a28] ${
              railCollapsed ? "justify-center p-0.5" : "gap-2.5 p-1.5"
            } ${userMenuOpen ? "bg-[#2a2a28]" : ""}`}
            type="button"
            aria-label={t("sidebar.accountMenu")}
            aria-haspopup="menu"
            aria-expanded={userMenuOpen}
            onClick={onToggleUserMenu}
          >
            <div className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-[#bbbaaf] text-[13px] font-semibold text-[#1d1d1b]">
              {initialsFor(displayName)}
            </div>
            {!railCollapsed && (
              <div className="min-w-0 flex-1 text-left">
                <div className="truncate text-[#c7c5bd]">{displayName}</div>
                <div className="truncate text-xs font-normal text-[#8f8b82]">
                  {roleLabel(user.role)}
                </div>
              </div>
            )}
            {!railCollapsed && <AccountChevron />}
          </button>
          {userMenuOpen && (
            <UserMenu
              className="bottom-full left-3 mb-2"
              onClose={onCloseUserMenu}
              onSettings={onOpenSettings}
              onLogout={onLogout}
            />
          )}
        </div>
      </aside>
      {mobileSidebarOpen && (
        <div
          className="fixed inset-0 z-40 bg-black/50 md:hidden"
          onClick={onCloseMobileSidebar}
          aria-hidden="true"
        />
      )}
    </>
  );
});

// Up-down chevron: the account menu opens upwards, so a single down chevron
// would point the wrong way.
function AccountChevron() {
  return (
    <svg
      data-account-chevron=""
      className="h-4 w-4 shrink-0 text-[#8f8b82]"
      viewBox="0 0 24 24"
      aria-hidden="true"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M8 9.5l4-4 4 4" />
      <path d="M8 14.5l4 4 4-4" />
    </svg>
  );
}

function roleLabel(_role: User["role"]): string {
  return i18n.t("sidebar.plan");
}

function initialsFor(name: string): string {
  const trimmed = name.trim();
  if (trimmed === "") return "S";
  return trimmed
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}
