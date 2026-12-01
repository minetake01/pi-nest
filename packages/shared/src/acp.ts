import type { CanonicalEvent } from "./events.js";
import {
  SESSION_STATUSES,
  type HostOs,
  type SessionStatus,
  type SessionSummary,
  parseCanonicalEvent,
} from "./events.js";
import { HOST_OSES } from "./events.js";
import {
  parseSteeringEvidenceArray,
  type SteeringEvidence,
} from "./evidence.js";
import type {
  NodeHeartbeatParams,
  NodeHeartbeatResult,
  SessionClaimParams,
  SessionClaimResult,
} from "./hub-client.js";
import { ValidationError } from "./errors.js";
import { isRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectBoolean,
  expectEnum,
  expectEnumArray,
  expectInteger,
  expectNullableString,
  expectOptionalBoolean,
  expectOptionalInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
  type IntegerOptions,
} from "./validation.js";

export { methods as ACP_METHODS } from "@agentclientprotocol/sdk";

/**
 * Hub-specific ACP extension methods. Every name carries the `_` prefix so a
 * stock ACP client can ignore them without mistaking them for protocol calls.
 */
export const ACP_EXTENSION_METHODS = {
  nodesList: "_hub/nodes.list",
  nodesRegister: "_hub/nodes.register",
  nodesHeartbeat: "_hub/nodes.heartbeat",
  nodesStatus: "_hub/nodes.status",
  sessionsList: "_hub/sessions.list",
  sessionsCreate: "_hub/sessions.create",
  sessionsBind: "_hub/sessions.bind",
  sessionsClaim: "_hub/sessions.claim",
  sessionsSubscribe: "_hub/sessions.subscribe",
  sessionsOwnership: "_hub/sessions.ownership",
  nodesChanged: "_hub/nodes.changed",
  nodesModels: "_hub/nodes.models",
  nodesSetDefaults: "_hub/nodes.set_defaults",
  sessionSteering: "_session/steering",
  sessionSetWorkspace: "_session/set_workspace",
  sessionSetTitle: "_session/set_title",
  proxyEvent: "_proxy/event",
  proxyNeedsHuman: "_proxy/needs_human",
  sessionEvent: "_hub/event",
} as const;

export const ACP_EXTENSION_REQUESTS = [
  ACP_EXTENSION_METHODS.nodesList,
  ACP_EXTENSION_METHODS.nodesRegister,
  ACP_EXTENSION_METHODS.nodesHeartbeat,
  ACP_EXTENSION_METHODS.nodesStatus,
  ACP_EXTENSION_METHODS.sessionsList,
  ACP_EXTENSION_METHODS.sessionsCreate,
  ACP_EXTENSION_METHODS.sessionsBind,
  ACP_EXTENSION_METHODS.sessionsClaim,
  ACP_EXTENSION_METHODS.sessionsSubscribe,
  ACP_EXTENSION_METHODS.sessionsOwnership,
  ACP_EXTENSION_METHODS.nodesModels,
  ACP_EXTENSION_METHODS.nodesSetDefaults,
  ACP_EXTENSION_METHODS.sessionSteering,
  ACP_EXTENSION_METHODS.sessionSetWorkspace,
  ACP_EXTENSION_METHODS.sessionSetTitle,
] as const;

export const ACP_EXTENSION_NOTIFICATIONS = [
  ACP_EXTENSION_METHODS.proxyEvent,
  ACP_EXTENSION_METHODS.proxyNeedsHuman,
  ACP_EXTENSION_METHODS.sessionEvent,
  ACP_EXTENSION_METHODS.nodesChanged,
] as const;

export interface NodeProject {
  project_id: string;
  local_path: string | null;
}

export interface NodeSessionRegistration {
  session_id: string;
  project_id: string | null;
  generation?: number;
}

/** What the node's startup probe proved, or why it refused to start. */
export interface NodeProbeReport {
  ok: boolean;
  tools: string[];
  hooks: string[];
  memory_available: boolean;
  guard_blocked: boolean | null;
  checked_at: string;
  error?: string;
}

/** The runtime policy a node is currently running with. */
export interface NodeRuntimeConfig {
  observer_mode: "shadow" | "active";
  observer_model: string | null;
  guard_mode: "active" | "shadow";
  guard_allow: string[];
}

