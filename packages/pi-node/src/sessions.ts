import {
  createAgentSession,
  DefaultResourceLoader,
  SessionManager,
  SettingsManager,
  type AgentSession,
  type FileEntry,
  type ModelRuntime,
  type SessionEntry,
} from "@earendil-works/pi-coding-agent";
import type { Model, Api } from "@earendil-works/pi-ai";
import type { ThinkingLevel } from "@earendil-works/pi-agent-core";
import {
  newUuidv7,
  nowRfc3339,
  parseModelReference,
  SESSION_CONFIG_MODEL_ID,
  SESSION_CONFIG_THOUGHT_LEVEL_ID,
  type HubBlobStore,
  type HubEventWriter,
  type HubReader,
  type MemoryProvider,
  type NodeProbeReport,
  type NodesModelsResult,
  type NodeSessionRegistration,
  type ProxyNotifier,
  type SessionConfigOption,
  type SessionEndReason,
  type SessionPluginContext,
  type SessionStatus,
  type SteeringActor,
  type SteeringEvidence,
} from "@pi-nest/shared";
import { GUARD_PROBE_COMMAND } from "@pi-nest/guard";
import { verifySteeringEvidence } from "@pi-nest/hub-sync";
import {
  NODE_BLOB_THRESHOLD_BYTES,
  NODE_OUTBOX_ATTEMPTS,
  NODE_OUTBOX_DELAY_MS,
} from "./defaults.js";
import { SessionBinding } from "./binding.js";
import type { SessionHostConfig } from "./host-config.js";
import type {
  HarnessFactoryForContext,
  HarnessHostOptions,
} from "./health.js";
import { EventRecorder } from "./recorder.js";
import {
  readGitInfo,
  type ProjectResolverLike,
  type ResolvedProject,
} from "./project-resolver.js";
import { ScratchWorkspaces } from "./scratch.js";
import { replayEntries, restoreSession } from "./restore.js";
import { createTurnUsageExtension } from "./turn-usage.js";

interface PiImage {
  type: "image";
  data: string;
  mimeType: string;
}

/** A workspace or title change the session refuses instead of half-applying. */
export class WorkspaceChangeError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "WorkspaceChangeError";
  }
}

async function statPath(
  path: string,
): Promise<{ isDirectory(): boolean } | null> {
  try {
    const { stat } = await import("node:fs/promises");
    return await stat(path);
  } catch {
    return null;
  }
}

export interface CreateSessionInput {
  /** Absolute path on this node. Absent means an unattached start. */
  cwd?: string;
  /** Explicit project binding; absent means resolve (or stay unattached). */
  projectId?: string | null;
  generation: number;
  title?: string | null;
  /** Model for the session's first turn, named at creation. */
  initialModel?: { provider: string; modelId: string };
}

export interface RestoreSessionInput {
  sessionId: string;
  cwd: string;
  generation: number;
  replay: boolean;
  notify: (update: unknown) => Promise<void>;
}

export interface SessionDependencies {
  config: SessionHostConfig;
  reader: HubReader;
  writer: HubEventWriter;
  blobs: HubBlobStore;
  projects: ProjectResolverLike;
  pluginFactoryFor: HarnessFactoryForContext;
  /**
   * The host's observer policy, passed through to every harness composition.
   * The probe uses the same values; they never create canonical events there.
   */
  hostOptions: HarnessHostOptions;
  memoryForSession: (projectId: string | null) => MemoryProvider;
  notify: ProxyNotifier;
  /** Tool allowlist passed to Pi. Undefined keeps Pi's default tools. */
  tools?: readonly string[];
  /**
   * Publishes a promotion to the Hub's node inventory. Failing fast keeps the
   * node and the Hub from disagreeing about which project a session serves.
   */
  bindSessionToProject: (
    sessionId: string,
    projectId: string,
    localPath: string,
  ) => Promise<void>;
  /** Extra directory roots treated as ephemeral by project resolution. */
  ephemeralPaths?: readonly string[];
  /** The node's shared model/auth runtime; one per agent dir. */
  modelRuntime: ModelRuntime;
  /**
   * Resolves `provider/model-id` against the shared runtime. A model the
   * runtime does not know fails fast instead of silently falling back.
   */
  resolveModel: (provider: string, modelId: string) => Model<Api>;
  /**
   * Models the node can run right now, with each provider's auth state. The
   * caller refreshes the runtime first, so a credential added after startup
   * appears without a node restart.
   */
  nodeModels: () => Promise<NodesModelsResult>;
  /** The agent settings' default selection. */
  nodeDefaults: () => {
    provider: string | null;
    model: string | null;
    thinking_level: string | null;
  };
  /** Writes the default selection to the agent settings. */
  setNodeDefaults: (input: {
    provider: string;
    modelId: string;
    thinkingLevel?: string;
  }) => Promise<{
    provider: string;
    model: string;
    thinking_level: string | null;
  }>;
  /** Chat models currently available (auth OK), as the runtime's snapshot sees. */
  availableModels: () => ReadonlyArray<{
    provider: string;
    id: string;
    name: string;
  }>;
  logger?: (message: string) => void;
}

