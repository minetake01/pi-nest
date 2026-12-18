import { ValidationError } from "./errors.js";
import { splitModelReference } from "./decision.js";
import {
  HOST_OSES,
  SESSION_STATUSES,
  type CanonicalEvent,
  type HostOs,
  type SessionStatus,
  type SessionSummary,
} from "./events.js";
import {
  HARNESS_IDS,
  POLICY_MODES,
  type HarnessId,
  type PolicyMode,
} from "./payloads.js";
import type { SteeringEvidence } from "./evidence.js";
import { expectRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectBoolean,
  expectEnum,
  expectEnumArray,
  expectInteger,
  expectNonBlankText,
  expectNullableString,
  expectOptionalBoolean,
  expectOptionalInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
  type IntegerOptions,
} from "./validation.js";

/**
 * PiNest's single internal JSON-RPC 2.0 protocol over WebSocket, used between
 * GUI ↔ Hub and Hub ↔ Node. Every method and field is `snake_case`.
 */
export const PROTOCOL_METHODS = {
  hubHello: "hub.hello",
  nodeRegister: "node.register",
  nodeHeartbeat: "node.heartbeat",
  nodeStatus: "node.status",
  nodesList: "nodes.list",
  nodesHarnesses: "nodes.harnesses",
  nodesAuthLogin: "nodes.auth_login",
  nodesModels: "nodes.models",
  nodesSetDefaults: "nodes.set_defaults",
  sessionsList: "sessions.list",
  sessionsCreate: "sessions.create",
  sessionsBind: "sessions.bind",
  sessionsSubscribe: "sessions.subscribe",
  sessionsPrompt: "sessions.prompt",
  sessionsSteer: "sessions.steer",
  sessionsCancel: "sessions.cancel",
  sessionsSetConfig: "sessions.set_config",
  sessionsSetTitle: "sessions.set_title",
  permissionsRespond: "permissions.respond",
  // Hub -> Node forwarded RPCs
  agentSessionCreate: "agent.session_create",
  agentSessionPrompt: "agent.session_prompt",
  agentSessionSteer: "agent.session_steer",
  agentSessionCancel: "agent.session_cancel",
  agentSessionSetConfig: "agent.session_set_config",
  agentPermissionRespond: "agent.permission_respond",
  agentHarnessesInspect: "agent.harnesses_inspect",
  agentAuthLogin: "agent.auth_login",
  agentNodeModels: "agent.node_models",
  agentNodeSetDefaults: "agent.node_set_defaults",
  // Server -> Client notifications
  hubEvent: "hub.event",
  hubNodesChanged: "hub.nodes_changed",
  sessionStream: "session.stream",
  sessionPermissionRequested: "session.permission_requested",
  sessionObserverNote: "session.observer_note",
} as const;

export const PROTOCOL_VERSION = 2;

export const APPROVAL_MODES = [
  "supervised",
  "auto_safe",
  "allow_all",
] as const;
export type ApprovalMode = (typeof APPROVAL_MODES)[number];

export const PERMISSION_OPTION_KINDS = [
  "allow_once",
  "allow_always",
  "reject_once",
  "reject_always",
] as const;
export type PermissionOptionKind = (typeof PERMISSION_OPTION_KINDS)[number];

export interface NodeProject {
  project_id: string;
  local_path: string | null;
}

export interface NodeSessionRegistration {
  session_id: string;
  project_id: string | null;
  harness: HarnessId;
  generation?: number;
}

export interface HarnessAuthInfo {
  authenticated: boolean;
  method: "oauth" | "api_key" | "cli" | "none";
  detail?: string;
}

export interface HarnessSummary {
  id: HarnessId;
  name: string;
  available: boolean;
  version?: string | null;
  supports_steering: boolean;
  auth: HarnessAuthInfo;
  error?: string;
}

export interface NodeRuntimeConfig {
  approval_mode: ApprovalMode;
  observer_mode: PolicyMode;
  observer_model: string | null;
  guard_allow: string[];
}

export interface NodeRegisterParams {
  node_id: string;
  host_os: HostOs;
  epoch?: number;
  projects: NodeProject[];
  harnesses?: HarnessSummary[];
  sessions?: NodeSessionRegistration[];
  config?: NodeRuntimeConfig | null;
}

export interface NodeRegisterResult {
  node_id: string;
  registered_at: string;
  epoch: number;
}