export interface NodeRegisterParams {
  node_id: string;
  host_os: HostOs;
  /**
   * Monotonically increasing connection incarnation. A newer epoch replaces an
   * older connection for the same node_id; an older one is rejected.
   */
  epoch?: number;
  projects: NodeProject[];
  sessions?: NodeSessionRegistration[];
  /** Harness revision the node loaded, so a client can tell which policy runs. */
  revision?: string | null;
  probe?: NodeProbeReport | null;
  config?: NodeRuntimeConfig | null;
}

export interface NodeRegisterResult {
  node_id: string;
  registered_at: string;
  epoch: number;
}

export interface HubNodeSummary {
  node_id: string;
  host_os: HostOs;
  online: boolean;
  projects: NodeProject[];
  epoch: number;
  registered_at: string;
  last_seen_at: string;
  revision: string | null;
  probe: NodeProbeReport | null;
  config: NodeRuntimeConfig | null;
  sessions: string[];
}

export type NodesListParams = Record<string, never>;

export interface NodesListResult {
  nodes: HubNodeSummary[];
}

export interface SessionsListParams {
  project_id?: string | null;
  status?: SessionStatus;
  needs_human?: boolean;
  limit?: number;
}

export interface SessionsListResult {
  sessions: SessionSummary[];
}

export interface SessionsOwnershipParams {
  session_id: string;
}

/**
 * Who may write a session right now. `generation` is the fencing token: a node
 * or UI holding an older one is rejected by the Hub.
 */
export interface SessionOwnership {
  session_id: string;
  node_id: string;
  host_os: HostOs;
  generation: number;
  active: boolean;
  released_at: string | null;
  /** The UI client holding the turn, when one does. */
  writer: { client_id: string; acquired_at: string } | null;
  node_online: boolean;
}

export interface SessionsOwnershipResult {
  ownership: SessionOwnership | null;
}

/**
 * A session starts either in a project (existing or by path) or unattached.
 * `project_id` and `local_path` are both absent for an unattached start: the
 * node mints a fresh scratch workspace and the session runs with
 * `project_id: null` until `session_set_workspace` promotes it.
 */
export interface SessionsCreateParams {
  node_id: string;
  local_path?: string;
  project_id?: string;
  /**
   * `provider/model-id` for the session's first turn. Applied at creation, so
   * the canonical log records one selection instead of two.
   */
  model?: string;
}

export interface SessionsCreateResult {
  session_id: string;
  node_id: string;
  project_id: string | null;
  /** The directory the node actually runs the session in. */
  cwd: string;
  generation: number;
  /** The session's model and thought level, as the node advertises them. */
  config_options?: SessionConfigOption[];
}

/**
 * A node's report that a live session moved to a project workspace. Only the
 * unattached → project and same-project directory moves exist; the Hub rejects
 * everything else so a session can never silently change projects.
 */
export interface SessionsBindParams {
  session_id: string;
  node_id: string;
  project_id: string;
  local_path: string;
}

export interface SessionsBindResult {
  session_id: string;
  project_id: string;
}

export interface SessionsSubscribeParams {
  session_id: string;
  after_event_id?: string;
}

export interface SessionsSubscribeResult {
  session_id: string;
  after_event_id: string | null;
}

export interface SessionEventNotification {
  event: CanonicalEvent;
}

export type SteeringActor = "user" | "proxy";
export const STEERING_ACTORS = ["user", "proxy"] as const;

export interface SessionSteeringParams {
  session_id: string;
  actor: SteeringActor;
  content: string;
  evidence: SteeringEvidence[];
}

export interface SessionSteeringResult {
  accepted: true;
}

export type ProxyMode = "shadow" | "active";
export const PROXY_MODES = ["shadow", "active"] as const;

export type ProxyDecision = "silent" | "steer" | "needs_human";
export const PROXY_DECISIONS = ["silent", "steer", "needs_human"] as const;

export type ProxyEvidence = SteeringEvidence;

/**
 * Live observer notification. `event_id` is the canonical `proxy_decision` or
 * `needs_human` event that was successfully appended before this notification
 * was sent, so a UI can join the live signal with the immutable log. `stage`
 * says whether the judgment was made by the cheap gate or by evidence
 * grounding.
 */
