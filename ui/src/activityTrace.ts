import type { ToolCallEvent, ToolResultEvent } from "./api";
import i18n from "./i18n";

const TOOL_FAILED_PREFIX = "tool failed";
const SANDBOX_TOOL = "run_python";
const VIEW_IMAGE_TOOL = "view_image";

// toolOutputFailed marks a step failed: an infrastructure failure, or a
// run_python program that exited non-zero (its output still reaches the model,
// which may fix the code and run it again). The exit-code check applies to
// run_python alone: another tool's output may begin with the same text.
function toolOutputFailed(name: string, output: string): boolean {
  return (
    output.startsWith(TOOL_FAILED_PREFIX) ||
    (name === SANDBOX_TOOL && /^exit_code: (?!0\n|0$)-?\d+/.test(output))
  );
}

export type ActivityTraceEvent =
  | {
      id: string;
      type: "reasoning";
      content: string;
      title?: string;
      status: "running" | "done";
    }
  | ActivityTraceToolEvent;

export type ActivityTraceToolEvent = {
  id: string;
  type: "tool";
  name: string;
  status: "running" | "done" | "failed";
  summary: ToolSummary;
  preview?: ToolResultPreview;
  rawArguments?: string;
  rawOutput?: string;
  // toolTitle is the tool's human-readable name from its MCP server (live from
  // the tool_call event, persisted with the trace).
  toolTitle?: string;
};

export type ToolSummary =
  | { kind: "search"; title: string }
  | { kind: "conversationSearch"; title: string }
  | { kind: "lookup"; title: string }
  | { kind: "fetch"; title: string; url?: string }
  | { kind: "file"; title: string }
  | { kind: "generated"; title: string }
  | { kind: "code"; title: string; code: string }
  // placeholder marks a titled call whose arguments have not arrived: the
  // title already names the source, so the row hides its tag.
  | { kind: "generic"; title: string; placeholder?: true };

export type ToolResultPreview =
  | {
      kind: "searchResults";
      resultCount: number;
      results: SearchResultPreview[];
    }
  | {
      kind: "text";
      detail: string;
    }
  | {
      kind: "codeResult";
      exitCode?: number;
      output: string;
    };

export type SearchResultPreview = {
  title: string;
  url?: string;
  domain?: string;
  snippet?: string;
};

export function appendReasoningDelta(
  events: ActivityTraceEvent[],
  delta: string,
): ActivityTraceEvent[] {
  if (delta === "") return events;
  const last = events[events.length - 1];
  if (last?.type === "reasoning" && last.status === "running") {
    return [...events.slice(0, -1), { ...last, content: last.content + delta }];
  }
  const reasoningCount =
    events.filter((event) => event.type === "reasoning").length + 1;
  return [
    ...events,
    {
      id: `reasoning-${reasoningCount}`,
      type: "reasoning",
      content: delta,
      status: "running",
    },
  ];
}

export function upsertTraceToolCall(
  events: ActivityTraceEvent[],
  event: ToolCallEvent,
): ActivityTraceEvent[] {
  const next = events.filter((item) => item.id !== event.id);
  return [
    ...next,
    {
      id: event.id,
      type: "tool",
      name: event.name,
      status: "running",
      summary: summarizeToolCall(event.name, event.arguments, event.title, {
        running: true,
      }),
      rawArguments: event.arguments,
      toolTitle: event.title,
    },
  ];
}

export function upsertTraceToolResult(
  events: ActivityTraceEvent[],
  event: ToolResultEvent,
): ActivityTraceEvent[] {
  return events.map((item) => {
    if (item.type !== "tool" || item.id !== event.id) return item;
    const failed = toolOutputFailed(item.name, event.content);
    return {
      ...item,
      summary: settledSummary(item),
      status: failed ? "failed" : "done",
      preview: summarizeToolResult(item, event.content),
      rawOutput: event.content,
    };
  });
}

export function completeTrace(
  events: ActivityTraceEvent[],
): ActivityTraceEvent[] {
  return events.map((event) => {
    if (event.status !== "running") return event;
    if (event.type === "tool") {
      return { ...event, status: "done", summary: settledSummary(event) };
    }
    return { ...event, status: "done" };
  });
}

// settledSummary replaces a placeholder title once a call stopped running: the
// arguments are as complete as they will get, so the query or title speaks.
function settledSummary(event: ActivityTraceToolEvent): ToolSummary {
  if (event.summary.kind !== "generic" || !event.summary.placeholder) {
    return event.summary;
  }
  return summarizeToolCall(
    event.name,
    event.rawArguments ?? "{}",
    event.toolTitle,
  );
}

