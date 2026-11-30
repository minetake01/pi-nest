import {
  createAgentSession,
  DefaultResourceLoader,
  SessionManager,
  SettingsManager,
} from "@earendil-works/pi-coding-agent";
import type { MetaTurnSummary } from "@pi-nest/shared";
import { createMetaToolsExtension, META_TOOL_NAMES } from "./tools.js";
import type { MetaAgent, MetaAgentInput } from "./types.js";

export interface MetaTurnMessage {
  role: string;
  stopReason?: string;
  errorMessage?: string;
  model?: string;
  usage?: { totalTokens?: number };
  content?: unknown;
}

/**
 * What the meta agent's turn ran on and used, from the messages it left: the
 * model of its last answer, the tokens all its answers spent, and how often it
 * called each tool. An answer without usage (a provider that does not count)
 * adds no tokens rather than failing the run.
 */
export function summarizeMetaTurn(
  messages: readonly MetaTurnMessage[],
): MetaTurnSummary {
  let model = "";
  let totalTokens = 0;
  const tools: Record<string, number> = {};
  for (const message of messages) {
    if (message.role !== "assistant") {
      continue;
    }
    if (message.model !== undefined && message.model.length > 0) {
      model = message.model;
    }
    totalTokens += message.usage?.totalTokens ?? 0;
    if (Array.isArray(message.content)) {
      for (const part of message.content as Array<Record<string, unknown>>) {
        if (part["type"] === "toolCall" && typeof part["name"] === "string") {
          tools[part["name"]] = (tools[part["name"]] ?? 0) + 1;
        }
      }
    }
  }
  if (model.length === 0) {
    throw new Error("meta turn names no model");
  }
  return { model, total_tokens: totalTokens, tools };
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

  async run(input: MetaAgentInput): Promise<MetaTurnSummary> {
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
      const messages = session.messages as readonly MetaTurnMessage[];
      assertMetaTurnSucceeded(messages);
      return summarizeMetaTurn(messages);
    } finally {
      session.dispose();
    }
  }
}