export interface NodeStatusParams {
  node_id: string;
  epoch: number;
  harnesses: HarnessSummary[];
  config: NodeRuntimeConfig | null;
}

export interface HubNodeSummary {
  node_id: string;
  host_os: HostOs;
  online: boolean;
  projects: NodeProject[];
  harnesses: HarnessSummary[];
  epoch: number;
  registered_at: string;
  last_seen_at: string;
  config: NodeRuntimeConfig | null;
  sessions: string[];
}

export interface SessionConfigOptionChoice {
  value: string;
  name: string;
  group?: string;
}

export interface SessionConfigOption {
  id: string;
  category: "model" | "thought_level" | "mode" | "other";
  name: string;
  current_value: string;
  options: SessionConfigOptionChoice[];
}

export interface AvailableSlashCommand {
  name: string;
  description: string;
  source?: string;
}

export interface SessionsListParams {
  project_id?: string | null;
  status?: SessionStatus;
  limit?: number;
}

export interface SessionsListResult {
  sessions: SessionSummary[];
}

export interface SessionsCreateParams {
  node_id: string;
  harness?: HarnessId;
  local_path?: string;
  project_id?: string;
  model?: string;
}

export interface SessionsCreateResult {
  session_id: string;
  node_id: string;
  harness: HarnessId;
  project_id: string | null;
  cwd: string;
  generation: number;
  config_options?: SessionConfigOption[];
  available_commands?: AvailableSlashCommand[];
}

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

export interface PromptBlock {
  type: "text" | "image";
  text?: string;
  data?: string;
  mime_type?: string;
}

export interface SessionsPromptParams {
  session_id: string;
  blocks: PromptBlock[];
}

export interface SessionsPromptResult {
  stop_reason: string;
}

export interface SessionsSteerParams {
  session_id: string;
  text: string;
}

export interface SessionsSteerResult {
  accepted: boolean;
  delivered: "steer" | "unsupported";
}

export interface SessionsCancelParams {
  session_id: string;
}

export interface SessionsSetConfigParams {
  session_id: string;
  config_id: string;
  value: string;
}

export interface SessionsSetConfigResult {
  config_options: SessionConfigOption[];
}

export interface SessionsSetTitleParams {
  session_id: string;
  title: string;
}

export interface PermissionOption {
  option_id: string;
  name: string;
  kind: PermissionOptionKind;
}

export interface PermissionRequestedNotification {
  session_id: string;
  request_id: string;
  tool_name: string;
  title: string;
  description?: string;
  command?: string;
  options: PermissionOption[];
}

export interface PermissionsRespondParams {
  session_id: string;
  request_id: string;
  decision: PermissionOptionKind;
}

export interface NodesHarnessesParams {
  node_id: string;
}

export interface NodesHarnessesResult {
  node_id: string;
  harnesses: HarnessSummary[];
}

export interface NodesAuthLoginParams {
  node_id: string;
  harness: HarnessId;
  api_key?: string;
  provider?: string;
}

export interface NodesAuthLoginResult {
  ok: boolean;
  message: string;
  auth_url?: string;
}

export const THINKING_LEVELS = [
  "off",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
] as const;
export type ThinkingLevel = (typeof THINKING_LEVELS)[number];

export interface NodeProviderAuthInfo {
  configured: boolean;
  source: string | null;
}

/** One model the node can run right now. */
export interface NodeModelInfo {
  provider: string;
  id: string;
  name: string;
  reasoning: boolean;
  thinking_levels: ThinkingLevel[];
  auth: NodeProviderAuthInfo;
}

export const NODE_PROVIDER_LOGIN_METHODS = ["api_key", "oauth"] as const;
export type NodeProviderLoginMethod =
  (typeof NODE_PROVIDER_LOGIN_METHODS)[number];

export interface NodeProviderInfo {
  id: string;
  name: string;
  auth: NodeProviderAuthInfo;
  login_methods: NodeProviderLoginMethod[];
}

/** The node's agent settings default; each part is null while unset. */
export interface NodeDefaults {
  provider: string | null;
  model: string | null;
  thinking_level: ThinkingLevel | null;
}

export interface NodesModelsParams {
  node_id: string;
}

export interface NodesModelsResult {
  /** Models the node can run right now (their provider has credentials). */
  models: NodeModelInfo[];
  /** Every provider the node knows, configured or not. */
  providers: NodeProviderInfo[];
  defaults: NodeDefaults;
}