export interface ProbeExpectations {
  tools?: readonly string[];
  hooks?: readonly string[];
  /** Active mode must demonstrably block the guard's probe command. */
  expectGuardBlock?: boolean;
}

const GUARD_PROBE_MESSAGE =
  "the harness guard is not composed, or it allowed a release command";

/**
 * Drives the real `tool_call` hook chain with a command that is blocked by
 * construction (not by allowlist), so a missing or shadow guard cannot pass.
 */
async function assertGuardBlocksProbe(agent: AgentSession): Promise<void> {
  const hook = agent.agent.beforeToolCall;
  if (hook === undefined) {
    throw new Error("Agent session did not install a tool call hook");
  }
  const call = hook as unknown as (
    context: unknown,
  ) => Promise<{ block?: boolean; reason?: string } | undefined>;
  const result = await call({
    assistantMessage: { role: "assistant", content: [] },
    toolCall: {
      type: "toolCall",
      id: "pi-nest-guard-probe",
      name: "bash",
      arguments: { command: GUARD_PROBE_COMMAND },
    },
    args: { command: GUARD_PROBE_COMMAND },
    context: { messages: [], tools: [] },
  });
  if (result?.block !== true) {
    throw new Error(`Harness probe failed: ${GUARD_PROBE_MESSAGE}`);
  }
  if ((result.reason ?? "").trim().length === 0) {
    throw new Error("Harness probe failed: guard blocked without a reason");
  }
}

export const DEFAULT_PROBE_TOOLS = [
  "session_list",
  "session_search",
  "session_read",
  "memory_search",
  "memory_get",
] as const;

export const DEFAULT_PROBE_HOOKS = [
  "session_start",
  "input",
  "tool_call",
  "message_update",
  "turn_end",
] as const;

export interface ManagedSession {
  sessionId: string;
  cwd: string;
  projectId: string | null;
  generation: number;
  agent: AgentSession;
  recorder: EventRecorder;
  running: boolean;
}

export type PromptBlock = {
  type: string;
  text?: string;
  data?: string;
  mimeType?: string;
  uri?: string;
  resource?: {
    text?: string;
    blob?: string;
    mimeType?: string;
  };
};

function extractContent(blocks: readonly PromptBlock[]): {
  text: string;
  images: PiImage[];
} {
  const texts: string[] = [];
  const images: PiImage[] = [];
  for (const block of blocks) {
    switch (block.type) {
      case "text":
        if (typeof block.text === "string") {
          texts.push(block.text);
        }
        break;
      case "image":
        if (
          typeof block.data === "string" &&
          typeof block.mimeType === "string"
        ) {
          images.push({ type: "image", data: block.data, mimeType: block.mimeType });
        }
        break;
      case "resource_link":
        if (typeof block.uri === "string") {
          texts.push(`[resource] ${block.uri}`);
        }
        break;
      case "resource":
        if (typeof block.resource?.text === "string") {
          texts.push(block.resource.text);
        } else {
          throw new Error("Binary embedded resources are not supported");
        }
        break;
      case "audio":
        throw new Error("Audio prompts are not supported");
      default:
        throw new Error(`Unsupported prompt block type: ${block.type}`);
    }
  }
  return { text: texts.join("\n"), images };
}

function stopReasonFor(agent: AgentSession): string {
  const last = [...agent.messages]
    .reverse()
    .find((message) => message.role === "assistant");
  if (last === undefined) {
    return "end_turn";
  }
  switch (last.stopReason) {
    case "length":
      return "max_tokens";
    case "aborted":
      return "cancelled";
    case "error":
      throw new Error(last.errorMessage ?? "Agent stopped with an error");
    default:
      return "end_turn";
  }
}

/**
 * `message_end` reaches public subscribers just before Pi persists the message,
 * so the recorder resolves the persisted entry on the following microtask.
 * Identity works for normal messages; custom messages are matched by type and
 * content/details because `CustomMessageEntry` has no message object.
 */
