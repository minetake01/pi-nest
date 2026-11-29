import { createHash } from "node:crypto";
import type { ExtensionContext, SessionEntry } from "@earendil-works/pi-coding-agent";
import type { ProxyHook } from "@pi-nest/shared";
import type { Observation } from "./types.js";

const MAX_THINKING = 4000;
const MAX_OUTPUT = 4000;
const MAX_PRIOR = 2000;
const MAX_PROMPT = 2000;
const MAX_TOOL_ARGS = 1500;
const MAX_TOOL_CALLS = 5;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function clip(value: string, max: number): string {
  return value.length <= max ? value : `${value.slice(0, max)}\n[truncated]`;
}

function blockText(content: unknown): {
  text: string;
  thinking: string;
  toolCalls: Array<{ name: string; input: unknown }>;
} {
  const text: string[] = [];
  const thinking: string[] = [];
  const toolCalls: Array<{ name: string; input: unknown }> = [];
  if (!Array.isArray(content)) {
    return { text: "", thinking: "", toolCalls };
  }
  for (const item of content) {
    if (!isRecord(item)) {
      continue;
    }
    if (item["type"] === "text" && typeof item["text"] === "string") {
      text.push(item["text"]);
    } else if (
      item["type"] === "thinking" &&
      item["redacted"] !== true &&
      typeof item["thinking"] === "string"
    ) {
      thinking.push(item["thinking"]);
    } else if (
      item["type"] === "toolCall" &&
      typeof item["name"] === "string"
    ) {
      toolCalls.push({ name: item["name"], input: item["arguments"] });
    }
  }
  return {
    text: text.join("\n"),
    thinking: thinking.join("\n"),
    toolCalls,
  };
}

function messageRole(entry: SessionEntry): string | null {
  if (entry.type !== "message") {
    return null;
  }
  const message = entry.message as unknown;
  return isRecord(message) && typeof message["role"] === "string"
    ? message["role"]
    : null;
}

function messageContent(entry: SessionEntry): { text: string; thinking: string } {
  if (entry.type !== "message") {
    return { text: "", thinking: "" };
  }
  const message = entry.message as unknown;
  if (!isRecord(message)) {
    return { text: "", thinking: "" };
  }
  const blocks = blockText(message["content"]);
  return { text: blocks.text, thinking: blocks.thinking };
}

function lastUserPrompt(entries: readonly SessionEntry[]): string {
  for (let index = entries.length - 1; index >= 0; index -= 1) {
    const entry = entries[index]!;
    if (messageRole(entry) === "user") {
      return clip(messageContent(entry).text, MAX_PROMPT);
    }
  }
  return "";
}

function lastPriorOutput(
  entries: readonly SessionEntry[],
  currentEntryId: string | undefined,
): string {
  for (let index = entries.length - 1; index >= 0; index -= 1) {
    const entry = entries[index]!;
    if (entry.id === currentEntryId) {
      continue;
    }
    if (messageRole(entry) === "assistant") {
      return clip(messageContent(entry).text, MAX_PRIOR);
    }
  }
  return "";
}

function mergeToolCalls(
  fromMessage: Array<{ name: string; input: unknown }>,
  captured: ReadonlyArray<{ name: string; input: unknown }>,
): Array<{ name: string; input: unknown }> {
  const merged: Array<{ name: string; input: unknown }> = [];
  const seen = new Set<string>();
  for (const call of [...fromMessage, ...captured]) {
    let key: string;
    try {
      key = `${call.name}:${JSON.stringify(call.input)}`;
    } catch {
      key = `${call.name}:${String(call.input)}`;
    }
    if (seen.has(key)) {
      continue;
    }
    seen.add(key);
    merged.push({
      name: call.name,
      input: clip(
        typeof call.input === "string" ? call.input : safeJson(call.input),
        MAX_TOOL_ARGS,
      ),
    });
    if (merged.length >= MAX_TOOL_CALLS) {
      break;
    }
  }
  return merged;
}

function safeJson(value: unknown): string {
  try {
    return JSON.stringify(value) ?? String(value);
  } catch {
    return String(value);
  }
}

function baseObservation(
  hook: ProxyHook,
  entries: readonly SessionEntry[],
  currentEntryId: string | undefined,
  captured: ReadonlyArray<{ name: string; input: unknown }>,
): Observation {
  return {
    hook,
    user_prompt: lastUserPrompt(entries),
    prior_output: lastPriorOutput(entries, currentEntryId),
    thinking: "",
    output: "",
    tool_calls: mergeToolCalls([], captured),
  };
}

/** Observation for a finalized (or partial) assistant message. */
export function observationFromMessage(options: {
  hook: ProxyHook;
  entries: readonly SessionEntry[];
  message: unknown;
  currentEntryId?: string;
  capturedToolCalls?: ReadonlyArray<{ name: string; input: unknown }>;
}): Observation {
  const base = baseObservation(
    options.hook,
    options.entries,
    options.currentEntryId,
    options.capturedToolCalls ?? [],
  );
  const content = isRecord(options.message)
    ? blockText(options.message["content"])
    : { text: "", thinking: "", toolCalls: [] };
  return {
    ...base,
    thinking: clip(content.thinking, MAX_THINKING),
    output: clip(content.text, MAX_OUTPUT),
    tool_calls: mergeToolCalls(
      content.toolCalls,
      options.capturedToolCalls ?? [],
    ),
  };
}

/** Observation for a single `thinking_end` or `text_end` block. */
export function observationFromBlock(options: {
  hook: "thinking_end" | "text_end";
  block: string;
  entries: readonly SessionEntry[];
  message: unknown;
  capturedToolCalls?: ReadonlyArray<{ name: string; input: unknown }>;
}): Observation {
  const base = baseObservation(
    options.hook,
    options.entries,
    undefined,
    options.capturedToolCalls ?? [],
  );
  const content = isRecord(options.message)
    ? blockText(options.message["content"])
    : { text: "", thinking: "", toolCalls: [] };
  return {
    ...base,
    thinking: clip(
      options.hook === "thinking_end" ? options.block : content.thinking,
      MAX_THINKING,
    ),
    output: clip(
      options.hook === "text_end" ? options.block : content.text,
      MAX_OUTPUT,
    ),
    tool_calls: mergeToolCalls(
      content.toolCalls,
      options.capturedToolCalls ?? [],
    ),
  };
}

export function observationSignature(observation: Observation): string {
  return createHash("sha1")
    .update(
      JSON.stringify({
        thinking: observation.thinking,
        output: observation.output,
        tool_calls: observation.tool_calls,
      }),
    )
    .digest("hex");
}

export function branchEntries(ctx: ExtensionContext): SessionEntry[] {
  return ctx.sessionManager.getBranch();
}
