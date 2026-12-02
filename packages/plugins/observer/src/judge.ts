import {
  STAGE1_SIGNALS,
  type Stage1Signal,
  type SteeringEvidence,
} from "@pi-nest/shared";
import type {
  Grounding,
  JudgeContext,
  Observation,
  ObserverJudge,
  PiModel,
  Stage1Request,
  Stage1Result,
  Stage2Request,
  Stage2Result,
} from "./types.js";

export interface LlmObserverJudgeOptions {
  /**
   * Stage 1's model: the cheap gate that runs on every judgment. The host
   * composes the observer only when an operator configured one.
   */
  gate: { provider: string; id: string };
  /** Stage 2's `provider/modelId` override; otherwise the session model. */
  model?: { provider: string; id: string };
  maxTokens?: number;
}

const SYSTEM_PROMPT =
  "You are a read-only observer of a coding agent. You never execute tools and never invent facts. You answer with a single JSON object and nothing else.";

function clip(value: string, max: number): string {
  return value.length <= max ? value : `${value.slice(0, max)}\n[truncated]`;
}

function formatObservation(observation: Observation): string {
  const toolCalls =
    observation.tool_calls.length === 0
      ? "(none)"
      : observation.tool_calls
          .map(
            (call, index) =>
              `${index + 1}. ${call.name} ${clip(String(call.input), 1200)}`,
          )
          .join("\n");
  return [
    `User request:\n${clip(observation.user_prompt, 2000) || "(unknown)"}`,
    `Recent thinking:\n${clip(observation.thinking, 3000) || "(none)"}`,
    `Tool calls in this turn:\n${toolCalls}`,
    `Output draft:\n${clip(observation.output, 3000) || "(none)"}`,
    `Earlier output:\n${clip(observation.prior_output, 1200) || "(none)"}`,
  ].join("\n\n");
}

function formatUnits(grounding: Grounding): string {
  if (grounding.units.length === 0) {
    return "(none)";
  }
  return grounding.units
    .map((unit) => {
      const sources = unit.sources
        .map(
          (source) =>
            `    source event ${source.event_id} @ ${source.stated_at}: ${clip(source.quote, 400)}`,
        )
        .join("\n");
      return `[unit ${unit.id}] ${unit.content}\n${sources}`;
    })
    .join("\n\n");
}

function formatEvents(
  label: string,
  events: Grounding["events"],
): string {
  if (events.length === 0) {
    return `${label}: (none)`;
  }
  const lines = events.slice(0, 30).map(
    (event) =>
      `[event ${event.event_id} session ${event.session_id} @ ${event.ts}]\n${clip(event.text, 1200)}`,
  );
  return `${label}:\n${lines.join("\n\n")}`;
}

function stage1Prompt(request: Stage1Request): string {
  return [
    "Decide whether this moment shows one of these suspicious states:",
    '- "contradiction": the agent is about to act against an explicit instruction or standing policy.',
    '- "hesitation": the agent is re-deriving a decision that is already settled.',
    '- "fork": a genuine, unresolved design decision that needs a human.',
    'If none clearly applies, answer "none". Do not guess.',
    "",
    "Standing global policies:",
    clip(request.core, 4000) || "(none)",
    "",
    formatObservation(request.observation),
    "",
    'Return exactly: {"signal":"none|contradiction|hesitation|fork","reason":"..."}',
  ].join("\n");
}

function stage2Prompt(request: Stage2Request): string {
  return [
    `Stage 1 suspicion: ${request.signal}`,
    "You may only cite evidence from the candidates below. A quote must be copied exactly from a candidate text.",
    "",
    "Rules:",
    "- Choose \"steer\" only when a candidate directly resolves the suspicion. Put the instruction in content and cite the exact evidence.",
    "- Choose \"needs_human\" only for a true design fork that no candidate resolves. Give a short summary and optional options.",
    "- Otherwise choose \"silent\" with no evidence.",
    "- unit_ids may only contain ids from the memory units below.",
    "",
    formatObservation(request.observation),
    "",
    "Memory units:",
    formatUnits(request.grounding),
    "",
    formatEvents("Candidate events", request.grounding.events),
    "",
    formatEvents("Earlier session events", request.grounding.prior_events),
    "",
    'Return exactly: {"decision":"silent|steer|needs_human","reason":"...","content":"...","evidence":[{"event_id":"...","quote":"..."}],"unit_ids":["..."],"summary":"...","options":["..."]}',
  ].join("\n");
}

function parseJsonObject(text: string): Record<string, unknown> {
  const fenced = /```(?:json)?\s*([\s\S]*?)```/i.exec(text);
  const raw = fenced?.[1] ?? text;
  const start = raw.indexOf("{");
  const end = raw.lastIndexOf("}");
  if (start < 0 || end <= start) {
    throw new Error("observer judge returned no JSON object");
  }
  const parsed = JSON.parse(raw.slice(start, end + 1)) as unknown;
  if (
    typeof parsed !== "object" ||
    parsed === null ||
    Array.isArray(parsed)
  ) {
    throw new Error("observer judge returned a non-object JSON value");
  }
  return parsed as Record<string, unknown>;
}