function sameJson(left: unknown, right: unknown): boolean {
  try {
    return JSON.stringify(left) === JSON.stringify(right);
  } catch {
    return left === right;
  }
}

function findPersistedEntry(
  session: AgentSession,
  message: unknown,
): SessionEntry | null {
  const branch = session.sessionManager.getBranch();
  for (let index = branch.length - 1; index >= 0; index -= 1) {
    const entry = branch[index]!;
    if (entry.type === "message" && entry.message === message) {
      return entry;
    }
  }
  if (
    typeof message === "object" &&
    message !== null &&
    !Array.isArray(message)
  ) {
    const record = message as Record<string, unknown>;
    if (
      record["role"] === "custom" &&
      typeof record["customType"] === "string"
    ) {
      for (let index = branch.length - 1; index >= 0; index -= 1) {
        const entry = branch[index]!;
        if (
          entry.type === "custom_message" &&
          entry.customType === record["customType"] &&
          (entry.details === record["details"] ||
            sameJson(entry.content, record["content"]))
        ) {
          return entry;
        }
      }
    }
  }
  return null;
}

/**
 * The latest model and thinking level a branch records, regardless of whether
 * any message exists yet. Pi's own restore skips a message-less session, which
 * would drop a selection made before the first turn.
 */
export function selectionOf(
  entries: readonly SessionEntry[],
): { provider: string; modelId: string; thinkingLevel?: string } | undefined {
  let model: { provider: string; modelId: string } | undefined;
  let thinkingLevel: string | undefined;
  for (const entry of entries) {
    if (entry.type === "model_change") {
      model = { provider: entry.provider, modelId: entry.modelId };
    } else if (entry.type === "thinking_level_change") {
      thinkingLevel = entry.thinkingLevel;
    }
  }
  return model === undefined
    ? undefined
    : thinkingLevel === undefined
      ? { ...model }
      : { ...model, thinkingLevel };
}

export class SessionRuntime {
  private readonly deps: SessionDependencies;
  /**
   * The host's config with the constants filled in: a host only overrides what
   * it needs to differ from production, so every read below sees a number.
   */
  private readonly config: SessionHostConfig & {
    blobThresholdBytes: number;
    outboxMaxAttempts: number;
    outboxBaseDelayMs: number;
    scratchDir: string;
  };
  private readonly sessions = new Map<string, ManagedSession>();
  private readonly bindings = new Map<string, SessionBinding>();
  private pluginFactoryFor: HarnessFactoryForContext;

  constructor(deps: SessionDependencies) {
    this.deps = deps;
    this.config = {
      ...deps.config,
      blobThresholdBytes:
        deps.config.blobThresholdBytes ?? NODE_BLOB_THRESHOLD_BYTES,
      outboxMaxAttempts: deps.config.outboxMaxAttempts ?? NODE_OUTBOX_ATTEMPTS,
      outboxBaseDelayMs: deps.config.outboxBaseDelayMs ?? NODE_OUTBOX_DELAY_MS,
      scratchDir: deps.config.scratchDir ?? "",
    };
    this.pluginFactoryFor = deps.pluginFactoryFor;
  }

  setPluginFactoryFor(factory: HarnessFactoryForContext): void {
    this.pluginFactoryFor = factory;
  }

