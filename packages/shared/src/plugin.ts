import type {
  ProxyEventNotification,
  ProxyNeedsHumanNotification,
} from "./acp.js";
import type { CanonicalEvent } from "./events.js";
import type { SteeringEvidence } from "./evidence.js";
import type { GuardDecisionPayload } from "./guard.js";
import type { HubReader } from "./hub-client.js";
import type { MemoryProvider, MemoryScope } from "./memory.js";
import type {
  ProxyDecisionPayload,
  ProxyNeedsHumanPayload,
} from "./proxy.js";

/**
 * The only write surface an observer receives. Implementations enqueue on the
 * same per-session tail as recorded entries so a `needs_human` event can never
 * be overtaken by an entry the recorder already accepted.
 */
export interface ProxyEventSink {
  appendProxyDecision(
    payload: ProxyDecisionPayload,
  ): Promise<CanonicalEvent>;
  appendNeedsHuman(
    payload: ProxyNeedsHumanPayload,
  ): Promise<CanonicalEvent>;
}

/** Steer delivery is owned by pi-node, which verifies evidence and records it. */
export interface ProxySteerSink {
  steer(content: string, evidence: SteeringEvidence[]): Promise<void>;
}

/**
 * The only write surface the guard receives. It shares the recorder tail with
 * entries and proxy decisions, so a block is durable before the tool result that
 * carries the refusal reaches the model.
 */
export interface GuardDecisionSink {
  appendGuardDecision(payload: GuardDecisionPayload): Promise<CanonicalEvent>;
}

/**
 * Best-effort live notifications. The canonical event is the source of truth;
 * a notification is only sent after that event is durable.
 */
export interface ProxyNotifier {
  proxyEvent(notification: ProxyEventNotification): void;
  needsHuman(notification: ProxyNeedsHumanNotification): void;
}

/**
 * Everything a harness plugin may know about the session it runs in. The host
 * composes this per session so a plugin never guesses node or project identity
 * from the current working directory.
 *
 * `cwd`, `project_id` and `git_head` are accessors: a session may promote from
 * an unattached start to a project mid-life, and the next read sees the new
 * binding instead of the one the session was composed with.
 */
export interface SessionPluginContext {
  session_id: string;
  cwd(): string;
  project_id(): string | null;
  generation(): number;
  git_head(): string | null;
  reader: HubReader;
  memory: MemoryProvider;
  proxy: ProxyEventSink;
  /**
   * Null in the startup probe: it exercises the guard on a throwaway session
   * whose decisions belong to no record.
   */
  guard: GuardDecisionSink | null;
  /**
   * The newest canonical event this session made durable. A judgment uses it to
   * name the step it was about, which is what anchors it in a trajectory.
   */
  current_event_id(): string | null;
  steer: ProxySteerSink;
  notify: ProxyNotifier;
  logger?: (message: string) => void;
}

/**
 * Read scopes available to a running agent: global policy plus the project it
 * is working in. A session without a project sees only global memory.
 */
export function memoryScopesForProject(
  projectId: string | null,
): MemoryScope[] {
  return projectId === null
    ? ["global"]
    : ["global", `project:${projectId}`];
}
