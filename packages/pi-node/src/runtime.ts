import { join } from "node:path";
import {
  ModelRuntime,
  SettingsManager,
  type ExtensionFactory,
} from "@earendil-works/pi-coding-agent";
import { getSupportedThinkingLevels, type Model } from "@earendil-works/pi-ai";
import type { Api } from "@earendil-works/pi-ai";
import type { GuardExtensionOptions } from "@pi-nest/guard";
import {
  ACP_EXTENSION_METHODS,
  HubHttpClient,
  isDecisionModelReference,
  splitModelReference,
  type MemoryProvider,
  type NodeProbeReport,
  type NodesModelsResult,
  type ProxyNotifier,
  type SessionPluginContext,
} from "@pi-nest/shared";
import { BlobMemoryProvider } from "@pi-nest/memory";
import type { ObserverJudge } from "@pi-nest/observer";
import { AcpBridge } from "./acp-bridge.js";
import { loadNodeConfig, deriveWsUrl, type PiNodeConfig } from "./config.js";
import {
  NODE_HEARTBEAT_INTERVAL_MS,
  TREAT_TMP_AS_EPHEMERAL,
} from "./defaults.js";
import {
  loadRevisionFactory,
  RevisionStore,
  type HarnessFactoryForContext,
} from "./health.js";
import { NodeIdentityStore } from "./identity.js";
import {
  createHarnessExtension,
  harnessOptionsFor,
  withGuardExtension,
  type HarnessHostOptions,
} from "./harness.js";
import {
  ProjectResolver,
  readGitInfo,
} from "./project-resolver.js";
import { SessionRuntime } from "./sessions.js";
import { NodeTransport } from "./ws-client.js";

/**
 * Global-scope view of the agent settings file. Project settings are beside
 * the point for a node-wide default, and project trust is off in harness dirs.
 */
function defaultSettings(agentDir: string): SettingsManager {
  return SettingsManager.create(process.cwd(), agentDir);
}

export interface PiNodeRuntimeOptions {
  config?: PiNodeConfig;
  /** Test override: one provider for every session. */
  memory?: MemoryProvider;
  /** Tests inject a factory instead of the composed harness or a revision. */
  pluginFactory?: ExtensionFactory;
  /** Tests inject a judge so no model credentials are needed. */
  observerJudge?: ObserverJudge;
  logger?: (message: string) => void;
}

export class PiNodeRuntime {
  readonly config: PiNodeConfig;
  readonly client: HubHttpClient;
  readonly sessions: SessionRuntime;
  private readonly transport: NodeTransport;
  private readonly bridge: AcpBridge;
  private readonly revisions: RevisionStore | null;
  private activeRevision: string | null = null;
  private probeReport: NodeProbeReport | null = null;
  private readonly factoryLoader: (
    revision: string | null,
  ) => Promise<HarnessFactoryForContext>;
  private started = false;

  private constructor(
    config: PiNodeConfig,
    client: HubHttpClient,
    sessions: SessionRuntime,
    transport: NodeTransport,
    bridge: AcpBridge,
    revisions: RevisionStore | null,
    factoryLoader: (
      revision: string | null,
    ) => Promise<HarnessFactoryForContext>,
  ) {
    this.config = config;
    this.client = client;
    this.sessions = sessions;
    this.transport = transport;
    this.bridge = bridge;
    this.revisions = revisions;
    this.factoryLoader = factoryLoader;
  }