export function normalizeActivityTrace(
  events: ActivityTraceEvent[] | null | undefined,
): ActivityTraceEvent[] | undefined {
  // Guard null, not just undefined: the backend stores activity_trace as a
  // json.RawMessage that can serialize to JSON `null` (a persisted "null" blob),
  // and a null here would otherwise crash the whole thread load on `.length`.
  if (events == null || events.length === 0) return undefined;
  return events.map((event) => {
    if (event.type === "reasoning") {
      return {
        ...event,
        status: event.status === "running" ? "done" : event.status,
      };
    }
    const summary =
      event.summary ??
      summarizeToolCall(
        event.name,
        event.rawArguments ?? "{}",
        event.toolTitle,
      );
    const normalized: ActivityTraceToolEvent = {
      ...event,
      status:
        event.status === "running" && event.rawOutput !== undefined
          ? "done"
          : event.status,
      summary,
    };
    if (normalized.status !== "running") {
      normalized.summary = settledSummary(normalized);
    }
    if (event.rawOutput !== undefined && event.preview === undefined) {
      const failed = toolOutputFailed(event.name, event.rawOutput);
      normalized.status = failed ? "failed" : normalized.status;
      normalized.preview = summarizeToolResult(normalized, event.rawOutput);
    }
    return normalized;
  });
}

// The collapsed trace label always shows an abstract of the reasoning, never a
// tool-call statistic — the per-tool details (and failures) are available by
// expanding the activity panel. Prefer the backend-generated title of the most
// recent reasoning round; fall back to the client-side heuristic while no title
// has arrived yet.
export function summarizeTrace(events: ActivityTraceEvent[]): string {
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index];
    if (
      event.type === "reasoning" &&
      event.title !== undefined &&
      event.title.trim() !== ""
    ) {
      return event.title;
    }
  }
  return summarizeReasoning(events);
}

// applyReasoningTitle stamps a background-generated title onto the matching
// reasoning event, leaving the rest of the trace untouched.
export function applyReasoningTitle(
  events: ActivityTraceEvent[],
  id: string,
  title: string,
): ActivityTraceEvent[] {
  return events.map((event) =>
    event.type === "reasoning" && event.id === id ? { ...event, title } : event,
  );
}

