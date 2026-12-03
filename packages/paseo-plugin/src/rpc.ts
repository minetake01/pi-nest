import { defineRpc } from "@getpaseo/plugin";
import { z } from "zod";

export const hubStatusRpc = defineRpc({
  name: "pi-nest:hub-status",
  input: z.object({}),
  output: z.object({
    configured: z.boolean(),
    hubUrl: z.string().nullable(),
    nodeId: z.string().nullable(),
    healthy: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const memorySearchRpc = defineRpc({
  name: "pi-nest:memory-search",
  input: z.object({
    query: z.string().min(1),
    projectId: z.string().nullable().optional(),
    limit: z.number().int().min(1).max(50).optional(),
  }),
  output: z.object({
    units: z.array(
      z.object({
        id: z.string(),
        scope: z.string(),
        content: z.string(),
      }),
    ),
  }),
});

export const ObserverNoteTimelineDataSchema = z.object({
  content: z.string(),
  unitIds: z.array(z.string()),
});

export type ObserverNoteTimelineData = z.output<
  typeof ObserverNoteTimelineDataSchema
>;
