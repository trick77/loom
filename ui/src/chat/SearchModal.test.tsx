import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import "../i18n";
import type { Thread } from "../api";
import { SearchModal } from "./SearchModal";
import type { SearchResult } from "../search/useThreadSearch";
import { useThreadSearch } from "../search/useThreadSearch";

vi.mock("../search/useThreadSearch", () => ({ useThreadSearch: vi.fn() }));

const useThreadSearchMock = vi.mocked(useThreadSearch);

function thread(id: string, title: string): Thread {
  return {
    id,
    title,
    starred: false,
    createdAt: "2026-07-01T00:00:00Z",
    updatedAt: "2026-07-01T00:00:00Z",
    lastMessageAt: "2026-07-01T00:00:00Z",
  };
}

function setResults(results: SearchResult[]) {
  useThreadSearchMock.mockReturnValue({
    results,
    titleLoading: false,
    contentLoading: false,
    failed: false,
  });
}

beforeEach(() => {
  useThreadSearchMock.mockReset();
  setResults([]);
});

describe("SearchModal", () => {
  it("shows the recents empty state, then the no-match state once a query is typed", () => {
    render(<SearchModal onClose={vi.fn()} onSelectThread={vi.fn()} />);

    expect(screen.getByRole("textbox", { name: "Search chats" })).toHaveFocus();
    expect(screen.getByText("No chats yet.")).toBeInTheDocument();

    fireEvent.change(screen.getByRole("textbox", { name: "Search chats" }), {
      target: { value: "kayak" },
    });

    expect(useThreadSearchMock).toHaveBeenLastCalledWith(
      "kayak",
      expect.objectContaining({}),
    );
    expect(screen.getByText("No chats match your search.")).toBeInTheDocument();
  });

  it("opens the selected thread on Enter and closes", () => {
    setResults([
      { thread: thread("t1", "Alpha") },
      { thread: thread("t2", "Beta") },
    ]);
    const onClose = vi.fn();
    const onSelectThread = vi.fn();
    render(<SearchModal onClose={onClose} onSelectThread={onSelectThread} />);
    const input = screen.getByRole("textbox", { name: "Search chats" });

    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "Enter" });

    expect(onSelectThread).toHaveBeenCalledWith("t2");
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes on Escape", () => {
    const onClose = vi.fn();
    render(<SearchModal onClose={onClose} onSelectThread={vi.fn()} />);

    fireEvent.keyDown(screen.getByRole("textbox", { name: "Search chats" }), {
      key: "Escape",
    });

    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes on a backdrop click but not on a click inside the dialog", () => {
    const onClose = vi.fn();
    const { container } = render(
      <SearchModal onClose={onClose} onSelectThread={vi.fn()} />,
    );

    fireEvent.click(screen.getByRole("dialog"));
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.click(container.firstElementChild!);
    expect(onClose).toHaveBeenCalledOnce();
  });
});
