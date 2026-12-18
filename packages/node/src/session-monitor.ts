import type {
  MemoryProvider,
  MemoryScope,
  MemoryUnit,
  SteeringEvidence,
} from "@pi-nest/shared";
import {
  SESSION_MONITOR_CANDIDATE_LIMIT,
  SESSION_MONITOR_MODEL_TIMEOUT_MS,
  SESSION_MONITOR_RECENT_TOOL_LIMIT,
  SESSION_MONITOR_THOUGHT_LIMIT,
} from "./defaults.js";
import type { SessionMonitorConfig } from "./config.js";
import {
  renderSupplement,
  requestSupplementPlan,
  type MonitorMemoryCandidate,
  type MonitorToolUse,
  type MonitorWorkspaceSnapshot,
  type SupplementPlan,
  type MonitorPhase,
} from "./session-monitor-model.js";

export interface SessionMonitorDelivery {
  turn_id: number;
  content: string;
  unit_ids: string[];
  evidence: SteeringEvidence[];
  phase: MonitorPhase;
  model_type: SessionMonitorConfig["type"];
  model: string;
  confidence?: number;
  target_event_id?: string;
  duration_ms: number;
}

export interface SessionMonitorOptions {
  config: SessionMonitorConfig;
  readProjectId: () => string | null;
  memory: MemoryProvider;
  readTurn: () => {
    thought: string;
    tools: MonitorToolUse[];
  };
  readWorkspace: () => Promise<MonitorWorkspaceSnapshot | null>;
  /**
   * Delivers only after checking that the same turn is still active. Returns
   * true only when the running agent accepted the supplement.
   */
  deliver: (delivery: SessionMonitorDelivery) => Promise<boolean>;
  logger?: (message: string) => void;
  fetch?: typeof fetch;
  candidateLimit?: number;
  modelTimeoutMs?: number;
  now?: () => number;
}

interface Turn {
  id: number;
  prompt: string;
  userEventId: string | null;
  controller: AbortController;
  deliveredUnits: Set<string>;
  lastSuccessfulSignature: string | null;
  timer: NodeJS.Timeout | null;
  closed: boolean;
}

function clipTail(text: string, max: number): string {
  return text.length <= max ? text : text.slice(text.length - max);
}

function evidenceFor(
  units: readonly MemoryUnit[],
  selected: ReadonlySet<string>,
): SteeringEvidence[] {
  const seen = new Set<string>();
  const evidence: SteeringEvidence[] = [];
  for (const unit of units) {
    if (!selected.has(unit.id)) continue;
    for (const source of unit.sources) {
      const key = `${source.event_id}\u0000${source.quote}`;
      if (seen.has(key)) continue;
      seen.add(key);
      evidence.push({ event_id: source.event_id, quote: source.quote });
    }
  }
  return evidence;
}

/**
 * Per-session Session Monitor. The Node owns the live turn, workspace view, and
 * delivery; this class owns the asynchronous cadence, retrieval, model call,
 * grounding check, and per-turn deduplication.
 */
export class SessionMonitor {
  private readonly options: SessionMonitorOptions;
  private readonly logger: (message: string) => void;
  private turn: Turn | null = null;
  private nextTurnId = 0;
  private closed = false;

  constructor(options: SessionMonitorOptions) {
    this.options = options;
    this.logger = options.logger ?? ((message) => console.info(message));
  }

  /**
   * Called when Node has accepted a user prompt. The initial pass deliberately
   * is not awaited by the prompt handler.
   */
  startTurn(input: { prompt: string; userEventId?: string }): number | null {
    if (this.closed) return null;
    this.endTurn();
    const turn: Turn = {
      id: ++this.nextTurnId,
      prompt: input.prompt.trim(),
      userEventId: input.userEventId ?? null,
      controller: new AbortController(),
      deliveredUnits: new Set(),
      lastSuccessfulSignature: null,
      timer: null,
      closed: false,
    };
    this.turn = turn;
    if (turn.prompt.length === 0) {
      this.schedule(turn);
      return turn.id;
    }
    void this.run(turn, "initial");
    return turn.id;
  }

  /** Stops cadence and aborts an in-flight model request for the ended turn. */
  endTurn(): void {
    const turn = this.turn;
    if (turn === null) return;
    this.turn = null;
    turn.closed = true;
    if (turn.timer !== null) {
      clearTimeout(turn.timer);
      turn.timer = null;
    }
    turn.controller.abort();
  }

  close(): void {
    this.closed = true;
    this.endTurn();
  }

  private isCurrent(turn: Turn): boolean {
    return !this.closed && !turn.closed && this.turn === turn;
  }

  private schedule(turn: Turn): void {
    if (!this.isCurrent(turn)) return;
    if (turn.timer !== null) clearTimeout(turn.timer);
    turn.timer = setTimeout(() => {
      turn.timer = null;
      if (this.isCurrent(turn)) void this.run(turn, "periodic");
    }, this.options.config.intervalMs);
    turn.timer.unref?.();
  }

