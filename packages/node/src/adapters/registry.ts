import type { HarnessId, HarnessSummary } from "@pi-nest/shared";
import {
  createAgyAdapter,
  createClaudeAdapter,
  createDshAdapter,
  ExternalAcpAdapter,
} from "./acp-adapters.js";
import { PiHarnessAdapter } from "./pi-adapter.js";
import type { HarnessAdapter } from "./types.js";

export interface HarnessRegistryOptions {
  agentDir?: string;
  dshPatchPath?: string;
  customCommand?: string;
  customArgs?: string[];
}

export class HarnessRegistry {
  private readonly adapters = new Map<HarnessId, HarnessAdapter>();

  constructor(options: HarnessRegistryOptions = {}) {
    this.register(
      new PiHarnessAdapter(
        options.agentDir === undefined ? {} : { agentDir: options.agentDir },
      ),
    );
    this.register(
      createDshAdapter(
        options.dshPatchPath === undefined
          ? {}
          : { patchPath: options.dshPatchPath },
      ),
    );
    this.register(createAgyAdapter());
    this.register(createClaudeAdapter());
    if (options.customCommand) {
      this.register(
        new ExternalAcpAdapter({
          id: "custom",
          name: `Custom (${options.customCommand})`,
          command: options.customCommand,
          args: options.customArgs ?? [],
          loginHint: `Configure credentials for ${options.customCommand}.`,
        }),
      );
    }
  }

  register(adapter: HarnessAdapter): void {
    this.adapters.set(adapter.id, adapter);
  }

  get(id: HarnessId): HarnessAdapter {
    const adapter = this.adapters.get(id);
    if (adapter === undefined) {
      throw new Error(`Unknown harness adapter: ${id}`);
    }
    return adapter;
  }

  all(): HarnessAdapter[] {
    return [...this.adapters.values()];
  }

  async inspectAll(): Promise<HarnessSummary[]> {
    return Promise.all(this.all().map((adapter) => adapter.inspect()));
  }
}