// running marks a call that has not returned yet: its arguments may still be
// streaming in.
export function summarizeToolCall(
  name: string,
  rawArguments: string,
  toolTitle?: string,
  { running = false }: { running?: boolean } = {},
): ToolSummary {
  const args = parseJSONRecord(rawArguments);
  if (name === SANDBOX_TOOL) {
    return {
      kind: "code",
      title: i18n.t("activityTrace.trace.runningPython"),
      code: stringValue(args, ["code"]) ?? "",
    };
  }
  // Before the generated labels: its name holds "image", but it only looks.
  if (name === VIEW_IMAGE_TOOL) {
    const image = stringValue(args, ["name"]);
    return {
      kind: "file",
      title: image
        ? i18n.t("activityTrace.trace.viewingImage", { name: image })
        : i18n.t("activityTrace.trace.viewingLatestImage"),
    };
  }
  const query = stringValue(args, ["query", "q", "search", "searchQuery"]);
  const url = stringValue(args, ["url", "uri", "href"]);
  const memory = memoryToolLabel(name, stringValue(args, ["action"]));
  if (memory !== undefined) {
    return { kind: "generated", title: memory };
  }
  const idea = ideaToolLabel(name, stringValue(args, ["action"]));
  if (idea !== undefined) {
    return { kind: "generated", title: idea };
  }
  if (/conversation_search/i.test(name)) {
    // Distinct kind so the trace renders a loupe (own-history search) rather than
    // the globe used for web search — see ActivityTracePanel.
    return {
      kind: "conversationSearch",
      title: query
        ? capitalizeFirst(query)
        : i18n.t("activityTrace.trace.searchPastConversations"),
    };
  }
  if (/read_thread/i.test(name)) {
    return {
      kind: "generated",
      title: i18n.t("activityTrace.trace.readingConversation"),
    };
  }
  if (name === "road_traffic") {
    const towns = [stringValue(args, ["from"]), stringValue(args, ["to"])]
      .filter((town) => town !== undefined)
      .map((town) =>
        town.trim().toLowerCase() === "here"
          ? i18n.t("activityTrace.trace.here")
          : town,
      )
      .join(" – ");
    const way = [stringValue(args, ["road"]), towns].filter(Boolean).join(" ");
    return {
      kind: "lookup",
      title: way
        ? i18n.t("activityTrace.trace.roadTraffic", { way })
        : i18n.t("activityTrace.trace.roadTrafficToWork"),
    };
  }
  if (/ipverse/i.test(name)) {
    // IP-reputation lookups: render a loupe with explanatory text rather than a
    // bare IP under the generic external-link glyph — check before the web-search
    // branch since an IP arg may be named "query".
    const ip = ipAddressValue(args);
    return {
      kind: "lookup",
      title:
        ip !== undefined
          ? i18n.t("activityTrace.trace.lookupIp", { ip })
          : i18n.t("activityTrace.trace.lookupIpAddress"),
    };
  }
  const serverTitle = toolTitle?.trim();
  if (
    serverTitle &&
    url === undefined &&
    !isBrowserTool(name) &&
    !isFetchTool(name)
  ) {
    // The tool's own server said what it does; that beats guessing from the
    // name (a library search is not a web search, so no globe either). A
    // query stands alone: the step's tag already names the tool, so the title
    // in front of it ("Web search: …") only repeated it. The title speaks
    // when there is no query; other arguments (ids and the like) never show.
    // A page fetch keeps its own row below: domain, favicon and link.
    // Before any argument has arrived the server's title would only name the
    // tool ("Web search"); say which source is in use instead.
    if (running && /^\s*(?:\{\s*\})?\s*$/.test(rawArguments)) {
      return {
        kind: "generic",
        title: usingToolTitle(name),
        placeholder: true,
      };
    }
    return {
      kind: query !== undefined ? "lookup" : "generic",
      title: query
        ? capitalizeFirst(truncateText(query.replace(/\s+/g, " ").trim(), 80))
        : serverTitle,
    };
  }
  if (isSearchTool(name) || query !== undefined) {
    return {
      kind: "search",
      title: query
        ? capitalizeFirst(query)
        : i18n.t("activityTrace.trace.searchWeb"),
    };
  }
  if (isDocsTool(name)) {
    return {
      kind: "search",
      title: i18n.t("activityTrace.trace.searchDocumentation"),
    };
  }
  if (/read_project_threads/i.test(name)) {
    return {
      kind: "generated",
      title: i18n.t("activityTrace.trace.readingProjectThreads"),
    };
  }
  if (url !== undefined) {
    return { kind: "fetch", title: domainFromURL(url) ?? url, url };
  }
  if (isBrowserTool(name)) {
    return { kind: "fetch", title: i18n.t("activityTrace.trace.browsingWeb") };
  }
  if (isFetchTool(name)) {
    return {
      kind: "fetch",
      title: i18n.t("activityTrace.trace.fetchingWebPage"),
    };
  }
  const file = stringValue(args, [
    "filename",
    "file",
    "path",
    "displayFilename",
  ]);
  const generated = generatedToolLabel(name, file);
  if (generated !== undefined) {
    return {
      kind: "generated",
      title: i18n.t("activityTrace.trace.creating", { name: generated }),
    };
  }
  if (file !== undefined) {
    return { kind: "file", title: file };
  }
  return { kind: "generic", title: readableToolName(name) };
}

export function summarizeToolResult(
  tool: ActivityTraceToolEvent,
  rawOutput: string,
): ToolResultPreview {
  if (tool.summary.kind === "code") {
    return summarizeCodeResult(rawOutput);
  }
  const parsed = parseJSONValue(rawOutput);
  const searchResults = extractSearchResults(parsed);
  if (searchResults.length > 0 || isSearchTool(tool.name)) {
    return {
      kind: "searchResults",
      resultCount: searchResults.length,
      results: searchResults,
    };
  }
  const text = truncateText(rawOutput.trim(), 500);
  return { kind: "text", detail: text };
}

// The backend's marker for a run that printed nothing; not shown in the trace.
const NOTHING_PRINTED = "(nothing printed)";

