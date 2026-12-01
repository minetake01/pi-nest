import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  createCanonicalEvent,
  type Actor,
  type CanonicalEvent,
  type EventKind,
  type HostOs,
} from "@pi-nest/shared";

/**
 * A minimal valid `needs_human` payload. The Hub validates this kind on append,
 * so a fixture that omits its required fields is rejected rather than stored.
 */
export function needsHumanPayload(summary = "needs a human"): unknown {
  return {
    mode: "shadow",
    stage: 1,
    hook: "turn_end",
    summary,
    evidence: [],
    unit_ids: [],
  };
}

export function timestamp(index = 0): string {
  return new Date(Date.UTC(2026, 0, 1, 0, 0, index)).toISOString();
}

export interface MakeEventOptions {
  session_id?: string;
  parent_session_id?: string | null;
  actor?: Actor;
  kind?: EventKind;
  payload?: unknown;
  /** Plain prose for the default entry payload. */
  text?: string;
  project_id?: string | null;
  node_id?: string;
  host_os?: HostOs;
  ts?: string;
  event_id?: string;
  git_head?: string | null;
  generation?: number;
}

export function makeEvent(
  options: MakeEventOptions = {},
): CanonicalEvent {
  const ts = options.ts ?? timestamp();
  const text = options.text ?? "hello";
  const entryId = options.event_id ?? "entry-1";
  return createCanonicalEvent({
    session_id: options.session_id ?? "session-1",
    parent_session_id: options.parent_session_id ?? null,
    actor: options.actor ?? "user",
    kind: options.kind ?? "entry",
    payload: options.payload ?? {
      entry: {
        type: "message",
        id: entryId,
        parentId: null,
        timestamp: ts,
        message: {
          role: options.actor === "agent" ? "assistant" : "user",
          content: [{ type: "text", text }],
        },
      },
      blob: null,
      text,
      entry_id: entryId,
      entry_type: "message",
      parent_id: null,
      timestamp: ts,
      evidence: [],
    },
    meta: {
      node_id: options.node_id ?? "node-1",
      host_os: options.host_os ?? "linux",
      project_id: options.project_id ?? null,
      git_head: options.git_head ?? null,
      generation: options.generation ?? 1,
    },
    ...(options.ts === undefined ? {} : { ts: options.ts }),
    ...(options.event_id === undefined
      ? {}
      : { event_id: options.event_id }),
  });
}

export async function withTempDir<T>(
  operation: (directory: string) => Promise<T>,
): Promise<T> {
  const directory = await mkdtemp(join(tmpdir(), "pi-nest-hub-"));
  try {
    return await operation(directory);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