  /**
   * Startup health check: load the composed harness in a throwaway session and
   * assert the expected tools and hooks registered. Proxy writes are disabled:
   * the probe must not create canonical events.
   */
  async probe(
    cwd: string,
    expectations: ProbeExpectations = {},
  ): Promise<NodeProbeReport> {
    const checkedAt = nowRfc3339();
    const memory = this.deps.memoryForSession(null);
    const probeId = newUuidv7();
    const context: SessionPluginContext = {
      session_id: probeId,
      cwd: () => cwd,
      project_id: () => null,
      generation: () => 1,
      git_head: () => null,
      reader: this.deps.reader,
      memory,
      proxy: {
        async appendProxyDecision(): Promise<never> {
          throw new Error("proxy events are unavailable during the startup probe");
        },
        async appendNeedsHuman(): Promise<never> {
          throw new Error("proxy events are unavailable during the startup probe");
        },
      },
      guard: null,
      current_event_id: () => null,
      steer: {
        async steer(): Promise<never> {
          throw new Error("steering is unavailable during the startup probe");
        },
      },
      notify: {
        proxyEvent: () => undefined,
        needsHuman: () => undefined,
      },
      ...(this.deps.logger === undefined
        ? {}
        : { logger: this.deps.logger }),
    };
    const pluginFactory = this.pluginFactoryFor(context, this.deps.hostOptions);
    const settingsManager = SettingsManager.create(cwd, this.deps.config.agentDir);
    settingsManager.setProjectTrusted(false);
    const resourceLoader = new DefaultResourceLoader({
      cwd,
      agentDir: this.deps.config.agentDir,
      settingsManager,
      noExtensions: true,
      noContextFiles: true,
      noSkills: true,
      noPromptTemplates: true,
      noThemes: true,
      extensionFactories: [pluginFactory],
    });
    await resourceLoader.reload();
    const sessionManager = SessionManager.inMemory(cwd, {
      id: probeId,
    });
    const { session, extensionsResult } = await createAgentSession({
      cwd,
      agentDir: this.deps.config.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
      ...(this.deps.tools === undefined
        ? {}
        : { tools: [...this.deps.tools] }),
      sessionStartEvent: { type: "session_start", reason: "startup" },
    });
    try {
      if (extensionsResult.errors.length > 0) {
        throw new Error(
          extensionsResult.errors
            .map((error) => `${error.path}: ${error.error}`)
            .join("\n"),
        );
      }
      await session.bindExtensions({ mode: "rpc" });
      const core = await memory.getGlobalCore();
      if (!Array.isArray(core)) {
        throw new Error("MemoryProvider.getGlobalCore did not return an array");
      }
      const names = new Set(session.getAllTools().map((tool) => tool.name));
      for (const name of expectations.tools ?? DEFAULT_PROBE_TOOLS) {
        if (!names.has(name)) {
          throw new Error(`Harness plugin did not register ${name}`);
        }
      }
      const handlers = new Set(
        extensionsResult.extensions.flatMap((extension) => [
          ...extension.handlers.keys(),
        ]),
      );
      for (const handler of expectations.hooks ?? DEFAULT_PROBE_HOOKS) {
        if (!handlers.has(handler)) {
          throw new Error(`Harness plugin did not register ${handler}`);
        }
      }
      if (expectations.expectGuardBlock === true) {
        await assertGuardBlocksProbe(session);
      }
      return {
        ok: true,
        tools: [...names].sort(),
        hooks: [...handlers].sort(),
        memory_available: true,
        guard_blocked:
          expectations.expectGuardBlock === true ? true : null,
        checked_at: checkedAt,
      };
    } finally {
      session.dispose();
    }
  }

  list(): ManagedSession[] {
    return [...this.sessions.values()];
  }

  get(sessionId: string): ManagedSession {
    const session = this.sessions.get(sessionId);
    if (session === undefined) {
      throw new Error(`Session ${sessionId} is not loaded on this node`);
    }
    return session;
  }

  private bindingOf(sessionId: string): SessionBinding {
    const binding = this.bindings.get(sessionId);
    if (binding === undefined) {
      throw new Error(`Session ${sessionId} has no live binding on this node`);
    }
    return binding;
  }

  registrations(): NodeSessionRegistration[] {
    return [...this.sessions.values()].map((session) => ({
      session_id: session.sessionId,
      project_id: this.bindingOf(session.sessionId).projectId,
      generation: session.generation,
    }));
  }

  async create(input: CreateSessionInput): Promise<ManagedSession> {
    if (input.cwd === undefined && this.config.scratchDir === "") {
      // Only a host that cannot host unattached sessions (meta-runner) lacks a
      // scratch root; failing here beats writing into an undefined directory.
      throw new WorkspaceChangeError(
        "this host has no scratch workspace root for unattached sessions",
      );
    }
    const scratch = new ScratchWorkspaces(this.config.scratchDir);
    const cwd = input.cwd ?? (await scratch.create(newUuidv7()));
    const resolved =
      input.projectId === undefined
        ? await this.resolveProject(cwd, null)
        : { projectId: input.projectId, projectName: null, git: await readGitInfo(cwd) };
    const sessionId = newUuidv7();
    const { agent, recorder } = await this.createAgent({
      sessionId,
      cwd,
      projectId: resolved.projectId,
      generation: input.generation,
      reason: "startup",
      entries: undefined,
      knownEntryIds: [],
      title: input.title ?? null,
      gitHead: resolved.git.head,
      gitBranch: resolved.git.branch,
      ...(input.initialModel === undefined
        ? {}
        : { initialModel: input.initialModel }),
    });
    const managed: ManagedSession = {
      sessionId,
      cwd,
      projectId: resolved.projectId,
      generation: input.generation,
      agent,
      recorder,
      running: false,
    };
    this.sessions.set(sessionId, managed);
    return managed;
  }

