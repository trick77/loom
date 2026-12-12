import "@testing-library/jest-dom/vitest";
import { useState } from "react";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";

import * as api from "../api";
import type { Project, Thread } from "../api";
import { ProjectDetailPage } from "./ProjectDetailPage";
import { ProjectsPage } from "./ProjectsPage";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return { ...actual, listProjects: vi.fn() };
});

const projects: Project[] = [
  {
    id: "p1",
    name: "Research",
    description: "Paper notes",
    starred: false,
    // The backend serializes archivedAt as null (not omitted) for active
    // projects; the badge predicate must treat null as "not archived".
    archivedAt: null,
    createdAt: "2026-06-10T00:00:00Z",
    // updatedAt is the project-record edit time; deliberately distinct from
    // lastActivityAt so the card's "Updated … ago" proves it reads activity.
    updatedAt: "2026-06-10T00:00:00Z",
    lastActivityAt: new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString(),
  },
];

// Relative to "now" so the row's relative-time label ("… ago") is deterministic
// regardless of when the suite runs (a fixed date crosses the "yesterday"
// boundary as the day progresses).
const recentIso = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString();

const threads: Thread[] = [
  {
    id: "t1",
    projectId: "p1",
    title: "Literature review",
    starred: false,
    createdAt: "2026-06-10T00:00:00Z",
    updatedAt: "2026-06-10T12:00:00Z",
    lastMessageAt: recentIso,
  },
];

function listProps() {
  return {
    loadError: "",
    onOpenSidebar: vi.fn(),
    onCreateProject: vi.fn(),
    onOpenProject: vi.fn(),
    onEditProject: vi.fn(),
    onArchiveProject: vi.fn(),
    onUnarchiveProject: vi.fn(),
    onDeleteProject: vi.fn(),
  };
}

function detailProps() {
  return {
    threads,
    draft: "",
    sendError: "",
    openThreadMenuID: null as string | null,
    onBack: vi.fn(),
    onDraftChange: vi.fn(),
    pastedTexts: [],
    onAddPastedText: vi.fn(),
    onRemovePastedText: vi.fn(),
    onSend: vi.fn(),
    onStop: vi.fn(),
    onOpenThread: vi.fn(),
    onRenameThread: vi.fn(),
    onDeleteThread: vi.fn(),
    onStarThread: vi.fn(),
    onRemoveFromProject: vi.fn(),
    onToggleThreadMenu: vi.fn(),
    onCloseThreadMenu: vi.fn(),
    onEditProject: vi.fn(),
    onArchiveProject: vi.fn(),
    onUnarchiveProject: vi.fn(),
    onDeleteProject: vi.fn(),
    onToggleStar: vi.fn(),
    onOpenSidebar: vi.fn(),
  };
}

test("ProjectsPage renders projects", () => {
  render(<ProjectsPage projects={projects} {...listProps()} />);

  expect(screen.getByRole("heading", { name: "Projects" })).toBeInTheDocument();
  expect(screen.getByText("Research")).toBeInTheDocument();
  expect(screen.getByText("Paper notes")).toBeInTheDocument();
  expect(screen.getByText("Updated 3 hours ago")).toBeInTheDocument();
});

test("ProjectsPage shows archived projects only under the Archived tab", async () => {
  const archivedProject: Project = {
    id: "p2",
    name: "Old initiative",
    description: "Wrapped up",
    starred: false,
    archivedAt: "2026-06-01T00:00:00Z",
    createdAt: "2026-05-01T00:00:00Z",
    updatedAt: "2026-06-01T00:00:00Z",
    lastActivityAt: "2026-06-01T00:00:00Z",
  };
  vi.mocked(api.listProjects).mockResolvedValue([archivedProject]);

  render(<ProjectsPage projects={projects} {...listProps()} />);

  // Active tab (C2/C8): the active project shows, the archived one does not,
  // and an active project (archivedAt: null) carries no badge (C7 regression).
  expect(screen.getByText("Research")).toBeInTheDocument();
  expect(screen.queryByText("Old initiative")).not.toBeInTheDocument();
  expect(
    screen.queryByRole("img", { name: "Archived" }),
  ).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole("tab", { name: "Archived" }));

  // Archived tab is tab-local: only the archived project, with its name badge (C7).
  expect(await screen.findByText("Old initiative")).toBeInTheDocument();
  expect(screen.queryByText("Research")).not.toBeInTheDocument();
  expect(api.listProjects).toHaveBeenCalledWith(true);
  const card = screen.getByText("Old initiative").closest("article");
  expect(
    within(card!).getByRole("img", { name: "Archived" }),
  ).toBeInTheDocument();

  // The archived card's action menu offers Unarchive instead of Archive.
  fireEvent.click(
    screen.getByRole("button", {
      name: "Open project actions for Old initiative",
    }),
  );
  const menu = screen.getByRole("menu", { name: "Project actions" });
  expect(
    within(menu).getByRole("menuitem", { name: "Unarchive" }),
  ).toBeInTheDocument();
  expect(
    within(menu).queryByRole("menuitem", { name: "Archive" }),
  ).not.toBeInTheDocument();
});

