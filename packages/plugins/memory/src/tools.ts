import {
  defineTool,
  type ToolDefinition,
} from "@earendil-works/pi-coding-agent";
import {
  type MemoryProvider,
  type MemoryScope,
  type MemoryUnit,
} from "@pi-nest/shared";
import { Type } from "typebox";

export interface MemoryToolDependencies {
  provider: MemoryProvider;
  /**
   * Resolved per call, so a session that promoted from an unattached start
   * reads its new project's scope on the next search without re-composing.
   */
  scopes: () => MemoryScope[];
}

function textResult(value: unknown): {
  content: Array<{ type: "text"; text: string }>;
  details: unknown;
} {
  return {
    content: [{ type: "text", text: JSON.stringify(value, null, 2) }],
    details: value,
  };
}

function serializeUnit(unit: MemoryUnit): Record<string, unknown> {
  return {
    id: unit.id,
    scope: unit.scope,
    content: unit.content,
    sources: unit.sources,
    supersedes: unit.supersedes,
  };
}

/**
 * Read-only memory access for a running agent. The scope set is fixed by the
 * host, so the model cannot ask for another project's memory.
 */
export function createMemoryTools(
  deps: MemoryToolDependencies,
  register: (tool: ToolDefinition) => void,
): void {
  register(
    defineTool({
      name: "memory_search",
      label: "Search memory",
      description:
        "Search the harness memory for this project and global policy. Use it before re-deriving a decision that an earlier session already made.",
      parameters: Type.Object({
        query: Type.String({ minLength: 1 }),
        limit: Type.Optional(Type.Integer({ minimum: 1, maximum: 1000 })),
      }),
      async execute(_toolCallId, params) {
        const scopes = deps.scopes();
        const units = await deps.provider.query({
          scopes,
          query: params.query,
          ...(params.limit === undefined
            ? {}
            : { limit: params.limit }),
        });
        return textResult({
          units: units.map(serializeUnit),
          scopes,
        });
      },
    }),
  );

  register(
    defineTool({
      name: "memory_get",
      label: "Read memory unit",
      description:
        "Read one harness memory unit by id. Returns null when the unit is missing, retired, or superseded.",
      parameters: Type.Object({
        id: Type.String({ minLength: 1 }),
      }),
      async execute(_toolCallId, params) {
        const unit = await deps.provider.getById(params.id);
        return textResult({ unit: unit === null ? null : serializeUnit(unit) });
      },
    }),
  );
}