export interface ProxyEventNotification {
  event_id: string;
  session_id: string;
  mode: ProxyMode;
  decision: ProxyDecision;
  stage: 1 | 2;
  content?: string;
  unit_ids: string[];
  evidence: ProxyEvidence[];
}

export interface ProxyNeedsHumanNotification {
  session_id: string;
  summary: string;
  options?: string[];
}

const LIMIT_OPTIONS: IntegerOptions = { min: 1, max: 1000 };

function parseNonBlankText(value: unknown, path: string): string {
  const text = expectString(value, path, { trim: false });
  if (text.trim().length === 0) {
    throw new ValidationError(path, "must not be blank");
  }
  return text;
}

export function parseNodeProject(
  value: unknown,
  path = "project",
): NodeProject {
  const record = expectRecord(value, path);
  return {
    project_id: expectString(record["project_id"], `${path}.project_id`),
    local_path: expectNullableString(
      record["local_path"],
      `${path}.local_path`,
    ),
  };
}

export function parseNodeSessionRegistration(
  value: unknown,
  path = "session",
): NodeSessionRegistration {
  const record = expectRecord(value, path);
  const generation = expectOptionalInteger(
    record["generation"],
    `${path}.generation`,
    { min: 1 },
  );
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    project_id: expectNullableString(
      record["project_id"],
      `${path}.project_id`,
    ),
    ...(generation === undefined ? {} : { generation }),
  };
}

export function parseNodeRegisterParams(
  value: unknown,
  path = "params",
): NodeRegisterParams {
  const record = expectRecord(value, path);
  const projects = expectArray(record["projects"], `${path}.projects`).map(
    (project, index) =>
      parseNodeProject(project, `${path}.projects[${index}]`),
  );
  const epoch = expectOptionalInteger(record["epoch"], `${path}.epoch`, {
    min: 0,
  });

  const sessions = record["sessions"];
  const revision = expectOptionalString(record["revision"], `${path}.revision`);
  const probe = parseProbeReport(record["probe"], `${path}.probe`);
  const config = parseRuntimeConfig(record["config"], `${path}.config`);
  const status = {
    ...(revision === undefined ? {} : { revision }),
    ...(probe === null ? {} : { probe }),
    ...(config === null ? {} : { config }),
  };

  if (sessions === undefined) {
    return {
      node_id: expectString(record["node_id"], `${path}.node_id`),
      host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
      epoch: epoch ?? 0,
      projects,
      ...status,
    };
  }

  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
    epoch: epoch ?? 0,
    projects,
    sessions: expectArray(sessions, `${path}.sessions`).map((session, index) =>
      parseNodeSessionRegistration(session, `${path}.sessions[${index}]`),
    ),
    ...status,
  };
}

export function parseNodeRegisterResult(
  value: unknown,
  path = "result",
): NodeRegisterResult {
  const record = expectRecord(value, path);
  const registeredAt = expectString(
    record["registered_at"],
    `${path}.registered_at`,
  );
  if (!isRfc3339Timestamp(registeredAt)) {
    throw new ValidationError(
      `${path}.registered_at`,
      "must be an RFC3339 timestamp",
    );
  }
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    registered_at: registeredAt,
    epoch: expectInteger(record["epoch"] ?? 0, `${path}.epoch`, {
      min: 0,
    }),
  };
}

export function parseNodeHeartbeatParams(
  value: unknown,
  path = "params",
): NodeHeartbeatParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    epoch: expectInteger(record["epoch"], `${path}.epoch`, { min: 0 }),
  };
}

export function parseNodeHeartbeatResult(
  value: unknown,
  path = "result",
): NodeHeartbeatResult {
  const record = expectRecord(value, path);
  const serverTime = expectString(
    record["server_time"],
    `${path}.server_time`,
  );
  if (!isRfc3339Timestamp(serverTime)) {
    throw new ValidationError(
      `${path}.server_time`,
      "must be an RFC3339 timestamp",
    );
  }
  if (record["online"] !== true) {
    throw new ValidationError(`${path}.online`, "expected true");
  }
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    online: true,
    server_time: serverTime,
  };
}

