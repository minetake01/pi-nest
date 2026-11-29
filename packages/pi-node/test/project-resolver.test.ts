import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { afterEach, describe, expect, it } from "vitest";
import {
  HubClientError,
  normalizeGitRemoteUrl,
  type CreateProjectInput,
  type HubProjectStore,
  type Project,
} from "@pi-nest/shared";
import { ProjectResolver, readGitInfo } from "../src/project-resolver.js";

const execFileAsync = promisify(execFile);

async function git(cwd: string, ...args: string[]): Promise<void> {
  await execFileAsync("git", ["-C", cwd, ...args], { windowsHide: true });
}

class FakeProjectStore implements HubProjectStore {
  readonly projects = new Map<string, Project>();
  readonly aliases = new Map<string, string>();
  private next = 1;

  async findProjectByAlias(alias: string): Promise<Project | null> {
    const id = this.aliases.get(normalizeGitRemoteUrl(alias));
    return id === undefined ? null : (this.projects.get(id) ?? null);
  }

  async createProject(input: CreateProjectInput): Promise<Project> {
    const project: Project = {
      project_id: `p${this.next}`,
      name: input.name,
      aliases: (input.aliases ?? []).map(normalizeGitRemoteUrl),
      created_at: "2026-01-01T00:00:00.000Z",
    };
    this.next += 1;
    this.projects.set(project.project_id, project);
    for (const alias of project.aliases) {
      this.aliases.set(alias, project.project_id);
    }
    return project;
  }

  async addProjectAlias(projectId: string, alias: string): Promise<Project> {
    const project = this.projects.get(projectId);
    if (project === undefined) {
      throw new HubClientError("missing project", { status: 404 });
    }
    const normalized = normalizeGitRemoteUrl(alias);
    project.aliases.push(normalized);
    this.aliases.set(normalized, projectId);
    return project;
  }

  async listProjects(): Promise<Project[]> {
    return [...this.projects.values()];
  }
}

const directories: string[] = [];

async function tempRepo(): Promise<string> {
  const directory = await mkdtemp(join(tmpdir(), "pi-nest-node-"));
  directories.push(directory);
  return directory;
}

afterEach(async () => {
  await Promise.all(
    directories.splice(0).map((directory) =>
      rm(directory, { recursive: true, force: true }),
    ),
  );
});

describe("ProjectResolver", () => {
  it("creates and remembers a project for a non-git workspace", async () => {
    const directory = await tempRepo();
    const store = new FakeProjectStore();
    const mapPath = join(directory, "projects.json");
    const resolver = new ProjectResolver({
      client: store,
      mapPath,
      treatTmpAsEphemeral: false,
    });

    const first = await resolver.resolve(directory);
    expect(first.projectId).toBe("p1");
    const second = await resolver.resolve(directory);
    expect(second.projectId).toBe("p1");

    const map = JSON.parse(await readFile(mapPath, "utf8")) as {
      paths: Record<string, { local_path: string }>;
    };
    expect(Object.values(map.paths)[0]?.local_path).toBe(directory);
  });

  it("resolves a git remote and attaches a later remote to the mapped project", async () => {
    const directory = await tempRepo();
    await git(directory, "init");
    const store = new FakeProjectStore();
    const resolver = new ProjectResolver({
      client: store,
      mapPath: join(directory, "state", "projects.json"),
      treatTmpAsEphemeral: false,
    });

    const local = await resolver.resolve(directory);
    expect(local.projectId).toBe("p1");

    await git(
      directory,
      "remote",
      "add",
      "origin",
      "https://github.com/example/repo.git",
    );
    const withRemote = await resolver.resolve(directory);
    expect(withRemote.projectId).toBe("p1");
    expect(store.projects.get("p1")?.aliases).toEqual([
      "https://github.com/example/repo",
    ]);
  });

  it("adopts the existing project for an already known remote", async () => {
    const directory = await tempRepo();
    await git(directory, "init");
    await git(
      directory,
      "remote",
      "add",
      "origin",
      "https://github.com/example/repo.git",
    );
    const store = new FakeProjectStore();
    const existing = await store.createProject({
      name: "repo",
      aliases: ["https://github.com/example/repo.git"],
    });
    const resolver = new ProjectResolver({
      client: store,
      mapPath: join(directory, "state", "projects.json"),
      treatTmpAsEphemeral: false,
    });

    const resolved = await resolver.resolve(directory);
    expect(resolved.projectId).toBe(existing.project_id);
    const info = await readGitInfo(directory);
    expect(info.remote).toBe("https://github.com/example/repo.git");
  });
});