// summarizeCodeResult reads the run_python result format: "exit_code: N",
// file lines, an optional "stderr (tail):" block whose lines all start with
// "| ", and "stdout:" with the printed text last. Because of that prefix the
// first "stdout:" line is always the marker. The preview shows what the
// program printed, or the error tail of a failed run.
function summarizeCodeResult(rawOutput: string): ToolResultPreview {
  const exit = rawOutput.match(/^exit_code: (-?\d+)/);
  if (exit === null) {
    return { kind: "codeResult", output: truncateText(rawOutput.trim(), 500) };
  }
  const exitCode = Number(exit[1]);
  const stdoutAt = rawOutput.indexOf("\nstdout:\n");
  const printed =
    stdoutAt < 0 ? "" : rawOutput.slice(stdoutAt + "\nstdout:\n".length);
  const stdout = printed.trim() === NOTHING_PRINTED ? "" : printed;
  const stderrBlock =
    rawOutput.match(/\nstderr \(tail\):\n([\s\S]*?)(?=\nstdout:\n|$)/)?.[1] ??
    "";
  const stderr = stderrBlock
    .split("\n")
    .map((line) => line.replace(/^\| ?/, ""))
    .join("\n");
  const shown = exitCode !== 0 && stderr.trim() !== "" ? stderr : stdout;
  return {
    kind: "codeResult",
    exitCode,
    output: truncateText(shown.trim(), 1500),
  };
}

export function domainFromURL(value: string): string | undefined {
  const href = externalHTTPURL(value);
  if (href === undefined) return undefined;
  try {
    return new URL(href).hostname.replace(/^www\./, "");
  } catch {
    return undefined;
  }
}

// faviconURL routes a row's page url through the backend favicon proxy — the same
// endpoint SourceFavicon uses for citations. It replaces a direct browser call to
// Google's favicon service, which leaked every visited domain to a third party from
// the user's browser and answered 200 with an invisible black-on-transparent
// placeholder for sites it had no icon for. The proxy resolves the site's own icon
// first, screens that placeholder out, and caches the answer on disk; it needs the
// full page url (it 400s without an http/https scheme and a host), so this passes
// externalHTTPURL's normalised href rather than the bare domain.
export function faviconURL(value: string): string | undefined {
  const href = externalHTTPURL(value);
  return href === undefined
    ? undefined
    : `/api/favicon?u=${encodeURIComponent(href)}`;
}

export function externalHTTPURL(value: string): string | undefined {
  const trimmed = value.trim();
  if (
    trimmed === "" ||
    trimmed.startsWith("?") ||
    trimmed.startsWith("#") ||
    (trimmed.startsWith("/") && !trimmed.startsWith("//"))
  ) {
    return undefined;
  }

  let candidate = trimmed;
  if (trimmed.startsWith("//")) {
    candidate = `https:${trimmed}`;
  } else if (looksLikeDomainURL(trimmed)) {
    candidate = `https://${trimmed}`;
  } else if (!/^[a-z][a-z0-9+.-]*:/i.test(trimmed)) {
    return undefined;
  }

  try {
    const url = new URL(candidate);
    return url.protocol === "http:" || url.protocol === "https:"
      ? url.toString()
      : undefined;
  } catch {
    return undefined;
  }
}

function isSearchTool(name: string): boolean {
  return /search|tavily|web/i.test(name);
}

function isDocsTool(name: string): boolean {
  return /context7|library|docs/i.test(name);
}

function isBrowserTool(name: string): boolean {
  return /browser|obscura/i.test(name);
}

function isFetchTool(name: string): boolean {
  return /fetch|crawl/i.test(name);
}

function generatedToolLabel(name: string, file?: string): string | undefined {
  const normalized = name.toLowerCase();
  const extension = file?.match(/\.([a-z0-9]+)\s*$/i)?.[1]?.toLowerCase();
  if (normalized === "generate_image" || normalized.includes("image"))
    return i18n.t("activityTrace.trace.gen.image");
  if (normalized.includes("pdf") || extension === "pdf")
    return i18n.t("activityTrace.trace.gen.pdf");
  if (normalized.includes("docx") || extension === "docx")
    return i18n.t("activityTrace.trace.gen.document");
  if (normalized.includes("xlsx") || extension === "xlsx")
    return i18n.t("activityTrace.trace.gen.spreadsheet");
  if (
    normalized.includes("pptx") ||
    normalized.includes("presentation") ||
    extension === "pptx"
  )
    return i18n.t("activityTrace.trace.gen.presentation");
  // Every tool of the document server makes a file (docs/docgen.md);
  // create_text_file and the like from before it are loom's own names.
  if (
    splitExposedName(name).server === DOCUMENT_SERVER ||
    /^(create|generate|render|export)_/i.test(name)
  )
    return i18n.t("activityTrace.trace.gen.file");
  return undefined;
}

// DOCUMENT_SERVER is the document tools' MCP server (docs/docgen.md).
const DOCUMENT_SERVER = "docgen";