  /**
   * Moves a live session to a workspace directory. Only two moves exist: an
   * unattached session promoting into a project (its first and only binding),
   * and a bound session moving inside the project it already belongs to. The
   * resolver never runs for a bound session, so no move can create a project
   * as a side effect.
   */
  async setWorkspace(input: {
    sessionId: string;
    cwd: string;
  }): Promise<{
    projectId: string;
    previousCwd: string;
    leftoverFiles: string[];
  }> {
    const session = this.get(input.sessionId);
    if (session.running) {
      throw new WorkspaceChangeError(
        "cannot change the workspace while a turn is running",
      );
    }
    const binding = this.bindingOf(input.sessionId);
    const stat = await statPath(input.cwd);
    if (stat === null || !stat.isDirectory()) {
      throw new WorkspaceChangeError(
        `workspace ${input.cwd} does not exist or is not a directory`,
      );
    }
    const scratch = new ScratchWorkspaces(this.config.scratchDir);
    if (scratch.owns(input.cwd)) {
      throw new WorkspaceChangeError(
        "a scratch workspace cannot become a project workspace",
      );
    }

    const previousCwd = binding.cwd;
    if (binding.projectId !== null) {
      // Already bound: the destination must resolve to the same project with
      // no side effects. A remote that belongs to the project, or a path the
      // local map already ties to it, is proof; anything else is refused.
      const mapped = await this.deps.projects.projectForPath(input.cwd);
      if (mapped !== null) {
        if (mapped !== binding.projectId) {
          throw new WorkspaceChangeError(
            `workspace ${input.cwd} belongs to project ${mapped}, not ${binding.projectId}`,
          );
        }
      } else {
        const git = await readGitInfo(input.cwd);
        if (git.remote === null) {
          throw new WorkspaceChangeError(
            `workspace ${input.cwd} is not tied to project ${binding.projectId}; add a remote or map the path first`,
          );
        }
        const owner = await this.deps.projects.projectForRemote(git.remote);
        if (owner !== binding.projectId) {
          throw new WorkspaceChangeError(
            git.remote === null
              ? `workspace ${input.cwd} has no project owner`
              : `remote ${git.remote} belongs to ${String(owner)}, not ${binding.projectId}`,
          );
        }
      }
      binding.cwd = input.cwd;
      binding.git = await readGitInfo(input.cwd);
    } else {
      // Unattached: resolve the destination. This is the one promotion a
      // session gets, and it may create a project, as a plain start would.
      const resolved = await this.deps.projects.resolve(input.cwd);
      if (resolved.projectId === null) {
        throw new WorkspaceChangeError(
          `workspace ${input.cwd} resolved to no project; it sits in an ephemeral root`,
        );
      }
      binding.cwd = input.cwd;
      binding.projectId = resolved.projectId;
      binding.git = resolved.git;
      binding.bound = true;
    }

    session.cwd = input.cwd;
    session.projectId = binding.projectId;
    await session.agent.setCwd(input.cwd);
    const leftoverFiles = await scratch.release(input.sessionId, previousCwd);
    await session.recorder.recordSessionWorkspace({
      cwd: input.cwd,
      project_id: binding.projectId,
      git_branch: binding.git.branch,
      generation: session.generation,
    });
    await session.recorder.flush();
    if (binding.projectId !== null) {
      await this.deps.bindSessionToProject(
        input.sessionId,
        binding.projectId,
        input.cwd,
      );
    }
    return {
      projectId: binding.projectId,
      previousCwd,
      leftoverFiles,
    };
  }

  /** Renames the session in its own record; the title lives in session_meta. */
  async setTitle(sessionId: string, title: string): Promise<void> {
    const session = this.get(sessionId);
    const binding = this.bindingOf(sessionId);
    if (session.running) {
      throw new WorkspaceChangeError(
        "cannot change the title while a turn is running",
      );
    }
    const trimmed = title.trim();
    if (trimmed.length === 0) {
      throw new WorkspaceChangeError("title must not be blank");
    }
    binding.title = trimmed;
    await session.recorder.recordSessionMeta(binding.cwd, trimmed);
    await session.recorder.flush();
  }

