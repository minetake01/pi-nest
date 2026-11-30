import { ValidationError } from "./errors.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  isRecord,
} from "./validation.js";

/**
 * What a meta run did with the harness repository. `none` means the run left it
 * alone; `branch` means it produced a candidate branch with a commit.
 */
export const META_HARNESS_OUTCOMES = ["none", "branch"] as const;
export type MetaHarnessOutcome = (typeof META_HARNESS_OUTCOMES)[number];

export const META_TEST_OUTCOMES = ["skipped", "passed", "failed"] as const;
export type MetaTestOutcome = (typeof META_TEST_OUTCOMES)[number];

export const META_SHADOW_OUTCOMES = [
  "skipped",
  "identical",
  "different",
  "error",
] as const;
export type MetaShadowOutcome = (typeof META_SHADOW_OUTCOMES)[number];

/**
 * Where a harness branch stands on its way to the base branch. A run without
 * a branch has nothing to promote (`none`); a branch whose tests and Shadow
 * comparison passed waits for a human (`pending`); one that did not is
 * `rejected`. Promotion itself is a human act outside the runner.
 */
export const META_PROMOTION_STATES = ["none", "pending", "rejected"] as const;
export type MetaPromotionState = (typeof META_PROMOTION_STATES)[number];

export const META_RUN_STATUSES = ["completed", "failed"] as const;
export type MetaRunStatus = (typeof META_RUN_STATUSES)[number];

export interface MetaRunPayload {
  run_id: string;
  status: MetaRunStatus;
  /** Exclusive cursor the run started from and the seq it processed through. */
  from_seq: number;
  to_seq: number;
  event_count: number;
  started_at: string;
  finished_at: string;
  /** Memory units written and retired by this run. */
  memory_put_ids: string[];
  memory_retired_ids: string[];
  harness: MetaHarnessOutcome;
  branch?: string;
  commit?: string;
  test: MetaTestOutcome;
  shadow: MetaShadowOutcome;
  promotion: MetaPromotionState;
  /** Model messages the run added, so the trajectory can show the meta turn. */
  model?: string;
  error?: string;
}

function parseStringArray(value: unknown, path: string): string[] {
  if (value === undefined) {
    return [];
  }
  return expectArray(value, path).map((item, index) =>
    expectString(item, `${path}[${index}]`),
  );
}

export function parseMetaRunPayload(
  value: unknown,
  path = "payload",
): MetaRunPayload {
  const record = expectRecord(value, path);
  const branch = expectOptionalString(record["branch"], `${path}.branch`);
  const commit = expectOptionalString(record["commit"], `${path}.commit`);
  const model = expectOptionalString(record["model"], `${path}.model`);
  const error = expectOptionalString(record["error"], `${path}.error`);
  if (record["status"] === "failed" && error === undefined) {
    throw new ValidationError(
      `${path}.error`,
      "a failed run must record why it failed",
    );
  }
  const payload: MetaRunPayload = {
    run_id: expectString(record["run_id"], `${path}.run_id`),
    status: expectEnum(record["status"], `${path}.status`, META_RUN_STATUSES),
    from_seq: expectInteger(record["from_seq"], `${path}.from_seq`, {
      min: 0,
    }),
    to_seq: expectInteger(record["to_seq"], `${path}.to_seq`, { min: 0 }),
    event_count: expectInteger(
      record["event_count"],
      `${path}.event_count`,
      { min: 0 },
    ),
    started_at: expectString(record["started_at"], `${path}.started_at`),
    finished_at: expectString(record["finished_at"], `${path}.finished_at`),
    memory_put_ids: parseStringArray(
      record["memory_put_ids"],
      `${path}.memory_put_ids`,
    ),
    memory_retired_ids: parseStringArray(
      record["memory_retired_ids"],
      `${path}.memory_retired_ids`,
    ),
    harness: expectEnum(
      record["harness"],
      `${path}.harness`,
      META_HARNESS_OUTCOMES,
    ),
    test: expectEnum(record["test"], `${path}.test`, META_TEST_OUTCOMES),
    shadow: expectEnum(record["shadow"], `${path}.shadow`, META_SHADOW_OUTCOMES),
    promotion: expectEnum(
      record["promotion"],
      `${path}.promotion`,
      META_PROMOTION_STATES,
    ),
    ...(branch === undefined ? {} : { branch }),
    ...(commit === undefined ? {} : { commit }),
    ...(model === undefined ? {} : { model }),
    ...(error === undefined ? {} : { error }),
  };
  return payload;
}

/**
 * A meta run is the only thing `hub:meta` is allowed to append. It describes
 * work the runner performed; it is never evidence for a memory unit.
 */
export function isMetaRunEvent(payload: unknown): boolean {
  return isRecord(payload) && typeof payload["run_id"] === "string";
}
