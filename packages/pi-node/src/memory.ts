import type {
  MemoryPatchOp,
  MemoryProvider,
  MemoryQuery,
  MemoryUnit,
} from "@pi-nest/shared";

/**
 * Phase 2 only needs the injection point. Reads are empty and writes fail
 * loudly instead of pretending a memory was stored.
 */
export function createEmptyMemoryProvider(): MemoryProvider {
  return {
    async getGlobalCore(): Promise<MemoryUnit[]> {
      return [];
    },
    async query(_params: MemoryQuery): Promise<MemoryUnit[]> {
      return [];
    },
    async getById(_id: string): Promise<MemoryUnit | null> {
      return null;
    },
    async applyPatch(_ops: MemoryPatchOp[]): Promise<void> {
      throw new Error("MemoryProvider is not configured in Phase 2");
    },
  };
}
