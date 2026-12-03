import { createHash } from "node:crypto";
import {
  HubClientError,
  createCanonicalEvent,
  newUuidv7,
  nowRfc3339,
  type Actor,
  type CanonicalEvent,
  type EventBlobDigest,
  type EventKind,
  type EventMeta,
  type HostOs,
  type HubBlobStore,
  type HubEventWriter,
  type ObserverNotePayload,
  type PermissionPayload,
  type SessionMetaPayload,
  type SessionWorkspacePayload,
  type ToolCallPayload,
  type ToolResultPayload,
  type TurnUsagePayload,
  type UserMessagePayload,
} from "@pi-nest/shared";
import type { SessionBinding } from "./binding.js";

export interface EventRecorderOptions {
  writer: HubEventWriter;
  blobs: HubBlobStore;
  sessionId: string;
  nodeId: string;
  hostOs: HostOs;
  binding: SessionBinding;
  generation: number;
  blobThresholdBytes?: number;
  maxAttempts?: number;
  baseDelayMs?: number;
  onFatal?: (error: Error) => void;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function isRetryable(error: unknown): boolean {
  if (error instanceof HubClientError) return error.retryable;
  return true;
}

/**
 * Single serialized append tail per session writing harness-agnostic canonical
 * events to the Hub with outbox retry and large-payload Blob offloading.
 */
export class EventRecorder {
  private readonly options: EventRecorderOptions;
  private readonly blobThresholdBytes: number;
  private readonly maxAttempts: number;
  private readonly baseDelayMs: number;
  private tail: Promise<void> = Promise.resolve();
  private fatalError: Error | null = null;
  private lastEventId: string | null = null;

  constructor(options: EventRecorderOptions) {
    this.options = options;
    this.blobThresholdBytes = options.blobThresholdBytes ?? 256 * 1024;
    this.maxAttempts = options.maxAttempts ?? 6;
    this.baseDelayMs = options.baseDelayMs ?? 250;
  }

  get currentEventId(): string | null {
    return this.lastEventId;
  }

  get fatal(): Error | null {
    return this.fatalError;
  }

  async flush(): Promise<void> {
    await this.tail;
    if (this.fatalError !== null) {
      throw this.fatalError;
    }
  }

  recordSessionMeta(payload: SessionMetaPayload): Promise<CanonicalEvent> {
    return this.enqueueResult("system", "session_meta", payload);
  }

  recordSessionWorkspace(
    payload: SessionWorkspacePayload,
  ): Promise<CanonicalEvent> {
    return this.enqueueResult("system", "session_workspace", payload);
  }

  recordUserMessage(payload: UserMessagePayload): Promise<CanonicalEvent> {
    return this.enqueueResult(
      payload.source === "observer_steer" ? "observer" : "user",
      "user_message",
      payload,
    );
  }

  recordThought(text: string): Promise<CanonicalEvent> {
    return this.enqueueResult("agent", "thought", { text });
  }

  async recordAssistantMessage(text: string): Promise<CanonicalEvent> {
    const bytes = Buffer.byteLength(text, "utf8");
    if (bytes > this.blobThresholdBytes) {
      const blob = await this.uploadBlob(text);
      return this.enqueueResult("agent", "assistant_message", {
        text: text.slice(0, 4000),
        blob,
      });
    }
    return this.enqueueResult("agent", "assistant_message", { text });
  }

  recordToolCall(payload: ToolCallPayload): Promise<CanonicalEvent> {
    return this.enqueueResult("agent", "tool_call", payload);
  }

  async recordToolResult(payload: ToolResultPayload): Promise<CanonicalEvent> {
    const bytes = Buffer.byteLength(payload.text, "utf8");
    if (bytes > this.blobThresholdBytes) {
      const blob = await this.uploadBlob(payload.text);
      return this.enqueueResult("agent", "tool_result", {
        ...payload,
        text: payload.text.slice(0, 4000),
        blob,
      });
    }
    return this.enqueueResult("agent", "tool_result", payload);
  }

  recordPermission(payload: PermissionPayload): Promise<CanonicalEvent> {
    return this.enqueueResult(
      payload.decided_by === "user" ? "user" : "gate",
      "permission",
      payload,
    );
  }

  recordObserverNote(payload: ObserverNotePayload): Promise<CanonicalEvent> {
    return this.enqueueResult("observer", "observer_note", payload);
  }

  recordTurnUsage(payload: TurnUsagePayload): Promise<CanonicalEvent> {
    return this.enqueueResult("system", "turn_usage", payload);
  }

  private async uploadBlob(text: string): Promise<EventBlobDigest> {
    const data = Buffer.from(text, "utf8");
    const sha256 = createHash("sha256").update(data).digest("hex");
    const key = `events/${this.options.sessionId}/${sha256}.txt`;
    return this.options.blobs.putBlob(key, data, "text/plain; charset=utf-8");
  }

  private enqueueResult<T>(
    actor: Actor,
    kind: EventKind,
    payload: T,
  ): Promise<CanonicalEvent<T>> {
    let result!: CanonicalEvent<T>;
    const run = async (): Promise<void> => {
      if (this.fatalError !== null) {
        throw this.fatalError;
      }
      const meta: EventMeta = {
        node_id: this.options.nodeId,
        host_os: this.options.hostOs,
        project_id: this.options.binding.projectId,
        git_head: this.options.binding.git.head,
        generation: this.options.generation,
      };
      const event = createCanonicalEvent({
        event_id: newUuidv7(),
        session_id: this.options.sessionId,
        parent_session_id: null,
        ts: nowRfc3339(),
        actor,
        kind,
        payload,
        meta,
      });
      await this.writeWithRetry(event);
      this.lastEventId = event.event_id;
      result = event;
    };
    const next = this.tail.then(run, run);
    this.tail = next.catch((err) => {
      const error = err instanceof Error ? err : new Error(String(err));
      if (this.fatalError === null) {
        this.fatalError = error;
        this.options.onFatal?.(error);
      }
    });
    return next.then(() => result);
  }

  private async writeWithRetry(event: CanonicalEvent): Promise<void> {
    let attempt = 0;
    while (true) {
      try {
        await this.options.writer.appendEvent(event);
        return;
      } catch (error) {
        attempt += 1;
        if (!isRetryable(error) || attempt >= this.maxAttempts) {
          throw error;
        }
        await sleep(this.baseDelayMs * Math.pow(2, attempt - 1));
      }
    }
  }
}
