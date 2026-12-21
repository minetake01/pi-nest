import { afterEach, describe, expect, it } from "vitest";
import { httpJson, startTestHub, type TestHub } from "./support/server.js";

let hub: TestHub | null = null;

afterEach(async () => {
  if (hub !== null) {
    await hub.close();
    hub = null;
  }
});

function skillBody(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    name: "review",
    description: "Review changes",
    source: "folder",
    install_command: null,
    files: [
      {
        path: "SKILL.md",
        content_base64: Buffer.from("---\nname: review\ndescription: Review changes\n---\nbody").toString("base64"),
      },
    ],
    ...overrides,
  };
}

describe("Hub-managed definitions", () => {
  it("starts empty and stores skill folders", async () => {
    hub = await startTestHub();
    const empty = await httpJson(hub.baseUrl, "/api/definitions");
    expect(empty.status).toBe(200);
    expect(empty.body).toMatchObject({ version: 1, skills: [], mcp_servers: [] });

    const created = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "PUT",
      body: skillBody(),
    });
    expect(created.status).toBe(200);
    expect(created.body).toMatchObject({ skill: { id: "review", source: "folder" } });

    const listed = await httpJson(hub.baseUrl, "/api/definitions");
    const body = listed.body as { skills: Array<{ id: string; files: unknown[] }> };
    expect(body.skills).toHaveLength(1);
    expect(body.skills[0]?.id).toBe("review");
    expect(body.skills[0]?.files).toHaveLength(1);
  });

  it("stores MCP servers with commands, env, and files", async () => {
    hub = await startTestHub();
    const created = await httpJson(hub.baseUrl, "/api/definitions/mcp-servers/tools", {
      method: "PUT",
      body: {
        name: "tools",
        command: ["node", "${MCP_DIR}/server.js"],
        env: { API_TOKEN: "secret" },
        files: [{ path: "server.js", content_base64: Buffer.from("console.log('x')").toString("base64") }],
      },
    });
    expect(created.status).toBe(200);
    const listed = await httpJson(hub.baseUrl, "/api/definitions");
    const body = listed.body as {
      mcp_servers: Array<{ id: string; command: string[]; env: Record<string, string> }>;
    };
    expect(body.mcp_servers).toHaveLength(1);
    expect(body.mcp_servers[0]?.command).toEqual(["node", "${MCP_DIR}/server.js"]);
    expect(body.mcp_servers[0]?.env["API_TOKEN"]).toBe("secret");
  });

  it("deletes definitions and reports missing ones", async () => {
    hub = await startTestHub();
    await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "PUT",
      body: skillBody(),
    });
    const deleted = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "DELETE",
    });
    expect(deleted.status).toBe(200);
    const missing = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "DELETE",
    });
    expect(missing.status).toBe(404);
    const listed = await httpJson(hub.baseUrl, "/api/definitions");
    expect((listed.body as { skills: unknown[] }).skills).toHaveLength(0);
  });

  it("rejects definitions with escaping file paths", async () => {
    hub = await startTestHub();
    const response = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "PUT",
      body: skillBody({
        files: [{ path: "../outside.txt", content_base64: Buffer.from("x").toString("base64") }],
      }),
    });
    expect(response.status).toBe(400);
  });

  it("records file digests and increments the definition version", async () => {
    hub = await startTestHub();
    const first = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "PUT",
      body: skillBody(),
    });
    const firstSkill = (first.body as { skill: { version: number; files: Array<{ sha256: string }> } }).skill;
    expect(firstSkill.version).toBe(1);
    expect(firstSkill.files[0]?.sha256).toMatch(/^[0-9a-f]{64}$/);

    const second = await httpJson(hub.baseUrl, "/api/definitions/skills/review", {
      method: "PUT",
      body: skillBody(),
    });
    expect((second.body as { skill: { version: number } }).skill.version).toBe(2);
  });
});
