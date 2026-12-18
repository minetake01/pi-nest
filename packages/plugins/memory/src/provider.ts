import {
  EvidenceError,
  HubClientError,
  MEMORY_STATE_PREFIX,
  ValidationError,
  memoryScopesForProject,
  nowRfc3339,
  parseMemoryPatch,
  verifyEvidence,
  type CanonicalEvent,
  type HubBlobStore,
  type HubReader,
  type MemoryPatch,
  type MemoryPatchOp,
  type MemoryPatchResult,
  type MemoryProvider,
  type MemoryQuery,
  type MemoryScope,
  type MemoryUnit,
} from "@pi-nest/shared";
import { rankMemoryUnits } from "./retrieval.js";
import {
  activeUnits,
  compareStoredUnits,
  emptyScopeState,
  findStoredUnit,
  isRetired,
  latestSource,
  parseScopeState,
  projectIdOfScope,
  stateBlobKey,
  type MemoryScopeState,
  type MemoryTombstone,
  type StoredMemoryUnit,
} from "./state.js";

export class MemoryEvidenceError extends Error {
  readonly eventId: string;

  constructor(eventId: string, message: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = "MemoryEvidenceError";
    this.eventId = eventId;
  }
}

export interface BlobMemoryProviderOptions {
  reader: HubReader;
  blobs: HubBlobStore;
  /**
   * Project bound to this session, read at each call: a session that promotes
   * from an unattached start widens its scope without re-composing. Null means
   * global-only reads.
   */
  projectId: () => string | null;
  prefix?: string;
  /**
   * Fixed scope set for a reader that spans projects (Memory Runner); absent
   * means the session's own project.
   */
  readScopes?: readonly MemoryScope[];
  now?: () => string;
  defaultLimit?: number;
}

const DEFAULT_PREFIX = MEMORY_STATE_PREFIX;
const DEFAULT_SEARCH_LIMIT = 20;

function stableJson(value: unknown): string {
  if (Array.isArray(value)) {
    return `[${value.map((item) => stableJson(item)).join(",")}]`;
  }
  if (value !== null && typeof value === "object") {
    const record = value as Record<string, unknown>;
    return `{${Object.keys(record)
      .sort()
      .map((key) => `${JSON.stringify(key)}:${stableJson(record[key])}`)
      .join(",")}}`;
  }
  return JSON.stringify(value);
}

/**
 * All providers in one process share this tail. Sessions on the same node use
 * separate provider instances, but a lost update between them would still be a
 * bug, so the serialization is process-wide.
 */
let processWriteTail: Promise<unknown> = Promise.resolve();

/**
 * Phase 3 memory: one immutable-state blob per scope, verified against the
 * canonical event log on every write. Writes are serialized per process so two
 * sessions on the same node cannot lose each other's patch. Cross-process
 * writers are not fenced (the Blob API has no conditional put); Phase 3 keeps
 * memory writes on the node that owns the session.
 */
export class BlobMemoryProvider implements MemoryProvider {
  private readonly options: BlobMemoryProviderOptions;
  private readonly prefix: string;
  private readonly now: () => string;
  /** Session → project resolutions; a null means "does not belong". */
  private readonly sessionProjectCache = new Map<string, string | null>();

  constructor(options: BlobMemoryProviderOptions) {
    this.options = options;
    this.prefix = options.prefix ?? DEFAULT_PREFIX;
    this.now = options.now ?? (() => nowRfc3339());
  }

  /** The scopes this reader may see, resolved per call. */
  private scopes(): readonly MemoryScope[] {
    return (
      this.options.readScopes ??
      memoryScopesForProject(this.options.projectId())
    );
  }

  async getGlobalCore(): Promise<MemoryUnit[]> {
    const state = await this.readState("global");
    return activeUnits(state);
  }

  async listActive(scopes: MemoryScope[]): Promise<MemoryUnit[]> {
    const unique = [...new Set(scopes)];
    const states = await Promise.all(
      unique.map((scope) => this.readState(scope)),
    );
    const records: StoredMemoryUnit[] = [];
    for (const state of states) {
      for (const record of state.units) {
        if (record.superseded_by === null) {
          records.push(record);
        }
      }
    }
    records.sort(compareStoredUnits);
    return records.map((record) => record.unit);
  }

