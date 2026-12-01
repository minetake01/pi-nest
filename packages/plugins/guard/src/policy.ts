/**
 * Release actions that the guard understands. The identifiers are part of the
 * operator-facing allowlist, so they are stable and descriptive.
 */
export const GUARD_ACTIONS = [
  "git.push",
  "npm.publish",
  "pnpm.publish",
  "yarn.publish",
  "bun.publish",
  "gh.pr.create",
  "gh.release.create",
] as const;

export type GuardAction = (typeof GUARD_ACTIONS)[number];

export { GUARD_MODES, type GuardMode } from "@pi-nest/shared";

import type { GuardMode } from "@pi-nest/shared";

export interface GuardPolicy {
  mode: GuardMode;
  /** Actions this node is allowed to perform without a human gate. */
  allow: readonly GuardAction[];
}

export function isGuardAction(value: string): value is GuardAction {
  return (GUARD_ACTIONS as readonly string[]).includes(value);
}
