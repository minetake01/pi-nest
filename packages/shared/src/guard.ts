import { ValidationError } from "./errors.js";
import {
  expectEnum,
  expectOptionalString,
  expectRecord,
  expectString,
} from "./validation.js";

/**
 * How the guard resolved a tool call. `would_block` is the shadow-mode outcome:
 * the guard judged the call but left execution to the agent.
 */
export const GUARD_OUTCOMES = ["block", "would_block", "allow"] as const;
export type GuardOutcome = (typeof GUARD_OUTCOMES)[number];

export const GUARD_MODES = ["active", "shadow"] as const;
export type GuardMode = (typeof GUARD_MODES)[number];

/**
 * The one policy-mode vocabulary: the guard's gate and the observer's judgment
 * mode are the same "advice only, or act" choice, so both run on this union.
 */
export const POLICY_MODES = ["shadow", "active"] as const;
export type PolicyMode = (typeof POLICY_MODES)[number];

/**
 * The canonical `guard_decision` payload. Only decisions worth reviewing are
 * recorded: a block in active mode, and the equivalent judgment in shadow mode.
 * A permitted call is not recorded, so the store stays a record of the gate's
 * interventions rather than a copy of every tool call.
 */
export interface GuardDecisionPayload {
  mode: GuardMode;
  outcome: GuardOutcome;
  /** Guard action id such as `git.push`, absent for unverifiable commands. */
  action?: string;
  /** Why the policy rejected the call, in the guard's own words. */
  detail: string;
  tool_name: string;
  /** The tool call this judgment belongs to, when the host knows it. */
  tool_call_id?: string;
  /** The command as the classifier saw it, bounded by the caller. */
  command?: string;
}

export function parseGuardDecisionPayload(
  value: unknown,
  path = "payload",
): GuardDecisionPayload {
  const record = expectRecord(value, path);
  const action = expectOptionalString(record["action"], `${path}.action`);
  const toolCallId = expectOptionalString(
    record["tool_call_id"],
    `${path}.tool_call_id`,
  );
  const command = expectOptionalString(record["command"], `${path}.command`);
  const detail = expectString(record["detail"], `${path}.detail`, {
    trim: false,
  });
  if (detail.trim().length === 0) {
    throw new ValidationError(`${path}.detail`, "must not be blank");
  }
  return {
    mode: expectEnum(record["mode"], `${path}.mode`, GUARD_MODES),
    outcome: expectEnum(record["outcome"], `${path}.outcome`, GUARD_OUTCOMES),
    ...(action === undefined ? {} : { action }),
    detail,
    tool_name: expectString(record["tool_name"], `${path}.tool_name`),
    ...(toolCallId === undefined ? {} : { tool_call_id: toolCallId }),
    ...(command === undefined ? {} : { command }),
  };
}
