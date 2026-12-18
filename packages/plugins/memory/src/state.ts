import {
  ValidationError,
  isRfc3339Timestamp,
  memoryStateBlobKey,
  parseMemoryUnit,
  type MemoryEvidence,
  type MemoryPatchOp,
  type MemoryScope,
  type MemoryUnit,
} from "@pi-nest/shared";
import { expectArray, expectInteger, expectRecord } from "@pi-nest/shared";

export const MEMORY_STATE_VERSION = 2;

export interface MemoryTombstone {
  id: string;
  reason: string;
  retired_at: string;
}

/**
 * A unit plus the derived ordering data the interface does not carry. `seq` is
 * the Hub append order of the source that produced `unit_time`; it only breaks
 * ties between units whose latest evidence shares a timestamp.
 */
export interface StoredMemoryUnit {
  unit: MemoryUnit;
  unit_time: string;
  seq: number;
  created_at: string;
  superseded_by: string | null;
}

export interface AppliedMemoryPatch {
  patch_id: string;
  applied_at: string;
  /** Present when the patch was applied by a Memory Runner execution. */
  run_id?: string;
  ops: MemoryPatchOp[];
}

export interface MemoryScopeState {
  version: typeof MEMORY_STATE_VERSION;
  scope: MemoryScope;
  revision: number;
  updated_at: string;
  units: StoredMemoryUnit[];
  tombstones: MemoryTombstone[];
  history: AppliedMemoryPatch[];
}

export function emptyScopeState(scope: MemoryScope, updatedAt: string): MemoryScopeState {
  return {
    version: MEMORY_STATE_VERSION,
    scope,
    revision: 0,
    updated_at: updatedAt,
    units: [],
    tombstones: [],
    history: [],
  };
}

function stateError(scope: MemoryScope, detail: string): Error {
  return new Error(`Memory state for ${scope} is corrupt: ${detail}`);
}

function expectTimestamp(value: unknown, scope: MemoryScope, field: string): string {
  if (typeof value !== "string" || !isRfc3339Timestamp(value)) {
    throw stateError(scope, `${field} must be an RFC3339 timestamp`);
  }
  return value;
}

function expectString(value: unknown, scope: MemoryScope, field: string): string {
  if (typeof value !== "string" || value.length === 0) {
    throw stateError(scope, `${field} must be a non-empty string`);
  }
  return value;
}

function parseTombstone(value: unknown, scope: MemoryScope): MemoryTombstone {
  const record = expectRecord(value, "tombstone");
  return {
    id: expectString(record["id"], scope, "tombstone.id"),
    reason: expectString(record["reason"], scope, "tombstone.reason"),
    retired_at: expectTimestamp(
      record["retired_at"],
      scope,
      "tombstone.retired_at",
    ),
  };
}

function parseStoredUnit(value: unknown, scope: MemoryScope): StoredMemoryUnit {
  const record = expectRecord(value, "unit");
  const unit = parseMemoryUnit(record["unit"], "unit.unit");
  if (unit.scope !== scope) {
    throw stateError(scope, `unit ${unit.id} belongs to ${unit.scope}`);
  }
  const supersededBy = record["superseded_by"];
  if (supersededBy !== null && typeof supersededBy !== "string") {
    throw stateError(scope, `unit ${unit.id} has an invalid superseded_by`);
  }
  return {
    unit,
    unit_time: expectTimestamp(record["unit_time"], scope, "unit.unit_time"),
    seq: expectInteger(record["seq"], "unit.seq", { min: 0 }),
    created_at: expectTimestamp(record["created_at"], scope, "unit.created_at"),
    superseded_by: supersededBy,
  };
}

function parsePatch(value: unknown, scope: MemoryScope): AppliedMemoryPatch {
  const record = expectRecord(value, "history entry");
  const runId = record["run_id"];
  return {
    patch_id: expectString(record["patch_id"], scope, "history.patch_id"),
    applied_at: expectTimestamp(record["applied_at"], scope, "history.applied_at"),
    ...(runId === undefined
      ? {}
      : { run_id: expectString(runId, scope, "history.run_id") }),
    ops: expectArray(record["ops"], "history.ops") as MemoryPatchOp[],
  };
}

