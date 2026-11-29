import {
  createAgentSession,
  DefaultResourceLoader,
  SessionManager,
  SettingsManager,
} from "@earendil-works/pi-coding-agent";
import { createMetaToolsExtension, META_TOOL_NAMES } from "./tools.js";
import type { MetaAgent, MetaAgentInput } from "./types.js";

export interface MetaTurnMessage {
  role: string;
  stopReason?: string;
  errorMessage?: string;
}

/**
 * Pi's `session.prompt` resolves even when the underlying model call ends in
 * `error` or `aborted`, so the meta runner must check the final assistant turn
 * explicitly before allowing the cursor to advance.
 */
export function assertMetaTurnSucceeded(
  messages: readonly MetaTurnMessage[],
): void {
  const lastAssistant = [...messages]
    .reverse()
    .find((message) => message.role === "assistant");
  if (lastAssistant === undefined) {
    throw new Error("meta turn produced no assistant response");
  }
  if (lastAssistant.stopReason === "error") {
    throw new Error(
      lastAssistant.errorMessage ?? "meta turn stopped with an error",
    );
  }
  if (lastAssistant.stopReason === "aborted") {
    throw new Error("meta turn was aborted");
  }
}

export interface PiMetaAgentOptions {
  agentDir: string;
  cwd: string;
  turnTimeoutMs?: number;
  logger?: (message: string) => void;
}

/**
 * A clean Pi session with an allowlist only. There is deliberately no recorder:
 * the meta agent holds a `hub:meta` token that cannot append canonical events,
 * and its work is audited by the memory history, Git commit, and report.
 */
export class PiMetaAgent implements MetaAgent {
  private readonly options: PiMetaAgentOptions;

  constructor(options: PiMetaAgentOptions) {
    this.options = options;
  }

  async run(input: MetaAgentInput): Promise<void> {
    const settingsManager = SettingsManager.create(
      this.options.cwd,
      this.options.agentDir,
    );
    settingsManager.setProjectTrusted(false);
    const resourceLoader = new DefaultResourceLoader({
      cwd: this.options.cwd,
      agentDir: this.options.agentDir,
      settingsManager,
      noExtensions: true,
      noContextFiles: true,
      noSkills: true,
      noPromptTemplates: true,
      noThemes: true,
      extensionFactories: [
        createMetaToolsExtension({
          toolset: input.toolset,
          ...(this.options.logger === undefined
            ? {}
            : { logger: this.options.logger }),
        }),
      ],
    });
    await resourceLoader.reload();
    const sessionManager = SessionManager.inMemory(this.options.cwd, {
      id: `meta-${input.run_id}`,
    });
    const { session, extensionsResult } = await createAgentSession({
      cwd: this.options.cwd,
      agentDir: this.options.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
      tools: [...META_TOOL_NAMES],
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
      let timedOut = false;
      const timer =
        this.options.turnTimeoutMs === undefined
          ? null
          : setTimeout(() => {
              timedOut = true;
              void session.abort();
            }, this.options.turnTimeoutMs);
      try {
        await session.prompt(input.prompt);
      } finally {
        if (timer !== null) {
          clearTimeout(timer);
        }
      }
      if (timedOut) {
        throw new Error(
          `meta turn exceeded ${this.options.turnTimeoutMs}ms`,
        );
      }
      assertMetaTurnSucceeded(
        session.messages as readonly MetaTurnMessage[],
      );
    } finally {
      session.dispose();
    }
  }
}