export interface NodeSetDefaultsParams {
  /** `provider/model-id`. */
  model: string;
  thinking_level?: ThinkingLevel;
}

export interface NodesSetDefaultsParams extends NodeSetDefaultsParams {
  node_id: string;
}

export interface NodesSetDefaultsResult {
  provider: string;
  model: string;
  thinking_level: ThinkingLevel | null;
}

export interface SessionEventNotification {
  event: CanonicalEvent;
}

export interface NodesChangedNotification {
  nodes: HubNodeSummary[];
}

export interface SessionStreamNotification {
  session_id: string;
  kind:
    | "thought"
    | "text"
    | "tool_start"
    | "tool_update"
    | "commands"
    | "config";
  text?: string;
  tool_call_id?: string;
  tool_name?: string;
  tool_status?: string;
  commands?: AvailableSlashCommand[];
  config_options?: SessionConfigOption[];
}

export interface SessionObserverNoteNotification {
  session_id: string;
  event_id: string;
  content: string;
  unit_ids: string[];
  evidence: SteeringEvidence[];
  delivered: "steer" | "ui_only" | "shadow";
}

const LIMIT_OPTIONS: IntegerOptions = { min: 1, max: 1000 };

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

export function parseHarnessSummary(
  value: unknown,
  path = "harness",
): HarnessSummary {
  const record = expectRecord(value, path);
  const authRec = expectRecord(record["auth"], `${path}.auth`);
  const authDetail = expectOptionalString(
    authRec["detail"],
    `${path}.auth.detail`,
  );
  const version = record["version"];
  const error = expectOptionalString(record["error"], `${path}.error`);
  return {
    id: expectEnum(record["id"], `${path}.id`, HARNESS_IDS),
    name: expectString(record["name"], `${path}.name`),
    available: expectBoolean(record["available"], `${path}.available`),
    ...(version === undefined
      ? {}
      : { version: expectNullableString(version, `${path}.version`) }),
    supports_steering: expectBoolean(
      record["supports_steering"],
      `${path}.supports_steering`,
    ),
    auth: {
      authenticated: expectBoolean(
        authRec["authenticated"],
        `${path}.auth.authenticated`,
      ),
      method: expectEnum(authRec["method"], `${path}.auth.method`, [
        "oauth",
        "api_key",
        "cli",
        "none",
      ] as const),
      ...(authDetail === undefined ? {} : { detail: authDetail }),
    },
    ...(error === undefined ? {} : { error }),
  };
}

export function parseRuntimeConfig(
  value: unknown,
  path = "config",
): NodeRuntimeConfig | null {
  if (value === null || value === undefined) return null;
  const record = expectRecord(value, path);
  return {
    approval_mode: expectEnum(
      record["approval_mode"] ?? "auto_safe",
      `${path}.approval_mode`,
      APPROVAL_MODES,
    ),
    observer_mode: expectEnum(
      record["observer_mode"] ?? "shadow",
      `${path}.observer_mode`,
      POLICY_MODES,
    ),
    observer_model: expectNullableString(
      record["observer_model"] ?? null,
      `${path}.observer_model`,
    ),
    guard_allow: expectStringArray(
      record["guard_allow"] ?? [],
      `${path}.guard_allow`,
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
    harness: expectEnum(
      record["harness"] ?? "pi",
      `${path}.harness`,
      HARNESS_IDS,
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
    (project, idx) => parseNodeProject(project, `${path}.projects[${idx}]`),
  );
  const harnesses =
    record["harnesses"] === undefined
      ? []
      : expectArray(record["harnesses"], `${path}.harnesses`).map((h, idx) =>
          parseHarnessSummary(h, `${path}.harnesses[${idx}]`),
        );
  const epoch = expectOptionalInteger(record["epoch"], `${path}.epoch`, {
    min: 0,
  });
  const config = parseRuntimeConfig(record["config"], `${path}.config`);
  const sessions =
    record["sessions"] === undefined
      ? undefined
      : expectArray(record["sessions"], `${path}.sessions`).map((s, idx) =>
          parseNodeSessionRegistration(s, `${path}.sessions[${idx}]`),
        );
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
    epoch: epoch ?? 0,
    projects,
    harnesses,
    ...(sessions === undefined ? {} : { sessions }),
    ...(config === null ? {} : { config }),
  };
}

export function parseNodeRegisterResult(
  value: unknown,
  path = "result",
): NodeRegisterResult {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    registered_at: expectRfc3339Timestamp(
      record["registered_at"],
      `${path}.registered_at`,
    ),
    epoch: expectInteger(record["epoch"] ?? 0, `${path}.epoch`, { min: 0 }),
  };
}

