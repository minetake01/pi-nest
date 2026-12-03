import { type GitInfo } from "./project-resolver.js";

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
