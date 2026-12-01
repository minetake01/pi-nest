import type {
  ExtensionContext,
  ExtensionFactory,
} from "@earendil-works/pi-coding-agent";
import {
  extractEventText,
  type CanonicalEvent,
  type MemoryUnit,
  type ProxyDecisionPayload,
  type ProxyEventNotification,
  type ProxyHook,
  type ProxyNeedsHumanPayload,
  type Stage1Signal,
  type SteeringEvidence,
} from "@pi-nest/shared";
import { verifySteeringEvidence } from "@pi-nest/hub-sync";
import {
  branchEntries,
  observationFromBlock,
  observationFromMessage,
  observationSignature,
} from "./observe.js";
import {
  readAllSessionEvents,
  reconstructObserverState,
} from "./state.js";
import type {
  Grounding,
  GroundingEvent,
  JudgeContext,
  Observation,
  ObserverDependencies,
  Stage1Result,
  Stage2Result,
} from "./types.js";

const MAX_CORE_CHARS = 4000;
const MAX_CORE_UNITS = 20;

function log(deps: ObserverDependencies, message: string): void {
  deps.logger?.(`[observer] ${message}`);
}

function formatCore(units: readonly MemoryUnit[]): string {
  return units
    .slice(0, MAX_CORE_UNITS)
    .map((unit) => `[${unit.id}] ${unit.content}`)
    .join("\n")
    .slice(0, MAX_CORE_CHARS);
}

function isObservationEmpty(observation: Observation): boolean {
  return (
    observation.thinking.trim().length === 0 &&
    observation.output.trim().length === 0 &&
    observation.tool_calls.length === 0
  );
}

function buildQuery(observation: Observation): string {
  const source =
    observation.user_prompt.length > 0
      ? observation.user_prompt
      : observation.output.length > 0
        ? observation.output
        : observation.thinking;
  return source.replace(/\s+/gu, " ").trim().slice(0, 200);
}

function isHumanInput(event: CanonicalEvent): boolean {
  return (
    event.actor === "user" &&
    (event.kind === "prompt" ||
      event.kind === "entry" ||
      event.kind === "steer")
  );
}