export function parseSessionClaimParams(
  value: unknown,
  path = "params",
): SessionClaimParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    node_id: expectString(record["node_id"], `${path}.node_id`),
    expected_generation: expectInteger(
      record["expected_generation"],
      `${path}.expected_generation`,
      { min: 0 },
    ),
  };
}

export function parseSessionClaimResult(
  value: unknown,
  path = "result",
): SessionClaimResult {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    node_id: expectString(record["node_id"], `${path}.node_id`),
    generation: expectInteger(
      record["generation"],
      `${path}.generation`,
      { min: 1 },
    ),
  };
}

function parseProbeReport(
  value: unknown,
  path: string,
): NodeProbeReport | null {
  if (value === null || value === undefined) {
    return null;
  }
  const record = expectRecord(value, path);
  const error = expectOptionalString(record["error"], `${path}.error`);
  return {
    ok: expectBoolean(record["ok"], `${path}.ok`),
    tools: expectStringArray(record["tools"], `${path}.tools`),
    hooks: expectStringArray(record["hooks"], `${path}.hooks`),
    memory_available: expectBoolean(
      record["memory_available"],
      `${path}.memory_available`,
    ),
    guard_blocked:
      record["guard_blocked"] === null || record["guard_blocked"] === undefined
        ? null
        : expectBoolean(record["guard_blocked"], `${path}.guard_blocked`),
    checked_at: expectString(record["checked_at"], `${path}.checked_at`),
    ...(error === undefined ? {} : { error }),
  };
}

function parseRuntimeConfig(
  value: unknown,
  path: string,
): NodeRuntimeConfig | null {
  if (value === null || value === undefined) {
    return null;
  }
  const record = expectRecord(value, path);
  return {
    observer_mode: expectEnum(record["observer_mode"], `${path}.observer_mode`, [
      "shadow",
      "active",
    ]),
    observer_model: expectNullableString(
      record["observer_model"],
      `${path}.observer_model`,
    ),
    guard_mode: expectEnum(record["guard_mode"], `${path}.guard_mode`, [
      "active",
      "shadow",
    ]),
    guard_allow: expectStringArray(record["guard_allow"], `${path}.guard_allow`),
  };
}

export function parseSessionsOwnershipParams(
  value: unknown,
  path = "params",
): SessionsOwnershipParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
  };
}

export interface NodeStatusParams {
  node_id: string;
  epoch: number;
  revision: string | null;
  probe: NodeProbeReport | null;
  config: NodeRuntimeConfig | null;
}

export function parseNodeStatusParams(
  value: unknown,
  path = "params",
): NodeStatusParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    epoch: expectInteger(record["epoch"], `${path}.epoch`, { min: 0 }),
    revision: expectNullableString(record["revision"], `${path}.revision`),
    probe: parseProbeReport(record["probe"], `${path}.probe`),
    config: parseRuntimeConfig(record["config"], `${path}.config`),
  };
}

export interface NodesChangedNotification {
  nodes: HubNodeSummary[];
}

export function parseHubNodeSummary(
  value: unknown,
  path = "node",
): HubNodeSummary {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
    online: expectBoolean(record["online"], `${path}.online`),
    projects: expectArray(record["projects"], `${path}.projects`).map(
      (project, index) =>
        parseNodeProject(project, `${path}.projects[${index}]`),
    ),
    epoch: expectInteger(record["epoch"], `${path}.epoch`, { min: 0 }),
    registered_at: expectString(
      record["registered_at"],
      `${path}.registered_at`,
    ),
    last_seen_at: expectString(record["last_seen_at"], `${path}.last_seen_at`),
    revision: expectNullableString(record["revision"], `${path}.revision`),
    probe: parseProbeReport(record["probe"], `${path}.probe`),
    config: parseRuntimeConfig(record["config"], `${path}.config`),
    sessions: expectStringArray(record["sessions"], `${path}.sessions`),
  };
}

export function parseNodesListParams(
  value: unknown,
  path = "params",
): NodesListParams {
  if (value === undefined) {
    return {};
  }
  const record = expectRecord(value, path);
  const keys = Object.keys(record);
  if (keys.length > 0) {
    throw new ValidationError(
      path,
      `unexpected parameter(s): ${keys.join(", ")}`,
    );
  }
  return {};
}

