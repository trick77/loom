import { describe, expect, test } from "vitest";

import type { Artifact, ContentBlock, Message } from "../api";
import {
  appendArtifactBlock,
  appendReasoningDeltaBlock,
  appendTextDelta,
  applyReasoningTitleBlock,
  arrangeBlocks,
  blocksFromLegacyMessage,
  graftStreamedBlocks,
  messageBlocks,
  upsertToolCallBlock,
  upsertToolResultBlock,
  withNormalizedBlocks,
} from "./contentBlocks";

const artifact: Artifact = {
  id: "art-1",
  displayFilename: "chart.png",
  mimeType: "image/png",
  sizeBytes: 1024,
  downloadUrl: "/api/artifacts/art-1/download",
};

function baseMessage(overrides: Partial<Message>): Message {
  return {
    id: "m1",
    threadId: "t1",
    role: "assistant",
    content: "",
    createdAt: "2026-06-19T00:00:00Z",
    ...overrides,
  };
}

describe("arrangeBlocks", () => {
  const arranged = (blocks: ContentBlock[], streaming = false) =>
    arrangeBlocks(blocks, streaming).map((item) => item.block);
  const hr: Artifact = {
    ...artifact,
    id: "art-hr",
    displayFilename: "hr_profile_7.png",
  };
  const splits: Artifact = {
    ...artifact,
    id: "art-sp",
    displayFilename: "split_variation_7.png",
  };

  test("moves charts drawn before the answer below it, in their order", () => {
    const second: Artifact = { ...artifact, id: "art-2" };
    const blocks: ContentBlock[] = [
      { type: "trace", events: [] },
      { type: "artifact", artifact },
      { type: "artifact", artifact: second },
      { type: "text", content: "The answer." },
    ];
    expect(arranged(blocks)).toEqual([
      { type: "trace", events: [] },
      { type: "text", content: "The answer." },
      { type: "artifact", artifact },
      { type: "artifact", artifact: second },
    ]);
  });

  test("keeps a generated image where it arrived", () => {
    const picture: Artifact = { ...artifact, id: "img", model: "m1" };
    const blocks: ContentBlock[] = [
      { type: "artifact", artifact: picture },
      { type: "text", content: "Here it is." },
    ];
    expect(arranged(blocks)).toEqual(blocks);
  });

  test("places each chart where the answer's line names it", () => {
    const blocks: ContentBlock[] = [
      { type: "artifact", artifact: hr },
      { type: "artifact", artifact: splits },
      {
        type: "text",
        content:
          "As the heart rate shows:\n\n![Heart rate](hr_profile_7.png)\n\nThe splits:\n![Splits](<split_variation_7.png>)\nDone.",
      },
    ];
    expect(arranged(blocks)).toEqual([
      { type: "text", content: "As the heart rate shows:" },
      { type: "artifact", artifact: hr },
      { type: "text", content: "The splits:" },
      { type: "artifact", artifact: splits },
      { type: "text", content: "Done." },
    ]);
  });

  test("while streaming, hides a placement line still being written", () => {
    const text = (content: string): ContentBlock[] => [
      { type: "artifact", artifact: hr },
      { type: "text", content },
    ];
    for (const partial of ["![Hea", "![HR (bpm)](hr_pro"]) {
      expect(arranged(text(`Look:\n\n${partial}`), true)).toEqual([
        { type: "text", content: "Look:" },
        { type: "artifact", artifact: hr },
      ]);
    }
    // A sentence's own "!" is not a placement line in the making.
    expect(arranged(text("Great!"), true)[0]).toEqual({
      type: "text",
      content: "Great!",
    });
  });

  test("keys stay put when a placement line completes mid-stream", () => {
    const before = arrangeBlocks(
      [
        { type: "trace", events: [] },
        { type: "artifact", artifact: hr },
        { type: "text", content: "Look:\n\n![HR](hr_pro" },
      ],
      true,
    );
    const after = arrangeBlocks(
      [
        { type: "trace", events: [] },
        { type: "artifact", artifact: hr },
        { type: "text", content: "Look:\n\n![HR](hr_profile_7.png)\n\nMore" },
      ],
      true,
    );
    expect(before.map((item) => item.key)).toEqual(["0", "2", "a:art-hr"]);
    expect(after.map((item) => item.key)).toEqual([
      "0",
      "2",
      "a:art-hr",
      "2.1",
    ]);
    // The trace keeps its index in the stream: the live panel finds it.
    expect(after[0].index).toBe(0);
  });
});
describe("streaming reducer", () => {
  test("interleaves reasoning, prose, tool and artifact into chronological blocks", () => {
    let blocks: ContentBlock[] = [];
    blocks = appendReasoningDeltaBlock(blocks, "let me check");
    blocks = appendTextDelta(blocks, "Looking that up.");
    blocks = upsertToolCallBlock(blocks, {
      id: "c1",
      name: "search__web",
      arguments: '{"query":"x"}',
    });
    blocks = upsertToolResultBlock(blocks, {
      id: "c1",
      name: "search__web",
      content: "found it",
    });
    blocks = appendArtifactBlock(blocks, artifact);
    blocks = appendTextDelta(blocks, "Here is the result.");

    expect(blocks.map((block) => block.type)).toEqual([
      "trace",
      "text",
      "trace",
      "artifact",
      "text",
    ]);

    const firstTrace = blocks[0];
    const secondTrace = blocks[2];
    if (firstTrace.type !== "trace" || secondTrace.type !== "trace")
      throw new Error("expected trace blocks");
    expect(firstTrace.events).toHaveLength(1);
    expect(firstTrace.events[0]).toMatchObject({
      type: "reasoning",
      content: "let me check",
    });
    expect(secondTrace.events[0]).toMatchObject({
      type: "tool",
      id: "c1",
      status: "done",
    });

    expect(blocks[1]).toEqual({ type: "text", content: "Looking that up." });
    expect(blocks[4]).toEqual({ type: "text", content: "Here is the result." });
  });

  test("a reasoning title stamps the matching earlier trace block, not the trailing one", () => {
    let blocks: ContentBlock[] = [];
    blocks = appendReasoningDeltaBlock(blocks, "deliberating");
    blocks = appendTextDelta(blocks, "Answer streaming…");
    // The title arrives after prose has begun, so the trailing block is text.
    blocks = applyReasoningTitleBlock(
      blocks,
      "reasoning-1",
      "Deliberated the answer",
    );

    expect(blocks.map((block) => block.type)).toEqual(["trace", "text"]);
    const trace = blocks[0];
    if (trace.type !== "trace") throw new Error("expected trace block");
    expect(trace.events[0]).toMatchObject({
      type: "reasoning",
      title: "Deliberated the answer",
    });
  });
});

