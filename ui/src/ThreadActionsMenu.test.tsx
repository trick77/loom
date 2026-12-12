import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";

import { ThreadActionsMenu } from "./ThreadActionsMenu";
import type { Thread } from "./api";

function threadFixture(): Thread {
  return {
    id: "t1",
    title: "Thread title",
    starred: false,
    createdAt: "2026-06-01T00:00:00Z",
    updatedAt: "2026-06-04T15:00:00Z",
  };
}

test("shows enabled add to project for project-less chats when handler is provided", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onAddToProject={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  expect(
    screen.getByRole("menuitem", { name: "Add to project" }),
  ).toBeEnabled();
});

test("shows remove from project for project chats when handler is provided", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={{ ...threadFixture(), projectId: "p1" }}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onRemoveFromProject={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  expect(
    screen.getByRole("menuitem", { name: "Remove from project" }),
  ).toBeEnabled();
  expect(
    screen.queryByRole("menuitem", { name: "Add to project" }),
  ).not.toBeInTheDocument();
});

test("with an anchor it is portalled to the body, fixed above the drawer", () => {
  const anchorRef = { current: null as HTMLElement | null };
  const menuRef = { current: null as HTMLDivElement | null };
  const onRename = vi.fn();
  render(
    <div data-testid="row">
      <button ref={(node) => void (anchorRef.current = node)} type="button" />
      <ThreadActionsMenu
        menuKey="t1"
        thread={threadFixture()}
        anchorRef={anchorRef}
        menuRef={menuRef}
        onDelete={vi.fn()}
        onRename={onRename}
        onStarChange={vi.fn()}
      />
    </div>,
  );

  const menu = screen.getByRole("menu", { name: "Thread actions" });
  expect(menu.parentElement).toBe(document.body);
  expect(screen.getByTestId("row")).not.toContainElement(menu);
  expect(menu.style.position).toBe("fixed");
  expect(menuRef.current).toBe(menu);
  screen.getByRole("menuitem", { name: "Rename" }).click();
  expect(onRename).toHaveBeenCalledTimes(1);
});