function toGroundingEvent(
  event: CanonicalEvent,
  maxChars = 4000,
): GroundingEvent | null {
  const text = extractEventText(event).slice(0, maxChars);
  if (text.trim().length === 0) {
    return null;
  }
  return {
    event_id: event.event_id,
    session_id: event.session_id,
    ts: event.ts,
    text,
  };
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/**
 * Scale 2 observer. It is a Pi extension in the executor's process, so it can
 * only observe and advise; all writes go through the host's proxy sink and all
 * injections through the host's steer sink.
 */
export function createObserverExtension(
  deps: ObserverDependencies,
): ExtensionFactory {
  let initialized = false;
  let core = "";
  let consecutiveSteers = 0;
  let injectedKeys = new Set<string>();
  const turn: {
    toolCalls: Array<{ name: string; input: unknown }>;
    judgedSignature: string | null;
  judgeStartedAt: number | null;
    recordedThisTurn: boolean;
  } = {
    toolCalls: [],
    judgedSignature: null,
  judgeStartedAt: null,
    recordedThisTurn: false,
  };

  function resetHuman(): void {
    consecutiveSteers = 0;
    injectedKeys = new Set();
    turn.toolCalls = [];
    turn.judgedSignature = null;
    turn.recordedThisTurn = false;
  }

  async function initialize(): Promise<void> {
    if (initialized) {
      return;
    }
    initialized = true;
    try {
      const events = await readAllSessionEvents(
        deps.reader,
        deps.session_id,
      );
      const reconstructed = reconstructObserverState(events);
      consecutiveSteers = reconstructed.state.consecutiveSteers;
      injectedKeys = new Set(reconstructed.state.injectedKeys);
      for (const error of reconstructed.errors) {
        log(deps, `ignoring malformed proxy decision: ${error}`);
      }
    } catch (error) {
      log(deps, `failed to rebuild anti-loop state: ${errorMessage(error)}`);
    }
    try {
      core = formatCore(await deps.memory.getGlobalCore());
    } catch (error) {
      core = "";
      log(deps, `failed to load global core: ${errorMessage(error)}`);
    }
  }

  function judgeContext(
    ctx: ExtensionContext,
    signal: AbortSignal,
  ): JudgeContext {
    return {
      modelRegistry: ctx.modelRegistry,
      model: ctx.model,
      signal,
      session_id: deps.session_id,
    };
  }

  async function callJudge<T>(
    ctx: ExtensionContext,
    operation: (signal: AbortSignal) => Promise<T>,
  ): Promise<T> {
    const controller = new AbortController();
    const onAbort = (): void => {
      controller.abort(ctx.signal?.reason);
    };
    if (ctx.signal?.aborted === true) {
      controller.abort(ctx.signal.reason);
    } else {
      ctx.signal?.addEventListener("abort", onAbort, { once: true });
    }
    const timer = setTimeout(() => {
      controller.abort(new Error("observer judge timed out"));
    }, deps.timeout_ms);
    const aborted = new Promise<never>((_resolve, reject) => {
      controller.signal.addEventListener(
        "abort",
        () =>
          reject(
            controller.signal.reason instanceof Error
              ? controller.signal.reason
              : new Error("observer judge aborted"),
          ),
        { once: true },
      );
    });
    try {
      return await Promise.race([operation(controller.signal), aborted]);
    } finally {
      clearTimeout(timer);
      ctx.signal?.removeEventListener("abort", onAbort);
    }
  }

  async function notifyDecision(
    event: CanonicalEvent,
    payload: ProxyDecisionPayload,
  ): Promise<void> {
    const notification: ProxyEventNotification = {
      event_id: event.event_id,
      session_id: deps.session_id,
      mode: payload.mode,
      decision: payload.decision,
      stage: payload.stage,
      ...(payload.content === undefined
        ? {}
        : { content: payload.content }),
      unit_ids: payload.unit_ids,
      evidence: payload.evidence,
    };
    try {
      deps.notify.proxyEvent(notification);
    } catch (error) {
      log(deps, `failed to notify proxy event: ${errorMessage(error)}`);
    }
  }

  async function recordDecision(
    payload: ProxyDecisionPayload,
  ): Promise<CanonicalEvent> {
    // Every judgment names the step it was about and how long it took, so a
    // trajectory can put it under that step instead of guessing from the hook.
    const target = deps.current_event_id();
    const anchored: ProxyDecisionPayload = {
      ...payload,
      ...(target === null ? {} : { target_event_id: target }),
      ...(payload.duration_ms === undefined && turn.judgeStartedAt !== null
        ? { duration_ms: Date.now() - turn.judgeStartedAt }
        : {}),
    };
    const event = await deps.proxy.appendProxyDecision(anchored);
    await notifyDecision(event, anchored);
    return event;
  }

  async function recordSilent(
    hook: ProxyHook,
    options: {
      stage: 1 | 2;
      signal?: Stage1Signal;
      suppressed?: ProxyDecisionPayload["suppressed"];
      error?: string;
      reason?: string;
    },
  ): Promise<void> {
    try {
      await recordDecision({
        mode: deps.mode,
        stage: options.stage,
        decision: "silent",
        hook,
        ...(options.signal === undefined
          ? {}
          : { signal: options.signal }),
        evidence: [],
        unit_ids: [],
        ...(options.suppressed === undefined
          ? {}
          : { suppressed: options.suppressed }),
        ...(options.error === undefined ? {} : { error: options.error }),
        ...(options.reason === undefined ? {} : { reason: options.reason }),
      });
    } catch (error) {
      log(deps, `failed to record silent decision: ${errorMessage(error)}`);
    }
    turn.recordedThisTurn = true;
  }

  async function recordSilentOnce(
    hook: ProxyHook,
    reason?: string,
  ): Promise<void> {
    if (turn.recordedThisTurn) {
      return;
    }
    await recordSilent(hook, {
      stage: 1,
      ...(reason === undefined ? {} : { reason }),
    });
  }

  async function buildGrounding(
    observation: Observation,
  ): Promise<Grounding> {
    const query = buildQuery(observation);
    const scopes = deps.scopes();
    const units: MemoryUnit[] = [];
    if (query.length > 0) {
      try {
        units.push(
          ...(await deps.memory.query({
            scopes,
            query,
            limit: deps.max_units,
          })),
        );
      } catch (error) {
        log(deps, `memory query failed: ${errorMessage(error)}`);
      }
    }

    const events: GroundingEvent[] = [];
    const seen = new Set<string>();
    const add = (event: GroundingEvent): void => {
      if (seen.has(event.event_id)) {
        return;
      }
      seen.add(event.event_id);
      events.push(event);
    };

    for (const unit of units) {
      for (const source of unit.sources) {
        add({
          event_id: source.event_id,
          session_id: "memory",
          ts: source.stated_at,
          text: source.quote,
        });
      }
    }

    const projectId = deps.project_id();
    if (query.length > 0 && projectId !== null) {
      try {
        const found = await deps.reader.searchEvents({
          query,
          project_id: projectId,
          limit: deps.max_events,
        });
        for (const event of found) {
          if (event.session_id === deps.session_id) {
            continue;
          }
          const candidate = toGroundingEvent(event);
          if (candidate !== null) {
            add(candidate);
          }
        }
      } catch (error) {
        log(deps, `cross-session search failed: ${errorMessage(error)}`);
      }
    }

    const priorEvents: GroundingEvent[] = [];
    try {
      const all = await readAllSessionEvents(deps.reader, deps.session_id);
      let boundary = 0;
      for (let index = all.length - 1; index >= 0; index -= 1) {
        if (isHumanInput(all[index]!)) {
          boundary = index;
          break;
        }
      }
      const prior = all.slice(0, boundary);
      for (const event of prior.slice(-deps.history_limit)) {
        if (seen.has(event.event_id)) {
          continue;
        }
        const candidate = toGroundingEvent(event, 1200);
        if (candidate !== null) {
          seen.add(event.event_id);
          priorEvents.push(candidate);
        }
      }
    } catch (error) {
      log(deps, `session history read failed: ${errorMessage(error)}`);
    }

    return { units, events, prior_events: priorEvents };
  }

  async function validateStage2(
    result: Stage2Result,
    grounding: Grounding,
  ): Promise<{
    decision: Stage2Result["decision"];
    content?: string;
    evidence: SteeringEvidence[];
    unitIds: string[];
    summary?: string;
    options?: string[];
    reason: string;
  }> {
    const allowedEvents = new Map<string, GroundingEvent>();
    for (const event of [...grounding.events, ...grounding.prior_events]) {
      allowedEvents.set(event.event_id, event);
    }
    const allowedUnits = new Set(
      grounding.units.map((unit) => unit.id),
    );

    if (result.decision === "silent") {
      return {
        decision: "silent",
        evidence: [],
        unitIds: [],
        reason: result.reason,
      };
    }

    const unitIds = [...new Set(result.unit_ids)];
    for (const unitId of unitIds) {
      if (!allowedUnits.has(unitId)) {
        throw new Error(
          `observer cited unit ${unitId}, which was not grounded`,
        );
      }
    }

    const evidence: SteeringEvidence[] = [];
    const seen = new Set<string>();
    for (const source of result.evidence) {
      if (source.quote.trim().length === 0) {
        throw new Error("observer returned an empty evidence quote");
      }
      if (!allowedEvents.has(source.event_id)) {
        throw new Error(
          `observer cited event ${source.event_id}, which was not grounded`,
        );
      }
      if (seen.has(source.event_id)) {
        continue;
      }
      seen.add(source.event_id);
      evidence.push({ event_id: source.event_id, quote: source.quote });
    }

    if (result.decision === "steer") {
      if (result.content === undefined || result.content.trim().length === 0) {
        throw new Error("observer chose steer without content");
      }
      if (evidence.length === 0) {
        throw new Error("observer chose steer without evidence");
      }
    }

    if (evidence.length > 0) {
      await verifySteeringEvidence(deps.reader, evidence);
    }

    if (result.decision === "needs_human") {
      const summary =
        result.summary?.trim() ||
        result.reason.trim() ||
        "The observer detected an unresolved design fork.";
      return {
        decision: "needs_human",
        evidence,
        unitIds,
        summary,
        reason: result.reason,
        ...(result.options === undefined
          ? {}
          : { options: result.options }),
      };
    }

    return {
      decision: "steer",
      content: result.content!,
      evidence,
      unitIds,
      reason: result.reason,
    };
  }

  function evidenceKeys(
    unitIds: readonly string[],
    evidence: readonly SteeringEvidence[],
  ): string[] {
    return [
      ...unitIds.map((id) => `unit:${id}`),
      ...evidence.map((item) => `event:${item.event_id}`),
    ];
  }

  async function applySteer(
    hook: ProxyHook,
    signal: Stage1Signal,
    validated: Awaited<ReturnType<typeof validateStage2>>,
  ): Promise<void> {
    const content = validated.content!;
    const evidence = validated.evidence;
    const unitIds = validated.unitIds;
    const reason = validated.reason;

    if (deps.mode === "shadow") {
      await recordDecision({
        mode: "shadow",
        stage: 2,
        decision: "steer",
        hook,
        signal,
        content,
        evidence,
        unit_ids: unitIds,
        reason,
      });
      turn.recordedThisTurn = true;
      return;
    }

    const keys = evidenceKeys(unitIds, evidence);
    if (keys.some((key) => injectedKeys.has(key))) {
      await recordSilent(hook, {
        stage: 2,
        signal,
        suppressed: "duplicate_evidence",
        reason,
      });
      return;
    }
    if (consecutiveSteers >= deps.max_consecutive_steers) {
      await recordSilent(hook, {
        stage: 2,
        signal,
        suppressed: "steer_limit",
        reason,
      });
      return;
    }

    try {
      await deps.steer.steer(content, evidence);
    } catch (error) {
      await recordSilent(hook, {
        stage: 2,
        signal,
        error: `steer failed: ${errorMessage(error)}`,
        reason,
      });
      return;
    }

    for (const key of keys) {
      injectedKeys.add(key);
    }
    consecutiveSteers += 1;
    try {
      await recordDecision({
        mode: "active",
        stage: 2,
        decision: "steer",
        hook,
        signal,
        content,
        evidence,
        unit_ids: unitIds,
        reason,
      });
    } catch (error) {
      log(deps, `failed to record steer decision: ${errorMessage(error)}`);
    }
    turn.recordedThisTurn = true;
  }

  async function applyNeedsHuman(
    hook: ProxyHook,
    signal: Stage1Signal,
    validated: Awaited<ReturnType<typeof validateStage2>>,
  ): Promise<void> {
    const summary = validated.summary!;
    const options = validated.options;

    if (deps.mode === "shadow") {
      await recordDecision({
        mode: "shadow",
        stage: 2,
        decision: "needs_human",
        hook,
        signal,
        evidence: validated.evidence,
        unit_ids: validated.unitIds,
        summary,
        ...(options === undefined ? {} : { options }),
        reason: validated.reason,
      });
      turn.recordedThisTurn = true;
      return;
    }

    const payload: ProxyNeedsHumanPayload = {
      mode: "active",
      stage: 2,
      hook,
      summary,
      ...(options === undefined ? {} : { options }),
      evidence: validated.evidence,
      unit_ids: validated.unitIds,
    };
    try {
      const event = await deps.proxy.appendNeedsHuman(payload);
      await notifyDecision(event, {
        mode: "active",
        stage: 2,
        decision: "needs_human",
        hook,
        signal,
        evidence: payload.evidence,
        unit_ids: payload.unit_ids,
        summary,
        ...(options === undefined ? {} : { options }),
      });
      try {
        deps.notify.needsHuman({
          session_id: deps.session_id,
          summary,
          ...(options === undefined ? {} : { options }),
        });
      } catch (error) {
        log(deps, `failed to notify needs_human: ${errorMessage(error)}`);
      }
    } catch (error) {
      log(deps, `failed to record needs_human: ${errorMessage(error)}`);
    }
    turn.recordedThisTurn = true;
  }

  async function evaluate(
    observation: Observation,
    ctx: ExtensionContext,
  ): Promise<void> {
    try {
      await initialize();
      const signature = observationSignature(observation);
      if (
        observation.hook === "turn_end" &&
        signature === turn.judgedSignature
      ) {
        await recordSilentOnce(observation.hook);
        return;
      }
      turn.judgedSignature = signature;

      if (isObservationEmpty(observation)) {
        if (observation.hook === "turn_end") {
          await recordSilentOnce(observation.hook);
        }
        return;
      }

      turn.judgeStartedAt = Date.now();
      let stage1: Stage1Result;
      try {
        stage1 = await callJudge(ctx, (signal) =>
          deps.judge.stage1(
            { stage: 1, observation, core },
            judgeContext(ctx, signal),
          ),
        );
      } catch (error) {
        await recordSilent(observation.hook, {
          stage: 1,
          error: `stage 1 failed: ${errorMessage(error)}`,
        });
        return;
      }

      const signal = stage1.signal;
      if (signal === "none") {
        if (observation.hook === "turn_end") {
          await recordSilentOnce(
            observation.hook,
            stage1.reason || "stage 1 found no signal",
          );
        }
        return;
      }

      let grounding: Grounding;
      try {
        grounding = await buildGrounding(observation);
      } catch (error) {
        await recordSilent(observation.hook, {
          stage: 2,
          signal,
          error: `grounding failed: ${errorMessage(error)}`,
        });
        return;
      }

      let stage2: Stage2Result;
      try {
        stage2 = await callJudge(ctx, (judgeSignal) =>
          deps.judge.stage2(
            {
              stage: 2,
              signal,
              observation,
              grounding,
            },
            judgeContext(ctx, judgeSignal),
          ),
        );
      } catch (error) {
        await recordSilent(observation.hook, {
          stage: 2,
          signal,
          error: `stage 2 failed: ${errorMessage(error)}`,
        });
        return;
      }

      let validated: Awaited<ReturnType<typeof validateStage2>>;
      try {
        validated = await validateStage2(stage2, grounding);
      } catch (error) {
        await recordSilent(observation.hook, {
          stage: 2,
          signal,
          error: `invalid judgment: ${errorMessage(error)}`,
        });
        return;
      }

      if (validated.decision === "silent") {
        await recordSilent(observation.hook, {
          stage: 2,
          signal,
          suppressed: "no_evidence",
          reason:
            validated.reason || "stage 2 found no grounded intervention",
        });
        return;
      }
      if (validated.decision === "needs_human") {
        await applyNeedsHuman(observation.hook, signal, validated);
        return;
      }
      await applySteer(observation.hook, signal, validated);
    } catch (error) {
      log(deps, `observer pipeline failed: ${errorMessage(error)}`);
    }
  }

  return (pi) => {
    pi.on("session_start", async () => {
      await initialize();
    });

    pi.on("input", (event) => {
      // Proxy steers use source "extension"; anything else is human input and
      // clears the consecutive-steer budget and the evidence dedupe set.
      if (event.source !== "extension") {
        resetHuman();
      }
    });

    pi.on("turn_start", () => {
      turn.toolCalls = [];
      turn.judgedSignature = null;
      turn.recordedThisTurn = false;
    });

    pi.on("tool_call", (event) => {
      turn.toolCalls.push({ name: event.toolName, input: event.input });
      if (turn.toolCalls.length > 5) {
        turn.toolCalls.shift();
      }
      turn.judgedSignature = null;
    });

    pi.on("message_update", async (event, ctx) => {
      const update = event.assistantMessageEvent;
      if (update.type !== "thinking_end" && update.type !== "text_end") {
        return;
      }
      const observation = observationFromBlock({
        hook: update.type,
        block: update.content,
        entries: branchEntries(ctx),
        message: event.message,
        capturedToolCalls: turn.toolCalls,
      });
      await evaluate(observation, ctx);
    });

    pi.on("turn_end", async (event, ctx) => {
      const observation = observationFromMessage({
        hook: "turn_end",
        entries: branchEntries(ctx),
        message: event.message,
        currentEntryId: event.messageEntryId,
        capturedToolCalls: turn.toolCalls,
      });
      await evaluate(observation, ctx);
    });
  };
}

export type {
  ObserverDependencies,
  ObserverJudge,
  Stage1Request,
  Stage1Result,
  Stage2Request,
  Stage2Result,
} from "./types.js";

