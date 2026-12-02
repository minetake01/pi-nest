import {
  STAGE1_SIGNALS,
  decisionEndpoint,
  type Stage1Signal,
  type SteeringEvidence,
} from "@pi-nest/shared";
import type {
  Grounding,
  GroundingEvent,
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
  gate: {
    provider: string;
    id: string;
    /** True when the gate is a System One decision model, not a chat model. */
    decision?: boolean;
    /** Test/override endpoint; defaults to the provider's System One URL. */
    decisionUrl?: string;
  };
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
    "Decide whether the agent needs mid-flight intervention right now. Default to \"none\" when the agent is simply researching, reading files, drafting clarifying questions, or applying a decision the user already stated in User request.",
    '- "contradiction": the agent is about to write code or run a command that directly violates an explicit user instruction or a standing policy.',
    '- "hesitation": the agent is stuck re-debating or re-deriving a decision that is already settled, wasting turns.',
    '- "fork": the agent is about to unilaterally implement an unapproved major architectural/product choice WITHOUT asking the user, or is blocked and looping. Do NOT choose "fork" while the agent is still gathering facts or preparing questions to ask the user.',
    '- "none": normal progress, research, or applying an already-stated user decision.',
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
    '- Choose "steer" only when a candidate directly resolves the suspicion. Put a concise instruction in content (in the same language as the user request) and cite the exact evidence.',
    '- Choose "needs_human" only when the agent is about to unilaterally commit to an unapproved major design fork or is blocked/looping, and no candidate resolves it. Do NOT choose "needs_human" while the agent is still researching or preparing questions for the user. Write a concise summary and optional options in the user\'s language.',
    '- Otherwise choose "silent" with no evidence.',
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

const GATE_QUESTION = {
  type: "choice",
  instructions:
    "Decide whether the agent needs mid-flight intervention right now. Default to none when the agent is simply researching, reading files, or applying an already-stated user decision.",
  criteria: {
    none: "Normal progress: reading code/docs to prepare a response, executing an approved plan, or applying a decision the user already stated in user_request. Even if the thinking discusses trade-offs while researching before answering the user, choose none.",
    contradiction:
      "The agent is about to write code or run a command that directly violates an explicit user instruction or a standing policy in standing_policies (e.g., adding a silent fallback instead of Fail-Fast, or adding unrequested backward compatibility).",
    hesitation:
      "The agent is stuck re-debating or re-deriving a policy/decision that was already settled earlier, wasting turns.",
    fork: "The agent is about to commit to and implement an unapproved major architectural/product choice WITHOUT asking the user, or is completely blocked and looping on an unresolved fork. Do NOT choose fork while the agent is still gathering facts or drafting clarifying questions to ask the user.",
  },
} as const;

const RERANK_MAX_CANDIDATES = 8;

async function decisionRerank(
  query: string,
  candidates: readonly GroundingEvent[],
  context: JudgeContext,
  gate: LlmObserverJudgeOptions["gate"],
): Promise<GroundingEvent[]> {
  if (candidates.length === 0) {
    return [];
  }
  const apiKey = await context.modelRegistry.getApiKeyForProvider(
    gate.provider,
  );
  if (apiKey === undefined || apiKey.length === 0) {
    return [...candidates];
  }
  const slice = candidates.slice(0, RERANK_MAX_CANDIDATES);
  const url = gate.decisionUrl ?? decisionEndpoint(gate.provider);
  const questions: Record<
    string,
    { type: "choice"; instructions: string; criteria: Record<string, string> }
  > = {};
  for (let index = 0; index < slice.length; index += 1) {
    questions[`c${index}`] = {
      type: "choice",
      instructions: `Is candidate c${index} relevant to grounding or answering the query?`,
      criteria: {
        high: "Directly answers, constrains, or grounds the query.",
        medium: "Partially related background context.",
        none: "Not relevant to the query.",
      },
    };
  }
  const response = await fetch(url, {
    method: "POST",
    headers: {
      authorization: `Bearer ${apiKey}`,
      "content-type": "application/json",
    },
    body: JSON.stringify({
      model: gate.id,
      state: {
        query: clip(query, 600),
        candidates: slice.map((candidate, index) => ({
          key: `c${index}`,
          event_id: candidate.event_id,
          text: clip(candidate.text, 400),
        })),
      },
      questions,
    }),
    signal: context.signal,
  });
  if (!response.ok) {
    return [...candidates];
  }
  const body = (await response.json()) as {
    answers?: Record<
      string,
      { choice?: string; probabilities?: Record<string, number> }
    >;
  };
  const scored: Array<{ candidate: GroundingEvent; score: number }> = [];
  for (let index = 0; index < slice.length; index += 1) {
    const answer = body.answers?.[`c${index}`];
    if (answer === undefined || answer.choice === "none") {
      continue;
    }
    const pHigh =
      answer.probabilities?.["high"] ?? (answer.choice === "high" ? 0.9 : 0);
    const pMedium =
      answer.probabilities?.["medium"] ??
      (answer.choice === "medium" ? 0.4 : 0);
    scored.push({
      candidate: slice[index]!,
      score: pHigh + 0.4 * pMedium,
    });
  }
  scored.sort((left, right) => right.score - left.score);
  return scored.map((entry) => entry.candidate);
}

/**
 * Stage 1 through the provider's System One decision endpoint. Decision models
 * return typed answers rather than text, so there is no free-form reason: the
 * choice and its confidence are the record.
 */
async function decisionStage1(
  request: Stage1Request,
  context: JudgeContext,
  gate: LlmObserverJudgeOptions["gate"],
): Promise<Stage1Result> {
  const apiKey = await context.modelRegistry.getApiKeyForProvider(
    gate.provider,
  );
  if (apiKey === undefined || apiKey.length === 0) {
    throw new Error(`no credentials for ${gate.provider}`);
  }
  const url = gate.decisionUrl ?? decisionEndpoint(gate.provider);
  const observation = request.observation;
  const response = await fetch(url, {
    method: "POST",
    headers: {
      authorization: `Bearer ${apiKey}`,
      "content-type": "application/json",
    },
    body: JSON.stringify({
      model: gate.id,
      state: {
        user_request: clip(observation.user_prompt, 2000),
        recent_thinking: clip(observation.thinking, 3000),
        tool_calls: observation.tool_calls.map((call, index) => ({
          index: index + 1,
          name: call.name,
          input: clip(String(call.input), 1200),
        })),
        output_draft: clip(observation.output, 3000),
        earlier_output: clip(observation.prior_output, 1200),
        standing_policies: clip(request.core, 4000),
      },
      questions: { signal: GATE_QUESTION },
    }),
    signal: context.signal,
  });
  if (!response.ok) {
    const body = await response.text().catch(() => "");
    throw new Error(
      `decision judge call failed (${response.status}): ${clip(body, 500)}`,
    );
  }
  const body = (await response.json()) as {
    answers?: {
      signal?: {
        choice?: unknown;
        confidence?: unknown;
        probabilities?: Record<string, number>;
      };
    };
  };
  const answer = body.answers?.signal;
  const choice = answer?.choice;
  if (
    choice !== "none" &&
    (typeof choice !== "string" ||
      !(STAGE1_SIGNALS as readonly string[]).includes(choice))
  ) {
    throw new Error(`decision judge returned signal ${String(choice)}`);
  }
  const confidence =
    typeof answer?.confidence === "number" ? answer.confidence : undefined;
  const reason = `decision model chose ${choice}${
    confidence === undefined ? "" : ` (confidence ${confidence.toFixed(2)})`
  }`;
  return {
    signal: choice as Stage1Signal | "none",
    reason,
  };
}

/**
 * Default judge. Stage 1 runs on the gate model the operator configured and
 * Stage 2 on the session model unless an override is given. A gate marked as a
 * decision model goes through the provider's System One endpoint; every other
 * gate and every Stage 2 call is a chat completion. A classifier-backed judge
 * can still be injected without changing the observer.
 */
export function createLlmObserverJudge(
  options: LlmObserverJudgeOptions,
): ObserverJudge {
  return {
    async stage1(
      request: Stage1Request,
      context: JudgeContext,
    ): Promise<Stage1Result> {
      if (options.gate.decision === true) {
        return decisionStage1(request, context, options.gate);
      }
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
    ...(options.gate.decision === true
      ? {
          rerank(
            query: string,
            candidates: readonly GroundingEvent[],
            context: JudgeContext,
          ): Promise<GroundingEvent[]> {
            return decisionRerank(query, candidates, context, options.gate);
          },
        }
      : {}),
  };
}