  /**
   * The session's model and thought level, as the ACP config options the UI
   * renders. Values come from the live agent, so a mid-session switch shows.
   */
  sessionConfigOptions(sessionId: string): SessionConfigOption[] {
    const session = this.get(sessionId);
    const agent = session.agent;
    const model = agent.model;
    const currentModel =
      model === undefined ? "" : `${model.provider}/${model.id}`;
    const available = this.deps.availableModels();
    return [
      {
        id: SESSION_CONFIG_MODEL_ID,
        type: "select",
        category: "model",
        name: "Model",
        currentValue: currentModel,
        options: available.map((entry) => ({
          value: `${entry.provider}/${entry.id}`,
          name: entry.name,
        })),
      },
      {
        id: SESSION_CONFIG_THOUGHT_LEVEL_ID,
        type: "select",
        category: "thought_level",
        name: "Thinking level",
        currentValue: agent.thinkingLevel,
        options: agent.getAvailableThinkingLevels().map((level) => ({
          value: level,
          name: level,
        })),
      },
    ];
  }

  /**
   * Switches a session's model or thinking level. Idle only — Pi's setters
   * have no streaming guard of their own, so the same fail-fast as a workspace
   * change applies. Pi records the change on the branch but emits no
   * `entry_appended`; the recorder walks the branch explicitly so the canonical
   * log gains the selection immediately, not at the end of the next turn.
   */
  async setSessionConfigOption(input: {
    sessionId: string;
    configId: string;
    value: string;
  }): Promise<SessionConfigOption[]> {
    const session = this.get(input.sessionId);
    if (session.running) {
      throw new WorkspaceChangeError(
        "cannot change the model while a turn is running",
      );
    }
    if (input.configId === SESSION_CONFIG_MODEL_ID) {
      const reference = parseModelReference(
        input.value,
        "value",
      );
      const model = this.deps.resolveModel(
        reference.provider,
        reference.modelId,
      );
      await session.agent.setModel(model);
    } else if (input.configId === SESSION_CONFIG_THOUGHT_LEVEL_ID) {
      session.agent.setThinkingLevel(input.value as ThinkingLevel);
    } else {
      throw new WorkspaceChangeError(
        `unknown config option "${input.configId}"`,
      );
    }
    // `setModel` / `setThinkingLevel` append entries without announcing them;
    // walking the branch now is what makes the change durable before the next
    // turn's `recordBranch` would run.
    session.recorder.recordBranch(session.agent.sessionManager.getBranch());
    await session.recorder.flush();
    return this.sessionConfigOptions(input.sessionId);
  }

  /** The node's default model and thinking level, from the agent settings. */
  nodeDefaults(): { provider: string | null; model: string | null; thinking_level: string | null } {
    const defaults = this.deps.nodeDefaults();
    return defaults;
  }

  /**
   * Writes the node's default model and thinking level to the agent settings.
   * The settings file is the one source of truth; no restart is needed because
   * each new session reads it at creation.
   */
  async setNodeDefaults(input: {
    provider: string;
    modelId: string;
    thinkingLevel?: string;
  }): Promise<{ provider: string; model: string; thinking_level: string | null }> {
    const applied = await this.deps.setNodeDefaults(input);
    return applied;
  }

  /** Models the node can run right now, and each provider's auth state. */
  async nodeModels(): Promise<NodesModelsResult> {
    return this.deps.nodeModels();
  }

  async load(input: RestoreSessionInput): Promise<ManagedSession> {
    const restored = await restoreSession(
      this.deps.reader,
      this.deps.blobs,
      input.sessionId,
      input.cwd,
    );
    const eventProjectId =
      [...restored.events]
        .reverse()
        .find((event) => event.meta.project_id !== null)?.meta.project_id ??
      null;
    const mappedProjectId = await this.deps.projects.projectForPath(input.cwd);
    const projectId =
      mappedProjectId ??
      eventProjectId ??
      (await this.resolveProject(input.cwd, null)).projectId;
    if (projectId !== null && mappedProjectId === null) {
      await this.deps.projects.remember(input.cwd, projectId);
    }
    const git = await readGitInfo(input.cwd);
    const knownEntryIds = restored.entries.flatMap((entry) =>
      entry.type === "session" ? [] : [entry.id],
    );
    // A session with messages restores its model from the transcript by
    // itself. A message-less one would silently fall back to the defaults even
    // when its branch carries a model_change, so the selection is passed
    // explicitly; this mirrors what the SDK does for non-empty sessions.
    const entries = restored.entries.filter(
      (entry) => entry.type !== "session",
    );
    const hasMessages = entries.some((entry) => entry.type === "message");
    const selection = hasMessages ? undefined : selectionOf(entries);
    const { agent, recorder } = await this.createAgent({
      sessionId: input.sessionId,
      cwd: input.cwd,
      projectId,
      generation: input.generation,
      reason: "resume",
      entries: restored.entries,
      knownEntryIds,
      title: restored.meta?.title ?? null,
      gitHead: git.head,
      gitBranch: git.branch,
      ...(selection === undefined ? {} : { initialModel: selection }),
    });
    if (input.replay) {
      await replayEntries(restored.entries, input.notify);
    }
    const managed: ManagedSession = {
      sessionId: input.sessionId,
      cwd: input.cwd,
      projectId,
      generation: input.generation,
      agent,
      recorder,
      running: false,
    };
    this.sessions.set(input.sessionId, managed);
    return managed;
  }

