import { createHash } from "node:crypto";
import {
  HubClientError,
  extractEventText,
  memoryScopesForProject,
  parseEventKind,
  parseMemoryPatch,
  type CanonicalEvent,
  type EventKind,
  type HubBlobStore,
  type HubReader,
  type MemoryScope,
} from "@pi-nest/shared";
import { BlobMemoryProvider } from "@pi-nest/memory";
import { BlobNotFoundError } from "../errors.js";
import type { Hub } from "../hub.js";
import type { AuthPrincipal } from "../auth/token-verifier.js";

export interface McpToolDefinition {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

const READ_TOOLS: McpToolDefinition[] = [
  {
    name: "memory_search",
    description:
      "Search curated PiNest memory (global + optional project scope) by keywords or natural language.",
    inputSchema: {
      type: "object",
      properties: {
        query: { type: "string", description: "Search query." },
        project_id: {
          type: "string",
          description: "Optional project id to include alongside global scope.",
        },
        limit: { type: "integer", minimum: 1, maximum: 50 },
      },
      required: ["query"],
    },
  },
  {
    name: "memory_get",
    description: "Fetch a single PiNest memory unit by id, including its source citations.",
    inputSchema: {
      type: "object",
      properties: {
        id: { type: "string" },
        project_id: { type: "string" },
      },
      required: ["id"],
    },
  },
  {
    name: "session_list",
    description: "List sessions recorded in PiNest Hub across all nodes.",
    inputSchema: {
      type: "object",
      properties: {
        project_id: { type: "string" },
        limit: { type: "integer", minimum: 1, maximum: 200 },
      },
    },
  },
  {
    name: "session_search",
    description: "Search across all recorded session events in PiNest Hub.",
    inputSchema: {
      type: "object",
      properties: {
        query: { type: "string" },
        project_id: { type: "string" },
        session_id: { type: "string" },
        limit: { type: "integer", minimum: 1, maximum: 100 },
      },
      required: ["query"],
    },
  },
  {
    name: "session_read",
    description: "Read chronological events from a specific session in PiNest Hub.",
    inputSchema: {
      type: "object",
      properties: {
        session_id: { type: "string" },
        after_event_id: { type: "string" },
        limit: { type: "integer", minimum: 1, maximum: 500 },
      },
      required: ["session_id"],
    },
  },
  {
    name: "session_context",
    description:
      "Read the events surrounding one event in its session, in chronological order. Event text is capped at 2000 characters; use event_get for one event's complete text.",
    inputSchema: {
      type: "object",
      properties: {
        event_id: {
          type: "string",
          description: "The event at the center of the window.",
        },
        before: {
          type: "integer",
          minimum: 0,
          maximum: 20,
          description: "Number of preceding events to include. Defaults to 3.",
        },
        after: {
          type: "integer",
          minimum: 0,
          maximum: 20,
          description: "Number of following events to include. Defaults to 3.",
        },
      },
      required: ["event_id"],
    },
  },
  {
    name: "event_get",
    description:
      "Fetch one canonical event by id with its complete payload and extracted text, without truncation.",
    inputSchema: {
      type: "object",
      properties: {
        event_id: { type: "string" },
      },
      required: ["event_id"],
    },
  },
];

const MEMORY_RUNNER_TOOLS: McpToolDefinition[] = [
  {
    name: "events_after",
    description:
      "Forward-scan canonical events across all sessions after a Hub seq cursor (Memory Runner only).",
    inputSchema: {
      type: "object",
      properties: {
        after_seq: { type: "integer", minimum: 0 },
        project_id: { type: "string" },
        kinds: { type: "array", items: { type: "string" } },
        limit: { type: "integer", minimum: 1, maximum: 500 },
      },
      required: ["after_seq"],
    },
  },
  {
    name: "memory_apply_patch",
    description:
      "Apply an idempotent MemoryPatch (put / retire) with Fail-Fast source citation verification (Memory Runner only).",
    inputSchema: {
      type: "object",
      properties: {
        patch_id: { type: "string" },
        ops: { type: "array" },
      },
      required: ["patch_id", "ops"],
    },
  },
];

function summarizeEvent(event: CanonicalEvent): Record<string, unknown> {
  return {
    event_id: event.event_id,
    seq: event.seq,
    session_id: event.session_id,
    ts: event.ts,
    actor: event.actor,
    kind: event.kind,
    project_id: event.meta.project_id,
    text: extractEventText(event).slice(0, 2000),
  };
}

function requiredStringArgument(
  args: Record<string, unknown>,
  name: string,
): string {
  const value = args[name];
  if (typeof value !== "string" || value.length === 0) {
    throw new Error(`${name} is required`);
  }
  return value;
}

function windowArgument(
  args: Record<string, unknown>,
  name: string,
  fallback: number,
): number {
  const value = args[name];
  if (value === undefined) {
    return fallback;
  }
  if (
    typeof value !== "number" ||
    !Number.isInteger(value) ||
    value < 0 ||
    value > 20
  ) {
    throw new Error(`${name} must be an integer between 0 and 20`);
  }
  return value;
}

function asHubReader(hub: Hub): HubReader {
  return {
    getEvent: (id) => hub.getEvent(id),
    readEvents: (q) => hub.readEvents(q),
    searchEvents: (q) => hub.searchEvents(q),
    listSessions: (q) =>
      hub.listSessions(
        q === undefined
          ? {}
          : {
              ...(q.project_id === undefined ? {} : { project_id: q.project_id }),
              ...(q.status === undefined
                ? {}
                : { status: q.status as never }),
              ...(q.limit === undefined ? {} : { limit: q.limit }),
            },
      ),
  };
}

function asHubBlobs(hub: Hub): HubBlobStore {
  return {
    putBlob: async (key, data, contentType) => {
      const meta = await hub.blobs.put(key, data, { contentType });
      const sha256 = createHash("sha256").update(data).digest("hex");
      return {
        key: meta.key,
        sha256,
        size: meta.size,
        ...(meta.contentType === null ? {} : { content_type: meta.contentType }),
      };
    },
    getBlob: async (key) => {
      try {
        const blob = await hub.blobs.get(key);
        return blob.data;
      } catch (error) {
        if (error instanceof BlobNotFoundError) {
          throw new HubClientError(error.message, {
            status: 404,
            code: "blob_not_found",
          });
        }
        throw error;
      }
    },
  };
}

/**
 * Standard Streamable HTTP MCP JSON-RPC 2.0 handler hosted directly by the Hub
 * at `POST /mcp`. The Pi runtime connects here to share one memory and
 * cross-session query surface.
 */
export async function handleMcpRequest(
  hub: Hub,
  principal: AuthPrincipal,
  body: unknown,
  defaultProjectId: string | null = null,
  runId: string | null = null,
): Promise<{ status: number; payload: unknown }> {
  if (typeof body !== "object" || body === null || Array.isArray(body)) {
    return {
      status: 400,
      payload: {
        jsonrpc: "2.0",
        id: null,
        error: { code: -32600, message: "Invalid JSON-RPC request" },
      },
    };
  }
  const req = body as {
    jsonrpc?: string;
    id?: string | number | null;
    method?: string;
    params?: Record<string, unknown>;
  };
  const id = req.id ?? null;
  const method = req.method;
  const isMemoryRunner = principal.scopes.includes("hub:memory");

  if (method === "notifications/initialized") {
    return { status: 202, payload: null };
  }

  if (method === "initialize") {
    return {
      status: 200,
      payload: {
        jsonrpc: "2.0",
        id,
        result: {
          protocolVersion: "2025-03-26",
          capabilities: { tools: {} },
          serverInfo: { name: "pi-nest-hub-mcp", version: "0.2.0" },
        },
      },
    };
  }

  if (method === "tools/list") {
    const tools = isMemoryRunner
      ? [...READ_TOOLS, ...MEMORY_RUNNER_TOOLS]
      : READ_TOOLS;
    return {
      status: 200,
      payload: { jsonrpc: "2.0", id, result: { tools } },
    };
  }

  if (method === "tools/call") {
    const params = req.params ?? {};
    const name = typeof params["name"] === "string" ? params["name"] : "";
    const args =
      typeof params["arguments"] === "object" && params["arguments"] !== null
        ? (params["arguments"] as Record<string, unknown>)
        : {};

    try {
      const result = await executeMcpTool(
        hub,
        isMemoryRunner,
        defaultProjectId,
        runId,
        name,
        args,
      );
      return {
        status: 200,
        payload: {
          jsonrpc: "2.0",
          id,
          result: {
            content: [{ type: "text", text: JSON.stringify(result, null, 2) }],
          },
        },
      };
    } catch (error) {
      return {
        status: 200,
        payload: {
          jsonrpc: "2.0",
          id,
          result: {
            isError: true,
            content: [
              {
                type: "text",
                text: error instanceof Error ? error.message : String(error),
              },
            ],
          },
        },
      };
    }
  }

  return {
    status: 200,
    payload: {
      jsonrpc: "2.0",
      id,
      error: { code: -32601, message: `Method not found: ${String(method)}` },
    },
  };
}

export const HARNESS_READ_TOOL_NAMES = READ_TOOLS.map((tool) => tool.name);

/**
 * Runs one read-only harness tool for the Go node's native tools. The node does
 * not need the MCP protocol for its own memory and session access; this shares
 * the same implementation as the MCP surface without exposing memory writes.
 */
export async function executeHarnessReadTool(
  hub: Hub,
  projectId: string | null,
  name: string,
  args: Record<string, unknown>,
): Promise<unknown> {
  if (!READ_TOOLS.some((tool) => tool.name === name)) {
    throw new Error(`Unknown harness read tool: ${name}`);
  }
  return executeMcpTool(hub, false, projectId, null, name, args);
}

/**
 * Runs one Memory Runner write tool for the Go runner. The Hub still checks
 * the hub:memory scope at the HTTP boundary and ties every patch to a run id.
 */
export async function executeMemoryRunnerTool(
  hub: Hub,
  runId: string,
  name: string,
  args: Record<string, unknown>,
): Promise<unknown> {
  if (!MEMORY_RUNNER_TOOLS.some((tool) => tool.name === name)) {
    throw new Error(`Unknown Memory Runner tool: ${name}`);
  }
  return executeMcpTool(hub, true, null, runId, name, args);
}

async function executeMcpTool(
  hub: Hub,
  isMemoryRunner: boolean,
  defaultProjectId: string | null,
  runId: string | null,
  name: string,
  args: Record<string, unknown>,
): Promise<unknown> {
  const reader = asHubReader(hub);
  const blobs = asHubBlobs(hub);

  const projectId =
    typeof args["project_id"] === "string" && args["project_id"].length > 0
      ? args["project_id"]
      : defaultProjectId;
  const scopes: MemoryScope[] = memoryScopesForProject(projectId);
  const provider = new BlobMemoryProvider({
    reader,
    blobs,
    projectId: () => projectId,
    readScopes: scopes,
  });

  switch (name) {
    case "memory_search": {
      const query = typeof args["query"] === "string" ? args["query"] : "";
      const limit = typeof args["limit"] === "number" ? args["limit"] : 10;
      const units = await provider.query({ scopes, query, limit });
      return { scopes, units };
    }
    case "memory_get": {
      const id = typeof args["id"] === "string" ? args["id"] : "";
      const unit = await provider.getById(id);
      return { unit };
    }
    case "event_get": {
      const eventId = requiredStringArgument(args, "event_id");
      const event = await hub.getEvent(eventId);
      return {
        event:
          event === null
            ? null
            : { ...event, text: extractEventText(event) },
      };
    }
    case "session_context": {
      const eventId = requiredStringArgument(args, "event_id");
      const before = windowArgument(args, "before", 3);
      const after = windowArgument(args, "after", 3);
      const target = await hub.getEvent(eventId);
      if (target === null) {
        throw new Error(`Event not found: ${eventId}`);
      }
      if (target.seq === undefined) {
        throw new Error(`Event ${eventId} has no Hub sequence`);
      }
      const preceding =
        before === 0
          ? []
          : await hub.readEvents({
              session_id: target.session_id,
              before_seq: target.seq,
              limit: before,
            });
      const following =
        after === 0
          ? []
          : await hub.readEvents({
              session_id: target.session_id,
              after_seq: target.seq,
              limit: after,
            });
      return {
        event_id: target.event_id,
        session_id: target.session_id,
        events: [...preceding, target, ...following].map(summarizeEvent),
      };
    }
    case "session_list": {
      const limit = typeof args["limit"] === "number" ? args["limit"] : 30;
      const sessions = await hub.listSessions({
        ...(projectId === null ? {} : { project_id: projectId }),
        limit,
      });
      return { sessions };
    }
    case "session_search": {
      const query = typeof args["query"] === "string" ? args["query"] : "";
      const limit = typeof args["limit"] === "number" ? args["limit"] : 20;
      const sessionId =
        typeof args["session_id"] === "string" ? args["session_id"] : undefined;
      const events = await hub.searchEvents({
        query,
        ...(projectId === null ? {} : { project_id: projectId }),
        ...(sessionId === undefined ? {} : { session_id: sessionId }),
        limit,
      });
      return { events: events.map(summarizeEvent) };
    }
    case "session_read": {
      const sessionId =
        typeof args["session_id"] === "string" ? args["session_id"] : "";
      const afterEventId =
        typeof args["after_event_id"] === "string"
          ? args["after_event_id"]
          : undefined;
      const limit = typeof args["limit"] === "number" ? args["limit"] : 100;
      const events = await hub.readEvents({
        session_id: sessionId,
        ...(afterEventId === undefined ? {} : { after_event_id: afterEventId }),
        limit,
      });
      return { events: events.map(summarizeEvent) };
    }
    case "events_after": {
      if (!isMemoryRunner) {
        throw new Error("events_after requires hub:memory scope");
      }
      const afterSeq =
        typeof args["after_seq"] === "number" ? args["after_seq"] : 0;
      const limit = typeof args["limit"] === "number" ? args["limit"] : 200;
      const kinds = Array.isArray(args["kinds"])
        ? (args["kinds"] as unknown[]).map((k) => parseEventKind(k))
        : undefined;
      const events = await hub.readEvents({
        after_seq: afterSeq,
        ...(projectId === null ? {} : { project_id: projectId }),
        ...(kinds === undefined || kinds.length === 0
          ? {}
          : { kinds: kinds as EventKind[] }),
        limit,
      });
      return { events: events.map(summarizeEvent) };
    }
    case "memory_apply_patch": {
      if (!isMemoryRunner) {
        throw new Error("memory_apply_patch requires hub:memory scope");
      }
      if (runId === null) {
        throw new Error("memory_apply_patch requires an active Memory Runner run");
      }
      const patch = parseMemoryPatch(args, "arguments");
      const targetScopes = new Set<MemoryScope>(["global"]);
      for (const op of patch.ops) {
        if (op.op === "put") {
          targetScopes.add(op.unit.scope);
        }
      }
      const memoryProvider = new BlobMemoryProvider({
        reader,
        blobs,
        projectId: () => projectId,
        readScopes: [...targetScopes],
      });
      return await memoryProvider.applyPatch({ ...patch, run_id: runId });
    }
    default:
      throw new Error(`Unknown MCP tool: ${name}`);
  }
}
