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
  forkKey,
  readAllSessionEvents,
  reconstructObserverState,
} from "./state.js";
import type {
  Grounding,
  GroundingEvent,
  JudgeContext,
  Observation,
  ObserverDependencies,
  PiModel,
  Stage1Result,
  Stage2Result,
} from "./types.js";

const MAX_CORE_CHARS = 4000;
const MAX_CORE_UNITS = 20;
const MAX_GROUNDING_UNITS = 50;
const MAX_SEARCH_TERMS = 4;

const STOP_WORDS = new Set([
  "the",
  "and",
  "for",
  "with",
  "that",
  "this",
  "from",
  "have",
  "will",
  "should",
  "would",
  "could",
  "into",
  "about",
  "there",
  "their",
  "which",
  "when",
  "where",
  "what",
  "true",
  "false",
  "null",
  "undefined",
  "const",
  "return",
  "async",
  "await",
  "function",
]);

function isGroundableEvent(event: CanonicalEvent): boolean {
  return event.kind === "entry" || event.kind === "steer";
}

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
  const focus = [
    observation.thinking,
    observation.output,
    observation.tool_calls.map((c) => `${c.name} ${String(c.input)}`).join(" "),
  ]
    .join(" ")
    .replace(/\s+/gu, " ")
    .trim();
  const source = focus.length > 0 ? focus : observation.user_prompt;
  return source.replace(/\s+/gu, " ").trim().slice(0, 400);
}

/**
 * Extracts a few short, high-signal terms from the current step so SQL LIKE
 * cross-session search does not receive a 200-char sentence that matches nothing.
 */