export function parseNodesListResult(
  value: unknown,
  path = "result",
): NodesListResult {
  const record = expectRecord(value, path);
  return {
    nodes: expectArray(record["nodes"], `${path}.nodes`).map((node, index) =>
      parseHubNodeSummary(node, `${path}.nodes[${index}]`),
    ),
  };
}

export function parseSessionSummary(
  value: unknown,
  path = "session",
): SessionSummary {
  const record = expectRecord(value, path);
  const updatedAt = expectString(
    record["updated_at"],
    `${path}.updated_at`,
  );
  if (!isRfc3339Timestamp(updatedAt)) {
    throw new ValidationError(
      `${path}.updated_at`,
      "must be an RFC3339 timestamp",
    );
  }

  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    parent_session_id: expectNullableString(
      record["parent_session_id"],
      `${path}.parent_session_id`,
    ),
    project_id: expectNullableString(
      record["project_id"],
      `${path}.project_id`,
    ),
    node_id: expectString(record["node_id"], `${path}.node_id`),
    status: expectEnum(record["status"], `${path}.status`, SESSION_STATUSES),
    needs_human: expectBoolean(
      record["needs_human"],
      `${path}.needs_human`,
    ),
    updated_at: updatedAt,
    cwd:
      record["cwd"] === undefined
        ? null
        : expectNullableString(record["cwd"], `${path}.cwd`),
    title:
      record["title"] === undefined
        ? null
        : expectNullableString(record["title"], `${path}.title`),
  };
}

export function parseSessionsListParams(
  value: unknown,
  path = "params",
): SessionsListParams {
  if (value === undefined) {
    return {};
  }
  const record = expectRecord(value, path);
  const projectId = record["project_id"];
  const status = record["status"];
  const needsHuman = expectOptionalBoolean(
    record["needs_human"],
    `${path}.needs_human`,
  );
  const limit = expectOptionalInteger(
    record["limit"],
    `${path}.limit`,
    LIMIT_OPTIONS,
  );

  return {
    ...(projectId === undefined
      ? {}
      : {
          project_id:
            projectId === null
              ? null
              : expectString(projectId, `${path}.project_id`),
        }),
    ...(status === undefined
      ? {}
      : {
          status: expectEnum(status, `${path}.status`, SESSION_STATUSES),
        }),
    ...(needsHuman === undefined ? {} : { needs_human: needsHuman }),
    ...(limit === undefined ? {} : { limit }),
  };
}

export function parseSessionsListResult(
  value: unknown,
  path = "result",
): SessionsListResult {
  const record = expectRecord(value, path);
  return {
    sessions: expectArray(record["sessions"], `${path}.sessions`).map(
      (session, index) =>
        parseSessionSummary(session, `${path}.sessions[${index}]`),
    ),
  };
}

export function parseSessionsCreateParams(
  value: unknown,
  path = "params",
): SessionsCreateParams {
  const record = expectRecord(value, path);
  const nodeId = expectString(record["node_id"], `${path}.node_id`);
  const localPath = record["local_path"];
  const projectId = record["project_id"];

  if (localPath !== undefined && projectId !== undefined) {
    throw new ValidationError(
      path,
      "at most one of local_path or project_id is allowed",
    );
  }

  const model = record["model"];
  return {
    node_id: nodeId,
    ...(localPath === undefined
      ? {}
      : { local_path: expectString(localPath, `${path}.local_path`) }),
    ...(projectId === undefined
      ? {}
      : { project_id: expectString(projectId, `${path}.project_id`) }),
    ...(model === undefined
      ? {}
      : { model: expectModelReference(model, `${path}.model`) }),
  };
}

export function parseSessionsCreateResult(
  value: unknown,
  path = "result",
): SessionsCreateResult {
  const record = expectRecord(value, path);
  const configOptions = record["config_options"];
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    node_id: expectString(record["node_id"], `${path}.node_id`),
    project_id: expectNullableString(
      record["project_id"],
      `${path}.project_id`,
    ),
    cwd: expectString(record["cwd"], `${path}.cwd`),
    generation: expectInteger(
      record["generation"],
      `${path}.generation`,
      { min: 1 },
    ),
    ...(configOptions === undefined
      ? {}
      : {
          config_options: expectArray(
            configOptions,
            `${path}.config_options`,
          ).map((option, index) =>
            parseSessionConfigOption(
              option,
              `${path}.config_options[${index}]`,
            ),
          ),
        }),
  };
}