  async prompt(
    sessionId: string,
    blocks: readonly PromptBlock[],
  ): Promise<string> {
    const session = this.get(sessionId);
    if (session.running) {
      throw new Error(`Session ${sessionId} already has an active turn`);
    }
    const { text, images } = extractContent(blocks);
    if (text.trim().length === 0 && images.length === 0) {
      throw new Error("Prompt is empty");
    }
    session.running = true;
    try {
      try {
        await session.agent.prompt(
          text,
          images.length === 0 ? undefined : { images },
        );
      } finally {
        session.recorder.recordBranch(
          session.agent.sessionManager.getBranch(),
        );
        await session.recorder.flush();
      }
      return stopReasonFor(session.agent);
    } finally {
      session.running = false;
    }
  }

  async steer(
    sessionId: string,
    actor: SteeringActor,
    content: string,
    evidence: SteeringEvidence[],
  ): Promise<void> {
    const session = this.get(sessionId);
    if (!session.running || !session.agent.isStreaming) {
      throw new Error(`Session ${sessionId} has no active turn to steer`);
    }
    await verifySteeringEvidence(this.deps.reader, evidence);
    session.recorder.noteSteer(actor, evidence, content);
    try {
      const disposition = await session.agent.steer(
        content,
        undefined,
        { source: actor === "proxy" ? "extension" : "rpc" },
      );
      if (disposition === "handled") {
        session.recorder.discardSteer();
        throw new Error("Steering text was consumed by an extension command");
      }
    } catch (error) {
      session.recorder.discardSteer();
      throw error;
    }
  }

  async cancel(sessionId: string): Promise<void> {
    const session = this.sessions.get(sessionId);
    if (session === undefined) {
      return;
    }
    await session.agent.abort();
  }

  async close(
    sessionId: string,
    reason: SessionEndReason = "closed",
  ): Promise<void> {
    const session = this.sessions.get(sessionId);
    if (session === undefined) {
      return;
    }
    this.sessions.delete(sessionId);
    try {
      await session.agent.abort();
      session.recorder.recordBranch(session.agent.sessionManager.getBranch());
      await session.recorder.recordSessionEnd(reason);
      await session.recorder.flush();
    } finally {
      session.agent.dispose();
    }
  }

  async shutdown(): Promise<void> {
    for (const session of [...this.sessions.values()]) {
      await this.close(session.sessionId, "shutdown");
    }
  }

  status(): SessionStatus {
    return "idle";
  }

