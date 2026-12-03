import type {
  AgentPermissionRequest,
  AgentTimelineItem,
  ToolCallDetail,
} from "@getpaseo/protocol/agent-types";
import {
  createCanonicalEvent,
  type CanonicalEvent,
  type EventMeta,
} from "@pi-nest/shared";

export function extractPermissionCommand(
  request: AgentPermissionRequest,
): string | null {
  if (request.detail?.type === "shell" && request.detail.command.trim()) {
    return request.detail.command;
  }
  const input = request.input;
  if (typeof input === "object" && input !== null) {
    const cmd = input["command"] ?? input["cmd"];
    if (typeof cmd === "string" && cmd.trim().length > 0) {
      return cmd;
    }
  }
  return null;
}

function summarizeToolInput(detail: ToolCallDetail): Record<string, unknown> {
  switch (detail.type) {
    case "shell":
      return {
        command: detail.command,
        ...(detail.cwd === undefined ? {} : { cwd: detail.cwd }),
      };
    case "read":
      return { filePath: detail.filePath };
    case "edit":
      return { filePath: detail.filePath };
    case "write":
      return { filePath: detail.filePath };
    case "search":
      return { query: detail.query };
    case "fetch":
      return { url: detail.url };
    case "unknown":
      return typeof detail.input === "object" && detail.input !== null
        ? (detail.input as Record<string, unknown>)
        : { input: detail.input };
    default:
      return { type: detail.type };
  }
}

function summarizeToolOutput(detail: ToolCallDetail): string {
  switch (detail.type) {
    case "shell":
      return detail.output ?? "";
    case "read":
      return detail.content ?? "";
    case "edit":
      return detail.unifiedDiff ?? "";
    case "write":
      return detail.content ?? "";
    case "search":
      return detail.content ?? (detail.filePaths?.join("\n") ?? "");
    case "fetch":
      return detail.result ?? "";
    case "plain_text":
      return detail.text ?? "";
    case "plan":
      return detail.text;
    case "unknown":
      return typeof detail.output === "string"
        ? detail.output
        : JSON.stringify(detail.output ?? "");
    default:
      return "";
  }
}

export function mapTimelineItemToEvents(
  sessionId: string,
  item: AgentTimelineItem,
  meta: EventMeta,
  ts: string,
): CanonicalEvent[] {
  switch (item.type) {
    case "user_message":
      return [
        createCanonicalEvent({
          session_id: sessionId,
          actor: "user",
          kind: "user_message",
          payload: { text: item.text, steer: false },
          meta,
          ts,
        }),
      ];
    case "reasoning":
      if (!item.text.trim()) return [];
      return [
        createCanonicalEvent({
          session_id: sessionId,
          actor: "agent",
          kind: "thought",
          payload: { text: item.text },
          meta,
          ts,
        }),
      ];
    case "assistant_message":
      if (!item.text.trim()) return [];
      return [
        createCanonicalEvent({
          session_id: sessionId,
          actor: "agent",
          kind: "assistant_message",
          payload: { text: item.text },
          meta,
          ts,
        }),
      ];
    case "tool_call": {
      const events: CanonicalEvent[] = [
        createCanonicalEvent({
          session_id: sessionId,
          actor: "agent",
          kind: "tool_call",
          payload: {
            tool_call_id: item.callId,
            name: item.name,
            input: summarizeToolInput(item.detail),
          },
          meta,
          ts,
        }),
      ];
      if (item.status === "completed" || item.status === "failed") {
        const isError = item.status === "failed";
        const output = isError
          ? typeof item.error === "string"
            ? item.error
            : JSON.stringify(item.error ?? summarizeToolOutput(item.detail))
          : summarizeToolOutput(item.detail);
        events.push(
          createCanonicalEvent({
            session_id: sessionId,
            actor: "agent",
            kind: "tool_result",
            payload: {
              tool_call_id: item.callId,
              name: item.name,
              status: isError ? "failed" : "completed",
              text: output.slice(0, 32_000),
            },
            meta,
            ts,
          }),
        );
      }
      return events;
    }
    case "compaction":
      if (item.status !== "completed") return [];
      return [
        createCanonicalEvent({
          session_id: sessionId,
          actor: "system",
          kind: "compaction",
          payload: {
            summary: `Context compacted (${item.trigger ?? "auto"})`,
          },
          meta,
          ts,
        }),
      ];
    default:
      return [];
  }
}