/** Validates one `SessionConfigOption` as the node advertises it. */
export function parseSessionConfigOption(
  value: unknown,
  path = "config_option",
): SessionConfigOption {
  const record = expectRecord(value, path);
  const options = expectArray(record["options"], `${path}.options`).map(
    (option, index) => {
      const entry = expectRecord(option, `${path}.options[${index}]`);
      return {
        value: expectString(entry["value"], `${path}.options[${index}].value`),
        name: expectString(entry["name"], `${path}.options[${index}].name`),
      };
    },
  );
  return {
    id: expectString(record["id"], `${path}.id`),
    type: "select",
    category: expectEnum(record["category"], `${path}.category`, [
      "model",
      "thought_level",
    ]) as SessionConfigOption["category"],
    name: expectString(record["name"], `${path}.name`),
    currentValue: expectString(
      record["currentValue"],
      `${path}.currentValue`,
    ),
    options,
  };
}

export function parseSessionsBindParams(
  value: unknown,
  path = "params",
): SessionsBindParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    node_id: expectString(record["node_id"], `${path}.node_id`),
    project_id: expectString(record["project_id"], `${path}.project_id`),
    local_path: expectString(record["local_path"], `${path}.local_path`),
  };
}

export function parseSessionsBindResult(
  value: unknown,
  path = "result",
): SessionsBindResult {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    project_id: expectString(record["project_id"], `${path}.project_id`),
  };
}

export function parseSessionsSubscribeParams(
  value: unknown,
  path = "params",
): SessionsSubscribeParams {
  const record = expectRecord(value, path);
  const afterEventId = expectOptionalString(
    record["after_event_id"],
    `${path}.after_event_id`,
  );
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    ...(afterEventId === undefined ? {} : { after_event_id: afterEventId }),
  };
}

export function parseSessionsSubscribeResult(
  value: unknown,
  path = "result",
): SessionsSubscribeResult {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    after_event_id: expectNullableString(
      record["after_event_id"],
      `${path}.after_event_id`,
    ),
  };
}

export function parseSessionEventNotification(
  value: unknown,
  path = "params",
): SessionEventNotification {
  const record = expectRecord(value, path);
  return {
    event: parseCanonicalEvent(
      record["event"],
      undefined,
    ),
  };
}

export function parseSessionSteeringParams(
  value: unknown,
  path = "params",
): SessionSteeringParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    actor: expectEnum(record["actor"], `${path}.actor`, STEERING_ACTORS),
    content: parseNonBlankText(record["content"], `${path}.content`),
    evidence: parseSteeringEvidenceArray(
      record["evidence"],
      `${path}.evidence`,
    ),
  };
}

/** The node-side `session_set_workspace` tool call, relayed by the Hub. */
export interface SessionSetWorkspaceParams {
  sessionId: string;
  cwd: string;
}

export interface SessionSetWorkspaceResult {
  project_id: string;
  cwd: string;
  previous_cwd: string;
  /** Present when the old scratch directory still holds files. */
  leftover_files?: string[];
}

export function parseSessionSetWorkspaceParams(
  value: unknown,
  path = "params",
): SessionSetWorkspaceParams {
  const record = expectRecord(value, path);
  return {
    sessionId: expectString(record["sessionId"], `${path}.sessionId`),
    cwd: expectString(record["cwd"], `${path}.cwd`),
  };
}

/** The node-side `session_set_title` tool call, relayed by the Hub. */
export interface SessionSetTitleParams {
  sessionId: string;
  title: string;
}

export interface SessionSetTitleResult {
  title: string;
}

export function parseSessionSetTitleParams(
  value: unknown,
  path = "params",
): SessionSetTitleParams {
  const record = expectRecord(value, path);
  return {
    sessionId: expectString(record["sessionId"], `${path}.sessionId`),
    title: parseNonBlankText(record["title"], `${path}.title`),
  };
}

export function parseSessionSteeringResult(
  value: unknown,
  path = "result",
): SessionSteeringResult {
  const record = expectRecord(value, path);
  if (record["accepted"] !== true) {
    throw new ValidationError(`${path}.accepted`, "expected true");
  }
  return { accepted: true };
}