function looksLikeDomainURL(value: string): boolean {
  return /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+(?:[/:?#]|$)/i.test(
    value,
  );
}

// splitExposedName mirrors the backend's SplitExposedToolName: an MCP tool is
// "<server>__<tool>" with both parts non-empty; anything else is loom's own.
function splitExposedName(name: string): { server: string; tool: string } {
  const at = name.indexOf("__");
  if (at <= 0 || at + 2 >= name.length) return { server: "", tool: name };
  return { server: name.slice(0, at), tool: name.slice(at + 2) };
}

// readableToolName describes an untitled tool by its own name, without the
// server prefix the source label already shows: "peeq__get_video" reads
// "Get video", "context7__resolve-library-id" "Resolve library id".
function readableToolName(name: string): string {
  return capitalizeFirst(
    splitExposedName(name).tool.replace(/[_-]+/g, " ").trim(),
  );
}

// The memory tools take their action as an argument; while it is still
// streaming in, or is one the tool refuses, the call claims no action. The
// one-per-action names are traces stored before the tools were merged.
function memoryToolLabel(
  name: string,
  action: string | undefined,
): string | undefined {
  if (name === "user_directives" || name === "user_facts") {
    switch (action?.trim().toLowerCase()) {
      case "add":
        return i18n.t("activityTrace.trace.savingMemory");
      case "update":
        return i18n.t("activityTrace.trace.updatingMemory");
      case "remove":
      case "forget":
        return i18n.t("activityTrace.trace.forgettingMemory");
    }
    return i18n.t("activityTrace.trace.changingMemory");
  }
  switch (name) {
    case "remember_user_directive":
    case "remember_user_fact":
      return i18n.t("activityTrace.trace.savingMemory");
    case "update_user_directive":
    case "update_user_fact":
      return i18n.t("activityTrace.trace.updatingMemory");
    case "forget_user_directive":
    case "forget_user_fact":
      return i18n.t("activityTrace.trace.forgettingMemory");
  }
  return undefined;
}

// The idea tools: a lookup, and a proposal the user still has to click.
function ideaToolLabel(
  name: string,
  action: string | undefined,
): string | undefined {
  if (name === "ideas_lookup")
    return i18n.t("activityTrace.trace.lookingUpIdeas");
  if (name !== "idea_propose") return undefined;
  switch (action?.trim().toLowerCase()) {
    case "remove":
      return i18n.t("activityTrace.trace.proposingIdeaDelete");
    case "done":
      return i18n.t("activityTrace.trace.proposingIdeaDone");
  }
  return i18n.t("activityTrace.trace.proposingIdea");
}

// Built-in MCP servers and loom's own tools, by the name their label uses.
const KNOWN_TOOL_SOURCES: Record<string, string> = {
  search: "sources.tavily",
  // Traces stored before web search moved to the search server.
  tavily: "sources.tavily",
  fetch: "sources.fetch",
  obscura: "sources.browser",
  imagegen: "sources.imageGenerator",
  shop: "sources.shop",
  transit: "sources.transit",
  road_traffic: "sources.traffic",
  [DOCUMENT_SERVER]: "sources.files",
  run_python: "sources.python",
  conversation_search: "sources.conversations",
  read_thread: "sources.conversations",
  read_project_threads: "sources.projects",
  generate_image: "sources.imageGenerator",
  view_image: "sources.imageViewer",
  user_directives: "sources.memory",
  user_facts: "sources.memory",
  ideas_lookup: "sources.ideas",
  idea_propose: "sources.ideas",
  // Traces stored before the memory tools were merged.
  remember_user_directive: "sources.memory",
  update_user_directive: "sources.memory",
  forget_user_directive: "sources.memory",
  remember_user_fact: "sources.memory",
  update_user_fact: "sources.memory",
  forget_user_fact: "sources.memory",
};

// toolSourceLabel names the tool behind a trace step, so the user always sees
// which tool ran: the MCP server ("peeq", "Context7") or loom's own tool
// ("Python sandbox", "File generator").
export function toolSourceLabel(name: string): string {
  const { server } = splitExposedName(name);
  const key = KNOWN_TOOL_SOURCES[server] ?? KNOWN_TOOL_SOURCES[name];
  if (key !== undefined) return i18n.t(`activityTrace.${key}`);
  if (server !== "") return server;
  // Traces stored before the document tools moved to the docgen server.
  if (/^create_/.test(name)) return i18n.t("activityTrace.sources.files");
  return i18n.t("activityTrace.sources.loom");
}

// usingToolTitle says which source a call is using, by its label.
function usingToolTitle(name: string): string {
  const { server } = splitExposedName(name);
  if (server === "search" || server === "tavily") {
    return i18n.t("activityTrace.trace.usingWebSearch");
  }
  return i18n.t("activityTrace.trace.usingTool", {
    source: toolSourceLabel(name),
  });
}

function summarizeReasoning(events: ActivityTraceEvent[]): string {
  const content = events
    .filter((event) => event.type === "reasoning")
    .map((event) => event.content)
    .join(" ")
    .replace(/\s+/g, " ")
    .trim();
  if (content === "") return i18n.t("activityTrace.trace.activityComplete");
  const firstSentence = content.match(/^[^.!?]+[.!?]?/)?.[0] ?? content;
  const summary = stripReasoningLeadIn(firstSentence)
    .replace(/[.!?]+$/, "")
    .replace(/\s+before\s+(?:answering|responding)$/i, "")
    .trim();
  if (summary === "") return i18n.t("activityTrace.trace.activityComplete");
  return truncateText(summary.charAt(0).toUpperCase() + summary.slice(1), 72);
}

function stripReasoningLeadIn(value: string): string {
  return value
    .replace(/^(?:i|we)\s+should\s+compare\s+/i, "compared ")
    .replace(
      /^(?:i|we)\s+(?:should|need to|will|can|must|am going to|'ll)\s+/i,
      "",
    )
    .replace(/^let(?:'s| us)\s+/i, "")
    .replace(/^thinking through\s+/i, "")
    .replace(/^checking\s+/i, "checked ");
}

// Uppercase the first character so a verbatim tool query (which the model
// emits in lowercase) reads as a tidy line in the trace, leaving the rest as-is.
function capitalizeFirst(value: string): string {
  const trimmed = value.trimStart();
  if (trimmed === "") return value;
  return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
}

function stringValue(
  record: Record<string, unknown>,
  keys: string[],
): string | undefined {
  for (const key of keys) {
    const value = record[key];
    if (typeof value === "string" && value.trim() !== "") return value;
  }
  return undefined;
}

// Lenient — we are labeling a tool call, not validating input. Matches dotted
// IPv4 and colon-grouped IPv6 (including "::" shorthand).
const IP_PATTERN =
  /^(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7})$/i;

function ipAddressValue(record: Record<string, unknown>): string | undefined {
  const preferred = stringValue(record, ["ip", "address", "query", "q"]);
  if (preferred !== undefined && IP_PATTERN.test(preferred.trim()))
    return preferred.trim();
  for (const value of Object.values(record)) {
    if (typeof value === "string" && IP_PATTERN.test(value.trim()))
      return value.trim();
  }
  return undefined;
}

function parseJSONRecord(value: string): Record<string, unknown> {
  const parsed = parseJSONValue(value);
  return parsed !== null && typeof parsed === "object" && !Array.isArray(parsed)
    ? (parsed as Record<string, unknown>)
    : {};
}

function parseJSONValue(value: string): unknown {
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}

function extractSearchResults(value: unknown): SearchResultPreview[] {
  const candidates = Array.isArray(value)
    ? value
    : value !== null &&
        typeof value === "object" &&
        Array.isArray((value as { results?: unknown }).results)
      ? (value as { results: unknown[] }).results
      : [];
  return candidates.flatMap((item) => {
    if (item === null || typeof item !== "object") return [];
    const record = item as Record<string, unknown>;
    const title = typeof record.title === "string" ? record.title : undefined;
    const url =
      typeof record.url === "string"
        ? record.url
        : typeof record.href === "string"
          ? record.href
          : undefined;
    if (title === undefined && url === undefined) return [];
    const snippet =
      typeof record.snippet === "string"
        ? record.snippet
        : typeof record.content === "string"
          ? record.content
          : undefined;
    return [
      {
        title:
          title === undefined
            ? (url ?? "Result")
            : stripSearchResultMarkdown(title),
        url,
        domain: url !== undefined ? domainFromURL(url) : undefined,
        snippet:
          snippet === undefined
            ? undefined
            : stripSearchResultMarkdown(snippet),
      },
    ];
  });
}

function truncateText(value: string, maxLength: number): string {
  return value.length > maxLength ? `${value.slice(0, maxLength)}...` : value;
}

function stripSearchResultMarkdown(value: string): string {
  return value
    .replace(/^\s{0,3}#{1,6}\s+/gm, "")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[*_`~]+/g, "")
    .replace(/\s+/g, " ")
    .trim();
}