  async query(params: MemoryQuery): Promise<MemoryUnit[]> {
    const scopes = [...new Set(params.scopes)];
    const states = await Promise.all(
      scopes.map((scope) => this.readState(scope)),
    );
    const active: StoredMemoryUnit[] = [];
    for (const state of states) {
      for (const record of state.units) {
        if (record.superseded_by === null) {
          active.push(record);
        }
      }
    }
    const matches = rankMemoryUnits(active, params.query);
    matches.sort((left, right) => {
      if (left.score !== right.score) {
        return right.score - left.score;
      }
      return compareStoredUnits(left.record, right.record);
    });
    return matches
      .slice(0, params.limit ?? DEFAULT_SEARCH_LIMIT)
      .map((match) => match.record.unit);
  }

  async getById(id: string): Promise<MemoryUnit | null> {
    for (const scope of this.scopes()) {
      const state = await this.readState(scope);
      const record = findStoredUnit(state, id);
      if (record !== null) {
        return record.superseded_by === null ? record.unit : null;
      }
    }
    return null;
  }

  async applyPatch(patch: MemoryPatch): Promise<MemoryPatchResult> {
    const parsed = parseMemoryPatch(patch);
    if (parsed.ops.length === 0) {
      return { patch_id: parsed.patch_id, applied: true };
    }
    return this.serializeWrite(() => this.applyPatchLocked(parsed));
  }

  private async applyPatchLocked(
    patch: MemoryPatch,
  ): Promise<MemoryPatchResult> {
    const ops = patch.ops;
    const scopes = new Set<MemoryScope>(this.scopes());
    for (const op of ops) {
      if (op.op === "put") {
        scopes.add(op.unit.scope);
      }
    }
    const states = new Map<MemoryScope, MemoryScopeState>();
    for (const scope of scopes) {
      states.set(scope, await this.readState(scope));
    }

    // Replay detection must run before validatePut: the first application has
    // already created the unit, so the normal duplicate-id check would reject a
    // retry that should be a no-op.
    for (const state of states.values()) {
      const previous = state.history.find(
        (entry) => entry.patch_id === patch.patch_id,
      );
      if (previous === undefined) {
        continue;
      }
      if (stableJson(previous.ops) !== stableJson(ops)) {
        throw new ValidationError(
          `patch.${patch.patch_id}`,
          "was already applied with different operations",
        );
      }
      return { patch_id: patch.patch_id, applied: false };
    }

    const seqByEvent = new Map<string, number>();
    const verified = new Map<string, CanonicalEvent>();
    for (const op of ops) {
      if (op.op !== "put") {
        continue;
      }
      if (op.unit.sources.length === 0) {
        throw new ValidationError(
          `unit ${op.unit.id}.sources`,
          "must contain at least one evidence event",
        );
      }
      for (const source of op.unit.sources) {
        await this.verifySource(op.unit.scope, source.event_id, source.stated_at, source.quote, seqByEvent, verified);
      }
    }

    const batchIds = new Set<string>();
    for (const op of ops) {
      const id = op.op === "put" ? op.unit.id : op.id;
      if (batchIds.has(id)) {
        throw new ValidationError(
          `ops.${id}`,
          "the same unit id appears more than once in this patch",
        );
      }
      batchIds.add(id);
    }

    const puts = ops.filter(
      (op): op is Extract<MemoryPatchOp, { op: "put" }> => op.op === "put",
    );
    const retires = ops.filter(
      (op): op is Extract<MemoryPatchOp, { op: "retire" }> =>
        op.op === "retire",
    );

    for (const op of puts) {
      this.validatePut(op.unit, states, ops, batchIds);
    }

    const retireTargets = new Map<string, MemoryScope>();
    for (const op of retires) {
      let owner: MemoryScope | null = null;
      for (const [scope, state] of states) {
        if (findStoredUnit(state, op.id) !== null) {
          if (owner !== null) {
            throw new ValidationError(
              `retire.${op.id}`,
              "the unit id exists in more than one scope",
            );
          }
          owner = scope;
        }
      }
      if (owner === null) {
        throw new ValidationError(
          `retire.${op.id}`,
          "the unit does not exist in a readable scope",
        );
      }
      const state = states.get(owner)!;
      if (isRetired(state, op.id)) {
        throw new ValidationError(
          `retire.${op.id}`,
          "the unit is already retired",
        );
      }
      retireTargets.set(op.id, owner);
    }

    const touched = new Set<MemoryScope>();
    for (const op of ops) {
      touched.add(op.op === "put" ? op.unit.scope : retireTargets.get(op.id)!);
    }
    if (touched.size === 0) {
      return { patch_id: patch.patch_id, applied: true };
    }
    if (touched.size > 1) {
      throw new ValidationError(
        "patch",
        "a memory patch must target a single scope so it can be applied idempotently",
      );
    }
    const scope = [...touched][0]!;
    const state = states.get(scope)!;

    for (const op of puts) {
      const latest = latestSource(op.unit.sources, seqByEvent);
      const record: StoredMemoryUnit = {
        unit: op.unit,
        unit_time: latest.stated_at,
        seq: latest.seq,
        created_at: this.now(),
        superseded_by: null,
      };
      state.units.push(record);
      for (const supersededId of op.unit.supersedes) {
        const target = findStoredUnit(state, supersededId);
        if (target === null) {
          throw new ValidationError(
            `unit ${op.unit.id}.supersedes`,
            `unit ${supersededId} does not exist in ${op.unit.scope}`,
          );
        }
        if (target.superseded_by === null) {
          target.superseded_by = op.unit.id;
        }
      }
    }

    for (const op of retires) {
      const index = state.units.findIndex((record) => record.unit.id === op.id);
      if (index < 0) {
        throw new ValidationError(
          `retire.${op.id}`,
          "the unit is not active",
        );
      }
      state.units.splice(index, 1);
      const tombstone: MemoryTombstone = {
        id: op.id,
        reason: op.reason,
        retired_at: this.now(),
      };
      state.tombstones.push(tombstone);
    }

    const appliedAt = this.now();
    state.revision += 1;
    state.updated_at = appliedAt;
    state.history.push({
      patch_id: patch.patch_id,
      applied_at: appliedAt,
      ops,
    });

    const bytes = Buffer.from(JSON.stringify(state), "utf8");
    await this.options.blobs.putBlob(
      stateBlobKey(this.prefix, scope),
      bytes,
      "application/json",
    );
    return { patch_id: patch.patch_id, applied: true };
  }

