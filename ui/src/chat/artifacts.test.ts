import { describe, expect, test } from "vitest";
import {
  downloadableResponse,
  fileTypeLabel,
  markdownToPlainText,
  markdownToSpeech,
  pendingFencedArtifact,
} from "./artifacts";

describe("streamed downloadable artifacts", () => {
  const largeContent = "a".repeat(64 * 1024 + 1);
  const largeData = "a".repeat(16 * 1024 + 1);

  test("detects pending pdf fences and counts received bytes", () => {
    expect(pendingFencedArtifact(`\`\`\`pdf\n${"a".repeat(1536)}`)).toEqual({
      label: "PDF",
      before: "",
      receivedBytes: 1536,
    });
  });

  test.each([
    ["md", "MD", largeContent],
    ["json", "JSON", largeData],
  ])(
    "detects pending %s fences only after the inline threshold",
    (language, label, content) => {
      expect(pendingFencedArtifact(`\`\`\`${language}\n${content}`)).toEqual({
        label,
        before: "",
        receivedBytes: content.length,
      });
      expect(
        pendingFencedArtifact(`\`\`\`${language}\nsmall content`),
      ).toBeNull();
    },
  );

  test("types completed svg fences as image/svg+xml so they render in an <img>", () => {
    const embedded = downloadableResponse(
      '```svg\n<svg viewBox="0 0 10 10"></svg>\n```',
    );

    expect(embedded?.artifact).toMatchObject({
      extension: "svg",
      label: "SVG",
      mimeType: "image/svg+xml;charset=utf-8",
      content: '<svg viewBox="0 0 10 10"></svg>',
    });
  });

  test.each([
    ["yml", "yaml", "YAML", "application/yaml;charset=utf-8", largeContent],
    ["csv", "csv", "CSV", "text/csv;charset=utf-8", largeData],
  ])(
    "turns large completed %s fences into downloadable responses, small ones stay inline",
    (language, extension, label, mimeType, content) => {
      expect(
        downloadableResponse(`\`\`\`${language}\n${content}\n\`\`\``)?.artifact,
      ).toMatchObject({ extension, label, mimeType, content });
      expect(
        downloadableResponse(`\`\`\`${language}\nsmall content\n\`\`\``),
      ).toBeNull();
    },
  );

  test("keeps completed html fences downloadable regardless of size", () => {
    expect(
      downloadableResponse("```html\n<p>hi</p>\n```")?.artifact,
    ).toMatchObject({
      extension: "html",
      label: "HTML",
    });
  });
});

describe("fileTypeLabel", () => {
  test("derives the type label from the extension, null without one", () => {
    expect(fileTypeLabel("archive.name.with.dots.json")).toBe("JSON");
    expect(fileTypeLabel("README")).toBeNull();
    expect(fileTypeLabel("weird.extension-too-long")).toBeNull();
  });
});

describe("an answer holding a diagram", () => {
  const answer =
    'The flow:\n\n```mermaid\nflowchart TD\n  a["Start"] --> b["End"]\n```\n\nThat is **all**.';

  test("copies with the diagram's source", () => {
    expect(markdownToPlainText(answer)).toContain('a["Start"] --> b["End"]');
  });

  test("is read aloud without the diagram", () => {
    expect(markdownToSpeech(answer)).toBe("The flow:\n\nThat is all.");
  });

  test("reads every other code block aloud as before", () => {
    const code = "Run:\n\n```sh\nmake check\n```";
    expect(markdownToSpeech(code)).toBe(markdownToPlainText(code));
  });

  test("drops each diagram up to its own closing fence, keeping the prose between", () => {
    expect(
      markdownToSpeech(
        "A\n\n```mermaid\nflowchart TD\n```\n\nMiddle\n\n```mermaid\nmindmap\n```\n\nB",
      ),
    ).toBe("A\n\nMiddle\n\nB");
  });
});
