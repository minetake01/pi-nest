import { defineSettings } from "@getpaseo/plugin";
import { z } from "zod";

export const PinestSettingsSchema = z.object({
  hubUrl: z.string().default(""),
  hubToken: z.string().default(""),
  nodeId: z.string().default(""),
  injectMcp: z.boolean().default(true),
  injectGlobalMemory: z.boolean().default(true),
  approvalMode: z
    .enum(["off", "auto_safe", "supervised", "allow_all"])
    .default("auto_safe"),
  guardAllow: z.string().default(""),
  observerMode: z.enum(["off", "shadow", "active"]).default("active"),
});

export type PinestSettingsValues = z.output<typeof PinestSettingsSchema>;

export const pinestSettings = defineSettings({
  id: "pi-nest",
  scope: "host",
  version: 1,
  schema: PinestSettingsSchema,
});
