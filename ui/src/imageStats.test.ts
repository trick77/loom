// @vitest-environment node
import { expect, test } from "vitest";
import { buildImageStats } from "./chat/artifacts";
import type { Artifact } from "./api";

function artifact(extra: Partial<Artifact>): Artifact {
  return {
    id: "a1",
    displayFilename: "image.png",
    mimeType: "image/png",
    sizeBytes: 1024,
    downloadUrl: "/api/artifacts/a1/download",
    ...extra,
  };
}

test("buildImageStats joins model, resolution and duration", () => {
  const line = buildImageStats(
    artifact({
      model: "fal-ai/flux-2-pro",
      width: 1024,
      height: 1024,
      durationMs: 4200,
    }),
  );
  expect(line).toBe("fal-ai/flux-2-pro · 1024×1024 · 4s");
});

test("buildImageStats omits missing or zero segments", () => {
  expect(buildImageStats(artifact({ width: 512, height: 0 }))).toBeNull();
});