  private async resolveProject(
    cwd: string,
    requestedProjectId: string | null,
  ): Promise<ResolvedProject> {
    if (requestedProjectId !== null) {
      const git = await readGitInfo(cwd);
      return { projectId: requestedProjectId, projectName: null, git };
    }
    return this.deps.projects.resolve(cwd);
  }  private async createAgent(input: {
    sessionId: string;
    cwd: string;
    projectId: string | null;
    generation: number;
    reason: "startup" | "resume";
    entries: FileEntry[] | undefined;
    knownEntryIds: readonly string[];
    title: string | null;
    gitHead: string | null;
    gitBranch: string | null;
    /**
     * Initial model and thinking level. Only for sessions with no messages:
     * passing a model for a resumed session would override what its transcript
     * restores.
     */
    initialModel?: { provider: string; modelId: string; thinkingLevel?: string };
  }): Promise<{ agent: AgentSession; recorder: EventRecorder }> {
    const memory = this.deps.memoryForSession(input.projectId);
    let agent: AgentSession | null = null;
    // The binding holder is the one mutable truth a session's tools and plugins
    // read: a promotion updates it once and every later getter sees the move.
    const binding = new SessionBinding({
      cwd: input.cwd,
      projectId: input.projectId,
      git: { head: input.gitHead, branch: input.gitBranch, remote: null },
      title: input.title,
      bound: false,
    });
    this.bindings.set(input.sessionId, binding);
    const recorder = new EventRecorder({
      writer: this.deps.writer,
      blobs: this.deps.blobs,
      sessionId: input.sessionId,
      nodeId: this.deps.config.nodeId,
      hostOs: this.deps.config.hostOs,
      projectId: input.projectId,
      generation: input.generation,
      gitHead: input.gitHead,
      gitBranch: input.gitBranch,
      blobThresholdBytes: this.config.blobThresholdBytes,
      maxAttempts: this.config.outboxMaxAttempts,
      baseDelayMs: this.config.outboxBaseDelayMs,
      knownEntryIds: input.knownEntryIds,
      lookupEntry: (id) => agent?.sessionManager.getEntry(id),
      onFatal: () => {
        void agent?.abort();
      },
    });
    const context: SessionPluginContext = {
      session_id: input.sessionId,
      cwd: () => this.bindingOf(input.sessionId).cwd,
      project_id: () => this.bindingOf(input.sessionId).projectId,
      generation: () => input.generation,
      git_head: () => this.bindingOf(input.sessionId).git.head,
      reader: this.deps.reader,
      memory,
      proxy: {
        appendProxyDecision: (payload) =>
          recorder.appendProxyDecision(payload),
        appendNeedsHuman: (payload) => recorder.appendNeedsHuman(payload),
      },
      guard: {
        appendGuardDecision: (payload) =>
          recorder.appendGuardDecision(payload),
      },
      current_event_id: () => recorder.lastRecordedEventId(),
      steer: {
        steer: (content, evidence) =>
          this.steer(input.sessionId, "proxy", content, evidence),
      },
      notify: this.deps.notify,
      ...(this.deps.logger === undefined
        ? {}
        : { logger: this.deps.logger }),
    };
    const pluginFactory = this.pluginFactoryFor(context, this.deps.hostOptions);
    const turnUsage = createTurnUsageExtension(recorder, input.sessionId);
    const settingsManager = SettingsManager.create(
      input.cwd,
      this.deps.config.agentDir,
    );
    settingsManager.setProjectTrusted(false);
    const resourceLoader = new DefaultResourceLoader({
      cwd: input.cwd,
      agentDir: this.deps.config.agentDir,
      settingsManager,
      noExtensions: true,
      noContextFiles: true,
      noSkills: true,
      noPromptTemplates: true,
      noThemes: true,
      extensionFactories: [
        // The harness runs first so an observer turn_end judgment anchors on the
        // turn's entry event; usage is accounting that must trail the judgment.
        async (pi) => {
          await pluginFactory(pi);
          await turnUsage(pi);
        },
      ],
    });
    await resourceLoader.reload();

    const sessionManager = SessionManager.inMemory(
      input.cwd,
      { id: input.sessionId },
      input.entries,
    );
    const initialModel =
      input.initialModel === undefined
        ? {}
        : {
            model: this.deps.resolveModel(
              input.initialModel.provider,
              input.initialModel.modelId,
            ),
            ...(input.initialModel.thinkingLevel === undefined
              ? {}
              : {
                  thinkingLevel: input.initialModel
                    .thinkingLevel as ThinkingLevel,
                }),
          };
    const { session, extensionsResult } = await createAgentSession({
      cwd: input.cwd,
      agentDir: this.deps.config.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
      modelRuntime: this.deps.modelRuntime,
      ...(this.deps.tools === undefined
        ? {}
        : { tools: [...this.deps.tools] }),
      ...initialModel,
      sessionStartEvent: {
        type: "session_start",
        reason: input.reason,
      },
    });
    agent = session;
    if (extensionsResult.errors.length > 0) {
      const message = extensionsResult.errors
        .map((error) => `${error.path}: ${error.error}`)
        .join("\n");
      session.dispose();
      throw new Error(`Harness plugin failed to load:\n${message}`);
    }

    session.subscribe((event) => {
      if (event.type === "entry_appended") {
        recorder.recordEntry(event.entry as SessionEntry);
        return;
      }
      if (event.type === "message_end") {
        // Pi persists the message immediately after this subscriber returns;
        // wait one microtask so the canonical entry can carry its id/parentId.
        queueMicrotask(() => {
          const entry = findPersistedEntry(session, event.message);
          if (entry !== null) {
            recorder.recordEntry(entry);
          }
        });
      }
    });
    try {
      await session.bindExtensions({
        mode: "rpc",
        onError: (error) => {
          // Extension failures are reported, but the recorder owns canonical
          // durability; a failing tool must not silently masquerade as success.
          process.stderr.write(
            `[pi-node] extension error ${error.extensionPath} ${error.event}: ${error.error}\n`,
          );
        },
      });
      await recorder.recordSessionMeta(input.cwd, input.title);
    } catch (error) {
      session.dispose();
      throw error;
    }
    return { agent: session, recorder };
  }
}

export { extractContent, stopReasonFor };



