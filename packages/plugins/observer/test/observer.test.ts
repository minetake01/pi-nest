import { describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  type HubReader,
  type MemoryProvider,
  type MemoryUnit,
} from "@pi-nest/shared";
import { MemoryRecallObserver } from "../src/index.js";

describe("MemoryRecallObserver", () => {
  it("surfaces grounded memory reminders once and adapts delivery to steering capability", async () => {
    const sourceEvent = createCanonicalEvent({
      session_id: "sess-prev",
      actor: "user",
      kind: "user_message",
      payload: {
        text: "Unity build target is currently Android; switch carefully.",
        source: "user",
      },
      meta: {
        node_id: "win-main",
        host_os: "windows",
        project_id: "proj-unity",
        git_head: null,
      },
    });

    const unit: MemoryUnit = {
      id: "unity-android-target",
      scope: "project:proj-unity",
      content: "Unity build target is Android for Quest 2.",
      sources: [
        {
          event_id: sourceEvent.event_id,
          stated_at: sourceEvent.ts,
          quote: "Unity build target is currently Android",
        },
      ],
      supersedes: [],
    };

    const memory: MemoryProvider = {
      getGlobalCore: async () => [],
      listActive: async () => [unit],
      query: async () => [unit],
      getById: async () => unit,
      applyPatch: async () => ({ patch_id: "x", applied: false }),
    };

    const reader: HubReader = {
      getEvent: async (id) => (id === sourceEvent.event_id ? sourceEvent : null),
      readEvents: async () => [],
      searchEvents: async () => [],
      listSessions: async () => [],
    };

    const observer = new MemoryRecallObserver({
      mode: "active",
      memory,
      reader,
    });

    const note1 = await observer.observe(
      {
        session_id: "sess-now",
        project_id: "proj-unity",
        tool_name: "bash",
        tool_input: { command: "unity-cli build Android target" },
      },
      false,
    );
    expect(note1?.delivered).toBe("ui_only");
    expect(note1?.unit_ids).toEqual(["unity-android-target"]);

    // Deduplicated on subsequent steps
    const note2 = await observer.observe(
      {
        session_id: "sess-now",
        project_id: "proj-unity",
        tool_name: "bash",
        tool_input: { command: "unity-cli build Android target" },
      },
      true,
    );
    expect(note2).toBeNull();
  });
});
