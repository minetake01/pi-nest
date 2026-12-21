import { afterEach, describe, expect, it } from "vitest";
import { httpJson, startTestHub, type TestHub } from "./support/server.js";

let hub: TestHub | null = null;

afterEach(async () => {
  if (hub !== null) {
    await hub.close();
    hub = null;
  }
});

describe("native harness tools endpoint", () => {
  it("runs a read-only harness tool for a node", async () => {
    hub = await startTestHub();
    const response = await httpJson(hub.baseUrl, "/api/harness-tools", {
      method: "POST",
      body: { name: "session_list", args: { limit: 10 } },
    });
    expect(response.status).toBe(200);
    expect(response.body).toMatchObject({ result: { sessions: [] } });
  });

  it("refuses write tools and unknown tool names", async () => {
    hub = await startTestHub();
    const write = await httpJson(hub.baseUrl, "/api/harness-tools", {
      method: "POST",
      body: { name: "memory_apply_patch", args: {} },
    });
    expect(write.status).not.toBe(200);
    const unknown = await httpJson(hub.baseUrl, "/api/harness-tools", {
      method: "POST",
      body: { name: "no_such_tool", args: {} },
    });
    expect(unknown.status).not.toBe(200);
  });

  it("keeps Memory Runner write tools behind the memory scope", async () => {
    hub = await startTestHub();
    const response = await httpJson(hub.baseUrl, "/api/memory-runner-tools", {
      method: "POST",
      body: { run_id: "memory-1-2", name: "memory_apply_patch", args: {} },
    });
    expect(response.status).toBe(403);
  });
});
