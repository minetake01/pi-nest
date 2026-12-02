import type {
  ExtensionContext,
  ModelRegistry,
} from "@earendil-works/pi-coding-agent";
import type {
  MemoryProvider,
  MemoryScope,
  MemoryUnit,
  ProxyDecisionPayload,
  ProxyEventSink,
  ProxyHook,
  ProxyMode,
  ProxyNeedsHumanPayload,
  ProxyNotifier,
  ProxySteerSink,
  HubReader,
  Stage1Signal,
  SteeringEvidence,
} from "@pi-nest/shared";

export type ObserverMode = ProxyMode;

export type PiModel = NonNullable<ExtensionContext["model"]>;

/** The bounded slice of a turn the observer is allowed to look at. */
export interface Observation {
  hook: ProxyHook;
  user_prompt: string;
  prior_output: string;
  thinking: string;
  output: string;
  tool_calls: Array<{ name: string; input: unknown }>;
}

export interface GroundingEvent {
  event_id: string;
  session_id: string;
  ts: string;
  text: string;
}

export interface Grounding {
  units: MemoryUnit[];
  events: GroundingEvent[];
  prior_events: GroundingEvent[];
}

export interface Stage1Request {
  stage: 1;
  observation: Observation;
  core: string;
}

export interface Stage1Result {
  signal: Stage1Signal | "none";
  reason: string;
}

export interface Stage2Request {
  stage: 2;
  signal: Stage1Signal;
  observation: Observation;
  grounding: Grounding;
}

export interface Stage2Result {
  decision: "silent" | "steer" | "needs_human";
  reason: string;
  content?: string;
  evidence: SteeringEvidence[];
  unit_ids: string[];
  summary?: string;
  options?: string[];
}

export interface JudgeContext {
  modelRegistry: ModelRegistry;
  model: PiModel | undefined;
  signal: AbortSignal;
  /**
   * Routing id the provider needs to accept the request. Some providers
   * (opencode-go) reject a request that carries no session id at all, so the
   * judge must always send one; it is derived from the observed session.
   */
  session_id: string;
}

/** Injected so tests never need a model and the host can pick a small one. */
export interface ObserverJudge {
  stage1(request: Stage1Request, context: JudgeContext): Promise<Stage1Result>;
  stage2(request: Stage2Request, context: JudgeContext): Promise<Stage2Result>;
  /**
   * Optional fast reranker (e.g., System One decision model) that filters and
   * orders cross-session candidate events before Stage 2 sees them.
   */
  rerank?(
    query: string,
    candidates: readonly GroundingEvent[],
    context: JudgeContext,
  ): Promise<GroundingEvent[]>;
}

export interface ObserverDependencies {
  mode: ObserverMode;
  judge: ObserverJudge;
  reader: HubReader;
  memory: MemoryProvider;
  proxy: ProxyEventSink;
  steer: ProxySteerSink;
  notify: ProxyNotifier;
  /**
   * Resolved at each judgment, so a session that promoted from an unattached
   * start grounds against its new project from the next turn on.
   */
  scopes: () => MemoryScope[];
  session_id: string;
  /** Anchors each judgment to the step it observed. */
  current_event_id: () => string | null;
  project_id: () => string | null;
  max_consecutive_steers: number;
  timeout_ms: number;
  history_limit: number;
  max_units: number;
  max_events: number;
  logger?: (message: string) => void;
}

export interface DecisionContext {
  hook: ProxyHook;
  stage: 1 | 2;
  signal?: Stage1Signal;
}

export type ProxyDecision = ProxyDecisionPayload;
export type ProxyNeedsHuman = ProxyNeedsHumanPayload;

