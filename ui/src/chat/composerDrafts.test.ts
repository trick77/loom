// @vitest-environment node
import { expect, test } from "vitest";

import {
  clearDraft,
  composeContent,
  draftScopeKey,
  getDraft,
  restagedDrafts,
  restoreQueuedDrafts,
  setDraftPastedTexts,
  setDraftText,
  type ComposerDrafts,
} from "./composerDrafts";
import { createPastedText } from "./pastedText";

test("each surface owns its own scope; incognito wins over the route", () => {
  expect(draftScopeKey({ view: "thread", threadID: "t1" }, false)).toBe(
    "thread:t1",
  );
  expect(draftScopeKey({ view: "project", projectID: "p1" }, false)).toBe(
    "project:p1",
  );
  expect(draftScopeKey({ view: "thread", threadID: "t1" }, true)).toBe(
    "incognito",
  );
});

test("an unsent draft does not follow you to another thread", () => {
  const drafts = setDraftText({}, "thread:a", "half a question");

  expect(getDraft(drafts, "thread:a").text).toBe("half a question");
  expect(getDraft(drafts, "thread:b").text).toBe("");
  expect(getDraft(drafts, "new").text).toBe("");
});

test("clearing one scope leaves the others alone", () => {
  let drafts: ComposerDrafts = setDraftText({}, "thread:a", "keep me");
  drafts = setDraftText(drafts, "thread:b", "send me");
  drafts = clearDraft(drafts, "thread:b");

  expect(getDraft(drafts, "thread:a").text).toBe("keep me");
  expect(getDraft(drafts, "thread:b").text).toBe("");
});

test("emptied drafts are pruned rather than accumulating per thread visited", () => {
  let drafts = setDraftText({}, "thread:a", "typing");
  drafts = setDraftText(drafts, "thread:a", "");
  expect(Object.keys(drafts)).toEqual([]);

  // A scope that never held anything stays absent.
  expect(setDraftText(drafts, "thread:b", "")).toBe(drafts);
});

test("a draft with only pastes survives an empty textarea", () => {
  let drafts = setDraftPastedTexts({}, "thread:a", [
    createPastedText("pasted only"),
  ]);
  drafts = setDraftText(drafts, "thread:a", "");

  expect(getDraft(drafts, "thread:a").pastedTexts).toHaveLength(1);
});

test("content folds the trimmed draft together with its pastes", () => {
  expect(
    composeContent({
      text: "  look at this  ",
      pastedTexts: [createPastedText("first"), createPastedText("second")],
    }),
  ).toBe("look at this\n\nfirst\n\nsecond");

  expect(
    composeContent({ text: "   ", pastedTexts: [createPastedText("only")] }),
  ).toBe("only");

  expect(composeContent({ text: "", pastedTexts: [] })).toBe("");
});

test("restaging loads a sent message back into its scope", () => {
  const drafts: ComposerDrafts = {
    "thread:b": { text: "other", pastedTexts: [] },
  };

  const next = restagedDrafts(drafts, "thread:a", "again");

  expect(next).not.toBeNull();
  expect(getDraft(next!, "thread:a")).toEqual({
    text: "again",
    pastedTexts: [],
  });
  expect(getDraft(next!, "thread:b").text).toBe("other");
});

test("a handed-back passage keeps its outside mark even when it cannot be taken out of the text", () => {
  const next = restoreQueuedDrafts({}, "new", [
    {
      content: "about this, edited",
      pastedTexts: [
        { text: "page text", lineCount: 1, outside: true, ideaId: "i1" },
      ],
    },
  ]);
  expect(getDraft(next, "new").pastedTexts).toEqual([
    expect.objectContaining({ text: "page text", outside: true, ideaId: "i1" }),
  ]);
});

test("restaging turns pasted blocks back into chips", () => {
  const next = restagedDrafts({}, "thread:a", "see below", [
    { text: "first\nsecond", lineCount: 2 },
  ]);

  expect(getDraft(next!, "thread:a")).toEqual({
    text: "see below",
    pastedTexts: [
      { id: expect.any(String), text: "first\nsecond", lineCount: 2 },
    ],
  });
});
