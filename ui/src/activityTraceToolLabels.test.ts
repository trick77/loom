// @vitest-environment node
import { describe, expect, test } from "vitest";
import {
  completeTrace,
  normalizeActivityTrace,
  summarizeToolCall,
  toolSourceLabel,
  upsertTraceToolCall,
  upsertTraceToolResult,
} from "./activityTrace";

describe("tool call descriptions and labels", () => {
  test("a product search is a shop lookup, never a web search", () => {
    // The name holds "search", which alone would read as web search (globe).
    expect(
      summarizeToolCall(
        "shop__search_products",
        '{"query":"usb-c charger 65w"}',
        "Product search",
      ),
    ).toEqual({ kind: "lookup", title: "Usb-c charger 65w" });
  });

  test("the placeholder gives way to the query or, at the result, the title", () => {
    let events = upsertTraceToolCall([], {
      id: "c1",
      name: "search__web",
      arguments: "",
      title: "Web search",
    });
    expect(events[0]).toMatchObject({ summary: { title: "Using web search" } });
    events = upsertTraceToolCall(events, {
      id: "c1",
      name: "search__web",
      arguments: '{"query":"swiss rail"}',
      title: "Web search",
    });
    expect(events[0]).toMatchObject({ summary: { title: "Swiss rail" } });

    // A tool without arguments keeps "{}": its title shows once it returns.
    events = upsertTraceToolCall([], {
      id: "c2",
      name: "peeq__list_youtube_channels",
      arguments: "{}",
      title: "List channels",
    });
    expect(events[0]).toMatchObject({ summary: { title: "Using peeq" } });
    events = upsertTraceToolResult(events, {
      id: "c2",
      name: "peeq__list_youtube_channels",
      content: "[]",
    });
    expect(events[0]).toMatchObject({
      summary: { kind: "generic", title: "List channels" },
    });
    expect(events[0]).not.toHaveProperty("summary.placeholder");
  });

  test("a call stopped before its result drops the placeholder", () => {
    const running = upsertTraceToolCall([], {
      id: "c1",
      name: "tavily__tavily_search",
      arguments: "",
      title: "Tavily Search",
    });
    expect(completeTrace(running)[0]).toMatchObject({
      status: "done",
      summary: { kind: "generic", title: "Tavily Search" },
    });
    expect(completeTrace(running)[0]).not.toHaveProperty("summary.placeholder");
  });

  test("the live tool_call title is kept and survives a reload", () => {
    const reloaded = normalizeActivityTrace([
      {
        id: "c1",
        type: "tool",
        name: "peeq__get_video",
        status: "done",
        rawArguments: '{"id":"abc"}',
        toolTitle: "Get a video's summaries",
      },
    ] as never);
    expect(reloaded?.[0]).toMatchObject({
      summary: { title: "Get a video's summaries" },
    });
  });

  test("every tool names its source", () => {
    expect(toolSourceLabel("peeq__search")).toBe("peeq");
    expect(toolSourceLabel("search__web")).toBe("Web search");
    expect(toolSourceLabel("docgen__create_pdf_file")).toBe("File generator");
    expect(toolSourceLabel("transit__connections")).toBe("Swiss transit");
    expect(toolSourceLabel("user_facts")).toBe("Memory");
    expect(toolSourceLabel("something_new")).toBe("loom");
  });
});
