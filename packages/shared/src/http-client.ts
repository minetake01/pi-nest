import { createHash } from "node:crypto";
import type { EventBlobDigest } from "./payloads.js";
import type {
  CanonicalEvent,
  EventReadQuery,
  EventSearchQuery,
  SessionSummary,
} from "./events.js";
import type { HubClient, NodeIdentity, RunnerCursor } from "./hub-client.js";
import { HubClientError } from "./hub-client.js";
import type { CreateProjectInput, Project } from "./projects.js";
import type {
  MemoryChangeRecord,
  MemoryRunPayload,
  MemoryRunRecord,
} from "./memory-run.js";

export interface HubHttpClientOptions {
  baseUrl: string;
  token: string;
  requestTimeoutMs?: number;
}

interface ErrorEnvelope {
  error?: { code?: string; message?: string };
}

function isRetryable(status: number): boolean {
  return status === 429 || status >= 500;
}

/**
 * HTTP transport for the Hub. It lives in `shared` because both `pi-node` and
 * Memory Runner are hosts that need the same typed client, not because the Hub
 * owns a network-facing SDK.
 */
export class HubHttpClient implements HubClient {
  readonly baseUrl: string;
  private readonly token: string;
  private readonly requestTimeoutMs: number;
  private nodeEpoch: number | null = null;

  constructor(options: HubHttpClientOptions) {
    this.baseUrl = options.baseUrl.replace(/\/+$/, "");
    this.token = options.token;
    this.requestTimeoutMs = options.requestTimeoutMs ?? 30_000;
  }

  setNodeEpoch(epoch: number): void {
    this.nodeEpoch = epoch;
  }

  /**
   * Resolve the node id bound to this credential. `null` means the Hub predates
   * the endpoint, so the node must fall back to its configured id.
   */
  async getNodeIdentity(): Promise<NodeIdentity | null> {
    const response = await this.send("GET", "/api/nodes/identity");
    if (response.status === 404) {
      return null;
    }
    await this.ensureOk(response);
    const body = (await response.json()) as { node_id?: string | null };
    if (body.node_id === undefined) {
      throw new HubClientError("Hub returned no node identity");
    }
    return { node_id: body.node_id };
  }

  async health(): Promise<void> {
    const response = await this.send("GET", "/healthz", undefined, false);
    if (!response.ok) {
      throw new HubClientError("Hub health check failed", {
        status: response.status,
        retryable: isRetryable(response.status),
      });
    }
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    const response = await this.send(
      "GET",
      `/api/events/${encodeURIComponent(eventId)}`,
    );
    if (response.status === 404) {
      return null;
    }
    await this.ensureOk(response);
    const body = (await response.json()) as { event?: CanonicalEvent };
    if (body.event === undefined) {
      throw new HubClientError("Hub returned no event");
    }
    return body.event;
  }

  async readEvents(query: EventReadQuery): Promise<CanonicalEvent[]> {
    const params = new URLSearchParams();
    if (query.session_id !== undefined) {
      params.set("session_id", query.session_id);
    }
    if (query.project_id !== undefined) {
      params.set("project_id", query.project_id);
    }
    if (query.after_seq !== undefined) {
      params.set("after_seq", String(query.after_seq));
    }
    if (query.before_seq !== undefined) {
      params.set("before_seq", String(query.before_seq));
    }
    if (query.after_event_id !== undefined) {
      params.set("after_event_id", query.after_event_id);
    }
    for (const kind of query.kinds ?? []) {
      params.append("kind", kind);
    }
    for (const actor of query.actors ?? []) {
      params.append("actor", actor);
    }
    if (query.limit !== undefined) {
      params.set("limit", String(query.limit));
    }
    const response = await this.send("GET", `/api/events?${params.toString()}`);
    await this.ensureOk(response);
    const body = (await response.json()) as { events?: CanonicalEvent[] };
    return body.events ?? [];
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    const params = new URLSearchParams({ q: query.query });
    if (query.session_id !== undefined) {
      params.set("session_id", query.session_id);
    }
    if (query.project_id !== undefined) {
      params.set("project_id", query.project_id);
    }
    if (query.limit !== undefined) {
      params.set("limit", String(query.limit));
    }
    const response = await this.send(
      "GET",
      `/api/events/search?${params.toString()}`,
    );
    await this.ensureOk(response);
    const body = (await response.json()) as { events?: CanonicalEvent[] };
    return body.events ?? [];
  }

  async listSessions(query: {
    project_id?: string | null;
    status?: string;
    limit?: number;
  } = {}): Promise<SessionSummary[]> {
    const params = new URLSearchParams();
    if (query.project_id !== undefined && query.project_id !== null) {
      params.set("project_id", query.project_id);
    }
    if (query.status !== undefined) {
      params.set("status", query.status);
    }
    if (query.limit !== undefined) {
      params.set("limit", String(query.limit));
    }
    const response = await this.send(
      "GET",
      `/api/sessions?${params.toString()}`,
    );
    await this.ensureOk(response);
    const body = (await response.json()) as { sessions?: SessionSummary[] };
    return body.sessions ?? [];
  }

  async appendEvent(event: CanonicalEvent): Promise<void> {
    const response = await this.send("POST", "/api/events", event);
    if (response.status === 409) {
      let code: string | undefined;
      try {
        const body = (await response.json()) as ErrorEnvelope;
        code = body.error?.code;
      } catch {
        // The status is still a conflict.
      }
      if (code === "duplicate_event") {
        return;
      }
      throw new HubClientError(
        `Hub rejected event ${event.event_id} with conflict ${code ?? "unknown"}`,
        { status: 409, code: code ?? null, retryable: false },
      );
    }
    await this.ensureOk(response);
  }

