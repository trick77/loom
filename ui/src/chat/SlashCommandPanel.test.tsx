import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import "../i18n";
import * as api from "../api";
import { SlashCommandPanel } from "./SlashCommandPanel";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return { ...actual, getMCPServers: vi.fn(), getMCPTools: vi.fn() };
});

// The usage view is covered by its own tests; stub it so the panel's routing can
// be asserted without dragging in the usage panel's own data loading.
vi.mock("../settings/UsagePanel", () => ({
  UsagePanel: () => <div data-testid="usage-panel" />,
}));

const getMCPServersMock = vi.mocked(api.getMCPServers);
const getMCPToolsMock = vi.mocked(api.getMCPTools);

function server(
  overrides: Partial<api.MCPServerStatus> = {},
): api.MCPServerStatus {
  return {
    name: "files",
    active: true,
    transport: "stdio",
    endpoint: "stdio://files",
    origin: "built-in",
    toolCount: 3,
    ...overrides,
  };
}

beforeEach(() => {
  getMCPServersMock.mockReset();
  getMCPToolsMock.mockReset();
  getMCPServersMock.mockResolvedValue([]);
  getMCPToolsMock.mockResolvedValue([]);
});

describe("SlashCommandPanel", () => {
  it("renders /usage and closes on Escape", () => {
    const onClose = vi.fn();
    render(<SlashCommandPanel command="usage" onClose={onClose} />);

    expect(screen.getByRole("dialog", { name: "Usage" })).toBeInTheDocument();
    expect(screen.getByTestId("usage-panel")).toBeInTheDocument();

    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("/mcp renders a row per server with its status and normalised transport", async () => {
    getMCPServersMock.mockResolvedValue([
      server({
        name: "files",
        transport: "streamable-http",
        endpoint: "http://files",
      }),
      server({
        name: "search",
        active: false,
        transport: "stdio",
        origin: "file",
        toolCount: 0,
        error: "spawn failed",
      }),
    ]);
    render(<SlashCommandPanel command="mcp" onClose={vi.fn()} />);

    expect(await screen.findByText("files")).toBeInTheDocument();
    expect(screen.getByText("search")).toBeInTheDocument();
    // "streamable-http" is displayed as the shorter "http".
    expect(screen.getByText("http")).toBeInTheDocument();
    expect(screen.getByText("up")).toBeInTheDocument();
    expect(screen.getByText("down")).toBeInTheDocument();
    expect(screen.getByText("spawn failed")).toBeInTheDocument();
  });

  it("/mcp surfaces a load failure", async () => {
    getMCPServersMock.mockRejectedValue(new Error("boom"));
    render(<SlashCommandPanel command="mcp" onClose={vi.fn()} />);

    expect(await screen.findByText("boom")).toBeInTheDocument();
  });

  it("/tools groups tools by server and renders required args and descriptions", async () => {
    getMCPToolsMock.mockResolvedValue([
      {
        name: "read_file",
        server: "files",
        description: "Read a file",
        required: ["path"],
      },
      {
        name: "ping",
        server: "",
        description: "Ping the host",
        required: null,
      },
    ]);
    render(<SlashCommandPanel command="tools" onClose={vi.fn()} />);

    expect(await screen.findByText("read_file")).toBeInTheDocument();
    expect(screen.getByText("files")).toBeInTheDocument();
    // A tool with a blank server is grouped under "other".
    expect(screen.getByText("other")).toBeInTheDocument();
    expect(screen.getByText("(path)")).toBeInTheDocument();
    expect(screen.getByText("Read a file")).toBeInTheDocument();
  });
});