export function parseProxyEventNotification(
  value: unknown,
  path = "params",
): ProxyEventNotification {
  const record = expectRecord(value, path);
  const content = expectOptionalString(record["content"], `${path}.content`);
  const stage = expectInteger(record["stage"], `${path}.stage`, {
    min: 1,
    max: 2,
  });

  return {
    event_id: expectString(record["event_id"], `${path}.event_id`),
    session_id: expectString(record["session_id"], `${path}.session_id`),
    mode: expectEnum(record["mode"], `${path}.mode`, PROXY_MODES),
    decision: expectEnum(
      record["decision"],
      `${path}.decision`,
      PROXY_DECISIONS,
    ),
    stage: stage === 1 ? 1 : 2,
    ...(content === undefined ? {} : { content }),
    unit_ids: expectStringArray(record["unit_ids"], `${path}.unit_ids`),
    evidence: parseSteeringEvidenceArray(
      record["evidence"],
      `${path}.evidence`,
    ),
  };
}

export function parseProxyNeedsHumanNotification(
  value: unknown,
  path = "params",
): ProxyNeedsHumanNotification {
  const record = expectRecord(value, path);
  const options = record["options"];
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    summary: parseNonBlankText(record["summary"], `${path}.summary`),
    ...(options === undefined
      ? {}
      : { options: expectStringArray(options, `${path}.options`) }),
  };
}

/**
 * One model a node can run, with its thinking levels and whether the provider
 * has working credentials. No secret ever crosses the Hub; `auth.source` only
 * names where the credential lives.
 */
export interface NodeModelInfo {
  provider: string;
  id: string;
  name: string;
  reasoning: boolean;
  thinking_levels: string[];
  auth: NodeProviderAuthInfo;
}

export interface NodeProviderAuthInfo {
  configured: boolean;
  /** `stored` / `runtime` / `environment` / `models_json_key` / … */
  source: string | null;
}

/** How a credential for a provider can be set up. */
export type NodeProviderLoginMethod = "api_key" | "oauth";

const LOGIN_METHODS = ["api_key", "oauth"] as const;

export interface NodeProviderInfo {
  id: string;
  name: string;
  auth: NodeProviderAuthInfo;
  /** Login flows the provider offers; empty for ambient-only credentials. */
  login_methods: NodeProviderLoginMethod[];
}

/** The session's own config options, in the ACP `SessionConfigOption` shape. */
export interface SessionConfigOption {
  id: string;
  type: "select";
  category: "model" | "thought_level";
  name: string;
  description?: string;
  currentValue: string;
  options: Array<{ value: string; name: string }>;
}

export interface NodesModelsParams {
  node_id: string;
}

export interface NodesModelsResult {
  /** Models the node can run right now (their provider has credentials). */
  models: NodeModelInfo[];
  /** Every provider the node knows, configured or not. */
  providers: NodeProviderInfo[];
  /** The agent settings' default selection, as `_hub/nodes.set_defaults` writes it. */
  defaults: NodeDefaults;
}

/** The agent settings' default selection; each part is null while unset. */
export interface NodeDefaults {
  provider: string | null;
  model: string | null;
  thinking_level: string | null;
}

export interface NodesSetDefaultsParams {
  node_id: string;
  /** `provider/model-id`. */
  model: string;
  thinking_level?: string;
}

export interface NodesSetDefaultsResult {
  provider: string;
  model: string;
  thinking_level: string | null;
}

/** `pi-nest/model` / `pi-nest/thought_level` — the two config option ids the
 * node advertises. A select `session/set_config_option` dispatches on them. */
export const SESSION_CONFIG_MODEL_ID = "pi-nest/model";
export const SESSION_CONFIG_THOUGHT_LEVEL_ID = "pi-nest/thought_level";

const THINKING_LEVELS = [
  "off",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
] as const;

/**
 * Parses `provider/model-id`. A bare id without a slash is rejected, so a
 * model can never be confused with a provider.
 */