export function parseScopeState(
  value: unknown,
  expectedScope: MemoryScope,
): MemoryScopeState {
  const record = expectRecord(value, "state");
  if (record["version"] !== MEMORY_STATE_VERSION) {
    throw stateError(expectedScope, `unsupported version ${String(record["version"])}`);
  }
  if (record["scope"] !== expectedScope) {
    throw stateError(
      expectedScope,
      `state was written for ${String(record["scope"])}`,
    );
  }
  return {
    version: MEMORY_STATE_VERSION,
    scope: expectedScope,
    revision: expectInteger(record["revision"], "state.revision", { min: 0 }),
    updated_at: expectTimestamp(record["updated_at"], expectedScope, "state.updated_at"),
    units: expectArray(record["units"], "state.units").map((item) =>
      parseStoredUnit(item, expectedScope),
    ),
    tombstones: expectArray(record["tombstones"], "state.tombstones").map(
      (item) => parseTombstone(item, expectedScope),
    ),
    history: expectArray(record["history"], "state.history").map((item) =>
      parsePatch(item, expectedScope),
    ),
  };
}

export function isRetired(state: MemoryScopeState, id: string): boolean {
  return state.tombstones.some((tombstone) => tombstone.id === id);
}

export function findStoredUnit(
  state: MemoryScopeState,
  id: string,
): StoredMemoryUnit | null {
  return state.units.find((record) => record.unit.id === id) ?? null;
}

export function isActive(record: StoredMemoryUnit): boolean {
  return record.superseded_by === null;
}

export function activeUnits(state: MemoryScopeState): MemoryUnit[] {
  return state.units
    .filter(isActive)
    .sort(compareStoredUnits)
    .map((record) => record.unit);
}

export function compareStoredUnits(
  left: StoredMemoryUnit,
  right: StoredMemoryUnit,
): number {
  const byTime = Date.parse(right.unit_time) - Date.parse(left.unit_time);
  if (byTime !== 0) {
    return byTime;
  }
  if (left.seq !== right.seq) {
    return right.seq - left.seq;
  }
  return left.unit.id.localeCompare(right.unit.id);
}

/**
 * The unit's temporal position is its most recent source, not its write time.
 * Hub seq is the tie-breaker so two sources with the same instant still have a
 * stable order.
 */
export function latestSource(
  sources: readonly MemoryEvidence[],
  seqByEvent: ReadonlyMap<string, number>,
): { stated_at: string; seq: number; event_id: string } {
  if (sources.length === 0) {
    throw new ValidationError("sources", "a memory unit requires evidence");
  }
  let latest = {
    stated_at: sources[0]!.stated_at,
    seq: seqByEvent.get(sources[0]!.event_id) ?? 0,
    event_id: sources[0]!.event_id,
  };
  for (const source of sources.slice(1)) {
    const seq = seqByEvent.get(source.event_id) ?? 0;
    const byTime = Date.parse(source.stated_at) - Date.parse(latest.stated_at);
    if (
      byTime > 0 ||
      (byTime === 0 &&
        (seq > latest.seq ||
          (seq === latest.seq && source.event_id > latest.event_id)))
    ) {
      latest = { stated_at: source.stated_at, seq, event_id: source.event_id };
    }
  }
  return latest;
}

export function projectIdOfScope(scope: MemoryScope): string | null {
  return scope.startsWith("project:") ? scope.slice("project:".length) : null;
}

/**
 * Provider call sites pass the configured prefix first; the shared contract
 * takes the scope first because its default prefix is the only prefix readers
 * use.
 */
export function stateBlobKey(prefix: string, scope: MemoryScope): string {
  return memoryStateBlobKey(scope, prefix);
}
