import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as api from "../api";
import { AppleMusicPanel } from "./AppleMusicPanel";

const hoursAgo = (h: number) =>
  new Date(Date.now() - h * 3_600_000).toISOString();

const connected: api.AppleMusicStatus = {
  state: "connected",
  storefront: "ch",
  playlistCount: 12,
  lastOkAt: hoursAgo(3),
  setAt: hoursAgo(48),
};

function tokenInput(): HTMLInputElement {
  return screen.getByLabelText("media-user-token");
}

describe("AppleMusicPanel", () => {
  beforeEach(() => vi.restoreAllMocks());

  it("shows a never-connected account without disconnect or check", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue({ state: "never" });
    render(<AppleMusicPanel />);

    expect(await screen.findByText("Not connected yet.")).toBeInTheDocument();
    expect(tokenInput()).toHaveAttribute("type", "password");
    expect(
      screen.queryByRole("button", { name: "Disconnect" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Check now" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByText(/media-user-token/, { selector: "li" }),
    ).toBeVisible();
    expect(
      screen.getByText(/never shown again/, { exact: false }),
    ).toBeInTheDocument();
  });

  it("shows storefront, playlists and the last check when connected", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue(connected);
    render(<AppleMusicPanel />);

    expect(
      await screen.findByText(
        "Connected · CH · 12 playlists · last checked 3 hours ago",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Disconnect" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Check now" })).toBeEnabled();
  });

  it("words an error by its kind, never with the server's text", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue({
      state: "error",
      lastError: "apple music: /v1/me/library/playlists returned 500",
      errorKind: "upstream",
      setAt: hoursAgo(5),
    });
    render(<AppleMusicPanel />);

    expect(
      await screen.findByText(/^The last check failed/),
    ).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("/v1/me");
  });

  it("saves a token, clears the input and shows connected", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue({ state: "never" });
    let resolveSave!: (s: api.AppleMusicStatus) => void;
    const save = vi.spyOn(api, "setAppleMusicToken").mockReturnValue(
      new Promise((resolve) => {
        resolveSave = resolve;
      }),
    );
    render(<AppleMusicPanel />);
    await screen.findByText("Not connected yet.");

    const saveButton = screen.getByRole("button", { name: "Save" });
    expect(saveButton).toBeDisabled();
    fireEvent.change(tokenInput(), { target: { value: "  secret-token  " } });
    fireEvent.click(saveButton);

    expect(save).toHaveBeenCalledWith("secret-token");
    expect(screen.getByRole("button", { name: "Saving…" })).toBeDisabled();

    resolveSave(connected);
    expect(
      await screen.findByText(
        "Connected · CH · 12 playlists · last checked 3 hours ago",
      ),
    ).toBeInTheDocument();
    expect(tokenInput()).toHaveValue("");
    expect(document.body.textContent).not.toContain("secret-token");
  });

  it("disconnects", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue(connected);
    const disconnect = vi
      .spyOn(api, "disconnectAppleMusic")
      .mockResolvedValue({ state: "never" });
    render(<AppleMusicPanel />);

    fireEvent.click(await screen.findByRole("button", { name: "Disconnect" }));

    expect(await screen.findByText("Not connected yet.")).toBeInTheDocument();
    expect(disconnect).toHaveBeenCalledTimes(1);
    expect(
      screen.queryByRole("button", { name: "Disconnect" }),
    ).not.toBeInTheDocument();
  });

  it("checks now with a spinner and shows the fresh status", async () => {
    vi.spyOn(api, "getAppleMusicStatus").mockResolvedValue({
      ...connected,
      playlistCount: 3,
    });
    let resolveCheck!: (s: api.AppleMusicStatus) => void;
    vi.spyOn(api, "checkAppleMusic").mockReturnValue(
      new Promise((resolve) => {
        resolveCheck = resolve;
      }),
    );
    render(<AppleMusicPanel />);
    await screen.findByText(/3 playlists/);

    fireEvent.click(screen.getByRole("button", { name: "Check now" }));
    expect(screen.getByRole("button", { name: "Checking…" })).toBeDisabled();

    resolveCheck({ state: "expired", setAt: hoursAgo(1) });
    expect(
      await screen.findByText(
        "Your token has expired. Paste a new one below to reconnect.",
      ),
    ).toBeInTheDocument();
  });
});
