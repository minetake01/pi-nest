import { defineTool, type ExtensionFactory } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import type { HubReader } from "@pi-nest/shared";
import {
  summarizeEvent,
  type HubSyncDependencies,
} from "./evidence.js";

export {
  SteeringEvidenceError,
  summarizeEvent,
  verifySteeringEvidence,
  type HubSyncDependencies,
} from "./evidence.js";

const SESSION_STATUS = Type.Union([
  Type.Literal("idle"),
  Type.Literal("active"),
  Type.Literal("needs_human"),
  Type.Literal("closed"),
]);

function textResult(value: unknown): {
  content: Array<{ type: "text"; text: string }>;
  details: unknown;
} {
  return {
    content: [
      {
        type: "text",
        text: JSON.stringify(value, null, 2),
      },
    ],
    details: value,
  };
}

function sessionListTool(reader: HubReader) {
  return defineTool({
    name: "session_list",
    label: "List sessions",
    description:
      "List sessions known to the PiNest Hub across every node. Use it to discover sessions in the current or another project.",
    parameters: Type.Object({
      project_id: Type.Optional(Type.String()),
      status: Type.Optional(SESSION_STATUS),
      limit: Type.Optional(Type.Integer({ minimum: 1, maximum: 1000 })),
    }),
    async execute(_toolCallId, params) {
      const sessions = await reader.listSessions({
        ...(params.project_id === undefined
          ? {}
          : { project_id: params.project_id }),
        ...(params.status === undefined ? {} : { status: params.status }),
        ...(params.limit === undefined ? {} : { limit: params.limit }),
      });
      return textResult({
        sessions: sessions.map((session) => ({
          session_id: session.session_id,
          parent_session_id: session.parent_session_id,
          project_id: session.project_id,
          node_id: session.node_id,
          status: session.status,
          needs_human: session.needs_human,
          updated_at: session.updated_at,
          cwd: session.cwd,
          title: session.title,
        })),
      });
    },
  });
}

function sessionSearchTool(reader: HubReader) {
  return defineTool({
    name: "session_search",
    label: "Search sessions",
    description:
      "Search the canonical event text of every session, including sessions running on other nodes.",
    parameters: Type.Object({
      query: Type.String({ minLength: 1 }),
      project_id: Type.Optional(Type.String()),
      limit: Type.Optional(Type.Integer({ minimum: 1, maximum: 500 })),
    }),
    async execute(_toolCallId, params) {
      const events = await reader.searchEvents({
        query: params.query,
        ...(params.project_id === undefined
          ? {}
          : { project_id: params.project_id }),
        ...(params.limit === undefined ? {} : { limit: params.limit }),
      });
      return textResult({ events: events.map(summarizeEvent) });
    },
  });
}

function sessionReadTool(reader: HubReader) {
  return defineTool({
    name: "session_read",
    label: "Read session",
    description:
      "Read canonical events from one session, optionally after a known event id. Use it to inspect another node's session without interrupting it.",
    parameters: Type.Object({
      session_id: Type.String({ minLength: 1 }),
      after_event_id: Type.Optional(Type.String()),
      limit: Type.Optional(Type.Integer({ minimum: 1, maximum: 5000 })),
    }),
    async execute(_toolCallId, params) {
      const events = await reader.readEvents({
        session_id: params.session_id,
        ...(params.after_event_id === undefined
          ? {}
          : { after_event_id: params.after_event_id }),
        ...(params.limit === undefined ? {} : { limit: params.limit }),
      });
      return textResult({ events: events.map(summarizeEvent) });
    },
  });
}

/**
 * The Pi extension exposed to `pi-node`. The Hub client is injected by the host
 * because the plugin never owns a network identity of its own.
 */
export function createHubSyncExtension(
  deps: HubSyncDependencies,
): ExtensionFactory {
  return (pi) => {
    pi.registerTool(sessionListTool(deps.reader));
    pi.registerTool(sessionSearchTool(deps.reader));
    pi.registerTool(sessionReadTool(deps.reader));
  };
}