  static async create(
    options: PiNodeRuntimeOptions = {},
  ): Promise<PiNodeRuntime> {
    const config = options.config ?? loadNodeConfig();
    if (config.harnessDir !== null && config.harnessRevision === null) {
      throw new Error(
        "PI_NEST_NODE_HARNESS_REVISION is required when PI_NEST_NODE_HARNESS_DIR is set",
      );
    }
    const logger = options.logger;
    const log = (message: string): void => {
      logger?.(message);
    };

    const client = new HubHttpClient({
      baseUrl: config.hubUrl,
      token: config.token,
    });
    // The credential binding is authoritative. Resolve it before any component
    // captures `config.nodeId`, so registration, claims, and every recorded
    // event use the same identity.
    const credential = await client.getNodeIdentity();
    if (credential === null) {
      log(
        "[pi-node] Hub does not expose node identity; using the configured node id",
      );
    } else if (
      credential.node_id !== null &&
      credential.node_id !== config.nodeId
    ) {
      log(
        `[pi-node] credential is bound to ${credential.node_id}; using it instead of ${config.nodeId}`,
      );
      config.nodeId = credential.node_id;
    }
    const memoryForSession = (
      projectIdOf: () => string | null,
    ): MemoryProvider =>
      options.memory ??
      new BlobMemoryProvider({
        reader: client,
        blobs: client,
        projectId: projectIdOf,
        prefix: config.memoryBlobPrefix,
      });
    const resolver = new ProjectResolver({
      client,
      mapPath: join(config.stateDir, "projects.json"),
      treatTmpAsEphemeral: TREAT_TMP_AS_EPHEMERAL,
    });
    const identity = await NodeIdentityStore.open(config.stateDir);
    // One model/auth runtime per agent dir, shared by every session. Sessions
    // would otherwise each snapshot the credentials at their own creation, and
    // a credential added later would not reach the older ones.
    const modelRuntime = await ModelRuntime.create({
      authPath: join(config.agentDir, "auth.json"),
    });
    await modelRuntime.refresh({ allowNetwork: false });

    /**
     * A configured model the node cannot run is not allowed to look enabled.
     * The gate is the observer's on/off switch: an unavailable gate turns the
     * observer off and says why. An unavailable Stage-2 override falls back to
     * the judged session's model, which is the documented default.
     */
    const observerModelOrNull = (
      reference: string | null,
      label: string,
      allowDecision: boolean,
    ): string | null => {
      if (reference === null) {
        return null;
      }
      const split = splitModelReference(reference);
      const decision = isDecisionModelReference(reference);
      if (
        split === null ||
        (decision && !allowDecision) ||
        !modelRuntime.hasConfiguredAuth(split.provider) ||
        (!decision && modelRuntime.getModel(split.provider, split.id) === undefined)
      ) {
        log(
          `[pi-node] ${label} ${reference} is not available; ${
            label === "observer gate model"
              ? "the observer is off"
              : "using the session model"
          }`,
        );
        return null;
      }
      return reference;
    };
    config.observerGateModel = observerModelOrNull(
      config.observerGateModel,
      "observer gate model",
      true,
    );
    config.observerModel = observerModelOrNull(
      config.observerModel,
      "observer stage-2 model",
      false,
    );
    const revisions =
      config.harnessDir === null || options.pluginFactory !== undefined
        ? null
        : await RevisionStore.open(
            config.stateDir,
            config.harnessRevision!,
          );

    /**
     * Rebuilds the provider composition from the files on disk. Called before
     * a model listing and after an `auth` CLI run, so a credential written
     * while the node is up appears without a restart.
     */
    const refreshModels = async (): Promise<void> => {
      await modelRuntime.refresh({ allowNetwork: false });
    };
    const resolveModel = (provider: string, modelId: string): Model<Api> => {
      const model = modelRuntime.getModel(provider, modelId);
      if (model === undefined) {
        throw new Error(`Unknown model ${provider}/${modelId}`);
      }
      if (!modelRuntime.hasConfiguredAuth(provider)) {
        throw new Error(`No credentials for provider ${provider}`);
      }
      return model;
    };
    const nodeModels = async (): Promise<NodesModelsResult> => {
      await refreshModels();
      const models = modelRuntime.getAvailableSnapshot();
      // Every known provider, not only those with a credential: the list is
      // also where a person picks which provider to set a key for.
      const providers = modelRuntime.getProviders().map((provider) => {
        const status = modelRuntime.getProviderAuthStatus(provider.id);
        return {
          id: provider.id,
          name: provider.name,
          auth: {
            configured: status.configured,
            source: status.source ?? null,
          },
          login_methods: [
            ...(provider.auth.apiKey?.login === undefined
              ? []
              : (["api_key"] as const)),
            ...(provider.auth.oauth === undefined ? [] : (["oauth"] as const)),
          ],
        };
      });
      return {
        models: models.map((model) => ({
          provider: model.provider,
          id: model.id,
          name: model.name,
          reasoning: model.reasoning === true,
          thinking_levels: [...getSupportedThinkingLevels(model)],
          auth: {
            configured: modelRuntime.hasConfiguredAuth(model.provider),
            source:
              modelRuntime.getProviderAuthStatus(model.provider).source ?? null,
          },
        })),
        providers,
        defaults: nodeDefaults(),
      };
    };
    const availableModels = () =>
      modelRuntime.getAvailableSnapshot().map((model) => ({
        provider: model.provider,
        id: model.id,
        name: model.name,
      }));
    const nodeDefaults = () => {
      const settings = defaultSettings(config.agentDir);
      return {
        provider: settings.getDefaultProvider() ?? null,
        model: settings.getDefaultModel() ?? null,
        thinking_level: settings.getDefaultThinkingLevel() ?? null,
      };
    };
    const setNodeDefaults = async (input: {
      provider: string;
      modelId: string;
      thinkingLevel?: string;
    }) => {
      const settings = defaultSettings(config.agentDir);
      settings.setDefaultModelAndProvider(input.provider, input.modelId);
      if (input.thinkingLevel !== undefined) {
        settings.setDefaultThinkingLevel(input.thinkingLevel as never);
      }
      await settings.flush();
      return {
        provider: input.provider,
        model: input.modelId,
        thinking_level: input.thinkingLevel ?? null,
      };
    };

    // The host owns the observer's policy; every composition (in-process or a
    // disk revision) receives the same values, so what reportStatus claims is
    // what actually runs.
    const hostOptions: HarnessHostOptions = {
      observerMode: config.observerMode,
      observerGateModel: config.observerGateModel,
      observerModel: config.observerModel,
      ...(logger === undefined ? {} : { logger }),
    };

    const inProcessFactoryFor: HarnessFactoryForContext = (context) =>
      createHarnessExtension(
        context,
        harnessOptionsFor(hostOptions, {
          ...(logger === undefined ? {} : { logger }),
          ...(options.observerJudge === undefined
            ? {}
            : { judge: options.observerJudge }),
        }),
      );
    const guardOptions: GuardExtensionOptions = {
      mode: config.guardMode,
      allow: config.guardAllow,
      ...(logger === undefined ? {} : { logger }),
    };
    const guarded = (
      factory: ExtensionFactory,
      context: SessionPluginContext,
    ): ExtensionFactory =>
      withGuardExtension(factory, {
        ...guardOptions,
        ...(context.guard === null ? {} : { sink: context.guard }),
      });
    const guardedFactoryFor = (
      factoryFor: HarnessFactoryForContext,
    ): HarnessFactoryForContext => {
      return (context, host) => guarded(factoryFor(context, host), context);
    };
    const factoryLoader = async (
      revision: string | null,
    ): Promise<HarnessFactoryForContext> => {
      if (options.pluginFactory !== undefined) {
        const factory = options.pluginFactory;
        return (context) => guarded(factory, context);
      }
      if (config.harnessDir !== null) {
        return guardedFactoryFor(
          await loadRevisionFactory({
            harnessDir: config.harnessDir,
            revision: revision ?? revisions!.active,
          }),
        );
      }
      return guardedFactoryFor(inProcessFactoryFor);
    };
    const unavailableFactoryFor: HarnessFactoryForContext = () => () => {
      throw new Error("Harness factory was requested before the node started");
    };

    let transport: NodeTransport | null = null;
    const notifier: ProxyNotifier = {
      proxyEvent: (notification) => {
        transport?.notify(ACP_EXTENSION_METHODS.proxyEvent, notification);
      },
      needsHuman: (notification) => {
        transport?.notify(ACP_EXTENSION_METHODS.proxyNeedsHuman, notification);
      },
    };

    const sessions = new SessionRuntime({
      config,
      reader: client,
      writer: client,
      blobs: client,
      projects: resolver,
      pluginFactoryFor: unavailableFactoryFor,
      hostOptions,
      modelRuntime,
      resolveModel,
      nodeModels,
      nodeDefaults,
      setNodeDefaults,
      availableModels,
      memoryForSession,
      notify: notifier,
      bindSessionToProject: (sessionId, projectId, localPath) =>
        transport?.bindSession(sessionId, projectId, localPath).catch(
          (error: unknown) => {
            log(
              `[pi-node] hub bind failed for ${sessionId}: ${String(error)}`,
            );
            throw error;
          },
        ) ?? Promise.reject(new Error("Node transport is not connected")),
      ...(logger === undefined ? {} : { logger }),
    });
    const bridge = new AcpBridge(sessions);
    const nodeTransport = new NodeTransport({
      wsUrl: deriveWsUrl(config.hubUrl),
      token: config.token,
      nodeId: config.nodeId,
      hostOs: config.hostOs,
      heartbeatIntervalMs: NODE_HEARTBEAT_INTERVAL_MS,
      nextEpoch: () => identity.nextEpoch(),
      onRegistered: (epoch) => {
        client.setNodeEpoch(epoch);
      },
      getProjects: () => resolver.knownProjects(),
      getSessions: async () => sessions.registrations(),
      openAttachment: (send) => bridge.attach(send),
      ...(logger === undefined ? {} : { logger }),
    });
    transport = nodeTransport;
    log(
      `[pi-node] runtime composed for ${config.nodeId} (${config.observerMode} observer)`,
    );

    return new PiNodeRuntime(
      config,
      client,
      sessions,
      nodeTransport,
      bridge,
      revisions,
      factoryLoader,
    );
  }