  async appendMemoryRun(payload: MemoryRunPayload): Promise<MemoryRunRecord> {
    const response = await this.send("POST", "/api/memory-runs", payload);
    await this.ensureOk(response);
    const body = (await response.json()) as { run?: MemoryRunRecord };
    if (body.run === undefined) {
      throw new HubClientError("Hub returned no Memory Runner record");
    }
    return body.run;
  }

  async listMemoryChanges(runId: string): Promise<MemoryChangeRecord[]> {
    const response = await this.send(
      "GET",
      `/api/memory-runs/${encodeURIComponent(runId)}/changes`,
    );
    await this.ensureOk(response);
    const body = (await response.json()) as { changes?: MemoryChangeRecord[] };
    return body.changes ?? [];
  }

  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    const response = await this.send(
      "PUT",
      `/api/blobs/${encodeURIComponent(key)}`,
      data,
      true,
      contentType,
    );
    await this.ensureOk(response);
    return {
      key,
      sha256: createHash("sha256").update(data).digest("hex"),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(key: string): Promise<Uint8Array> {
    const response = await this.send(
      "GET",
      `/api/blobs/${encodeURIComponent(key)}`,
    );
    if (response.status === 404) {
      throw new HubClientError(`Blob ${key} does not exist`, {
        status: 404,
        code: "blob_not_found",
      });
    }
    await this.ensureOk(response);
    return new Uint8Array(await response.arrayBuffer());
  }

  async findProjectByAlias(alias: string): Promise<Project | null> {
    const response = await this.send(
      "GET",
      `/api/projects/resolve?alias=${encodeURIComponent(alias)}`,
    );
    if (response.status === 404) {
      return null;
    }
    await this.ensureOk(response);
    const body = (await response.json()) as { project?: Project };
    if (body.project === undefined) {
      throw new HubClientError("Hub returned no project");
    }
    return body.project;
  }

  async createProject(input: CreateProjectInput): Promise<Project> {
    const response = await this.send("POST", "/api/projects", {
      ...input,
      ...(input.aliases === undefined ? {} : { aliases: input.aliases }),
    });
    await this.ensureOk(response);
    const body = (await response.json()) as { project?: Project };
    if (body.project === undefined) {
      throw new HubClientError("Hub returned no project");
    }
    return body.project;
  }

  async addProjectAlias(projectId: string, alias: string): Promise<Project> {
    const response = await this.send(
      "POST",
      `/api/projects/${encodeURIComponent(projectId)}/aliases`,
      { alias },
    );
    await this.ensureOk(response);
    const body = (await response.json()) as { project?: Project };
    if (body.project === undefined) {
      throw new HubClientError("Hub returned no project");
    }
    return body.project;
  }

  async listProjects(): Promise<Project[]> {
    const response = await this.send("GET", "/api/projects");
    await this.ensureOk(response);
    const body = (await response.json()) as { projects?: Project[] };
    return body.projects ?? [];
  }

  async getCursor(name: string): Promise<RunnerCursor | null> {
    const response = await this.send(
      "GET",
      `/api/cursors/${encodeURIComponent(name)}`,
    );
    if (response.status === 404) {
      return null;
    }
    await this.ensureOk(response);
    const body = (await response.json()) as { cursor?: RunnerCursor };
    if (body.cursor === undefined) {
      throw new HubClientError("Hub returned no cursor");
    }
    return body.cursor;
  }

  async setCursor(
    name: string,
    lastProcessedEventId: string,
    expectedEventId: string | null,
  ): Promise<RunnerCursor> {
    const response = await this.send(
      "PUT",
      `/api/cursors/${encodeURIComponent(name)}`,
      {
        last_processed_event_id: lastProcessedEventId,
        expected_event_id: expectedEventId,
      },
    );
    await this.ensureOk(response);
    const body = (await response.json()) as { cursor?: RunnerCursor };
    if (body.cursor === undefined) {
      throw new HubClientError("Hub returned no cursor");
    }
    return body.cursor;
  }

  private async send(
    method: string,
    path: string,
    body?: unknown,
    authenticated = true,
    contentType?: string,
  ): Promise<Response> {
    const headers: Record<string, string> = {};
    if (authenticated) {
      headers["Authorization"] = `Bearer ${this.token}`;
    }
    if (
      authenticated &&
      this.nodeEpoch !== null &&
      method === "POST" &&
      path === "/api/events"
    ) {
      headers["X-PiNest-Node-Epoch"] = String(this.nodeEpoch);
    }
    let payload: string | Uint8Array | undefined;
    if (body !== undefined) {
      if (body instanceof Uint8Array) {
        payload = body;
        headers["Content-Type"] = contentType ?? "application/octet-stream";
      } else {
        payload = JSON.stringify(body);
        headers["Content-Type"] = "application/json";
      }
    }

    const init: RequestInit = {
      method,
      headers,
      signal: AbortSignal.timeout(this.requestTimeoutMs),
    };
    if (payload !== undefined) {
      init.body = payload as NonNullable<RequestInit["body"]>;
    }

    try {
      return await fetch(`${this.baseUrl}${path}`, init);
    } catch (error) {
      throw new HubClientError(
        `Hub request ${method} ${path} failed: ${String(error)}`,
        { retryable: true, cause: error },
      );
    }
  }

  private async ensureOk(response: Response): Promise<void> {
    if (response.ok) {
      return;
    }
    let envelope: ErrorEnvelope = {};
    try {
      envelope = (await response.json()) as ErrorEnvelope;
    } catch {
      // The status still carries the failure.
    }
    throw new HubClientError(
      envelope.error?.message ??
        `Hub request failed with status ${response.status}`,
      {
        status: response.status,
        code: envelope.error?.code ?? null,
        retryable: isRetryable(response.status),
      },
    );
  }
}
