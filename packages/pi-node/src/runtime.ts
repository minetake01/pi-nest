import { join } from "node:path";
import { createHubSyncExtension } from "@pi-nest/hub-sync";
import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import type { MemoryProvider } from "@pi-nest/shared";
import { AcpBridge } from "./acp-bridge.js";
import { loadNodeConfig, type PiNodeConfig } from "./config.js";
import { loadRevisionFactory, RevisionStore } from "./health.js";
import { HubHttpClient } from "./http-client.js";
import { NodeIdentityStore } from "./identity.js";
import { createEmptyMemoryProvider } from "./memory.js";
import {
  ProjectResolver,
  readGitInfo,
} from "./project-resolver.js";
import { SessionRuntime } from "./sessions.js";
import { NodeTransport } from "./ws-client.js";

export interface PiNodeRuntimeOptions {
  config?: PiNodeConfig;
  memory?: MemoryProvider;
  /** Tests inject a factory instead of importing a harness revision. */
  pluginFactory?: ExtensionFactory;
  logger?: (message: string) => void;
}

export class PiNodeRuntime {
  readonly config: PiNodeConfig;
  readonly client: HubHttpClient;
  readonly sessions: SessionRuntime;
  private readonly transport: NodeTransport;
  private readonly bridge: AcpBridge;
  private readonly revisions: RevisionStore | null;
  private readonly memory: MemoryProvider;
  private started = false;

  private constructor(
    config: PiNodeConfig,
    client: HubHttpClient,
    sessions: SessionRuntime,
    transport: NodeTransport,
    bridge: AcpBridge,
    revisions: RevisionStore | null,
    memory: MemoryProvider,
  ) {
    this.config = config;
    this.client = client;
    this.sessions = sessions;
    this.transport = transport;
    this.bridge = bridge;
    this.revisions = revisions;
    this.memory = memory;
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

    const client = new HubHttpClient({
      baseUrl: config.hubUrl,
      token: config.token,
    });
    const memory = options.memory ?? createEmptyMemoryProvider();
    const resolver = new ProjectResolver({
      client,
      mapPath: join(config.stateDir, "projects.json"),
    });
    const identity = await NodeIdentityStore.open(
      config.stateDir,
      config.epoch,
    );
    const revisions =
      config.harnessDir === null
        ? null
        : await RevisionStore.open(
            config.stateDir,
            config.harnessRevision!,
          );

    const loadFactory = async (): Promise<ExtensionFactory> => {
      if (options.pluginFactory !== undefined) {
        return options.pluginFactory;
      }
      if (config.harnessDir !== null) {
        return loadRevisionFactory({
          harnessDir: config.harnessDir,
          revision: revisions!.active,
          reader: client,
          memory,
        });
      }
      return createHubSyncExtension({ reader: client, memory });
    };

    const initialFactory = await loadFactory();
    const sessions = new SessionRuntime({
      config,
      reader: client,
      writer: client,
      blobs: client,
      projects: resolver,
      pluginFactory: initialFactory,
      memory,
    });
    const bridge = new AcpBridge(sessions);
    const transport = new NodeTransport({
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
      ...(options.logger === undefined ? {} : { logger: options.logger }),
    });

    return new PiNodeRuntime(
      config,
      client,
      sessions,
      transport,
      bridge,
      revisions,
      memory,
    );
  }

  async start(): Promise<void> {
    if (this.started) {
      throw new Error("Pi node is already started");
    }
    await this.transport.start();
    try {
      await this.sessions.probe(this.config.stateDir);
    } catch (error) {
      const rolledBack =
        this.revisions === null ? null : await this.revisions.rollback();
      if (rolledBack === null || this.config.harnessDir === null) {
        await this.transport.stop();
        throw error;
      }
      const factory = await loadRevisionFactory({
        harnessDir: this.config.harnessDir,
        revision: rolledBack,
        reader: this.client,
        memory: this.memory,
      });
      this.sessions.setPluginFactory(factory);
      try {
        await this.sessions.probe(this.config.stateDir);
      } catch (secondError) {
        await this.transport.stop();
        throw secondError;
      }
    }
    if (this.revisions !== null) {
      await this.revisions.markHealthy(this.revisions.active);
    }
    this.started = true;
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