  async start(): Promise<void> {
    if (this.started) {
      throw new Error("Pi node is already started");
    }
    try {
      await this.transport.start();
      try {
        await this.activateRevision(null);
      } catch (error) {
        const rolledBack =
          this.revisions === null ? null : await this.revisions.rollback();
        if (rolledBack === null) {
          throw error;
        }
        await this.activateRevision(rolledBack);
      }
      if (this.revisions !== null) {
        await this.revisions.markHealthy(this.revisions.active);
      }
      await this.reportStatus();
      this.started = true;
    } catch (error) {
      await this.transport.stop().catch(() => undefined);
      throw error;
    }
  }

  private async activateRevision(revision: string | null): Promise<void> {
    const factory = await this.factoryLoader(revision);
    this.sessions.setPluginFactoryFor(factory);
    const probe = await this.sessions.probe(this.config.stateDir, {
      expectGuardBlock: this.config.guardMode === "active",
    });
    this.activeRevision = revision ?? null;
    this.probeReport = probe;
  }

  /** Tell the Hub which revision, probe result and policy this node runs. */
  private async reportStatus(): Promise<void> {
    await this.transport.reportStatus({
      revision: this.activeRevision,
      probe: this.probeReport,
      config: {
        observer_mode: this.config.observerMode,
        observer_gate_model: this.config.observerGateModel,
        observer_model: this.config.observerModel,
        guard_mode: this.config.guardMode,
        guard_allow: [...this.config.guardAllow],
      },
    });
  }

  async stop(): Promise<void> {
    if (!this.started) {
      return;
    }
    this.started = false;
    await this.transport.stop();
    await this.sessions.shutdown();
    this.bridge.close();
  }

  /** Exposed for tests and for future host-side discovery. */
  async gitInfo(cwd: string): Promise<Awaited<ReturnType<typeof readGitInfo>>> {
    return readGitInfo(cwd);
  }
}



