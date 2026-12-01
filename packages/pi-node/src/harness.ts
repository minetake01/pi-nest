import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import {
  createGuardExtension,
  type GuardExtensionOptions,
} from "@pi-nest/guard";
import {
  memoryScopesForProject,
  type SessionPluginContext,
} from "@pi-nest/shared";
import { createHubSyncExtension } from "@pi-nest/hub-sync";
import { createMemoryExtension } from "@pi-nest/memory";
import {
  createLlmObserverJudge,
  createObserverExtension,
  type ObserverJudge,
} from "@pi-nest/observer";

export interface HarnessOptions {
  observerMode: "shadow" | "active";
  observerMaxSteers: number;
  observerTimeoutMs: number;
  observerHistoryLimit: number;
  observerMaxUnits: number;
  observerMaxEvents: number;
  /** `provider/model-id`; null uses the session model. */
  observerModel: string | null;
  logger?: (message: string) => void;
  /** Tests inject a judge instead of a real model call. */
  judge?: ObserverJudge;
}

function parseModel(
  value: string,
): { provider: string; id: string } {
  const slash = value.indexOf("/");
  return {
    provider: value.slice(0, slash),
    id: value.slice(slash + 1),
  };
}

/**
 * Applies the mandatory guard before any harness plugin registers handlers.
 * The host wraps both the in-process composition and a revision factory, so a
 * revision cannot silently drop the policy.
 */
export function withGuardExtension(
  factory: ExtensionFactory,
  options: GuardExtensionOptions,
): ExtensionFactory {
  const guard = createGuardExtension(options);
  return async (pi) => {
    await guard(pi);
    await factory(pi);
  };
}

/**
 * The in-process harness profile: cross-session tools, memory, and the
 * observer. A harness revision loaded from disk exposes the same composition
 * entry point, so the host never special-cases a plugin.
 */
export function createHarnessExtension(
  context: SessionPluginContext,
  options: HarnessOptions,
): ExtensionFactory {
  // Resolved per read, so a promotion from an unattached start widens the
  // scopes the same session's next judgment or memory search sees.
  const scopes = () => memoryScopesForProject(context.project_id());
  const logger = options.logger;
  const judge =
    options.judge ??
    createLlmObserverJudge(
      options.observerModel === null
        ? {}
        : { model: parseModel(options.observerModel) },
    );

  const hubSync = createHubSyncExtension({ reader: context.reader });
  const memory = createMemoryExtension({
    provider: context.memory,
    scopes,
    ...(logger === undefined ? {} : { logger }),
  });
  const observer = createObserverExtension({
    mode: options.observerMode,
    judge,
    reader: context.reader,
    memory: context.memory,
    proxy: context.proxy,
    steer: context.steer,
    notify: context.notify,
    scopes,
    session_id: context.session_id,
    current_event_id: context.current_event_id,
    project_id: () => context.project_id(),
    max_consecutive_steers: options.observerMaxSteers,
    timeout_ms: options.observerTimeoutMs,
    history_limit: options.observerHistoryLimit,
    max_units: options.observerMaxUnits,
    max_events: options.observerMaxEvents,
    ...(logger === undefined ? {} : { logger }),
  });

  return async (pi) => {
    await hubSync(pi);
    await memory(pi);
    await observer(pi);
  };
}