describe("blocksFromLegacyMessage", () => {
  test("synthesizes trace-then-text-then-artifacts in the prior on-screen order", () => {
    const message = baseMessage({
      content: "The answer.",
      activityTrace: [
        {
          id: "reasoning-1",
          type: "reasoning",
          content: "thought",
          status: "done",
        },
      ],
      artifacts: [artifact],
    });

    expect(blocksFromLegacyMessage(message).map((block) => block.type)).toEqual(
      ["trace", "text", "artifact"],
    );
  });

  test("messageBlocks normalises persisted trace blocks so tool events gain a computed summary", () => {
    // The renderer reads event.summary.kind, so an unnormalised event crashes.
    const message = baseMessage({ contentBlocks: [rawToolBlock()] });

    const blocks = messageBlocks(message);
    const trace = blocks[0];
    if (trace.type !== "trace") throw new Error("expected trace block");
    const event = trace.events[0];
    if (event.type !== "tool") throw new Error("expected tool event");
    expect(event.summary).toBeDefined();
    expect(event.summary.kind).toBe("search");
  });

  // Normalizing parses tool arguments and output, and hands the renderer new
  // objects. It happens once, where a message enters state; after that
  // messageBlocks must keep returning the very same blocks.
  test("a message normalized on entry keeps one block list across reads", () => {
    const message = withNormalizedBlocks(
      baseMessage({ contentBlocks: [rawToolBlock()] }),
    );

    const blocks = messageBlocks(message);
    expect(blocks).toBe(message.contentBlocks);
    expect(messageBlocks(message)).toBe(blocks);
    const trace = blocks[0];
    if (trace.type !== "trace") throw new Error("expected trace block");
    const event = trace.events[0];
    if (event.type !== "tool") throw new Error("expected tool event");
    expect(event.summary.kind).toBe("search");
  });
});

// The backend persists tool events raw: name and rawArguments, no summary.
function rawToolBlock(): ContentBlock {
  return {
    type: "trace",
    events: [
      {
        id: "c1",
        type: "tool",
        name: "search__web",
        status: "done",
        rawArguments: '{"query":"x"}',
      },
    ],
  } as unknown as ContentBlock;
}

describe("graftStreamedBlocks", () => {
  test("replaces the trailing partial text block with the authoritative final answer", () => {
    const streamed: ContentBlock[] = [
      {
        type: "trace",
        events: [
          {
            id: "reasoning-1",
            type: "reasoning",
            content: "x",
            status: "running",
          },
        ],
      },
      { type: "text", content: "Partial" },
    ];
    const message = baseMessage({ id: "m2", content: "Partial answer." });

    const grafted = graftStreamedBlocks(message, streamed);
    expect(grafted.contentBlocks?.map((block) => block.type)).toEqual([
      "trace",
      "text",
    ]);
    expect(grafted.contentBlocks?.[1]).toEqual({
      type: "text",
      content: "Partial answer.",
    });
    // The running reasoning event settles to done.
    const trace = grafted.contentBlocks?.[0];
    if (trace?.type !== "trace") throw new Error("expected trace block");
    expect(trace.events[0]).toMatchObject({ status: "done" });
  });

  test("leaves the message untouched when the backend already sent contentBlocks", () => {
    const persisted: ContentBlock[] = [{ type: "text", content: "backend" }];
    const message = baseMessage({
      id: "m2",
      content: "ignored",
      contentBlocks: persisted,
    });
    expect(
      graftStreamedBlocks(message, [{ type: "text", content: "streamed" }])
        .contentBlocks,
    ).toEqual(persisted);
  });
});
