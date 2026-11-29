import {
  createAgentSession,
  DefaultResourceLoader,
  SessionManager,
  SettingsManager,
  type AgentSession,
  type ExtensionFactory,
  type FileEntry,
  type SessionEntry,
} from "@earendil-works/pi-coding-agent";
import {
  newUuidv7,
  type HubBlobStore,
  type HubEventWriter,
  type HubReader,
  type MemoryProvider,
  type NodeSessionRegistration,
  type SessionStatus,
  type SteeringActor,
  type SteeringEvidence,
} from "@pi-nest/shared";
import { verifySteeringEvidence } from "@pi-nest/hub-sync";
import type { PiNodeConfig } from "./config.js";
import { EventRecorder } from "./recorder.js";
import {
  readGitInfo,
  type ProjectResolver,
  type ResolvedProject,
} from "./project-resolver.js";
import { replayEntries, restoreSession } from "./restore.js";

interface PiImage {
  type: "image";
  data: string;
  mimeType: string;
}

export interface CreateSessionInput {
  cwd: string;
  projectId: string | null;
  generation: number;
  title?: string | null;
}

export interface RestoreSessionInput {
  sessionId: string;
  cwd: string;
  generation: number;
  replay: boolean;
  notify: (update: unknown) => Promise<void>;
}

export interface SessionDependencies {
  config: PiNodeConfig;
  reader: HubReader;
  writer: HubEventWriter;
  blobs: HubBlobStore;
  projects: ProjectResolver;
  pluginFactory: ExtensionFactory;
  memory: MemoryProvider;
}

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

export class SessionRuntime {
  private readonly deps: SessionDependencies;
  private readonly sessions = new Map<string, ManagedSession>();
  private pluginFactory: ExtensionFactory;

  constructor(deps: SessionDependencies) {
    this.deps = deps;
    this.pluginFactory = deps.pluginFactory;
  }

  setPluginFactory(factory: ExtensionFactory): void {
    this.pluginFactory = factory;
  }

  /**
   * Startup health check: load the harness extension in a throwaway session and
   * assert that the three cross-session tools registered.
   */
  async probe(cwd: string): Promise<void> {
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
      extensionFactories: [this.pluginFactory],
    });
    await resourceLoader.reload();
    const sessionManager = SessionManager.inMemory(cwd, {
      id: newUuidv7(),
    });
    const { session, extensionsResult } = await createAgentSession({
      cwd,
      agentDir: this.deps.config.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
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
      const core = await this.deps.memory.getGlobalCore();
      if (!Array.isArray(core)) {
        throw new Error("MemoryProvider.getGlobalCore did not return an array");
      }
      const names = new Set(session.getAllTools().map((tool) => tool.name));
      for (const name of ["session_list", "session_search", "session_read"]) {
        if (!names.has(name)) {
          throw new Error(`Harness plugin did not register ${name}`);
        }
      }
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

  registrations(): NodeSessionRegistration[] {
    return [...this.sessions.values()].map((session) => ({
      session_id: session.sessionId,
      project_id: session.projectId,
      generation: session.generation,
    }));
  }

  async create(input: CreateSessionInput): Promise<ManagedSession> {
    const resolved = await this.resolveProject(input.cwd, input.projectId);
    const sessionId = newUuidv7();
    const { agent, recorder } = await this.createAgent({
      sessionId,
      cwd: input.cwd,
      projectId: resolved.projectId,
      generation: input.generation,
      reason: "startup",
      entries: undefined,
      title: input.title ?? null,
      gitHead: resolved.git.head,
      gitBranch: resolved.git.branch,
    });
    const managed: ManagedSession = {
      sessionId,
      cwd: input.cwd,
      projectId: resolved.projectId,
      generation: input.generation,
      agent,
      recorder,
      running: false,
    };
    this.sessions.set(sessionId, managed);
    return managed;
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
    const { agent, recorder } = await this.createAgent({
      sessionId: input.sessionId,
      cwd: input.cwd,
      projectId,
      generation: input.generation,
      reason: "resume",
      entries: restored.entries,
      title: restored.meta?.title ?? null,
      gitHead: git.head,
      gitBranch: git.branch,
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

  async close(sessionId: string): Promise<void> {
    const session = this.sessions.get(sessionId);
    if (session === undefined) {
      return;
    }
    this.sessions.delete(sessionId);
    await session.agent.abort();
    session.agent.dispose();
  }

  async shutdown(): Promise<void> {
    for (const session of [...this.sessions.values()]) {
      await this.close(session.sessionId);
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
  }

  private async createAgent(input: {
    sessionId: string;
    cwd: string;
    projectId: string | null;
    generation: number;
    reason: "startup" | "resume";
    entries: FileEntry[] | undefined;
    title: string | null;
    gitHead: string | null;
    gitBranch: string | null;
  }): Promise<{ agent: AgentSession; recorder: EventRecorder }> {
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
      extensionFactories: [this.pluginFactory],
    });
    await resourceLoader.reload();

    const sessionManager = SessionManager.inMemory(
      input.cwd,
      { id: input.sessionId },
      input.entries,
    );
    const { session, extensionsResult } = await createAgentSession({
      cwd: input.cwd,
      agentDir: this.deps.config.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
      sessionStartEvent: {
        type: "session_start",
        reason: input.reason,
      },
    });
    if (extensionsResult.errors.length > 0) {
      const message = extensionsResult.errors
        .map((error) => `${error.path}: ${error.error}`)
        .join("\n");
      session.dispose();
      throw new Error(`Harness plugin failed to load:\n${message}`);
    }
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
      blobThresholdBytes: this.deps.config.blobThresholdBytes,
      maxAttempts: this.deps.config.outboxMaxAttempts,
      baseDelayMs: this.deps.config.outboxBaseDelayMs,
      onFatal: () => {
        void session.abort();
      },
    });

    session.subscribe((event) => {
      if (event.type === "entry_appended") {
        recorder.recordEntry(event.entry as SessionEntry);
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
