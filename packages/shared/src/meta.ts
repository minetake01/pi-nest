import { ValidationError } from "./errors.js";
import { ACTORS, type Actor } from "./events.js";
import { parseMemoryScope, type MemoryScope } from "./memory.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectOptionalInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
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

/**
 * The pseudo-session that holds the meta-runner's own history. It is a record
 * stream, not a conversation, so the Hub keeps it out of the session list.
 */
export const META_RUN_SESSION = "meta/runner";

export const META_RUN_STATUSES = ["completed", "failed"] as const;
export type MetaRunStatus = (typeof META_RUN_STATUSES)[number];

/**
 * Where a Memory unit's evidence came from, as the run saw it: the statement
 * itself and the session it was made in, so the record can be read without
 * looking every event up again.
 */
export interface MetaMemorySource {
  event_id: string;
  session_id: string;
  actor: Actor;
  stated_at: string;
  quote: string;
}

/** One Memory operation the run asserted. */
export type MetaMemoryOp =
  | {
      op: "put";
      id: string;
      scope: MemoryScope;
      supersedes: string[];
      sources: MetaMemorySource[];
    }
  | { op: "retire"; id: string; reason: string };

/** The meta agent's own turn: what it ran on and what it used. */
export interface MetaTurnSummary {
  model: string;
  total_tokens: number;
  /** Calls per tool name. */
  tools: Record<string, number>;
}

/** The candidate commit's size against the base branch. */
export interface MetaDiffStat {
  files: number;
  insertions: number;
  deletions: number;
}

export interface MetaRunPayload {
  run_id: string;
  status: MetaRunStatus;
  /** The range the run processed: seqs, the events at either end, and how
   * many events and sessions it held. */
  from_seq: number;
  to_seq: number;
  from_event_id: string;
  /** The session the range starts in, so a reader can open the run there. */
  from_session_id: string;
  to_event_id: string;
  event_count: number;
  session_count: number;
  started_at: string;
  finished_at: string;
  memory_ops: MetaMemoryOp[];
  /** Absent when the agent's turn never finished. */
  turn?: MetaTurnSummary;
  harness: MetaHarnessOutcome;
  branch?: string;
  commit?: string;
  diff?: MetaDiffStat;
  test: MetaTestOutcome;
  test_command?: string;
  test_ms?: number;
  shadow: MetaShadowOutcome;
  promotion: MetaPromotionState;
  /** The report the runner wrote for the branch, relative to its report dir. */
  report?: string;
  error?: string;
}

function parseMemorySource(value: unknown, path: string): MetaMemorySource {
  const record = expectRecord(value, path);
  return {
    event_id: expectString(record["event_id"], `${path}.event_id`),
    session_id: expectString(record["session_id"], `${path}.session_id`),
    actor: expectEnum(record["actor"], `${path}.actor`, ACTORS),
    stated_at: expectString(record["stated_at"], `${path}.stated_at`),
    quote: expectString(record["quote"], `${path}.quote`, { trim: false }),
  };
}

function parseMemoryOp(value: unknown, path: string): MetaMemoryOp {
  const record = expectRecord(value, path);
  const op = expectEnum(record["op"], `${path}.op`, ["put", "retire"] as const);
  if (op === "retire") {
    return {
      op,
      id: expectString(record["id"], `${path}.id`),
      reason: expectString(record["reason"], `${path}.reason`),
    };
  }
  return {
    op,
    id: expectString(record["id"], `${path}.id`),
    scope: parseMemoryScope(record["scope"], `${path}.scope`),
    supersedes: expectStringArray(record["supersedes"], `${path}.supersedes`),
    sources: expectArray(record["sources"], `${path}.sources`).map(
      (source, index) => parseMemorySource(source, `${path}.sources[${index}]`),
    ),
  };
}

function parseTurn(value: unknown, path: string): MetaTurnSummary {
  const record = expectRecord(value, path);
  const tools = expectRecord(record["tools"], `${path}.tools`);
  return {
    model: expectString(record["model"], `${path}.model`),
    total_tokens: expectInteger(record["total_tokens"], `${path}.total_tokens`, {
      min: 0,
    }),
    tools: Object.fromEntries(
      Object.entries(tools).map(([name, count]) => [
        name,
        expectInteger(count, `${path}.tools.${name}`, { min: 0 }),
      ]),
    ),
  };
}

function parseDiff(value: unknown, path: string): MetaDiffStat {
  const record = expectRecord(value, path);
  return {
    files: expectInteger(record["files"], `${path}.files`, { min: 0 }),
    insertions: expectInteger(record["insertions"], `${path}.insertions`, {
      min: 0,
    }),
    deletions: expectInteger(record["deletions"], `${path}.deletions`, {
      min: 0,
    }),
  };
}

export function parseMetaRunPayload(
  value: unknown,
  path = "payload",
): MetaRunPayload {
  const record = expectRecord(value, path);
  const branch = expectOptionalString(record["branch"], `${path}.branch`);
  const commit = expectOptionalString(record["commit"], `${path}.commit`);
  const error = expectOptionalString(record["error"], `${path}.error`);
  const testCommand = expectOptionalString(
    record["test_command"],
    `${path}.test_command`,
  );
  const testMs = expectOptionalInteger(record["test_ms"], `${path}.test_ms`, {
    min: 0,
  });
  const report = expectOptionalString(record["report"], `${path}.report`);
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
    from_event_id: expectString(
      record["from_event_id"],
      `${path}.from_event_id`,
    ),
    from_session_id: expectString(
      record["from_session_id"],
      `${path}.from_session_id`,
    ),
    to_event_id: expectString(record["to_event_id"], `${path}.to_event_id`),
    event_count: expectInteger(
      record["event_count"],
      `${path}.event_count`,
      { min: 0 },
    ),
    session_count: expectInteger(
      record["session_count"],
      `${path}.session_count`,
      { min: 0 },
    ),
    started_at: expectString(record["started_at"], `${path}.started_at`),
    finished_at: expectString(record["finished_at"], `${path}.finished_at`),
    memory_ops: expectArray(record["memory_ops"], `${path}.memory_ops`).map(
      (op, index) => parseMemoryOp(op, `${path}.memory_ops[${index}]`),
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
    ...(record["turn"] === undefined
      ? {}
      : { turn: parseTurn(record["turn"], `${path}.turn`) }),
    ...(branch === undefined ? {} : { branch }),
    ...(commit === undefined ? {} : { commit }),
    ...(record["diff"] === undefined
      ? {}
      : { diff: parseDiff(record["diff"], `${path}.diff`) }),
    ...(testCommand === undefined ? {} : { test_command: testCommand }),
    ...(testMs === undefined ? {} : { test_ms: testMs }),
    ...(report === undefined ? {} : { report }),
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
