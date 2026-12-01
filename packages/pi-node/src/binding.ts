import type { MemoryProvider } from "@pi-nest/shared";
import { readGitInfo, type GitInfo } from "./project-resolver.js";

/**
 * The live binding of one session: where it runs, which project it belongs to,
 * and who reads with it. A session starts unattached and may promote once, so
 * the holder is the single mutable truth the host re-reads — plugins capture
 * nothing, they ask the holder through their context accessors.
 */
export class SessionBinding {
  cwd: string;
  projectId: string | null;
  git: GitInfo;
  title: string | null;
  /** True once the session left its unattached start. */
  bound: boolean;

  constructor(input: {
    cwd: string;
    projectId: string | null;
    git: GitInfo;
    title?: string | null;
    bound?: boolean;
  }) {
    this.cwd = input.cwd;
    this.projectId = input.projectId;
    this.git = input.git;
    this.title = input.title ?? null;
    this.bound = input.bound ?? false;
  }
}

/**
 * The per-session view the plugin context exposes. Every getter resolves
 * against the holder at call time, so a promotion mid-turn is visible to the
 * next read without re-composing the session.
 */
export class SessionBindingHandle {
  constructor(private readonly binding: SessionBinding) {}

  get cwd(): string {
    return this.binding.cwd;
  }

  get project_id(): string | null {
    return this.binding.projectId;
  }

  get git_head(): string | null {
    return this.binding.git.head;
  }

  get title(): string | null {
    return this.binding.title;
  }

  get bound(): boolean {
    return this.binding.bound;
  }
}

/**
 * Builds the memory provider a session should read through right now. The host
 * supplies a factory instead of a fixed provider so a promotion switches the
 * project scope on the next `memory_search`.
 */
export type MemoryProviderFor = (
  projectId: string | null,
) => MemoryProvider;

export async function readBindingGit(cwd: string): Promise<GitInfo> {
  return readGitInfo(cwd);
}
