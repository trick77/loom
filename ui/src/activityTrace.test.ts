import { describe, expect, test } from "vitest";
import {
  appendReasoningDelta,
  completeTrace,
  externalHTTPURL,
  faviconURL,
  summarizeToolCall,
  summarizeTrace,
  upsertTraceToolCall,
  upsertTraceToolResult,
  type ActivityTraceEvent,
} from "./activityTrace";

describe("activity trace model", () => {
  test("starts a new reasoning block after a tool event", () => {
    let events: ActivityTraceEvent[] = [];

    events = appendReasoningDelta(events, "First ");
    events = appendReasoningDelta(events, "thought.");
    events = upsertTraceToolCall(events, {
      id: "call_1",
      name: "search__web",
      arguments: '{"query":"agentgateway kgateway"}',
    });
    events = appendReasoningDelta(events, "Next thought.");

    expect(events.map((event) => event.type)).toEqual([
      "reasoning",
      "tool",
      "reasoning",
    ]);
    expect(events[0]).toMatchObject({ content: "First thought." });
    expect(events[2]).toMatchObject({
      id: "reasoning-2",
      type: "reasoning",
      content: "Next thought.",
    });
  });

  test("marks all running trace events done on completion", () => {
    const events = completeTrace([
      {
        id: "reasoning-1",
        type: "reasoning",
        content: "Checking.",
        status: "running",
      },
      {
        id: "call_1",
        type: "tool",
        name: "search__web",
        status: "running",
        summary: { kind: "search", title: "agentgateway" },
        rawArguments: "{}",
      },
    ]);

    expect(events.every((event) => event.status === "done")).toBe(true);
  });

  test("shows the reasoning abstract, not tool stats, when a trace has tools", () => {
    const summary = summarizeTrace([
      {
        id: "reasoning-1",
        type: "reasoning",
        content: "I should compare the two proxies before answering.",
        status: "done",
      },
      {
        id: "call_1",
        type: "tool",
        name: "search__web",
        status: "done",
        summary: { kind: "search", title: "agentgateway" },
        preview: { kind: "searchResults", resultCount: 2, results: [] },
        rawArguments: "{}",
      },
    ]);

    expect(summary).toBe("Compared the two proxies");
  });

  test("keeps the fetched URL on the summary and renders no result frame", () => {
    let events: ActivityTraceEvent[] = [];
    events = upsertTraceToolCall(events, {
      id: "call_1",
      name: "fetch__fetch",
      arguments: '{"url":"https://example.com/docs"}',
    });
    events = upsertTraceToolResult(events, {
      id: "call_1",
      name: "fetch__fetch",
      content: "Example documentation page content",
    });

    expect(events[0]).toMatchObject({
      summary: {
        kind: "fetch",
        title: "example.com",
        url: "https://example.com/docs",
      },
      preview: { kind: "text", detail: "Example documentation page content" },
    });
  });

  test("derives tool titles from query, url, filename and readable name", () => {
    expect(
      summarizeToolCall("tavily__tavily_search", '{"query":"balcony glazing"}'),
    ).toMatchObject({
      title: "Balcony glazing",
    });
    expect(
      summarizeToolCall("fetch__fetch", '{"url":"https://example.com"}'),
    ).toMatchObject({
      title: "example.com",
    });
    expect(
      summarizeToolCall(
        "docgen__create_pdf_file",
        '{"filename":"report","content":"# Q3"}',
      ),
    ).toMatchObject({ kind: "generated", title: "Creating PDF file" });
    expect(summarizeToolCall("custom__lookup", "not-json")).toMatchObject({
      title: "Lookup",
    });
  });

  test("shows generic family strings before query/url arguments arrive", () => {
    expect(summarizeToolCall("tavily__tavily_search", "{}")).toMatchObject({
      kind: "search",
      title: "Searching the web",
    });
    expect(summarizeToolCall("fetch__fetch", "{}")).toMatchObject({
      kind: "fetch",
      title: "Fetching a web page",
    });
    expect(summarizeToolCall("ipverse__lookup", "{}")).toMatchObject({
      kind: "lookup",
      title: "Looking up an IP address",
    });
    expect(
      summarizeToolCall(
        "road_traffic",
        '{"road":"A14","from":"Rotkreuz","to":"Luzern"}',
      ),
    ).toMatchObject({ kind: "lookup", title: "Traffic A14 Rotkreuz – Luzern" });
    expect(
      summarizeToolCall("road_traffic", '{"from":"here","to":"Beckenried"}'),
    ).toMatchObject({ title: "Traffic current location – Beckenried" });
    expect(summarizeToolCall("road_traffic", "{}")).toMatchObject({
      title: "Traffic on your way to work",
    });
  });

  test("normalizes schemeless source URLs without accepting app-relative routes", () => {
    expect(externalHTTPURL("www.example.com/docs")).toBe(
      "https://www.example.com/docs",
    );
    expect(externalHTTPURL("/threads/t1")).toBeUndefined();
    expect(externalHTTPURL("mailto:hello@example.com")).toBeUndefined();
    expect(faviconURL("www.example.com/docs")).toBe(
      "/api/favicon?u=https%3A%2F%2Fwww.example.com%2Fdocs",
    );
  });
});
