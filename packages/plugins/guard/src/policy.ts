import type { ApprovalMode } from "@pi-nest/shared";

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

export interface ApprovalPolicy {
  mode: ApprovalMode;
  allow: readonly GuardAction[];
}

export function isGuardAction(value: string): value is GuardAction {
  return (GUARD_ACTIONS as readonly string[]).includes(value);
}
