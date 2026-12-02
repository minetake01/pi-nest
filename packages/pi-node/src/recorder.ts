import { createHash } from "node:crypto";
import {
  HubClientError,
  createCanonicalEvent,
  extractEventText,
  newUuidv7,
  nowRfc3339,
  type Actor,
  type CanonicalEvent,
  type EventBlobDigest,
  type EventKind,
  type EventMeta,
  type HostOs,
  type HubEventWriter,
  type HubBlobStore,
  type GuardDecisionPayload,
  type ProxyDecisionPayload,
  type ProxyNeedsHumanPayload,
  type SessionEndPayload,
  type SessionEndReason,
  type SessionWorkspacePayload,
  type TurnUsagePayload,
  type SteeringActor,
  type SteeringEvidence,
  type EntryEventPayload,
  type SessionMetaPayload,
} from "@pi-nest/shared";
import type { SessionEntry } from "@earendil-works/pi-coding-agent";
import type { SessionBinding } from "./binding.js";

interface PendingSteer {
  actor: SteeringActor;
  evidence: SteeringEvidence[];
  text: string;
  queuedAt: number;
}

export interface EventRecorderOptions {
  writer: HubEventWriter;
  blobs: HubBlobStore;
  sessionId: string;
  nodeId: string;
  hostOs: HostOs;
  /**
   * The session's live binding. Meta is read from it per event, because a
   * session that promotes from an unattached start changes project, git head
   * and branch mid-life.
   */
  binding: SessionBinding;
  generation: number;
  blobThresholdBytes: number;
  maxAttempts: number;
  baseDelayMs: number;
  /**
   * Resolves an entry by id on the current branch. Compaction, branch summaries,
   * model changes, and other entry types are appended by Pi without an
   * `entry_appended` event, so the recorder walks parents through this lookup.
   */
  lookupEntry?: (id: string) => SessionEntry | undefined;
  /** Entries already present in the canonical log (restored sessions). */
  knownEntryIds?: Iterable<string>;
  onFatal?: (error: Error) => void;
}

