import {
  createAgentSession,
  DefaultResourceLoader,
  SessionManager,
  SettingsManager,
  type AgentSession,
  type CreateAgentSessionOptions,
  type ExtensionFactory,
  type FileEntry,
  type ModelRuntime,
} from "@earendil-works/pi-coding-agent";

/**
 * The one recipe for assembling a Pi session: an isolated settings view, a
 * resource loader that loads no extensions or context files from disk, an
 * in-memory session, and the host-supplied extensions. Every host that stands
 * a Pi session up — the node's live sessions, its startup probe, and the meta
 * runner's clean profile — goes through this function, so a change to
 * isolation or binding happens once. What differs per caller is passed in: the
 * extensions, the tool allowlist, whether the agent dir's prompt templates and
 * skills are advertised, the restored entries, and the model wiring.
 */
export interface AssembleSessionOptions {
  cwd: string;
  agentDir: string;
  sessionId: string;
  extensionFactories: ExtensionFactory[];
  tools?: readonly string[];
  /** Entries of a session being restored; absent for a fresh session. */
  entries?: FileEntry[];
  /** A host that runs models passes its runtime; a tool-only host omits it. */
  modelRuntime?: ModelRuntime;
  initialModel?: {
    model: NonNullable<CreateAgentSessionOptions["model"]>;
    thinkingLevel?: string;
  };
  /**
   * Load the agent-dir prompt templates and skills, which Pi exposes as slash
   * commands. Project resources stay out: the project is not trusted here, so
   * only the host's own agent directory contributes.
   */
  piResources?: boolean;
  sessionStartReason: "startup" | "resume";
}

export interface AssembledSession {
  session: AgentSession;
  /** The hooks each loaded extension registered, for probe assertions. */
  extensionHandlers: string[];
  /** Extension load failures; an empty list is a loaded harness. */
  extensionErrors: string[];
}

export async function assembleSession(
  options: AssembleSessionOptions,
): Promise<AssembledSession> {
  const settingsManager = SettingsManager.create(
    options.cwd,
    options.agentDir,
  );
  settingsManager.setProjectTrusted(false);
  const resourceLoader = new DefaultResourceLoader({
    cwd: options.cwd,
    agentDir: options.agentDir,
    settingsManager,
    noExtensions: true,
    noContextFiles: true,
    ...(options.piResources === true
      ? {}
      : { noSkills: true, noPromptTemplates: true }),
    noThemes: true,
    extensionFactories: [...options.extensionFactories],
  });
  await resourceLoader.reload();

  const sessionManager = SessionManager.inMemory(
    options.cwd,
    { id: options.sessionId },
    options.entries,
  );
  const { session, extensionsResult } = await createAgentSession({
    cwd: options.cwd,
    agentDir: options.agentDir,
    sessionManager,
    settingsManager,
    resourceLoader,
    ...(options.modelRuntime === undefined
      ? {}
      : { modelRuntime: options.modelRuntime }),
    ...(options.tools === undefined
      ? {}
      : { tools: [...options.tools] }),
    ...(options.initialModel === undefined
      ? {}
      : {
          model: options.initialModel.model,
          ...(options.initialModel.thinkingLevel === undefined
            ? {}
            : {
                thinkingLevel:
                  options.initialModel.thinkingLevel as never,
              }),
        }),
    sessionStartEvent: {
      type: "session_start",
      reason: options.sessionStartReason,
    },
  });

  const extensionErrors = extensionsResult.errors.map(
    (error) => `${error.path}: ${error.error}`,
  );
  const extensionHandlers = [
    ...new Set(
      extensionsResult.extensions.flatMap((extension) => [
        ...extension.handlers.keys(),
      ]),
    ),
  ];
  return { session, extensionHandlers, extensionErrors };
}

/** The error message a caller raises when extension loading failed. */
export function extensionLoadError(errors: readonly string[]): string {
  return `Harness plugin failed to load:\n${errors.join("\n")}`;
}