  private async run(turn: Turn, phase: MonitorPhase): Promise<void> {
    if (!this.isCurrent(turn)) return;
    const started = (this.options.now ?? Date.now)();
    try {
      const snapshot = this.options.readTurn();
      const thought = clipTail(
        snapshot.thought.trim(),
        SESSION_MONITOR_THOUGHT_LIMIT,
      );
      const tools = snapshot.tools.slice(-SESSION_MONITOR_RECENT_TOOL_LIMIT);
      const signature = `${thought}\u0000${JSON.stringify(tools)}`;
      if (phase === "periodic" && signature === turn.lastSuccessfulSignature) {
        return;
      }

      const candidates = await this.findCandidates(turn, thought, tools);
      if (candidates.units.length === 0) {
        turn.lastSuccessfulSignature = signature;
        return;
      }
      const workspace = await this.options
        .readWorkspace()
        .catch(() => null);
      if (!this.isCurrent(turn)) return;

      const plan = await requestSupplementPlan(
        this.options.config,
        {
          phase,
          user_request: turn.prompt,
          thought: thought.length === 0 ? null : thought,
          recent_tools: tools,
          workspace,
          candidates: candidates.candidates,
        },
        {
          ...(this.options.fetch === undefined
            ? {}
            : { fetch: this.options.fetch }),
          signal: turn.controller.signal,
          timeoutMs:
            this.options.modelTimeoutMs ?? SESSION_MONITOR_MODEL_TIMEOUT_MS,
          ...(this.options.candidateLimit === undefined
            ? {}
            : { candidateLimit: this.options.candidateLimit }),
        },
      );
      if (!this.isCurrent(turn)) return;

      const delivered = await this.applyPlan(turn, plan, candidates, phase, started);
      if (!delivered) return;
      turn.lastSuccessfulSignature = signature;
    } catch (error) {
      if (turn.closed || turn.controller.signal.aborted) return;
      this.logger(
        `[session-monitor] ${this.options.config.type} monitor failed: ${
          error instanceof Error ? error.message : String(error)
        }`,
      );
    } finally {
      this.schedule(turn);
    }
  }

  private async findCandidates(
    turn: Turn,
    thought: string,
    tools: readonly MonitorToolUse[],
  ): Promise<{
    candidates: MonitorMemoryCandidate[];
    units: MemoryUnit[];
  }> {
    const toolText = tools
      .map((tool) => [tool.name, tool.title ?? ""].filter(Boolean).join(" "))
      .join(" ");
    const query = [turn.prompt, thought, toolText]
      .join("\n")
      .replace(/\s+/gu, " ")
      .trim()
      .slice(0, 4_000);
    if (query.length === 0) {
      return { candidates: [], units: [] };
    }
    const projectId = this.options.readProjectId();
    if (projectId === null) {
      // Global Memory already enters every session's system prompt. This
      // runner supplements the project-specific knowledge that does not.
      return { candidates: [], units: [] };
    }
    const limit =
      (this.options.candidateLimit ?? SESSION_MONITOR_CANDIDATE_LIMIT) +
      turn.deliveredUnits.size +
      4;
    const found = await this.options.memory.query({
      scopes: [`project:${projectId}`] satisfies MemoryScope[],
      query,
      limit,
    });
    const units = found
      .filter((unit) => !turn.deliveredUnits.has(unit.id))
      .slice(0, this.options.candidateLimit ?? SESSION_MONITOR_CANDIDATE_LIMIT);
    return {
      units,
      candidates: units.map((unit) => ({
        unit_id: unit.id,
        scope: unit.scope,
        // Prompt and delivery use the same live unit text. The rendered note is
        // a verified substring of this exact string.
        content: unit.content,
      })),
    };
  }

  private async applyPlan(
    turn: Turn,
    plan: SupplementPlan,
    candidates: { candidates: MonitorMemoryCandidate[]; units: MemoryUnit[] },
    phase: MonitorPhase,
    started: number,
  ): Promise<boolean> {
    if (plan.selections.length === 0) return true;
    if (!this.isCurrent(turn)) return false;

    // The plan was validated against context candidates by the model adapter.
    const selectedIds = new Set(plan.selections.map((selection) => selection.unit_id));
    for (const id of selectedIds) {
      if (!candidates.candidates.some((candidate) => candidate.unit_id === id)) {
        throw new Error(`supplement refers to unknown memory ${id}`);
      }
    }
    const content = renderSupplement(plan.selections, candidates.candidates);
    const accepted = await this.options.deliver({
      turn_id: turn.id,
      content,
      unit_ids: [...selectedIds],
      evidence: evidenceFor(candidates.units, selectedIds),
      phase,
      model_type: this.options.config.type,
      model: this.options.config.model,
      ...(plan.confidence === undefined ? {} : { confidence: plan.confidence }),
      ...(turn.userEventId === null ? {} : { target_event_id: turn.userEventId }),
      duration_ms: Math.max(0, (this.options.now ?? Date.now)() - started),
    });
    // The Node checks turn identity before actually steering. `accepted` covers
    // only a successful injection; a rejected one is retried on the next tick.
    if (!accepted) return false;
    for (const id of selectedIds) turn.deliveredUnits.add(id);
    this.logger(
      `[session-monitor] delivered ${selectedIds.size} memory unit(s) (${this.options.config.type}/${this.options.config.model})`,
    );
    return true;
  }
}