  private validatePut(
    unit: MemoryUnit,
    states: ReadonlyMap<MemoryScope, MemoryScopeState>,
    ops: readonly MemoryPatchOp[],
    batchIds: ReadonlySet<string>,
  ): void {
    const state = states.get(unit.scope);
    if (state === undefined) {
      throw new ValidationError("unit.scope", "unknown scope");
    }
    for (const [scope, candidate] of states) {
      if (
        findStoredUnit(candidate, unit.id) !== null ||
        isRetired(candidate, unit.id)
      ) {
        throw new ValidationError(
          `unit.${unit.id}`,
          `the unit id already exists in ${scope}`,
        );
      }
    }

    const supersedes = new Set<string>();
    for (const targetId of unit.supersedes) {
      if (targetId === unit.id) {
        throw new ValidationError(
          `unit.${unit.id}.supersedes`,
          "a unit cannot supersede itself",
        );
      }
      if (supersedes.has(targetId)) {
        throw new ValidationError(
          `unit.${unit.id}.supersedes`,
          `duplicate target ${targetId}`,
        );
      }
      supersedes.add(targetId);
      if (batchIds.has(targetId) && targetId !== unit.id) {
        throw new ValidationError(
          `unit.${unit.id}.supersedes`,
          `target ${targetId} is created by the same patch`,
        );
      }
      if (findStoredUnit(state, targetId) === null) {
        if (isRetired(state, targetId)) {
          throw new ValidationError(
            `unit.${unit.id}.supersedes`,
            `target ${targetId} is retired`,
          );
        }
        throw new ValidationError(
          `unit.${unit.id}.supersedes`,
          `target ${targetId} does not exist in ${unit.scope}`,
        );
      }
    }

    this.assertAcyclic(unit, state, states, ops);
  }

  /**
   * Existing state plus the new unit's edges. The same-scope existence check
   * above means every edge points at a known unit, so a cycle can only come
   * from an older state or a batch that links units to each other.
   */
  private assertAcyclic(
    unit: MemoryUnit,
    state: MemoryScopeState,
    states: ReadonlyMap<MemoryScope, MemoryScopeState>,
    ops: readonly MemoryPatchOp[],
  ): void {
    const edges = new Map<string, string[]>();
    for (const record of state.units) {
      edges.set(record.unit.id, [...record.unit.supersedes]);
    }
    for (const op of ops) {
      if (op.op !== "put" || op.unit.scope !== unit.scope) {
        continue;
      }
      edges.set(op.unit.id, [...op.unit.supersedes]);
    }
    edges.set(unit.id, [...unit.supersedes]);
    for (const [id, targets] of edges) {
      for (const target of targets) {
        if (!edges.has(target)) {
          const owner = [...states.values()].find(
            (candidate) => findStoredUnit(candidate, target) !== null,
          );
          if (owner === undefined) {
            throw new ValidationError(
              `unit.${id}.supersedes`,
              `target ${target} does not exist`,
            );
          }
          continue;
        }
      }
    }

    const visiting = new Set<string>();
    const visited = new Set<string>();
    const visit = (id: string): void => {
      if (visited.has(id)) {
        return;
      }
      if (visiting.has(id)) {
        throw new ValidationError(
          "supersedes",
          `cycle detected at unit ${id}`,
        );
      }
      visiting.add(id);
      for (const target of edges.get(id) ?? []) {
        if (edges.has(target)) {
          visit(target);
        }
      }
      visiting.delete(id);
      visited.add(id);
    };
    for (const id of edges.keys()) {
      visit(id);
    }
  }

