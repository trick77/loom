import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { ThreadActionsMenu } from "./ThreadActionsMenu";
import type { Thread } from "./api";

const offsetParentDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  "offsetParent",
);
const offsetHeightDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  "offsetHeight",
);

afterEach(() => {
  vi.restoreAllMocks();
  if (offsetParentDescriptor !== undefined) {
    Object.defineProperty(
      HTMLElement.prototype,
      "offsetParent",
      offsetParentDescriptor,
    );
  } else {
    delete (HTMLElement.prototype as { offsetParent?: unknown }).offsetParent;
  }
  if (offsetHeightDescriptor !== undefined) {
    Object.defineProperty(
      HTMLElement.prototype,
      "offsetHeight",
      offsetHeightDescriptor,
    );
  } else {
    delete (HTMLElement.prototype as { offsetHeight?: unknown }).offsetHeight;
  }
});

function threadFixture(): Thread {
  return {
    id: "t1",
    title: "Thread title",
    starred: false,
    createdAt: "2026-06-01T00:00:00Z",
    updatedAt: "2026-06-04T15:00:00Z",
  };
}

test("uses sidebar text sizing regardless of render location", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  expect(screen.getByRole("menu", { name: "Thread actions" })).toHaveClass(
    "ui-sidebar-text",
  );
});

test("adds a divider after select when select is available", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onSelect={vi.fn()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  const menu = screen.getByRole("menu", { name: "Thread actions" });
  const itemRoles = Array.from(menu.children).map(
    (child) => child.getAttribute("role") ?? child.tagName.toLowerCase(),
  );

  expect(itemRoles).toEqual([
    "menuitem",
    "separator",
    "menuitem",
    "menuitem",
    "menuitem",
    "separator",
    "menuitem",
  ]);
});

test("uses the brighter menu divider color for separators", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onSelect={vi.fn()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  for (const separator of screen.getAllByRole("separator")) {
    expect(separator).toHaveClass("bg-[#4a4741]");
  }
});

test("uses sidebar icon sizing for menu icons", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onSelect={vi.fn()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  for (const label of [
    "Select",
    "Star",
    "Rename",
    "Add to project",
    "Delete",
  ]) {
    const icon = screen
      .getByRole("menuitem", { name: label })
      .querySelector("[aria-hidden='true']");

    expect(icon).toHaveClass("h-[21px]");
    expect(icon).toHaveClass("w-[21px]");
  }
});

test("aligns menu icons with the first line of wrapping action text", () => {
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

  const item = screen.getByRole("menuitem", { name: "Add to project" });
  const icon = item.querySelector("[aria-hidden='true']");

  expect(item).toHaveClass("min-h-[30px]");
  expect(item).toHaveClass("items-start");
  expect(item).not.toHaveClass("items-center");
  expect(icon).toHaveClass("h-[21px]");
});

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

test("no longer offers archiving for chats", () => {
  render(
    <ThreadActionsMenu
      menuKey="t1"
      thread={threadFixture()}
      onSelect={vi.fn()}
      onDelete={vi.fn()}
      onRename={vi.fn()}
      onAddToProject={vi.fn()}
      onStarChange={vi.fn()}
    />,
  );

  expect(
    screen.queryByRole("menuitem", { name: "Archive" }),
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
  expect(menu).toHaveClass("ui-sidebar-text", "fixed", "z-[55]", "w-[168px]");
  expect(menu).not.toHaveClass("absolute");
  expect(menu).toHaveClass("ui-pop-fade");
  expect(menu).not.toHaveClass("ui-pop-in");
  expect(menu.style.position).toBe("fixed");
  expect(menuRef.current).toBe(menu);
  screen.getByRole("menuitem", { name: "Rename" }).click();
  expect(onRename).toHaveBeenCalledTimes(1);
});

test("without an anchor it stays absolutely placed in its parent", () => {
  render(
    <div data-testid="row">
      <ThreadActionsMenu
        menuKey="t1"
        thread={threadFixture()}
        className="right-0"
        onDelete={vi.fn()}
        onRename={vi.fn()}
        onStarChange={vi.fn()}
      />
    </div>,
  );
  const menu = screen.getByRole("menu", { name: "Thread actions" });
  expect(screen.getByTestId("row")).toContainElement(menu);
  expect(menu).toHaveClass("absolute", "z-20", "right-0");
  expect(menu).toHaveClass("ui-pop-in", "origin-top");
  expect(menu).not.toHaveClass("ui-pop-fade");
});

test("grows from the bottom when placement drops the menu up", () => {
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(480);
  Object.defineProperty(HTMLElement.prototype, "offsetParent", {
    configurable: true,
    get(this: HTMLElement) {
      return this.parentElement;
    },
  });
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get() {
      return 268;
    },
  });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(
    function () {
      return {
        top: 260,
        bottom: 288,
        left: 0,
        right: 0,
        width: 0,
        height: 0,
      } as DOMRect;
    },
  );

  render(
    <div data-testid="row">
      <ThreadActionsMenu
        menuKey="t1"
        thread={threadFixture()}
        onDelete={vi.fn()}
        onRename={vi.fn()}
        onStarChange={vi.fn()}
      />
    </div>,
  );

  expect(screen.getByRole("menu", { name: "Thread actions" })).toHaveClass(
    "ui-pop-in",
    "origin-bottom",
  );
});
