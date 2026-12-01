import { join } from "node:path";
import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import type { GuardExtensionOptions } from "@pi-nest/guard";
import {
  ACP_EXTENSION_METHODS,
  HubHttpClient,
  type MemoryProvider,
  type NodeProbeReport,
  type ProxyNotifier,
  type SessionPluginContext,
} from "@pi-nest/shared";
import { BlobMemoryProvider } from "@pi-nest/memory";
import type { ObserverJudge } from "@pi-nest/observer";
import { AcpBridge } from "./acp-bridge.js";
import { loadNodeConfig, type PiNodeConfig } from "./config.js";
import {
  loadRevisionFactory,
  RevisionStore,
  type HarnessFactoryForContext,
} from "./health.js";
import { NodeIdentityStore } from "./identity.js";
import {
  createHarnessExtension,
  withGuardExtension,
  type HarnessOptions,
} from "./harness.js";
import {
  ProjectResolver,
  readGitInfo,
} from "./project-resolver.js";
import { SessionRuntime } from "./sessions.js";
import { NodeTransport } from "./ws-client.js";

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
    const memoryForSession = (projectId: string | null): MemoryProvider =>
      options.memory ??
      new BlobMemoryProvider({
        reader: client,
        blobs: client,
        projectId,
        prefix: config.memoryBlobPrefix,
      });
    const resolver = new ProjectResolver({
      client,
      mapPath: join(config.stateDir, "projects.json"),
      treatTmpAsEphemeral: config.treatTmpAsEphemeral,
    });
    const identity = await NodeIdentityStore.open(
      config.stateDir,
      config.epoch,
    );
    const revisions =
      config.harnessDir === null || options.pluginFactory !== undefined
        ? null
        : await RevisionStore.open(
            config.stateDir,
            config.harnessRevision!,
          );

    const harnessOptions: HarnessOptions = {
      observerMode: config.observerMode,
      observerMaxSteers: config.observerMaxSteers,
      observerTimeoutMs: config.observerTimeoutMs,
      observerHistoryLimit: config.observerHistoryLimit,
      observerMaxUnits: config.observerMaxUnits,
      observerMaxEvents: config.observerMaxEvents,
      observerModel: config.observerModel,
      ...(logger === undefined ? {} : { logger }),
      ...(options.observerJudge === undefined
        ? {}
        : { judge: options.observerJudge }),
    };

    const inProcessFactoryFor: HarnessFactoryForContext = (context) =>
      createHarnessExtension(context, harnessOptions);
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
      return (context) => guarded(factoryFor(context), context);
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
      wsUrl: config.wsUrl,
      token: config.token,
      nodeId: config.nodeId,
      hostOs: config.hostOs,
      heartbeatIntervalMs: config.heartbeatIntervalMs,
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
        observer_model: this.config.observerModel,
        guard_mode: this.config.guardMode,
        guard_allow: [...this.config.guardAllow],
        blob_threshold_bytes: this.config.blobThresholdBytes,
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