function entryActor(entry: SessionEntry): Actor {
  if (entry.type === "message") {
    switch (entry.message.role) {
      case "user":
        return "user";
      case "assistant":
      case "toolResult":
        return "agent";
      case "system":
        return "system";
    }
  }
  return "system";
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function isRetryable(error: unknown): boolean {
  if (error instanceof HubClientError) {
    return error.retryable;
  }
  return true;
}

/**
 * The canonical recorder. It is driven by `AgentSession.subscribe` rather than
 * the extension API because only `entry_appended` carries the persisted entry
 * id/parentId/timestamp needed for exact restoration.
 *
 * The recorder owns two responsibilities that meet only here:
 *
 * - The single write tail. Every canonical event this session makes durable
 *   passes through it in order, retried by the outbox, with one fatal error
 *   gate. That is why steer matching lives here too: a delivered steer is not
 *   a separate event but a user entry with its origin integrated, and only the
 *   tail knows which entry the steer landed on.
 * - Two write contracts, named by shape. Streaming entries (`recordEntry`,
 *   `recordBranch`) cannot report back to a Pi callback that has already
 *   returned, so they enqueue and surface failures through `fatal` /
 *   `onFatal`. Command-originated writes (`recordSessionEnd`,
 *   `appendProxyDecision`, `appendGuardDecision`, `appendTurnUsage`) are
 *   awaited by their caller and reject directly. Neither contract reorders the
 *   other: both join the same tail.
 */
export class EventRecorder {
  private readonly options: EventRecorderOptions;
  private tail: Promise<void> = Promise.resolve();
  private fatalError: Error | null = null;
  private readonly pendingSteers: PendingSteer[] = [];
  private readonly recordedEntryIds = new Set<string>();
  private lastEventId: string | null = null;

  constructor(options: EventRecorderOptions) {
    this.options = options;
    for (const id of options.knownEntryIds ?? []) {
      this.recordedEntryIds.add(id);
    }
  }

  async recordSessionMeta(
    cwd: string,
    title: string | null,
  ): Promise<void> {
    const payload: SessionMetaPayload = {
      cwd,
      title,
      git_branch: this.options.binding.git.branch,
      generation: this.options.generation,
    };
    await this.enqueueEvent({
      actor: "system",
      kind: "session_meta",
      payload,
      ts: nowRfc3339(),
    });
    if (this.fatalError !== null) {
      throw this.fatalError;
    }
  }

  /**
   * Records a workspace change. It is a fact the session states about itself,
   * so it stays on the same durable tail as everything else the session
   * writes, and carries the binding that was true after the move.
   */
  async recordSessionWorkspace(payload: SessionWorkspacePayload): Promise<void> {
    await this.enqueueEvent({
      actor: "system",
      kind: "session_workspace",
      payload,
      ts: nowRfc3339(),
    });
    if (this.fatalError !== null) {
      throw this.fatalError;
    }
  }

  async recordSessionEnd(reason: SessionEndReason): Promise<CanonicalEvent> {
    const payload: SessionEndPayload = { reason };
    return this.enqueueWithResult(() =>
      this.appendEvent({
        actor: "system",
        kind: "session_end",
        payload,
        ts: nowRfc3339(),
      }),
    );
  }

  /**
   * Records a steer the host verified and delivered. The steer is not its own
   * row: when the matching user entry arrives, `recordEntry` integrates the
   * origin (actor, evidence) into that one entry event, which is what keeps
   * the log one-fact-per-row. Unmatched steers expire from the front.
   */
  noteSteer(
    actor: SteeringActor,
    evidence: SteeringEvidence[],
    content: string,
  ): void {
    this.pendingSteers.push({
      actor,
      evidence,
      text: content,
      queuedAt: Date.now(),
    });
    if (this.pendingSteers.length > 50) {
      this.pendingSteers.shift();
    }
  }

  discardSteer(): void {
    this.pendingSteers.pop();
  }

  recordEntry(entry: SessionEntry): void {
    this.recordChain(entry);
  }

  /**
   * Records every entry of a branch that is missing from the canonical log.
   * The branch is the only complete source for entries Pi persists without
   * announcing them (compaction, branch summaries, model and thinking-level
   * changes), and walking it in order also repairs a parent recorded late.
   */
  recordBranch(entries: readonly SessionEntry[]): void {
    for (const entry of entries) {
      this.recordChain(entry);
    }
  }

  private recordChain(entry: SessionEntry): void {
    if (this.fatalError !== null || this.recordedEntryIds.has(entry.id)) {
      return;
    }

    // Collect the missing path from the entry up to the first already recorded
    // ancestor, then enqueue it root-first so the Hub never sees a child first.
    const chain: SessionEntry[] = [];
    const visited = new Set<string>();
    let current: SessionEntry | undefined = entry;
    while (current !== undefined && !this.recordedEntryIds.has(current.id)) {
      if (visited.has(current.id)) {
        this.fail(
          new Error(`Session entry ${current.id} has a cyclic parent chain`),
        );
        return;
      }
      visited.add(current.id);
      chain.push(current);
      if (current.parentId === null) {
        break;
      }
      const parentId: string = current.parentId;
      current = this.options.lookupEntry?.(parentId);
      if (current === undefined) {
        this.fail(
          new Error(
            `Session entry ${entry.id} references missing parent ${parentId}`,
          ),
        );
        return;
      }
    }

    for (let index = chain.length - 1; index >= 0; index -= 1) {
      this.enqueueEntry(chain[index]!);
    }
  }

  private enqueueEntry(entry: SessionEntry): void {
    if (this.recordedEntryIds.has(entry.id)) {
      return;
    }
    this.recordedEntryIds.add(entry.id);
    const text = extractEventText({
      kind: "entry",
      payload: { entry },
    });
    const steer = this.takeMatchingSteer(entry, text);
    const kind: EventKind = steer === null ? "entry" : "steer";
    const actor = steer === null ? entryActor(entry) : steer.actor;
    const evidence = steer?.evidence ?? [];
    const entryJson = JSON.stringify(entry);
    const shouldOffload =
      Buffer.byteLength(entryJson, "utf8") >
      this.options.blobThresholdBytes;

    this.enqueue(async () => {
      let payloadEntry: SessionEntry | null = null;
      let blob: EventBlobDigest | null = null;
      if (shouldOffload) {
        const bytes = Buffer.from(entryJson, "utf8");
        const sha256 = createHash("sha256").update(bytes).digest("hex");
        const key = `events/${this.options.sessionId}/${sha256}.json`;
        blob = await this.retry(() =>
          this.options.blobs.putBlob(key, bytes, "application/json"),
        );
      } else {
        // Pi writes explicit `undefined` fields on compaction and branch
        // summaries. Canonical payloads are JSON, so normalize the exact bytes
        // the blob path would have stored instead of passing those through.
        payloadEntry = JSON.parse(entryJson) as SessionEntry;
      }

      const payload: EntryEventPayload = {
        entry: payloadEntry as unknown as EntryEventPayload["entry"],
        blob,
        text,
        entry_id: entry.id,
        entry_type: entry.type,
        parent_id: entry.parentId,
        timestamp: entry.timestamp,
        evidence,
      };
      await this.appendEvent({
        actor,
        kind,
        payload,
        ts: entry.timestamp,
      });
    });
  }

  private fail(error: Error): void {
    if (this.fatalError !== null) {
      return;
    }
    this.fatalError = error;
    this.options.onFatal?.(error);
  }

  async flush(): Promise<void> {
    await this.tail;
    if (this.fatalError !== null) {
      throw this.fatalError;
    }
  }

  get fatal(): Error | null {
    return this.fatalError;
  }

  private takeMatchingSteer(
    entry: SessionEntry,
    text: string,
  ): PendingSteer | null {
    if (
      entry.type !== "message" ||
      entry.message.role !== "user" ||
      this.pendingSteers.length === 0
    ) {
      return null;
    }
    const index = this.pendingSteers.findIndex(
      (candidate) => candidate.text.trim() === text.trim(),
    );
    if (index < 0) {
      return null;
    }
    const [matched] = this.pendingSteers.splice(index, 1);
    return matched ?? null;
  }

  /**
   * Proxy decisions share the entry tail: the Hub derives needs_human from
   * append order, so a decision must never overtake an entry the recorder
   * already accepted.
   */
  async appendProxyDecision(
    payload: ProxyDecisionPayload,
  ): Promise<CanonicalEvent> {
    return this.enqueueWithResult(() =>
      this.appendEvent({
        actor: "proxy",
        kind: "proxy_decision",
        payload,
        ts: nowRfc3339(),
      }),
    );
  }

  async appendNeedsHuman(
    payload: ProxyNeedsHumanPayload,
  ): Promise<CanonicalEvent> {
    return this.enqueueWithResult(() =>
      this.appendEvent({
        actor: "proxy",
        kind: "needs_human",
        payload,
        ts: nowRfc3339(),
      }),
    );
  }

  /**
   * A guard judgment shares the same tail, so the record of a block is durable
   * before the tool result carrying the refusal reaches the model.
   */
  async appendGuardDecision(
    payload: GuardDecisionPayload,
  ): Promise<CanonicalEvent> {
    return this.enqueueWithResult(() =>
      this.appendEvent({
        actor: "guard",
        kind: "guard_decision",
        payload,
        ts: nowRfc3339(),
      }),
    );
  }

  /**
   * Turn usage shares the entry tail so a turn's totals cannot land before the
   * entries they account for. The session id travels with the payload because
   * the usage hook receives it from the plugin context, and a recorder must not
   * silently file another session's turn under its own id.
   */
  async appendTurnUsage(
    input: TurnUsagePayload & { session_id: string },
  ): Promise<CanonicalEvent> {
    const { session_id: sessionId, ...payload } = input;
    return this.enqueueWithResult(() => {
      if (sessionId !== this.options.sessionId) {
        throw new Error(
          `Turn usage for session ${sessionId} reached the recorder for ${this.options.sessionId}`,
        );
      }
      return this.appendEvent({
        actor: "agent",
        kind: "turn_usage",
        payload,
        ts: nowRfc3339(),
      });
    });
  }

  /** The newest event this recorder made durable, used to anchor judgments. */
  lastRecordedEventId(): string | null {
    return this.lastEventId;
  }

  private async enqueueEvent(input: {
    actor: Actor;
    kind: EventKind;
    payload: unknown;
    ts: string;
  }): Promise<void> {
    await this.enqueueWithResult(() => this.appendEvent(input));
  }

  /** Enqueue for streaming entries: failures surface through `fatal`. */
  private enqueue(operation: () => Promise<void>): void {
    void this.enqueueWithResult(operation).catch(() => undefined);
  }

  /** Enqueue for command-originated writes: the caller awaits the result. */
  private enqueueWithResult<T>(operation: () => Promise<T>): Promise<T> {
    const run = this.tail.then(async () => {
      if (this.fatalError !== null) {
        throw this.fatalError;
      }
      try {
        return await operation();
      } catch (error) {
        const failure =
          error instanceof Error ? error : new Error(String(error));
        this.fail(failure);
        throw failure;
      }
    });
    this.tail = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }

  private async appendEvent(input: {
    actor: Actor;
    kind: EventKind;
    payload: unknown;
    ts: string;
  }): Promise<CanonicalEvent> {
    const binding = this.options.binding;
    const meta: EventMeta = {
      node_id: this.options.nodeId,
      host_os: this.options.hostOs,
      project_id: binding.projectId,
      git_head: binding.git.head,
      generation: this.options.generation,
    };
    const event: CanonicalEvent = createCanonicalEvent({
      session_id: this.options.sessionId,
      parent_session_id: null,
      actor: input.actor,
      kind: input.kind,
      payload: input.payload,
      meta,
      event_id: newUuidv7(),
      ts: input.ts,
    });
    await this.retry(() => this.options.writer.appendEvent(event));
    this.lastEventId = event.event_id;
    return event;
  }

  private async retry<T>(operation: () => Promise<T>): Promise<T> {
    let lastError: unknown;
    for (
      let attempt = 1;
      attempt <= this.options.maxAttempts;
      attempt += 1
    ) {
      try {
        return await operation();
      } catch (error) {
        lastError = error;
        if (!isRetryable(error) || attempt === this.options.maxAttempts) {
          throw error;
        }
        await sleep(this.options.baseDelayMs * 2 ** (attempt - 1));
      }
    }
    throw lastError;
  }
}