export function parseNodeStatusParams(
  value: unknown,
  path = "params",
): NodeStatusParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    epoch: expectInteger(record["epoch"], `${path}.epoch`, { min: 0 }),
    harnesses: expectArray(record["harnesses"] ?? [], `${path}.harnesses`).map(
      (h, idx) => parseHarnessSummary(h, `${path}.harnesses[${idx}]`),
    ),
    config: parseRuntimeConfig(record["config"], `${path}.config`),
  };
}

export function parseSessionsListParams(
  value: unknown,
  path = "params",
): SessionsListParams {
  if (value === undefined) return {};
  const record = expectRecord(value, path);
  const projectId = record["project_id"];
  const status = record["status"];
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
      : { status: expectEnum(status, `${path}.status`, SESSION_STATUSES) }),
    ...(limit === undefined ? {} : { limit }),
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
  const harness =
    record["harness"] === undefined
      ? undefined
      : expectEnum(record["harness"], `${path}.harness`, HARNESS_IDS);
  const model = expectOptionalString(record["model"], `${path}.model`);
  return {
    node_id: nodeId,
    ...(harness === undefined ? {} : { harness }),
    ...(localPath === undefined
      ? {}
      : { local_path: expectString(localPath, `${path}.local_path`) }),
    ...(projectId === undefined
      ? {}
      : { project_id: expectString(projectId, `${path}.project_id`) }),
    ...(model === undefined ? {} : { model }),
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

export function parseSessionsPromptParams(
  value: unknown,
  path = "params",
): SessionsPromptParams {
  const record = expectRecord(value, path);
  const blocks = expectArray(record["blocks"], `${path}.blocks`).map(
    (item, idx): PromptBlock => {
      const b = expectRecord(item, `${path}.blocks[${idx}]`);
      const type = expectEnum(
        b["type"],
        `${path}.blocks[${idx}].type`,
        ["text", "image"] as const,
      );
      if (type === "text") {
        return {
          type: "text",
          text: expectString(b["text"], `${path}.blocks[${idx}].text`, {
            allowEmpty: true,
            trim: false,
          }),
        };
      }
      return {
        type: "image",
        data: expectString(b["data"], `${path}.blocks[${idx}].data`),
        mime_type: expectString(
          b["mime_type"],
          `${path}.blocks[${idx}].mime_type`,
        ),
      };
    },
  );
  if (blocks.length === 0) {
    throw new ValidationError(`${path}.blocks`, "must not be empty");
  }
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    blocks,
  };
}

export function parseSessionsSteerParams(
  value: unknown,
  path = "params",
): SessionsSteerParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    text: expectNonBlankText(record["text"], `${path}.text`),
  };
}

export function parseSessionsCancelParams(
  value: unknown,
  path = "params",
): SessionsCancelParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
  };
}

export function parseSessionsSetConfigParams(
  value: unknown,
  path = "params",
): SessionsSetConfigParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    config_id: expectString(record["config_id"], `${path}.config_id`),
    value: expectString(record["value"], `${path}.value`, {
      allowEmpty: true,
    }),
  };
}

export function parseSessionsSetTitleParams(
  value: unknown,
  path = "params",
): SessionsSetTitleParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    title: expectNonBlankText(record["title"], `${path}.title`),
  };
}

export function parsePermissionsRespondParams(
  value: unknown,
  path = "params",
): PermissionsRespondParams {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
    request_id: expectString(record["request_id"], `${path}.request_id`),
    decision: expectEnum(
      record["decision"],
      `${path}.decision`,
      PERMISSION_OPTION_KINDS,
    ),
  };
}

export function parseNodesHarnessesParams(
  value: unknown,
  path = "params",
): NodesHarnessesParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
  };
}

export function parseNodesAuthLoginParams(
  value: unknown,
  path = "params",
): NodesAuthLoginParams {
  const record = expectRecord(value, path);
  const apiKey = expectOptionalString(record["api_key"], `${path}.api_key`);
  const provider = expectOptionalString(record["provider"], `${path}.provider`);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    harness: expectEnum(record["harness"], `${path}.harness`, HARNESS_IDS),
    ...(apiKey === undefined ? {} : { api_key: apiKey }),
    ...(provider === undefined ? {} : { provider }),
  };
}

