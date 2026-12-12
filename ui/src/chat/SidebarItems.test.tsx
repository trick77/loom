import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { expect, test, vi } from "vitest";

import type { Project, Thread } from "../api";
import { SidebarProjectItem, SidebarSection } from "./SidebarItems";

function thread(id: string, overrides: Partial<Thread> = {}): Thread {
  return {
    id,
    title: id,
    starred: false,
    createdAt: "2026-10-20T10:00:00Z",
    updatedAt: "2026-10-20T10:00:00Z",
    ...overrides,
  };
}

test("only a run thread without the user's reply carries the schedule clock", () => {
  render(
    <SidebarSection
      title="Recent"
      threads={[
        thread("fresh run", { scheduleId: "s1" }),
        thread("replied run", { scheduleId: "s1", scheduleReplied: true }),
        thread("plain"),
      ]}
      activeThreadID={null}
      openThreadMenuID={null}
      onSelect={vi.fn()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onStarChange={vi.fn()}
      onToggleMenu={vi.fn()}
      onCloseMenu={vi.fn()}
    />,
  );
  const clocks = (name: string) =>
    within(
      screen.getByRole("button", { name: new RegExp(`^${name}`) }),
    ).queryAllByRole("img");
  expect(clocks("fresh run")).toHaveLength(1);
  expect(clocks("replied run")).toHaveLength(0);
  expect(clocks("plain")).toHaveLength(0);
});

function ThreadHarness({
  onRename,
  onClose,
}: {
  onRename(thread: Thread): void;
  onClose(): void;
}) {
  const [open, setOpen] = useState<string | null>(null);
  return (
    <nav aria-label="Sidebar" className="overflow-y-auto">
      <SidebarSection
        title="Recent"
        threads={[thread("first")]}
        activeThreadID={null}
        openThreadMenuID={open}
        onSelect={vi.fn()}
        onDelete={vi.fn()}
        onRename={(target) => {
          setOpen(null);
          onRename(target);
        }}
        onStarChange={vi.fn()}
        onToggleMenu={(key) =>
          setOpen((current) => (current === key ? null : key))
        }
        onCloseMenu={() => {
          setOpen(null);
          onClose();
        }}
      />
    </nav>
  );
}

test("the thread menu is portalled out of the sidebar nav and its items still act", () => {
  const onRename = vi.fn();
  const onClose = vi.fn();
  render(<ThreadHarness onRename={onRename} onClose={onClose} />);
  fireEvent.click(screen.getByRole("button", { name: "Open thread actions" }));

  const menu = screen.getByRole("menu", { name: "Thread actions" });
  expect(menu.parentElement).toBe(document.body);
  expect(screen.getByRole("navigation")).not.toContainElement(menu);

  const rename = within(menu).getByRole("menuitem", { name: "Rename" });
  fireEvent.pointerDown(rename);
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.click(rename);
  expect(onRename).toHaveBeenCalledWith(
    expect.objectContaining({ id: "first" }),
  );
  expect(screen.queryByRole("menu", { name: "Thread actions" })).toBeNull();
});

function ProjectHarness({
  onEdit,
  onClose,
}: {
  onEdit(project: Project): void;
  onClose(): void;
}) {
  const [open, setOpen] = useState(false);
  const project: Project = {
    id: "p1",
    name: "Launch",
    starred: false,
    createdAt: "2026-10-20T10:00:00Z",
    updatedAt: "2026-10-20T10:00:00Z",
  } as Project;
  return (
    <nav aria-label="Sidebar" className="overflow-y-auto">
      <SidebarProjectItem
        menuKey="p1"
        project={project}
        active={false}
        menuOpen={open}
        onNavigate={vi.fn()}
        onStarChange={vi.fn()}
        onEdit={(target) => {
          setOpen(false);
          onEdit(target);
        }}
        onArchive={vi.fn()}
        onDelete={vi.fn()}
        onToggleMenu={() => setOpen((current) => !current)}
        onCloseMenu={() => {
          setOpen(false);
          onClose();
        }}
      />
    </nav>
  );
}

test("the project menu is portalled out of the sidebar nav, acts and closes outside", () => {
  const onEdit = vi.fn();
  const onClose = vi.fn();
  render(<ProjectHarness onEdit={onEdit} onClose={onClose} />);
  fireEvent.click(screen.getByRole("button", { name: "Open project actions" }));

  const menu = screen.getByRole("menu", { name: "Project actions" });
  expect(menu.parentElement).toBe(document.body);
  expect(screen.getByRole("navigation")).not.toContainElement(menu);

  expect(within(menu).getByRole("menuitem", { name: "Star" })).toHaveFocus();
  const edit = within(menu).getByRole("menuitem", { name: "Edit details" });
  fireEvent.pointerDown(edit);
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.click(edit);
  expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: "p1" }));

  fireEvent.click(screen.getByRole("button", { name: "Open project actions" }));
  expect(
    screen.getByRole("menu", { name: "Project actions" }),
  ).toBeInTheDocument();
  fireEvent.pointerDown(document.body);
  expect(onClose).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu", { name: "Project actions" })).toBeNull();
});
