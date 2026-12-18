import { type GitInfo } from "./project-resolver.js";

/**
 * The workspace of one session: where it runs and which project it belongs to.
 * A session belongs to one node, workspace and project for its whole life.
 */
export class SessionBinding {
  readonly cwd: string;
  readonly projectId: string | null;
  readonly git: GitInfo;

  constructor(input: {
    cwd: string;
    projectId: string | null;
    git: GitInfo;
  }) {
    this.cwd = input.cwd;
    this.projectId = input.projectId;
    this.git = input.git;
  }
}
