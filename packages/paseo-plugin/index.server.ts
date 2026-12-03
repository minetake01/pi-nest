import type { PluginServerContext } from "@getpaseo/plugin/server";
import { BlobMemoryProvider } from "@pi-nest/memory";
import { HubHttpClient, memoryScopesForProject } from "@pi-nest/shared";
import { PinestPaseoBridge } from "./server/bridge.js";
import { resolveEffectiveConfig } from "./server/config.js";
import { hubStatusRpc, memorySearchRpc } from "./shared/rpc.js";
import { pinestSettings, type PinestSettingsValues } from "./shared/settings.js";

export default function contribute(server: PluginServerContext) {
  let latestValues: PinestSettingsValues | null = null;
  const settings = server.registerSettings(pinestSettings);

  void settings.read().then((state) => {
    if (state.status === "ready") {
      latestValues = state.values;
    }
  });
  const unsubSettings = settings.subscribe((state) => {
    if (state.status === "ready") {
      latestValues = state.values;
    }
  });

  const getConfig = () => resolveEffectiveConfig(latestValues);
  const bridge = new PinestPaseoBridge(getConfig);

  const removeOpenHook = server.addHook(
    "agent.open.before",
    async ({ request }) => {
      return await bridge.onAgentOpenBefore(request);
    },
  );

  const removePermissionHook = server.addHook(
    "agent.permission.before",
    async ({ agent, request }, { paseo }) => {
      await bridge.onPermissionBefore(agent, request, paseo);
    },
  );

  const removeTurnAfterHook = server.addHook(
    "agent.turn.after",
    async ({ agent, turnId }, { paseo }) => {
      await bridge.onTurnAfter(agent, turnId, paseo);
    },
  );

  server.handle(hubStatusRpc, async () => {
    const config = getConfig();
    if (config === null) {
      return {
        configured: false,
        hubUrl: null,
        nodeId: null,
        healthy: false,
        error: "Hub URL またはトークンが未設定です",
      };
    }
    try {
      const res = await fetch(`${config.hubUrl}/healthz`, {
        signal: AbortSignal.timeout(3_000),
      });
      return {
        configured: true,
        hubUrl: config.hubUrl,
        nodeId: config.nodeId,
        healthy: res.ok,
        error: res.ok ? null : `HTTP ${res.status}`,
      };
    } catch (error) {
      return {
        configured: true,
        hubUrl: config.hubUrl,
        nodeId: config.nodeId,
        healthy: false,
        error: error instanceof Error ? error.message : String(error),
      };
    }
  });

  server.handle(memorySearchRpc, async (input) => {
    const config = getConfig();
    if (config === null) {
      return { units: [] };
    }
    const client = new HubHttpClient({
      baseUrl: config.hubUrl,
      token: config.hubToken,
    });
    const projectId = input.projectId ?? null;
    const scopes = memoryScopesForProject(projectId);
    const provider = new BlobMemoryProvider({
      reader: client,
      blobs: client,
      projectId: () => projectId,
      readScopes: scopes,
    });
    const units = await provider.query({
      scopes,
      query: input.query,
      limit: input.limit ?? 10,
    });
    return {
      units: units.map((u) => ({
        id: u.id,
        scope: u.scope,
        content: u.content,
      })),
    };
  });

  return () => {
    unsubSettings();
    removeOpenHook();
    removePermissionHook();
    removeTurnAfterHook();
  };
}
