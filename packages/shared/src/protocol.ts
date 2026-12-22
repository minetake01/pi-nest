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
} from "./payloads.js";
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
  nodesModels: "nodes.models",
  nodesSetDefaults: "nodes.set_defaults",
  nodesSettings: "nodes.settings",
  nodesUpdateSettings: "nodes.update_settings",
  nodesSetProvider: "nodes.set_provider",
  nodesRemoveProvider: "nodes.remove_provider",
  nodesSetManualModel: "nodes.set_manual_model",
  nodesRemoveManualModel: "nodes.remove_manual_model",
  nodesCommands: "nodes.commands",
  nodesListFolders: "nodes.list_folders",
  nodesSetProjectFolder: "nodes.set_project_folder",
  projectsSetName: "projects.set_name",
  sessionsList: "sessions.list",
  sessionsCreate: "sessions.create",
  sessionsSubscribe: "sessions.subscribe",
  sessionsUnsubscribe: "sessions.unsubscribe",
  sessionsPrompt: "sessions.prompt",
  sessionsSteer: "sessions.steer",
  sessionsCancel: "sessions.cancel",
  sessionsGetConfig: "sessions.get_config",
  sessionsSetConfig: "sessions.set_config",
  sessionsSnapshots: "sessions.snapshots",
  sessionsSetTitle: "sessions.set_title",
  permissionsList: "permissions.list",
  permissionsRespond: "permissions.respond",
  // Hub -> Node forwarded RPCs
  agentSessionCreate: "agent.session_create",
  agentSessionPrompt: "agent.session_prompt",
  agentSessionSteer: "agent.session_steer",
  agentSessionCancel: "agent.session_cancel",
  agentSessionGetConfig: "agent.session_get_config",
  agentSessionSetConfig: "agent.session_set_config",
  agentSessionSnapshots: "agent.session_snapshots",
  agentPermissionRespond: "agent.permission_respond",
  agentNodeModels: "agent.node_models",
  agentNodeSetDefaults: "agent.node_set_defaults",
  agentNodeSettings: "agent.node_settings",
  agentNodeUpdateSettings: "agent.node_update_settings",
  agentNodeSetProvider: "agent.node_set_provider",
  agentNodeRemoveProvider: "agent.node_remove_provider",
  agentNodeSetManualModel: "agent.node_set_manual_model",
  agentNodeRemoveManualModel: "agent.node_remove_manual_model",
  agentNodeCommands: "agent.node_commands",
  agentNodeListFolders: "agent.node_list_folders",
  agentNodeSetProjectFolder: "agent.node_set_project_folder",
  nodesSidecarStatus: "nodes.sidecar_status",
  nodesSidecarInstall: "nodes.sidecar_install",
  nodesSidecarStart: "nodes.sidecar_start",
  nodesSidecarUpdate: "nodes.sidecar_update",
  nodesSidecarCredentials: "nodes.sidecar_credentials",
  nodesSidecarDeleteCredential: "nodes.sidecar_delete_credential",
  nodesSidecarOAuthStart: "nodes.sidecar_oauth_start",
  nodesSidecarOAuthStatus: "nodes.sidecar_oauth_status",
  nodesSidecarOAuthCallback: "nodes.sidecar_oauth_callback",
  nodesSidecarOAuthCancel: "nodes.sidecar_oauth_cancel",
  agentSidecarStatus: "agent.sidecar_status",
  agentSidecarInstall: "agent.sidecar_install",
  agentSidecarStart: "agent.sidecar_start",
  agentSidecarUpdate: "agent.sidecar_update",
  agentSidecarCredentials: "agent.sidecar_credentials",
  agentSidecarDeleteCredential: "agent.sidecar_delete_credential",
  agentSidecarOAuthStart: "agent.sidecar_oauth_start",
  agentSidecarOAuthStatus: "agent.sidecar_oauth_status",
  agentSidecarOAuthCallback: "agent.sidecar_oauth_callback",
  agentSidecarOAuthCancel: "agent.sidecar_oauth_cancel",
  // Server -> Client notifications
  hubEvent: "hub.event",
  hubNodesChanged: "hub.nodes_changed",
  hubSessionsChanged: "hub.sessions_changed",
  hubProjectsChanged: "hub.projects_changed",
  sessionStream: "session.stream",
  sessionPermissionRequested: "session.permission_requested",
  definitionsChanged: "definitions.changed",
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
  "reject_once",
] as const;
export type PermissionOptionKind = (typeof PERMISSION_OPTION_KINDS)[number];