test("ProjectsPage sort options each produce a distinct ordering", () => {
  // Three projects whose three timestamps disagree, so a correct mapping yields
  // a different order per option (the regression: recent and edited were identical).
  const ordering: Project[] = [
    {
      id: "a",
      name: "Alpha",
      description: "",
      starred: false,
      archivedAt: null,
      createdAt: "2026-03-01T00:00:00Z", // newest created
      updatedAt: "2026-01-01T00:00:00Z", // oldest edited
      lastActivityAt: "2026-02-02T00:00:00Z",
    },
    {
      id: "b",
      name: "Bravo",
      description: "",
      starred: false,
      archivedAt: null,
      createdAt: "2026-01-01T00:00:00Z",
      updatedAt: "2026-03-01T00:00:00Z", // newest edited
      lastActivityAt: "2026-02-01T00:00:00Z", // oldest activity
    },
    {
      id: "c",
      name: "Charlie",
      description: "",
      starred: false,
      archivedAt: null,
      createdAt: "2026-02-01T00:00:00Z",
      updatedAt: "2026-02-02T00:00:00Z",
      lastActivityAt: "2026-03-01T00:00:00Z", // newest activity
    },
  ];

  render(<ProjectsPage projects={ordering} {...listProps()} />);

  const names = () =>
    screen
      .getAllByRole("article")
      .map((card) => within(card).getByText(/Alpha|Bravo|Charlie/).textContent);

  // Default sort is Recent activity → by lastActivityAt desc.
  expect(names()).toEqual(["Charlie", "Alpha", "Bravo"]);

  fireEvent.click(screen.getByRole("button", { name: /^Sort by/ }));
  fireEvent.click(screen.getByRole("menuitemradio", { name: "Last edited" }));
  expect(names()).toEqual(["Bravo", "Charlie", "Alpha"]); // by updatedAt desc

  fireEvent.click(screen.getByRole("button", { name: /^Sort by/ }));
  fireEvent.click(screen.getByRole("menuitemradio", { name: "Date created" }));
  expect(names()).toEqual(["Alpha", "Charlie", "Bravo"]); // by createdAt desc
});

test("ProjectsPage opens a project from anywhere on the card body", () => {
  const props = listProps();
  render(<ProjectsPage projects={projects} {...props} />);
  fireEvent.click(screen.getByText("Paper notes"));
  expect(props.onOpenProject).toHaveBeenCalledWith(projects[0]);
});

test("ProjectDetailPage renders project chats", () => {
  render(<ProjectDetailPage project={projects[0]} {...detailProps()} />);

  expect(screen.getByRole("heading", { name: "Research" })).toBeInTheDocument();
  expect(screen.getByText("Paper notes")).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: /Literature review/ }),
  ).toHaveTextContent("ago");
});

test("ProjectDetailPage thread menu items remain clickable after pointerdown", () => {
  const onRemoveFromProject = vi.fn();

  function Harness() {
    const [openMenuID, setOpenMenuID] = useState<string | null>(threads[0].id);
    return (
      <ProjectDetailPage
        project={projects[0]}
        {...detailProps()}
        openThreadMenuID={openMenuID}
        onRemoveFromProject={onRemoveFromProject}
        onToggleThreadMenu={(menuKey) =>
          setOpenMenuID((current) => (current === menuKey ? null : menuKey))
        }
        onCloseThreadMenu={() => setOpenMenuID(null)}
      />
    );
  }

  render(<Harness />);

  const removeItem = screen.getByRole("menuitem", {
    name: "Remove from project",
  });
  fireEvent.pointerDown(removeItem);
  fireEvent.click(removeItem);

  expect(onRemoveFromProject).toHaveBeenCalledWith(threads[0]);
});
