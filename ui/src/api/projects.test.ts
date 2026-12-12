import { afterEach, describe, expect, test, vi } from "vitest";
import {
  archiveProject,
  createProject,
  deleteProject,
  editProjectMemory,
  getProjectMemory,
  listProjects,
  setProjectStarred,
  unarchiveProject,
  updateProject,
} from "./projects";

afterEach(() => {
  vi.unstubAllGlobals();
});

const project = {
  id: "p1",
  name: "Roadmap",
  description: "Planning",
  starred: false,
  archived: false,
  createdAt: "2026-06-01T00:00:00Z",
  updatedAt: "2026-06-01T00:00:00Z",
};

const memory = {
  content: "remembered things",
  updatedAt: "2026-06-01T00:00:00Z",
};

function stubFetch(response: unknown) {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

test("listProjects sends archived when specified", async () => {
  const fetchMock = stubFetch(Response.json([project]));

  await expect(listProjects(true)).resolves.toEqual([project]);
  expect(fetchMock).toHaveBeenCalledWith("/api/projects?archived=true");
});

test("createProject posts the project payload", async () => {
  const fetchMock = stubFetch(Response.json(project));

  await expect(
    createProject({ name: "Roadmap", description: "Planning" }),
  ).resolves.toEqual(project);
  expect(fetchMock).toHaveBeenCalledWith("/api/projects", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name: "Roadmap", description: "Planning" }),
  });
});

test("updateProject patches the project and encodes the id", async () => {
  const fetchMock = stubFetch(Response.json(project));

  await expect(updateProject("p 1/x", { name: "Renamed" })).resolves.toEqual(
    project,
  );
  expect(fetchMock).toHaveBeenCalledWith("/api/projects/p%201%2Fx", {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name: "Renamed" }),
  });
});

test("setProjectStarred posts to the star endpoint", async () => {
  const fetchMock = stubFetch(Response.json({ ...project, starred: true }));

  await setProjectStarred("p1", true);
  expect(fetchMock).toHaveBeenCalledWith("/api/projects/p1/star", {
    method: "POST",
  });
});

test.each([
  [archiveProject, "archive"],
  [unarchiveProject, "unarchive"],
] as const)("%o posts to /%s", async (call, action) => {
  const fetchMock = stubFetch(new Response(null, { status: 204 }));

  await expect(call("p1")).resolves.toBeUndefined();
  expect(fetchMock).toHaveBeenCalledWith(`/api/projects/p1/${action}`, {
    method: "POST",
  });
});

describe("deleteProject", () => {
  test("deletes and resolves with no body", async () => {
    const fetchMock = stubFetch(new Response(null, { status: 204 }));

    await expect(deleteProject("p1")).resolves.toBeUndefined();
    expect(fetchMock).toHaveBeenCalledWith("/api/projects/p1", {
      method: "DELETE",
    });
  });

  test("throws on a non-ok response", async () => {
    stubFetch(new Response("", { status: 409 }));

    await expect(deleteProject("p1")).rejects.toThrow(
      "failed to delete project",
    );
  });
});

describe("project memory", () => {
  test("getProjectMemory reads the memory endpoint", async () => {
    const fetchMock = stubFetch(Response.json(memory));

    await expect(getProjectMemory("p1")).resolves.toEqual(memory);
    expect(fetchMock).toHaveBeenCalledWith("/api/projects/p1/memory");
  });

  test("editProjectMemory sends the instruction", async () => {
    const fetchMock = stubFetch(Response.json(memory));

    await expect(
      editProjectMemory("p1", "forget the launch date"),
    ).resolves.toEqual(memory);
    expect(fetchMock).toHaveBeenCalledWith("/api/projects/p1/memory:edit", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ instruction: "forget the launch date" }),
    });
  });
});