export interface NodeProject {
  project_id: string;
  local_path: string | null;
}

export interface NodeRuntimeConfig {
  approval_mode: ApprovalMode;
  guard_allow: string[];
}

export interface NodeRegisterParams {
  node_id: string;
  host_os: HostOs;
  epoch?: number;
  projects: NodeProject[];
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
  projects: NodeProject[];
  config: NodeRuntimeConfig | null;
}

export interface HubNodeSummary {
  node_id: string;
  host_os: HostOs;
  online: boolean;
  projects: NodeProject[];
  epoch: number;
  registered_at: string;
  last_seen_at: string;
  config: NodeRuntimeConfig | null;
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
  local_path?: string;
  project_id?: string;
  model?: string;
  thinking_level?: ThinkingLevel;
}

export interface SessionsCreateResult {
  session_id: string;
  node_id: string;
  project_id: string | null;
  cwd: string;
  config_options?: SessionConfigOption[];
  available_commands?: AvailableSlashCommand[];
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
  /** The attached file's name; images only. */
  name?: string;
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

export interface ProjectsSetNameParams {
  project_id: string;
  name: string;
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
    guard_allow: expectStringArray(
      record["guard_allow"] ?? [],
      `${path}.guard_allow`,
    ),
  };
}

function parseNodeProjects(value: unknown, path: string): NodeProject[] {
  return expectArray(value, path).map((project, idx) =>
    parseNodeProject(project, `${path}[${idx}]`),
  );
}

export function parseNodeRegisterParams(
  value: unknown,
  path = "params",
): NodeRegisterParams {
  const record = expectRecord(value, path);
  const projects = parseNodeProjects(record["projects"], `${path}.projects`);
  const epoch = expectOptionalInteger(record["epoch"], `${path}.epoch`, {
    min: 0,
  });
  const config = parseRuntimeConfig(record["config"], `${path}.config`);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
    epoch: epoch ?? 0,
    projects,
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
    projects: parseNodeProjects(record["projects"], `${path}.projects`),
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
  const model = expectOptionalString(record["model"], `${path}.model`);
  const thinkingLevel = record["thinking_level"];
  return {
    node_id: nodeId,
    ...(localPath === undefined
      ? {}
      : { local_path: expectString(localPath, `${path}.local_path`) }),
    ...(projectId === undefined
      ? {}
      : { project_id: expectString(projectId, `${path}.project_id`) }),
    ...(model === undefined ? {} : { model }),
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

/** For requests that carry nothing but the session they are about. */
export function parseSessionTarget(
  value: unknown,
  path = "params",
): { session_id: string } {
  const record = expectRecord(value, path);
  return {
    session_id: expectString(record["session_id"], `${path}.session_id`),
  };
}

/**
 * Splits off the node a request is addressed to. The rest belongs to the node,
 * which is the only side that knows what is valid for it.
 */
export function parseNodeAddressedParams(
  value: unknown,
  path = "params",
): { node_id: string; params: Record<string, unknown> } {
  const { node_id: nodeId, ...params } = expectRecord(value, path);
  return { node_id: expectString(nodeId, `${path}.node_id`), params };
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
      const name = expectOptionalString(
        b["name"],
        `${path}.blocks[${idx}].name`,
      );
      return {
        type: "image",
        ...(name === undefined ? {} : { name }),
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

export function parseProjectsSetNameParams(
  value: unknown,
  path = "params",
): ProjectsSetNameParams {
  const record = expectRecord(value, path);
  return {
    project_id: expectString(record["project_id"], `${path}.project_id`),
    name: expectNonBlankText(record["name"], `${path}.name`),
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
