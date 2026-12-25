// @vitest-environment node
import { describe, expect, it } from "vitest";

import { matchSlashCommand, slashSuggestions } from "./slashCommands";

describe("matchSlashCommand", () => {
  it("resolves an exact /name to its command, case-insensitively", () => {
    expect(matchSlashCommand("/mcp")?.name).toBe("mcp");
    expect(matchSlashCommand("  /Help  ")?.name).toBe("help");
  });

  it("does not match a command with trailing arguments (commands take none)", () => {
    // Critical invariant: anything that isn't an exact command must fall through
    // to a normal LLM message, never be hijacked as a command.
    expect(matchSlashCommand("/mcp now")).toBeNull();
    expect(matchSlashCommand("/help me write a poem")).toBeNull();
    expect(matchSlashCommand("/path/to/file")).toBeNull();
  });
});

describe("slashSuggestions", () => {
  it("prefix-filters by the typed token, case-insensitively", () => {
    expect(slashSuggestions("/m").map((c) => c.name)).toEqual(["mcp"]);
    expect(slashSuggestions("/T").map((c) => c.name)).toEqual(["tools"]);
  });

  it("returns nothing once the draft contains whitespace or a newline", () => {
    // A finished message that merely starts with "/" must not keep the popover open.
    expect(slashSuggestions("/mcp ")).toEqual([]);
    expect(slashSuggestions("/mcp\n")).toEqual([]);
  });
});
