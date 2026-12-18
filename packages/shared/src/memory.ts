import { ValidationError } from "./errors.js";
import { expectRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectNonBlankText,
  expectOptionalInteger,
  expectRecord,
  expectString,
  expectStringArray,
} from "./validation.js";

export type MemoryScope = "global" | `project:${string}`;

export function memoryScopesForProject(
  projectId: string | null,
): MemoryScope[] {
  return projectId === null ? ["global"] : ["global", `project:${projectId}`];
}

export interface MemoryQuery {
  scopes: MemoryScope[];
  query: string;
  limit?: number;
}

export interface MemoryEvidence {
  event_id: string;
  stated_at: string;
  quote: string;
}

export interface MemoryUnit {
  id: string;
  scope: MemoryScope;
  content: string;
  sources: MemoryEvidence[];
  supersedes: string[];
}

export type MemoryPatchOp =
  | { op: "put"; unit: MemoryUnit }
  | { op: "retire"; id: string; reason: string };

/**
 * A patch is the unit of idempotency. Replaying the same `patch_id` with the
 * same operations is a no-op; reusing it with different operations is an error.
 */
export interface MemoryPatch {
  patch_id: string;
  /** Set by the transport that authenticated the Memory Runner execution. */
  run_id?: string;
  ops: MemoryPatchOp[];
}

export interface MemoryPatchResult {
  patch_id: string;
  /** False when the patch had already been applied. */
  applied: boolean;
}

export interface MemoryProvider {
  getGlobalCore(): Promise<MemoryUnit[]>;
  listActive(scopes: MemoryScope[]): Promise<MemoryUnit[]>;
  query(params: MemoryQuery): Promise<MemoryUnit[]>;
  getById(id: string): Promise<MemoryUnit | null>;
  applyPatch(patch: MemoryPatch): Promise<MemoryPatchResult>;
}

const PROJECT_SCOPE_PREFIX = "project:";

export const MEMORY_STATE_PREFIX = "memory/v1";

/**
 * The memory plugin owns the state blob format, but readers other than the
 * plugin (the Hub's ops routes) must resolve the same key without importing
 * the plugin. Project ids are percent-encoded because they arrive from
 * user-facing project scopes, not from a closed alphabet.
 */
export function memoryStateBlobKey(
  scope: MemoryScope,
  prefix: string = MEMORY_STATE_PREFIX,
): string {
  const scopeKey =
    scope === "global"
      ? "global"
      : `projects/${encodeURIComponent(scope.slice(PROJECT_SCOPE_PREFIX.length))}`;
  return `${prefix}/scopes/${scopeKey}/state.json`;
}

export function parseMemoryScope(
  value: unknown,
  path = "scope",
): MemoryScope {
  const scope = expectString(value, path);
  if (scope === "global") {
    return "global";
  }
  if (
    scope.startsWith(PROJECT_SCOPE_PREFIX) &&
    scope.length > PROJECT_SCOPE_PREFIX.length
  ) {
    return scope as MemoryScope;
  }
  throw new ValidationError(
    path,
    'expected "global" or "project:<project_id>"',
  );
}

export function parseMemoryEvidence(
  value: unknown,
  path = "evidence",
): MemoryEvidence {
  const record = expectRecord(value, path);
  const statedAt = expectRfc3339Timestamp(
    record["stated_at"],
    `${path}.stated_at`,
  );

  return {
    event_id: expectString(record["event_id"], `${path}.event_id`),
    stated_at: statedAt,
    quote: expectNonBlankText(record["quote"], `${path}.quote`),
  };
}

export function parseMemoryUnit(value: unknown, path = "unit"): MemoryUnit {
  const record = expectRecord(value, path);
  const sources = expectArray(record["sources"], `${path}.sources`);

  return {
    id: expectString(record["id"], `${path}.id`),
    scope: parseMemoryScope(record["scope"], `${path}.scope`),
    content: expectNonBlankText(record["content"], `${path}.content`),
    sources: sources.map((source, index) =>
      parseMemoryEvidence(source, `${path}.sources[${index}]`),
    ),
    supersedes: expectStringArray(
      record["supersedes"],
      `${path}.supersedes`,
    ),
  };
}

export function parseMemoryQuery(value: unknown, path = "query"): MemoryQuery {
  const record = expectRecord(value, path);
  const scopes = expectArray(record["scopes"], `${path}.scopes`);
  if (scopes.length === 0) {
    throw new ValidationError(`${path}.scopes`, "must not be empty");
  }

  const limit = expectOptionalInteger(record["limit"], `${path}.limit`, {
    min: 1,
    max: 1000,
  });

  return {
    scopes: scopes.map((scope, index) =>
      parseMemoryScope(scope, `${path}.scopes[${index}]`),
    ),
    query: expectNonBlankText(record["query"], `${path}.query`),
    ...(limit === undefined ? {} : { limit }),
  };
}

export function parseMemoryPatchOp(
  value: unknown,
  path = "op",
): MemoryPatchOp {
  const record = expectRecord(value, path);
  const op = expectString(record["op"], `${path}.op`);

  switch (op) {
    case "put":
      return {
        op: "put",
        unit: parseMemoryUnit(record["unit"], `${path}.unit`),
      };
    case "retire":
      return {
        op: "retire",
        id: expectString(record["id"], `${path}.id`),
        reason: expectNonBlankText(record["reason"], `${path}.reason`),
      };
    default:
      throw new ValidationError(
        `${path}.op`,
        'expected "put" or "retire"',
      );
  }
}

export function parseMemoryPatchOps(
  value: unknown,
  path = "ops",
): MemoryPatchOp[] {
  return expectArray(value, path).map((op, index) =>
    parseMemoryPatchOp(op, `${path}[${index}]`),
  );
}

export function parseMemoryPatch(
  value: unknown,
  path = "patch",
): MemoryPatch {
  const record = expectRecord(value, path);
  return {
    patch_id: expectString(record["patch_id"], `${path}.patch_id`),
    ...(record["run_id"] === undefined
      ? {}
      : { run_id: expectString(record["run_id"], `${path}.run_id`) }),
    ops: parseMemoryPatchOps(record["ops"], `${path}.ops`),
  };
}