function asString(value: unknown): string | undefined {
  return typeof value === "string" && value.trim().length > 0
    ? value
    : undefined;
}

function parseEvidence(value: unknown): SteeringEvidence[] {
  if (!Array.isArray(value)) {
    return [];
  }
  const evidence: SteeringEvidence[] = [];
  for (const item of value) {
    if (
      typeof item !== "object" ||
      item === null ||
      Array.isArray(item)
    ) {
      continue;
    }
    const record = item as Record<string, unknown>;
    const eventId = asString(record["event_id"]);
    const quote = asString(record["quote"]);
    if (eventId !== undefined && quote !== undefined) {
      evidence.push({ event_id: eventId, quote });
    }
  }
  return evidence;
}

function parseUnitIds(value: unknown): string[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.filter(
    (item): item is string => typeof item === "string" && item.length > 0,
  );
}

function resolveModel(
  context: JudgeContext,
  reference: { provider: string; id: string },
): PiModel {
  const model = context.modelRegistry.find(reference.provider, reference.id);
  if (model === undefined) {
    throw new Error(
      `observer model ${reference.provider}/${reference.id} is not available`,
    );
  }
  return model as PiModel;
}

function sessionModel(context: JudgeContext): PiModel {
  if (context.model === undefined) {
    throw new Error("observer has no session model to ground with");
  }
  return context.model;
}

async function complete(
  context: JudgeContext,
  model: PiModel,
  options: LlmObserverJudgeOptions,
  prompt: string,
): Promise<string> {
  const response = await context.modelRegistry.complete(
    model,
    {
      systemPrompt: SYSTEM_PROMPT,
      messages: [
        {
          role: "user",
          content: [{ type: "text", text: prompt }],
          timestamp: Date.now(),
        },
      ],
    },
    {
      signal: context.signal,
      // Providers that route by conversation reject a request without this,
      // and the empty answer would then look like a malformed JSON reply.
      sessionId: `${context.session_id}/observer`,
      ...(options.maxTokens === undefined
        ? {}
        : { maxTokens: options.maxTokens }),
    },
  );
  if (response.stopReason === "error" || response.stopReason === "aborted") {
    throw new Error(
      `observer judge call failed (${response.stopReason}): ${response.errorMessage ?? "no error message"}`,
    );
  }
  const text = response.content
    .flatMap((block) => (block.type === "text" ? [block.text] : []))
    .join("\n");
  if (text.trim().length === 0) {
    throw new Error("observer judge returned no text");
  }
  return text;
}

/**
 * Default judge. Stage 1 runs on the gate model the operator configured and
 * Stage 2 on the session model unless an override is given. Both are chat
 * completions rather than a classifier, so the judge works with any configured
 * model; a classifier-backed gate can be injected without changing the
 * observer.
 */
export function createLlmObserverJudge(
  options: LlmObserverJudgeOptions,
): ObserverJudge {
  return {
    async stage1(
      request: Stage1Request,
      context: JudgeContext,
    ): Promise<Stage1Result> {
      const text = await complete(
        context,
        resolveModel(context, options.gate),
        options,
        stage1Prompt(request),
      );
      const record = parseJsonObject(text);
      const signal = record["signal"];
      const reason = asString(record["reason"]) ?? "";
      if (signal === "none") {
        return { signal: "none", reason };
      }
      if (
        typeof signal === "string" &&
        (STAGE1_SIGNALS as readonly string[]).includes(signal)
      ) {
        return { signal: signal as Stage1Signal, reason };
      }
      throw new Error(`observer judge returned signal ${String(signal)}`);
    },

    async stage2(
      request: Stage2Request,
      context: JudgeContext,
    ): Promise<Stage2Result> {
      const model =
        options.model === undefined
          ? sessionModel(context)
          : resolveModel(context, options.model);
      const text = await complete(
        context,
        model,
        options,
        stage2Prompt(request),
      );
      const record = parseJsonObject(text);
      const decision = record["decision"];
      if (
        decision !== "silent" &&
        decision !== "steer" &&
        decision !== "needs_human"
      ) {
        throw new Error(
          `observer judge returned decision ${String(decision)}`,
        );
      }
      const content = asString(record["content"]);
      const summary = asString(record["summary"]);
      const optionsValue = record["options"];
      return {
        decision,
        reason: asString(record["reason"]) ?? "",
        ...(content === undefined ? {} : { content }),
        evidence: parseEvidence(record["evidence"]),
        unit_ids: parseUnitIds(record["unit_ids"]),
        ...(summary === undefined ? {} : { summary }),
        ...(Array.isArray(optionsValue)
          ? {
              options: optionsValue.filter(
                (item): item is string => typeof item === "string",
              ),
            }
          : {}),
      };
    },
  };
}
