import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import type { Project } from "../api";
import { StartProjectPicker } from "./StartProjectPicker";

function project(overrides: Partial<Project>): Project {
  return {
    id: "p",
    name: "Project",
    description: "",
    starred: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
    lastActivityAt: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

const projects = [
  project({
    id: "trip",
    name: "Malaga City Trip",
    lastActivityAt: "2026-03-01T00:00:00Z",
    createdAt: "2026-01-01T00:00:00Z",
  }),
  project({
    id: "bi",
    name: "PowerBi",
    starred: true,
    description: "dashboards",
    lastActivityAt: "2026-01-01T00:00:00Z",
  }),
  project({
    id: "claims",
    name: "Claims",
    starred: true,
    lastActivityAt: "2026-02-01T00:00:00Z",
  }),
  project({
    id: "alpha",
    name: "Alpha",
    lastActivityAt: "2026-01-15T00:00:00Z",
    createdAt: "2026-04-01T00:00:00Z",
  }),
];

function renderPicker(
  overrides: Partial<Parameters<typeof StartProjectPicker>[0]> = {},
) {
  const props = {
    projects,
    selectedProject: null,
    onSelect: vi.fn(),
    onCreateProject: vi.fn(),
    ...overrides,
  };
  render(<StartProjectPicker {...props} />);
  return props;
}

function open() {
  fireEvent.click(screen.getByRole("button", { name: "Project" }));
  return screen.getByRole("dialog", { name: "Choose a project" });
}

function optionNames() {
  // The icon font's glyphs sit in the private use area; only the name counts.
  return screen
    .getAllByRole("option")
    .map((o) => o.textContent?.replace(/[-]/g, ""));
}

describe("StartProjectPicker", () => {
  test("is closed at first and opens on the trigger", () => {
    renderPicker();
    const trigger = screen.getByRole("button", { name: "Project" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    open();
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(
      screen.getByRole("combobox", { name: "Search projects" }),
    ).toHaveFocus();
  });

  test("lists starred projects first, each group by recent activity", () => {
    renderPicker();
    open();
    expect(screen.getByText("Starred")).toBeInTheDocument();
    expect(optionNames()).toEqual([
      "Claims",
      "PowerBi",
      "Malaga City Trip",
      "Alpha",
      "New project",
    ]);
  });

  test("search shows a flat list of hits on name and description", () => {
    renderPicker();
    open();
    const search = screen.getByRole("combobox", { name: "Search projects" });
    fireEvent.change(search, { target: { value: "dash" } });
    expect(screen.queryByText("Starred")).not.toBeInTheDocument();
    expect(optionNames()).toEqual(["PowerBi", "New project"]);
    fireEvent.change(search, { target: { value: "zzz" } });
    expect(screen.getByText("No matching projects")).toBeInTheDocument();
  });

  test("arrows move the highlight, Enter picks it", () => {
    const props = renderPicker();
    open();
    const search = screen.getByRole("combobox", { name: "Search projects" });
    fireEvent.change(search, { target: { value: "a" } });
    fireEvent.keyDown(search, { key: "ArrowDown" });
    const first = screen.getAllByRole("option")[0];
    expect(search).toHaveAttribute("aria-activedescendant", first.id);
    expect(first).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(search, { key: "ArrowDown" });
    fireEvent.keyDown(search, { key: "Enter" });
    expect(props.onSelect).toHaveBeenCalledWith("claims");
  });

  test("New project asks to create one", () => {
    const props = renderPicker();
    open();
    fireEvent.click(screen.getByRole("option", { name: "New project" }));
    expect(props.onCreateProject).toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  test("a selected project shows as a chip that removes it", () => {
    const props = renderPicker({ selectedProject: projects[0] });
    expect(
      screen.queryByRole("button", { name: "Project" }),
    ).not.toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "Remove Malaga City Trip" }),
    );
    expect(props.onSelect).toHaveBeenCalledWith(null);
  });
});
