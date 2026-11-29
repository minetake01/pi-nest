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
  type ProxyDecisionPayload,
  type ProxyNeedsHumanPayload,
  type SessionEndPayload,
  type SessionEndReason,
  type SteeringActor,
  type SteeringEvidence,
  type EntryEventPayload,
  type SessionMetaPayload,
} from "@pi-nest/shared";
import type { SessionEntry } from "@earendil-works/pi-coding-agent";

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
  projectId: string | null;
  generation: number;
  gitHead: string | null;
  gitBranch: string | null;
  blobThresholdBytes: number;
  maxAttempts: number;
  baseDelayMs: number;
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
 */
export class EventRecorder {
  private readonly options: EventRecorderOptions;
  private tail: Promise<void> = Promise.resolve();
  private fatalError: Error | null = null;
  private readonly pendingSteers: PendingSteer[] = [];
  private readonly recordedEntryIds = new Set<string>();

  constructor(options: EventRecorderOptions) {
    this.options = options;
  }

  async recordSessionMeta(
    cwd: string,
    title: string | null,
  ): Promise<void> {
    const payload: SessionMetaPayload = {
      cwd,
      title,
      git_branch: this.options.gitBranch,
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
    if (this.fatalError !== null) {
      return;
    }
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
      let payloadEntry: SessionEntry | null = entry;
      let blob: EventBlobDigest | null = null;
      if (shouldOffload) {
        const bytes = Buffer.from(entryJson, "utf8");
        const sha256 = createHash("sha256").update(bytes).digest("hex");
        const key = `events/${this.options.sessionId}/${sha256}.json`;
        blob = await this.retry(() =>
          this.options.blobs.putBlob(key, bytes, "application/json"),
        );
        payloadEntry = null;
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

  private async enqueueEvent(input: {
    actor: Actor;
    kind: EventKind;
    payload: unknown;
    ts: string;
  }): Promise<void> {
    await this.enqueueWithResult(() => this.appendEvent(input));
  }

  private enqueue(operation: () => Promise<void>): void {
    void this.enqueueWithResult(operation).catch(() => undefined);
  }

  private enqueueWithResult<T>(operation: () => Promise<T>): Promise<T> {
    const run = this.tail.then(async () => {
      if (this.fatalError !== null) {
        throw this.fatalError;
      }
      try {
        return await operation();
      } catch (error) {
        this.fatalError =
          error instanceof Error ? error : new Error(String(error));
        this.options.onFatal?.(this.fatalError);
        throw this.fatalError;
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
    const meta: EventMeta = {
      node_id: this.options.nodeId,
      host_os: this.options.hostOs,
      project_id: this.options.projectId,
      git_head: this.options.gitHead,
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