export function parseModelReference(
  value: string,
  path: string,
): { provider: string; modelId: string } {
  const slash = value.indexOf("/");
  if (slash <= 0 || slash === value.length - 1) {
    throw new ValidationError(path, 'must be "provider/model-id"');
  }
  return {
    provider: value.slice(0, slash),
    modelId: value.slice(slash + 1),
  };
}

/** A string that must be a `provider/model-id` reference. */
function expectModelReference(value: unknown, path: string): string {
  const text = expectString(value, path);
  parseModelReference(text, path);
  return text;
}

function parseAuthInfo(
  value: unknown,
  path: string,
): NodeProviderAuthInfo {
  const record = expectRecord(value, path);
  const source = record["source"];
  return {
    configured: expectBoolean(record["configured"], `${path}.configured`),
    ...(source === undefined || source === null
      ? { source: null }
      : { source: expectString(source, `${path}.source`) }),
  };
}

export function parseNodeModelInfo(
  value: unknown,
  path = "model",
): NodeModelInfo {
  const record = expectRecord(value, path);
  const thinking = expectStringArray(
    record["thinking_levels"],
    `${path}.thinking_levels`,
  );
  for (const level of thinking) {
    if (!(THINKING_LEVELS as readonly string[]).includes(level)) {
      throw new ValidationError(
        `${path}.thinking_levels`,
        `unknown thinking level "${level}"`,
      );
    }
  }
  return {
    provider: expectString(record["provider"], `${path}.provider`),
    id: expectString(record["id"], `${path}.id`),
    name: expectString(record["name"], `${path}.name`),
    reasoning: expectBoolean(record["reasoning"], `${path}.reasoning`),
    thinking_levels: thinking,
    auth: parseAuthInfo(record["auth"], `${path}.auth`),
  };
}

export function parseNodesModelsParams(
  value: unknown,
  path = "params",
): NodesModelsParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
  };
}

export function parseNodesModelsResult(
  value: unknown,
  path = "result",
): NodesModelsResult {
  const record = expectRecord(value, path);
  return {
    models: expectArray(record["models"], `${path}.models`).map(
      (model, index) => parseNodeModelInfo(model, `${path}.models[${index}]`),
    ),
    providers: expectArray(record["providers"], `${path}.providers`).map(
      (provider, index) => {
        const entry = expectRecord(provider, `${path}.providers[${index}]`);
        return {
          id: expectString(entry["id"], `${path}.providers[${index}].id`),
          name: expectString(entry["name"], `${path}.providers[${index}].name`),
          auth: parseAuthInfo(
            entry["auth"],
            `${path}.providers[${index}].auth`,
          ),
          login_methods: expectEnumArray(
            entry["login_methods"],
            `${path}.providers[${index}].login_methods`,
            LOGIN_METHODS,
          ),
        };
      },
    ),
    defaults: parseNodeDefaults(record["defaults"], `${path}.defaults`),
  };
}

function parseNodeDefaults(value: unknown, path: string): NodeDefaults {
  const record = expectRecord(value, path);
  return {
    provider: expectNullableString(record["provider"], `${path}.provider`),
    model: expectNullableString(record["model"], `${path}.model`),
    thinking_level: expectNullableString(
      record["thinking_level"],
      `${path}.thinking_level`,
    ),
  };
}

export function parseNodesSetDefaultsParams(
  value: unknown,
  path = "params",
): NodesSetDefaultsParams {
  const record = expectRecord(value, path);
  const model = expectString(record["model"], `${path}.model`);
  parseModelReference(model, `${path}.model`);
  const thinkingLevel = record["thinking_level"];
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    model,
    ...(thinkingLevel === undefined
      ? {}
      : {
          thinking_level: expectEnum(
            thinkingLevel,
            `${path}.thinking_level`,
            THINKING_LEVELS,
          ),
        }),
  };
}

export function parseNodesSetDefaultsResult(
  value: unknown,
  path = "result",
): NodesSetDefaultsResult {
  const record = expectRecord(value, path);
  const model = expectString(record["model"], `${path}.model`);
  const thinkingLevel = record["thinking_level"];
  return {
    provider: expectString(record["provider"], `${path}.provider`),
    model,
    ...(thinkingLevel === null || thinkingLevel === undefined
      ? { thinking_level: null }
      : { thinking_level: expectString(thinkingLevel, `${path}.thinking_level`) }),
  };
}






