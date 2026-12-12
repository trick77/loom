import { act, renderHook } from "@testing-library/react";
import { expect, test } from "vitest";

import { useShellChrome } from "./useShellChrome";

test("menus and the desktop rail toggle", () => {
  const { result } = renderHook(() => useShellChrome());

  act(() => result.current.toggleUserMenu());
  expect(result.current.userMenuOpen).toBe(true);
  act(() => result.current.closeUserMenu());
  expect(result.current.userMenuOpen).toBe(false);

  act(() => result.current.toggleThreadMenu("thread:a"));
  expect(result.current.openThreadMenuID).toBe("thread:a");
  act(() => result.current.toggleThreadMenu("thread:b"));
  expect(result.current.openThreadMenuID).toBe("thread:b");
  act(() => result.current.toggleThreadMenu("thread:b"));
  expect(result.current.openThreadMenuID).toBeNull();

  act(() => result.current.toggleDesktopCollapsed());
  expect(result.current.sidebarCollapsed).toBe(true);
});

test("the closers close what the openers opened", () => {
  const { result } = renderHook(() => useShellChrome());

  act(() => {
    result.current.openSettings();
    result.current.openSearch();
    result.current.openMobileSidebar();
  });
  act(() => {
    result.current.closeSettings();
    result.current.closeSearch();
    result.current.closeMobileSidebar();
  });

  expect(result.current.settingsOpen).toBe(false);
  expect(result.current.searchOpen).toBe(false);
  expect(result.current.mobileSidebarOpen).toBe(false);
});
