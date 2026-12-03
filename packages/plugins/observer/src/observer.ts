import {
  memoryScopesForProject,
  verifyEvidence,
  type HubReader,
  type MemoryProvider,
  type MemoryUnit,
  type ObserverNotePayload,
  type PolicyMode,
  type SteeringEvidence,
} from "@pi-nest/shared";
import { memoryMatchScore } from "@pi-nest/memory";

export interface StepObservation {
  session_id: string;
  project_id: string | null;
  tool_name?: string;
  tool_input?: unknown;
  thought?: string;
  target_event_id?: string;
}

export interface RelevanceFilter {
  /**
   * Optional LLM / Stage-1 filter that selects which candidate memory units
   * are genuinely relevant to the current step and returns a concise note.
   */
  filter(
    step: StepObservation,
    candidates: readonly MemoryUnit[],
  ): Promise<{ unit_ids: string[]; content: string } | null>;
}

export interface MemoryRecallObserverOptions {
  mode: PolicyMode;
  memory: MemoryProvider;
  reader: HubReader;
  /** Minimum deterministic match score before surfacing a unit. */
  minScore?: number;
  /** Maximum notes emitted per session before human input resets the budget. */
  maxNotesPerTurn?: number;
  filter?: RelevanceFilter;
}

function buildStepQuery(step: StepObservation): string {
  const parts: string[] = [];
  if (step.tool_name) parts.push(step.tool_name);
  if (step.tool_input !== undefined) {
    parts.push(
      typeof step.tool_input === "string"
        ? step.tool_input
        : JSON.stringify(step.tool_input),
    );
  }
  if (step.thought) parts.push(step.thought);
  return parts.join(" ").replace(/\s+/gu, " ").trim().slice(0, 600);
}

/**
 * Harness-agnostic Scale 2 Observer focused strictly on mid-task memory recall.
 *
 * Instead of judging design forks or cancelling turns, it matches the current
 * tool call / working step against curated Global + Project Memory and returns
 * a grounded, deduplicated reminder when a relevant memory unit has not yet
 * been surfaced in this session.
 */
export class MemoryRecallObserver {
  private readonly options: MemoryRecallObserverOptions;
  private readonly surfacedUnits = new Set<string>();
  private notesThisTurn = 0;

  constructor(options: MemoryRecallObserverOptions) {
    this.options = options;
  }

  resetTurnBudget(): void {
    this.notesThisTurn = 0;
  }

  async observe(
    step: StepObservation,
    canSteer: boolean,
  ): Promise<ObserverNotePayload | null> {
    const maxNotes = this.options.maxNotesPerTurn ?? 3;
    if (this.notesThisTurn >= maxNotes) {
      return null;
    }
    const query = buildStepQuery(step);
    if (query.length === 0) {
      return null;
    }

    const startedAt = Date.now();
    const scopes = memoryScopesForProject(step.project_id);
    const minScore = this.options.minScore ?? 2;

    const candidates = (
      await this.options.memory.query({ scopes, query, limit: 6 })
    ).filter(
      (unit) =>
        !this.surfacedUnits.has(unit.id) &&
        memoryMatchScore(unit, query) >= minScore,
    );

    if (candidates.length === 0) {
      return null;
    }

    let chosenUnits: MemoryUnit[] = candidates.slice(0, 2);
    let content = chosenUnits
      .map((u) => `[${u.id}] ${u.content}`)
      .join("\n");

    if (this.options.filter !== undefined) {
      const refined = await this.options.filter.filter(step, candidates);
      if (refined === null || refined.unit_ids.length === 0) {
        return null;
      }
      const allowed = new Set(refined.unit_ids);
      chosenUnits = candidates.filter((u) => allowed.has(u.id));
      if (chosenUnits.length === 0) {
        return null;
      }
      content = refined.content.trim();
      if (content.length === 0) {
        return null;
      }
    }

    const evidence: SteeringEvidence[] = [];
    for (const unit of chosenUnits) {
      const source = unit.sources[0];
      if (source === undefined) continue;
      const event = await this.options.reader.getEvent(source.event_id);
      try {
        verifyEvidence(event, {
          event_id: source.event_id,
          quote: source.quote,
        });
        evidence.push({ event_id: source.event_id, quote: source.quote });
      } catch {
        // Skip units whose source no longer verifies against the Hub.
      }
    }
    if (evidence.length === 0) {
      return null;
    }

    for (const unit of chosenUnits) {
      this.surfacedUnits.add(unit.id);
    }
    this.notesThisTurn += 1;

    const delivered =
      this.options.mode === "shadow"
        ? "shadow"
        : canSteer
          ? "steer"
          : "ui_only";

    return {
      mode: this.options.mode,
      delivered,
      content,
      unit_ids: chosenUnits.map((u) => u.id),
      evidence,
      ...(step.target_event_id === undefined
        ? {}
        : { target_event_id: step.target_event_id }),
      duration_ms: Date.now() - startedAt,
    };
  }
}