function parseNodeProviderAuthInfo(
  value: unknown,
  path: string,
): NodeProviderAuthInfo {
  const record = expectRecord(value, path);
  const source = record["source"];
  return {
    configured: expectBoolean(record["configured"], `${path}.configured`),
    source:
      source === undefined || source === null
        ? null
        : expectString(source, `${path}.source`),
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
      (model, index) => {
        const modelPath = `${path}.models[${index}]`;
        const entry = expectRecord(model, modelPath);
        return {
          provider: expectString(entry["provider"], `${modelPath}.provider`),
          id: expectString(entry["id"], `${modelPath}.id`),
          name: expectString(entry["name"], `${modelPath}.name`),
          reasoning: expectBoolean(
            entry["reasoning"],
            `${modelPath}.reasoning`,
          ),
          thinking_levels: expectEnumArray(
            entry["thinking_levels"],
            `${modelPath}.thinking_levels`,
            THINKING_LEVELS,
          ),
          auth: parseNodeProviderAuthInfo(
            entry["auth"],
            `${modelPath}.auth`,
          ),
        };
      },
    ),
    providers: expectArray(record["providers"], `${path}.providers`).map(
      (provider, index) => {
        const providerPath = `${path}.providers[${index}]`;
        const entry = expectRecord(provider, providerPath);
        return {
          id: expectString(entry["id"], `${providerPath}.id`),
          name: expectString(entry["name"], `${providerPath}.name`),
          auth: parseNodeProviderAuthInfo(
            entry["auth"],
            `${providerPath}.auth`,
          ),
          login_methods: expectEnumArray(
            entry["login_methods"],
            `${providerPath}.login_methods`,
            NODE_PROVIDER_LOGIN_METHODS,
          ),
        };
      },
    ),
    defaults: (() => {
      const defaultsPath = `${path}.defaults`;
      const entry = expectRecord(record["defaults"], defaultsPath);
      const level = entry["thinking_level"];
      return {
        provider: expectNullableString(
          entry["provider"],
          `${defaultsPath}.provider`,
        ),
        model: expectNullableString(entry["model"], `${defaultsPath}.model`),
        thinking_level:
          level === null
            ? null
            : expectEnum(level, `${defaultsPath}.thinking_level`, THINKING_LEVELS),
      };
    })(),
  };
}

export function parseNodeSetDefaultsParams(
  value: unknown,
  path = "params",
): NodeSetDefaultsParams {
  const record = expectRecord(value, path);
  const model = expectString(record["model"], `${path}.model`);
  if (splitModelReference(model) === null) {
    throw new ValidationError(`${path}.model`, 'must be "provider/model-id"');
  }
  const thinkingLevel = record["thinking_level"];
  return {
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

export function parseNodesSetDefaultsParams(
  value: unknown,
  path = "params",
): NodesSetDefaultsParams {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    ...parseNodeSetDefaultsParams(value, path),
  };
}

export function parseNodesSetDefaultsResult(
  value: unknown,
  path = "result",
): NodesSetDefaultsResult {
  const record = expectRecord(value, path);
  const level = record["thinking_level"];
  return {
    provider: expectString(record["provider"], `${path}.provider`),
    model: expectString(record["model"], `${path}.model`),
    thinking_level:
      level === null || level === undefined
        ? null
        : expectEnum(level, `${path}.thinking_level`, THINKING_LEVELS),
  };
}

export function parseSessionSummary(
  value: unknown,
  path = "session",
): SessionSummary {
  const record = expectRecord(value, path);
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
    harness: expectEnum(
      record["harness"] ?? "pi",
      `${path}.harness`,
      HARNESS_IDS,
    ),
    status: expectEnum(record["status"], `${path}.status`, SESSION_STATUSES),
    updated_at: expectRfc3339Timestamp(
      record["updated_at"],
      `${path}.updated_at`,
    ),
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

export function parseNodeHeartbeatParams(
  value: unknown,
  path = "params",
): { node_id: string; epoch: number } {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    epoch: expectInteger(record["epoch"], `${path}.epoch`, { min: 0 }),
  };
}

export function parseOptionalBool(
  value: unknown,
  path: string,
): boolean | undefined {
  return expectOptionalBoolean(value, path);
}
