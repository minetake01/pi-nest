import {
  defineTool,
  type ExtensionFactory,
} from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import {
  EVENT_KINDS,
  parseMemoryPatch,
  type EventKind,
} from "@pi-nest/shared";
import {
  createHubSyncExtension,
  summarizeEvent,
} from "@pi-nest/hub-sync";
import { createMemoryExtension } from "@pi-nest/memory";
import type { MetaToolset } from "./toolset.js";

export const META_TOOL_NAMES = [
  "session_list",
  "session_search",
  "session_read",
  "memory_search",
  "memory_get",
  "events_after",
  "memory_apply_patch",
  "harness_read_file",
  "harness_write_file",
  "harness_status",
  "harness_diff",
] as const;

function textResult(value: unknown): {
  content: Array<{ type: "text"; text: string }>;
  details: unknown;
} {
  return {
    content: [{ type: "text", text: JSON.stringify(value, null, 2) }],
    details: value,
  };
}

const EVENT_KIND_SCHEMA = Type.Union(
  EVENT_KINDS.map((kind) => Type.Literal(kind)),
);

const MEMORY_EVIDENCE_SCHEMA = Type.Object({
  event_id: Type.String({ minLength: 1 }),
  stated_at: Type.String({
    minLength: 1,
    description: "Must match the cited event's exact RFC3339 ts.",
  }),
  quote: Type.String({
    minLength: 1,
    description: "Exact substring of the cited event's text projection.",
  }),
});

const MEMORY_UNIT_SCHEMA = Type.Object({
  id: Type.String({
    minLength: 1,
    description: "Unique slug id for this memory unit.",
  }),
  scope: Type.String({
    minLength: 1,
    description: '"global" or "project:<project_id>"',
  }),
  content: Type.String({
    minLength: 1,
    description:
      "Concise higher-level intent or standing principle (100-300 chars; not concrete past decisions or decision history).",
  }),
  sources: Type.Array(MEMORY_EVIDENCE_SCHEMA, { minItems: 1 }),
  supersedes: Type.Array(Type.String({ minLength: 1 }), {
    description: "Existing unit ids replaced by this unit (empty array if new).",
  }),
});

const MEMORY_PATCH_OP_SCHEMA = Type.Union([
  Type.Object({
    op: Type.Literal("put"),
    unit: MEMORY_UNIT_SCHEMA,
  }),
  Type.Object({
    op: Type.Literal("retire"),
    id: Type.String({ minLength: 1 }),
    reason: Type.String({ minLength: 1 }),
  }),
]);

export interface MetaToolsOptions {
  toolset: MetaToolset;
  logger?: (message: string) => void;
}

/**
 * The clean meta profile. It includes read-only event access, memory reads and
 * writes, and Git worktree operations, but no shell, no generic filesystem
 * tools, and no observer.
 */
export function createMetaToolsExtension(
  options: MetaToolsOptions,
): ExtensionFactory {
  const { toolset } = options;
  return async (pi) => {
    await createMemoryExtension({
      provider: toolset.memory,
      scopes: () => [...toolset.scopes],
      ...(options.logger === undefined ? {} : { logger: options.logger }),
    })(pi);
    await createHubSyncExtension({ reader: toolset.reader })(pi);

    pi.registerTool(
      defineTool({
        name: "events_after",
        label: "Read canonical events",
        description:
          "Read canonical events in Hub append order after a sequence number. Read-only; use it to inspect the batch without touching the Event Store.",
        parameters: Type.Object({
          after_seq: Type.Integer({ minimum: 0 }),
          project_id: Type.Optional(Type.String({ minLength: 1 })),
          kinds: Type.Optional(Type.Array(EVENT_KIND_SCHEMA)),
          limit: Type.Optional(
            Type.Integer({ minimum: 1, maximum: 5000 }),
          ),
        }),
        async execute(_toolCallId, params) {
          const events = await toolset.reader.readEvents({
            after_seq: params.after_seq,
            ...(params.project_id === undefined
              ? {}
              : { project_id: params.project_id }),
            ...(params.kinds === undefined
              ? {}
              : { kinds: params.kinds as EventKind[] }),
            ...(params.limit === undefined ? {} : { limit: params.limit }),
          });
          return textResult({ events: events.map(summarizeEvent) });
        },
      }),
    );

    pi.registerTool(
      defineTool({
        name: "memory_apply_patch",
        label: "Apply memory patch",
        description:
          "Apply one idempotent memory patch. Reusing a patch_id with the same operations is a no-op; reusing it with different operations is rejected.",
        parameters: Type.Object({
          patch_id: Type.String({ minLength: 1 }),
          ops: Type.Array(MEMORY_PATCH_OP_SCHEMA, { minItems: 1 }),
        }),
        async execute(_toolCallId, params) {
          const patch = parseMemoryPatch({
            patch_id: params.patch_id,
            ops: params.ops,
          });
          return textResult(await toolset.applyMemoryPatch(patch));
        },
      }),
    );

    pi.registerTool(
      defineTool({
        name: "harness_read_file",
        label: "Read harness file",
        description:
          "Read a file inside this run's Harness Git worktree. Paths are relative to the worktree and cannot escape it.",
        parameters: Type.Object({
          path: Type.String({ minLength: 1 }),
        }),
        async execute(_toolCallId, params) {
          return textResult({
            path: params.path,
            content: await toolset.readHarnessFile(params.path),
          });
        },
      }),
    );

    pi.registerTool(
      defineTool({
        name: "harness_write_file",
        label: "Write harness file",
        description:
          "Write a file inside this run's Harness Git worktree. The host commits and evaluates the change after the turn.",
        parameters: Type.Object({
          path: Type.String({ minLength: 1 }),
          content: Type.String(),
        }),
        async execute(_toolCallId, params) {
          return textResult(
            await toolset.writeHarnessFile(params.path, params.content),
          );
        },
      }),
    );

    pi.registerTool(
      defineTool({
        name: "harness_status",
        label: "Harness worktree status",
        description: "Show the current meta branch and uncommitted changes.",
        parameters: Type.Object({}),
        async execute() {
          return textResult(await toolset.harnessStatus());
        },
      }),
    );

    pi.registerTool(
      defineTool({
        name: "harness_diff",
        label: "Harness worktree diff",
        description: "Show the stat summary of uncommitted harness changes.",
        parameters: Type.Object({}),
        async execute() {
          return textResult({ diff: await toolset.harnessDiff() });
        },
      }),
    );
  };
}
