import { execFile } from "node:child_process";
import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { basename, dirname, join } from "node:path";
import { tmpdir } from "node:os";
import { promisify } from "node:util";
import {
  HubClientError,
  normalizeGitRemoteUrl,
  type HubProjectStore,
  type NodeProject,
  type Project,
} from "@pi-nest/shared";

const execFileAsync = promisify(execFile);

export interface GitInfo {
  head: string | null;
  branch: string | null;
  remote: string | null;
}

export interface ResolvedProject {
  projectId: string | null;
  projectName: string | null;
  git: GitInfo;
}

interface ProjectMapEntry {
  project_id: string;
  local_path: string;
}

interface ProjectMapFile {
  version: 1;
  paths: Record<string, ProjectMapEntry>;
}

export function normalizeLocalPath(value: string): string {
  return value.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

export function isEphemeralPath(cwd: string, extra: readonly string[]): boolean {
  const normalized = normalizeLocalPath(cwd);
  const roots = [tmpdir(), ...extra].map(normalizeLocalPath);
  return roots.some(
    (root) => normalized === root || normalized.startsWith(`${root}/`),
  );
}

async function git(cwd: string, args: string[]): Promise<string | null> {
  try {
    const result = await execFileAsync("git", ["-C", cwd, ...args], {
      timeout: 10_000,
      windowsHide: true,
    });
    const value = result.stdout.trim();
    return value.length === 0 ? null : value;
  } catch {
    return null;
  }
}

export async function readGitInfo(cwd: string): Promise<GitInfo> {
  const topLevel = await git(cwd, ["rev-parse", "--show-toplevel"]);
  if (topLevel === null) {
    return { head: null, branch: null, remote: null };
  }
  const [head, branch, remote] = await Promise.all([
    git(topLevel, ["rev-parse", "HEAD"]),
    git(topLevel, ["symbolic-ref", "--short", "HEAD"]),
    git(topLevel, ["remote", "get-url", "origin"]),
  ]);
  return { head, branch, remote };
}

function projectNameForRemote(remote: string): string {
  try {
    const normalized = normalizeGitRemoteUrl(remote);
    const path = new URL(normalized).pathname.split("/").filter(Boolean);
    return path[path.length - 1] ?? "project";
  } catch {
    return "project";
  }
}

export interface ProjectResolverOptions {
  client: HubProjectStore;
  mapPath: string;
  ephemeralPaths?: readonly string[];
  treatTmpAsEphemeral?: boolean;
}

/** The narrow read/write surface `SessionRuntime` needs from a resolver. */
export interface ProjectResolverLike {
  resolve(cwd: string): Promise<ResolvedProject>;
  projectForPath(cwd: string): Promise<string | null>;
  /** The project a normalized git remote alias belongs to, or null. */
  projectForRemote(remote: string): Promise<string | null>;
  remember(cwd: string, projectId: string): Promise<void>;
}

/**
 * Project identity resolution: git remote alias, then a node-local path map,
 * then a new project. A remote added after the fact is attached to the existing
 * project instead of splitting its history.
 */
export class ProjectResolver implements ProjectResolverLike {
  private readonly client: HubProjectStore;
  private readonly mapPath: string;
  private readonly ephemeralPaths: readonly string[];
  private readonly treatTmpAsEphemeral: boolean;
  private map: ProjectMapFile | null = null;

  constructor(options: ProjectResolverOptions) {
    this.client = options.client;
    this.mapPath = options.mapPath;
    this.ephemeralPaths = options.ephemeralPaths ?? [];
    this.treatTmpAsEphemeral = options.treatTmpAsEphemeral ?? true;
  }

  async resolve(cwd: string): Promise<ResolvedProject> {
    const gitInfo = await readGitInfo(cwd);
    if (
      this.treatTmpAsEphemeral &&
      isEphemeralPath(cwd, this.ephemeralPaths)
    ) {
      return { projectId: null, projectName: null, git: gitInfo };
    }

    const map = await this.loadMap();
    const key = normalizeLocalPath(cwd);
    const mappedEntry = map.paths[key] ?? null;
    const mapped = mappedEntry?.project_id ?? null;

    if (gitInfo.remote === null) {
      if (mapped !== null) {
        return { projectId: mapped, projectName: null, git: gitInfo };
      }
      const name = basename(cwd) || "workspace";
      const project = await this.client.createProject({ name });
      map.paths[key] = {
        project_id: project.project_id,
        local_path: cwd,
      };
      await this.saveMap(map);
      return { projectId: project.project_id, projectName: name, git: gitInfo };
    }

    const alias = normalizeGitRemoteUrl(gitInfo.remote);
    const byAlias = await this.client.findProjectByAlias(alias);

    if (mapped !== null) {
      if (byAlias === null) {
        await this.client.addProjectAlias(mapped, alias);
        return { projectId: mapped, projectName: null, git: gitInfo };
      }
      if (byAlias.project_id !== mapped) {
        throw new Error(
          `Git remote ${alias} already belongs to project ${byAlias.project_id}, not mapped project ${mapped}`,
        );
      }
      return { projectId: mapped, projectName: null, git: gitInfo };
    }

    if (byAlias !== null) {
      map.paths[key] = {
        project_id: byAlias.project_id,
        local_path: cwd,
      };
      await this.saveMap(map);
      return { projectId: byAlias.project_id, projectName: byAlias.name, git: gitInfo };
    }

    const name = projectNameForRemote(gitInfo.remote);
    let project: Project;
    try {
      project = await this.client.createProject({ name, aliases: [alias] });
    } catch (error) {
      if (!(error instanceof HubClientError) || error.status !== 409) {
        throw error;
      }
      const raced = await this.client.findProjectByAlias(alias);
      if (raced === null) {
        throw error;
      }
      project = raced;
    }
    map.paths[key] = {
      project_id: project.project_id,
      local_path: cwd,
    };
    await this.saveMap(map);
    return { projectId: project.project_id, projectName: project.name, git: gitInfo };
  }

  async knownProjects(): Promise<NodeProject[]> {
    const map = await this.loadMap();
    return Object.values(map.paths).map((entry) => ({
      project_id: entry.project_id,
      local_path: entry.local_path,
    }));
  }

  async projectForPath(cwd: string): Promise<string | null> {
    const map = await this.loadMap();
    return map.paths[normalizeLocalPath(cwd)]?.project_id ?? null;
  }

  async projectForRemote(remote: string): Promise<string | null> {
    const alias = normalizeGitRemoteUrl(remote);
    const project = await this.client.findProjectByAlias(alias);
    return project?.project_id ?? null;
  }

  async remember(cwd: string, projectId: string): Promise<void> {
    const map = await this.loadMap();
    map.paths[normalizeLocalPath(cwd)] = {
      project_id: projectId,
      local_path: cwd,
    };
    await this.saveMap(map);
  }

  private async loadMap(): Promise<ProjectMapFile> {
    if (this.map !== null) {
      return this.map;
    }
    try {
      const raw = await readFile(this.mapPath, "utf8");
      const parsed = JSON.parse(raw) as ProjectMapFile;
      this.map =
        parsed.version === 1 && typeof parsed.paths === "object"
          ? parsed
          : { version: 1, paths: {} };
    } catch {
      this.map = { version: 1, paths: {} };
    }
    return this.map;
  }

  private async saveMap(map: ProjectMapFile): Promise<void> {
    await mkdir(dirname(this.mapPath), { recursive: true });
    const temp = join(
      dirname(this.mapPath),
      `${basename(this.mapPath)}.${process.pid}.tmp`,
    );
    await writeFile(temp, JSON.stringify(map, null, 2), "utf8");
    await rename(temp, this.mapPath);
    this.map = map;
  }
}