function extractSearchTerms(observation: Observation): string[] {
  const source = buildQuery(observation).normalize("NFKC");
  const candidates: string[] = [];
  const seen = new Set<string>();
  const add = (term: string): void => {
    const key = term.toLowerCase();
    if (seen.has(key) || STOP_WORDS.has(key)) {
      return;
    }
    seen.add(key);
    candidates.push(term);
  };
  // Prefer specific identifiers / technical terms, katakana words, and kanji nouns.
  for (const match of source.matchAll(/[A-Za-z][A-Za-z0-9_.-]{3,32}/gu)) {
    add(match[0]);
  }
  for (const match of source.matchAll(/[ァ-ヶー]{3,16}/gu)) {
    add(match[0]);
  }
  for (const match of source.matchAll(/[一-龥]{2,8}/gu)) {
    add(match[0]);
  }
  return candidates.slice(0, MAX_SEARCH_TERMS);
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
  let needsHumanIssued = false;
  interface JudgmentJob {
    observation: Observation;
    signature: string;
    modelRegistry: JudgeContext["modelRegistry"];
    model: PiModel | undefined;
    targetEventId: string | null;
    startedAt: number;
    stepGeneration: number;
    superseded: boolean;
    anchor: { targetEventId: string | null; startedAt: number };
  }
  let stepGeneration = 0;
  let pendingJob: JudgmentJob | null = null;
  let runningJob: JudgmentJob | null = null;
  let inflight: AbortController | null = null;
  const turn: {
    toolCalls: Array<{ name: string; input: unknown }>;
    judgedSignature: string | null;
    recordedThisTurn: boolean;
  } = {
    toolCalls: [],
    judgedSignature: null,
    recordedThisTurn: false,
  };

  function cancelJobs(reason: string): void {
    if (pendingJob !== null) {
      pendingJob.superseded = true;
      pendingJob = null;
    }
    if (runningJob !== null) {
      runningJob.superseded = true;
    }
    if (inflight !== null) {
      inflight.abort(new Error(reason));
    }
  }

  function resetHuman(): void {
    cancelJobs("human input");
    consecutiveSteers = 0;
    injectedKeys = new Set();
    needsHumanIssued = false;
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
      needsHumanIssued = reconstructed.state.needsHumanIssued;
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
    modelRegistry: JudgeContext["modelRegistry"],
    model: PiModel | undefined,
    signal: AbortSignal,
  ): JudgeContext {
    return {
      modelRegistry,
      model,
      signal,
      session_id: deps.session_id,
    };
  }

  async function callJudge<T>(
    signal: AbortSignal | undefined,
    operation: (signal: AbortSignal) => Promise<T>,
  ): Promise<T> {
    const controller = new AbortController();
    const onAbort = (): void => {
      controller.abort(signal?.reason);
    };
    if (signal?.aborted === true) {
      controller.abort(signal.reason);
    } else {
      signal?.addEventListener("abort", onAbort, { once: true });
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
      signal?.removeEventListener("abort", onAbort);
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
    anchor?: { targetEventId: string | null; startedAt: number },
  ): Promise<CanonicalEvent> {
    // Every judgment names the step it was about and how long it took, so a
    // trajectory can put it under that step instead of guessing from the hook.
    const target = anchor === undefined ? deps.current_event_id() : anchor.targetEventId;
    const startedAt = anchor?.startedAt ?? null;
    const anchored: ProxyDecisionPayload = {
      ...payload,
      ...(target === null ? {} : { target_event_id: target }),
      ...(payload.duration_ms === undefined && startedAt !== null
        ? { duration_ms: Date.now() - startedAt }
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
    anchor?: { targetEventId: string | null; startedAt: number },
  ): Promise<void> {
    try {
      await recordDecision(
        {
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
        },
        anchor,
      );
    } catch (error) {
      log(deps, `failed to record silent decision: ${errorMessage(error)}`);
    }
    turn.recordedThisTurn = true;
  }

  async function recordSilentOnce(
    hook: ProxyHook,
    reason?: string,
    anchor?: { targetEventId: string | null; startedAt: number },
  ): Promise<void> {
    if (turn.recordedThisTurn) {
      return;
    }
    await recordSilent(
      hook,
      {
        stage: 1,
        ...(reason === undefined ? {} : { reason }),
      },
      anchor,
    );
  }

  async function buildGrounding(
    observation: Observation,
    judgeCtx: JudgeContext,
  ): Promise<Grounding> {
    const scopes = deps.scopes();
    const units: MemoryUnit[] = [];
    try {
      // Pass all active Global + Project Memory directly to Stage 2 so curated
      // standing policies are never lost to brittle keyword search.
      const active = await deps.memory.listActive(scopes);
      units.push(
        ...active.slice(0, Math.max(deps.max_units, MAX_GROUNDING_UNITS)),
      );
    } catch (error) {
      log(deps, `memory listActive failed: ${errorMessage(error)}`);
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
    const searchTerms = extractSearchTerms(observation);
    if (searchTerms.length > 0 && projectId !== null) {
      const crossCandidates: GroundingEvent[] = [];
      const crossSeen = new Set<string>(seen);
      const perTermLimit = Math.max(
        3,
        Math.ceil(deps.max_events / searchTerms.length),
      );
      for (const term of searchTerms) {
        try {
          const found = await deps.reader.searchEvents({
            query: term,
            project_id: projectId,
            limit: perTermLimit,
          });
          for (const event of found) {
            if (
              event.session_id === deps.session_id ||
              !isGroundableEvent(event) ||
              crossSeen.has(event.event_id)
            ) {
              continue;
            }
            const candidate = toGroundingEvent(event);
            if (candidate !== null) {
              crossSeen.add(candidate.event_id);
              crossCandidates.push(candidate);
            }
          }
        } catch (error) {
          log(deps, `cross-session search failed: ${errorMessage(error)}`);
        }
      }

      let selectedCross = crossCandidates.slice(0, deps.max_events);
      if (selectedCross.length > 0 && deps.judge.rerank !== undefined) {
        try {
          selectedCross = await deps.judge.rerank(
            buildQuery(observation),
            selectedCross,
            judgeCtx,
          );
        } catch (error) {
          log(deps, `cross-session rerank failed: ${errorMessage(error)}`);
        }
      }
      for (const candidate of selectedCross) {
        add(candidate);
      }
    }

    const priorEvents: GroundingEvent[] = [];
    try {
      const all = await readAllSessionEvents(deps.reader, deps.session_id);
      // Include groundable events from the session (excluding proxy_decision
      // and telemetry so the observer can never self-cite its own decisions).
      const groundable = all.filter(isGroundableEvent);
      for (const event of groundable.slice(-deps.history_limit)) {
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
    anchor: { targetEventId: string | null; startedAt: number },
    stepGenerationAtJudge: number,
  ): Promise<void> {
    const content = validated.content!;
    const evidence = validated.evidence;
    const unitIds = validated.unitIds;
    const reason = validated.reason;
    const keys = evidenceKeys(unitIds, evidence);

    if (keys.some((key) => injectedKeys.has(key))) {
      await recordSilent(
        hook,
        {
          stage: 2,
          signal,
          suppressed: "duplicate_evidence",
          reason,
        },
        anchor,
      );
      return;
    }
    if (consecutiveSteers >= deps.max_consecutive_steers) {
      await recordSilent(
        hook,
        {
          stage: 2,
          signal,
          suppressed: "steer_limit",
          reason,
        },
        anchor,
      );
      return;
    }

    // A judgment is only useful for the step it observed. When the step has
    // already advanced, injecting it would land in the middle of the next one.
    if (stepGenerationAtJudge !== stepGeneration) {
      await recordSilent(
        hook,
        {
          stage: 2,
          signal,
          suppressed: "superseded",
          reason,
        },
        anchor,
      );
      return;
    }

    if (deps.mode === "active") {
      try {
        await deps.steer.steer(content, evidence);
      } catch (error) {
        const message = errorMessage(error);
        await recordSilent(
          hook,
          {
            stage: 2,
            signal,
            ...(message.includes("no active turn")
              ? { suppressed: "turn_ended" as const, reason }
              : { error: `steer failed: ${message}`, reason }),
          },
          anchor,
        );
        return;
      }
    }

    // Shadow mode records the same would-be intervention active mode would
    // deliver, including the evidence budget, so a shadow report is usable as
    // an estimate of active behavior.
    for (const key of keys) {
      injectedKeys.add(key);
    }
    consecutiveSteers += 1;
    try {
      await recordDecision(
        {
          mode: deps.mode,
          stage: 2,
          decision: "steer",
          hook,
          signal,
          content,
          evidence,
          unit_ids: unitIds,
          reason,
        },
        anchor,
      );
    } catch (error) {
      log(deps, `failed to record steer decision: ${errorMessage(error)}`);
    }
    turn.recordedThisTurn = true;
  }

  async function applyNeedsHuman(
    hook: ProxyHook,
    signal: Stage1Signal,
    validated: Awaited<ReturnType<typeof validateStage2>>,
    anchor: { targetEventId: string | null; startedAt: number },
  ): Promise<void> {
    const summary = validated.summary!;
    const options = validated.options;
    const key = forkKey(summary);

    if (needsHumanIssued || injectedKeys.has(key)) {
      await recordSilent(
        hook,
        {
          stage: 2,
          signal,
          suppressed: "duplicate_fork",
          reason: "an unresolved fork is already waiting for a human",
        },
        anchor,
      );
      return;
    }

    if (deps.mode === "shadow") {
      injectedKeys.add(key);
      needsHumanIssued = true;
      await recordDecision(
        {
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
        },
        anchor,
      );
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
      injectedKeys.add(key);
      needsHumanIssued = true;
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

  async function runJudgment(
    job: JudgmentJob,
    signal: AbortSignal,
  ): Promise<void> {
    const anchor = job.anchor;
    try {
      await initialize();
      if (job.superseded) {
        return;
      }

      let stage1: Stage1Result;
      try {
        stage1 = await callJudge(signal, (judgeSignal) =>
          deps.judge.stage1(
            { stage: 1, observation: job.observation, core },
            judgeContext(job.modelRegistry, job.model, judgeSignal),
          ),
        );
      } catch (error) {
        if (job.superseded) {
          return;
        }
        await recordSilent(
          job.observation.hook,
          {
            stage: 1,
            error: `stage 1 failed: ${errorMessage(error)}`,
          },
          anchor,
        );
        return;
      }
      if (job.superseded) {
        return;
      }

      const stage1Signal = stage1.signal;
      if (stage1Signal === "none") {
        if (job.observation.hook === "turn_end") {
          await recordSilentOnce(
            job.observation.hook,
            stage1.reason || "stage 1 found no signal",
            anchor,
          );
        }
        return;
      }

      let grounding: Grounding;
      try {
        grounding = await buildGrounding(
          job.observation,
          judgeContext(job.modelRegistry, job.model, signal),
        );
      } catch (error) {
        if (job.superseded) {
          return;
        }
        await recordSilent(
          job.observation.hook,
          {
            stage: 2,
            signal: stage1Signal,
            error: `grounding failed: ${errorMessage(error)}`,
          },
          anchor,
        );
        return;
      }
      if (job.superseded) {
        return;
      }

      let stage2: Stage2Result;
      try {
        stage2 = await callJudge(signal, (judgeSignal) =>
          deps.judge.stage2(
            {
              stage: 2,
              signal: stage1Signal,
              observation: job.observation,
              grounding,
            },
            judgeContext(job.modelRegistry, job.model, judgeSignal),
          ),
        );
      } catch (error) {
        if (job.superseded) {
          return;
        }
        await recordSilent(
          job.observation.hook,
          {
            stage: 2,
            signal: stage1Signal,
            error: `stage 2 failed: ${errorMessage(error)}`,
          },
          anchor,
        );
        return;
      }
      if (job.superseded) {
        return;
      }

      let validated: Awaited<ReturnType<typeof validateStage2>>;
      try {
        validated = await validateStage2(stage2, grounding);
      } catch (error) {
        if (job.superseded) {
          return;
        }
        await recordSilent(
          job.observation.hook,
          {
            stage: 2,
            signal: stage1Signal,
            error: `invalid judgment: ${errorMessage(error)}`,
          },
          anchor,
        );
        return;
      }
      if (job.superseded) {
        return;
      }

      if (validated.decision === "silent") {
        await recordSilent(
          job.observation.hook,
          {
            stage: 2,
            signal: stage1Signal,
            suppressed: "no_evidence",
            reason:
              validated.reason || "stage 2 found no grounded intervention",
          },
          anchor,
        );
        return;
      }
      if (validated.decision === "needs_human") {
        await applyNeedsHuman(
          job.observation.hook,
          stage1Signal,
          validated,
          anchor,
        );
        return;
      }
      await applySteer(
        job.observation.hook,
        stage1Signal,
        validated,
        anchor,
        job.stepGeneration,
      );
    } catch (error) {
      log(deps, `observer pipeline failed: ${errorMessage(error)}`);
    }
  }

  async function pump(): Promise<void> {
    if (runningJob !== null || inflight !== null) {
      return;
    }
    while (pendingJob !== null) {
      const job = pendingJob;
      pendingJob = null;
      runningJob = job;
      const controller = new AbortController();
      inflight = controller;
      try {
        await runJudgment(job, controller.signal);
      } finally {
        inflight = null;
        runningJob = null;
      }
    }
  }

  function enqueue(
    observation: Observation,
    ctx: ExtensionContext,
  ): void {
    const signature = observationSignature(observation);
    if (
      observation.hook === "turn_end" &&
      signature === turn.judgedSignature
    ) {
      void recordSilentOnce(observation.hook);
      return;
    }
    turn.judgedSignature = signature;

    if (isObservationEmpty(observation)) {
      if (observation.hook === "turn_end") {
        void recordSilentOnce(observation.hook);
      }
      return;
    }

    if (pendingJob !== null) {
      pendingJob.superseded = true;
    }
    if (runningJob !== null) {
      runningJob.superseded = true;
    }
    if (inflight !== null) {
      inflight.abort(new Error("superseded by a newer observation"));
    }

    const targetEventId = deps.current_event_id();
    const startedAt = Date.now();
    pendingJob = {
      observation,
      signature,
      modelRegistry: ctx.modelRegistry,
      model: ctx.model,
      targetEventId,
      startedAt,
      superseded: false,
      stepGeneration,
      anchor: { targetEventId, startedAt },
    };
    void pump();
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
      stepGeneration += 1;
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
      void enqueue(observation, ctx);
    });

    pi.on("turn_end", async (event, ctx) => {
      const observation = observationFromMessage({
        hook: "turn_end",
        entries: branchEntries(ctx),
        message: event.message,
        currentEntryId: event.messageEntryId,
        capturedToolCalls: turn.toolCalls,
      });
      void enqueue(observation, ctx);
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