  private async verifySource(
    scope: MemoryScope,
    eventId: string,
    statedAt: string,
    quote: string,
    seqByEvent: Map<string, number>,
    verified: Map<string, CanonicalEvent>,
  ): Promise<void> {
    let event = verified.get(eventId);
    if (event === undefined) {
      event = (await this.options.reader.getEvent(eventId)) ?? undefined;
      if (event === undefined) {
        throw new MemoryEvidenceError(
          eventId,
          `Evidence event ${eventId} does not exist`,
        );
      }
      verified.set(eventId, event);
      seqByEvent.set(eventId, event.seq ?? 0);
    }
    if (event.ts !== statedAt) {
      throw new MemoryEvidenceError(
        eventId,
        `Evidence ${eventId} stated_at ${statedAt} does not match ${event.ts}`,
      );
    }
    if (event.kind === "memory_run") {
      throw new MemoryEvidenceError(
        eventId,
        `Evidence ${eventId} is a Memory Runner record, not a human statement`,
      );
    }
    // Existence + quote containment are the shared citation checks; the
    // checks above are memory's own additions (stated_at pinning, Memory
    // Runner records are never evidence). The shared failure is wrapped so
    // callers keep the memory-flavored error.
    try {
      verifyEvidence(event, { event_id: eventId, quote });
    } catch (error) {
      if (error instanceof EvidenceError) {
        throw new MemoryEvidenceError(error.eventId, error.message, {
          cause: error,
        });
      }
      throw error;
    }
    const projectId = projectIdOfScope(scope);
    if (projectId !== null && event.meta.project_id !== projectId) {
      // A session may bind to a project mid-life; its pre-bind events carry
      // `project_id: null` but belong to the project through the session.
      const ownsSession = await this.eventSessionBelongsToProject(
        event.session_id,
        projectId,
      );
      if (!ownsSession) {
        throw new MemoryEvidenceError(
          eventId,
          `Evidence ${eventId} belongs to project ${String(event.meta.project_id)}, not ${projectId}`,
        );
      }
    }
  }

  /**
   * True when the event's session belongs to the project: it bound to it at
   * some point, with no later project taking the session over. A session that
   * never bound, or that the Hub lists under another project, is refused.
   */
  private async eventSessionBelongsToProject(
    sessionId: string,
    projectId: string,
  ): Promise<boolean> {
    if (this.sessionProjectCache.get(sessionId) === projectId) {
      return true;
    }
    if (this.sessionProjectCache.has(sessionId)) {
      return false;
    }
    const sessions = await this.options.reader.listSessions({
      project_id: projectId,
      limit: 1000,
    });
    const known = sessions.find(
      (session) => session.session_id === sessionId,
    );
    this.sessionProjectCache.set(sessionId, known?.project_id ?? null);
    return known !== undefined;
  }

  private async readState(scope: MemoryScope): Promise<MemoryScopeState> {
    const key = stateBlobKey(this.prefix, scope);
    let bytes: Uint8Array;
    try {
      bytes = await this.options.blobs.getBlob(key);
    } catch (error) {
      if (
        (error instanceof HubClientError && error.status === 404) ||
        (typeof error === "object" &&
          error !== null &&
          "status" in error &&
          (error as { status?: unknown }).status === 404)
      ) {
        return emptyScopeState(scope, this.now());
      }
      throw error;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(Buffer.from(bytes).toString("utf8")) as unknown;
    } catch (error) {
      throw new Error(`Memory state blob ${key} is not valid JSON`, {
        cause: error,
      });
    }
    return parseScopeState(parsed, scope);
  }

  private serializeWrite<T>(operation: () => Promise<T>): Promise<T> {
    const run = processWriteTail.then(operation, operation);
    processWriteTail = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }
}
