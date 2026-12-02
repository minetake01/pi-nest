import { describe, expect, it } from "vitest";
import type {
  CanonicalEvent,
  EventBlobDigest,
  HubBlobStore,
  HubEventWriter,
} from "@pi-nest/shared";
import { EventRecorder } from "../src/recorder.js";
import { SessionBinding } from "../src/binding.js";

class MemoryWriter implements HubEventWriter {
  readonly events: CanonicalEvent[] = [];

  async appendEvent(event: CanonicalEvent): Promise<void> {
    this.events.push(event);
  }
}

class MemoryBlobs implements HubBlobStore {
  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    return {
      key,
      sha256: "0".repeat(64),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(): Promise<Uint8Array> {
    return new Uint8Array();
  }
}

function recorder(writer: MemoryWriter): EventRecorder {
  return new EventRecorder({
    writer,
    blobs: new MemoryBlobs(),
    sessionId: "session-1",
    nodeId: "node-1",
    hostOs: "windows",
    binding: new SessionBinding({
      cwd: "/work",
      projectId: null,
      git: { head: null, branch: null, remote: null },
    }),
    generation: 1,
    blobThresholdBytes: 256 * 1024,
    maxAttempts: 3,
    baseDelayMs: 1,
  });
}

describe("guard decision recording", () => {
  it("appends one guard_decision event saying what the gate stopped", async () => {
    const writer = new MemoryWriter();
    const rec = recorder(writer);

    await rec.appendGuardDecision({
      mode: "active",
      outcome: "block",
      action: "git.push",
      detail: "git.push requires human review before release",
      tool_name: "bash",
      tool_call_id: "call-1",
      command: "git push origin main",
    });

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]).toMatchObject({
      session_id: "session-1",
      actor: "guard",
      kind: "guard_decision",
    });
    expect(writer.events[0]?.payload).toEqual({
      mode: "active",
      outcome: "block",
      action: "git.push",
      detail: "git.push requires human review before release",
      tool_name: "bash",
      tool_call_id: "call-1",
      command: "git push origin main",
    });
  });

  it("records a shadow block as a would_block, so a policy can be measured", async () => {
    const writer = new MemoryWriter();
    const rec = recorder(writer);

    await rec.appendGuardDecision({
      mode: "shadow",
      outcome: "would_block",
      detail: "would refuse",
      tool_name: "bash",
      command: "rm -rf /",
    });

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]?.payload).toMatchObject({
      mode: "shadow",
      outcome: "would_block",
    });
  });
});
