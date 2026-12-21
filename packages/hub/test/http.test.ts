import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createHash } from "node:crypto";
import { makeEvent } from "./support/events.js";
import {
  httpJson,
  startTestHub,
  type TestHub,
} from "./support/server.js";

const STATE_UPDATED_AT = "2026-11-30T10:19:00.000Z";
const UNIT_TIME = "2026-11-30T09:15:00.000Z";
const UNIT_CREATED_AT = "2026-11-30T08:00:00.000Z";
const RETIRED_AT = "2026-11-30T09:30:00.000Z";

function stateKey(projectId?: string): string {
  return projectId === undefined
    ? "memory/v1/scopes/global/state.json"
    : `memory/v1/scopes/projects/${encodeURIComponent(projectId)}/state.json`;
}

function memoryState(options: {
  scope: string;
  revision?: number;
  units?: unknown[];
  tombstones?: unknown[];
  patches?: number;
}): Record<string, unknown> {
  return {
    version: 2,
    scope: options.scope,
    revision: options.revision ?? 0,
    updated_at: STATE_UPDATED_AT,
    units: options.units ?? [],
    tombstones: options.tombstones ?? [],
    history: Array.from({ length: options.patches ?? 0 }, (_, index) => ({
      patch_id: `patch-${index + 1}`,
      applied_at: STATE_UPDATED_AT,
      ops: [],
    })),
  };
}

function storedUnit(
  id: string,
  scope: string,
  content: string,
  evidenceCount: number,
  supersededBy: string | null = null,
): Record<string, unknown> {
  return {
    unit: {
      id,
      scope,
      content,
      sources: Array.from({ length: evidenceCount }, (_, index) => ({
        event_id: `${id}-event-${index + 1}`,
        stated_at: UNIT_TIME,
        quote: `evidence ${index + 1}`,
      })),
      supersedes: [],
    },
    unit_time: UNIT_TIME,
    seq: 1,
    created_at: UNIT_CREATED_AT,
    superseded_by: supersededBy,
  };
}

function memoryUnitView(
  id: string,
  content: string,
  evidenceCount: number,
  supersededBy: string | null = null,
): Record<string, unknown> {
  return {
    id,
    content,
    evidence_count: evidenceCount,
    sources: Array.from({ length: evidenceCount }, (_, index) => ({
      event_id: `${id}-event-${index + 1}`,
      session_id: null,
      actor: null,
      stated_at: UNIT_TIME,
      quote: `evidence ${index + 1}`,
    })),
    superseded_by: supersededBy,
    created_at: UNIT_CREATED_AT,
    unit_time: UNIT_TIME,
  };
}

function emptyScopeView(scope: string): Record<string, unknown> {
  return {
    scope,
    revision: 0,
    updated_at: null,
    units: [],
    tombstones: [],
    applied_patches: 0,
  };
}

let testHub: TestHub;

beforeEach(async () => {
  testHub = await startTestHub();
});

afterEach(async () => {
  await testHub.close();
});

describe("HTTP transport", () => {
  it("serves health without auth and rejects missing or invalid tokens", async () => {
    expect(
      (await httpJson(testHub.baseUrl, "/healthz", { token: null })).status,
    ).toBe(200);

    const missing = await httpJson(testHub.baseUrl, "/api/sessions", {
      token: null,
    });
    expect(missing.status).toBe(401);

    const invalid = await httpJson(testHub.baseUrl, "/api/sessions", {
      token: "wrong",
    });
    expect(invalid.status).toBe(401);

    const valid = await httpJson(testHub.baseUrl, "/api/sessions");
    expect(valid.status).toBe(200);
  });

  it("reports the node identity bound to the credential", async () => {
    const boundHub = await startTestHub({
      tokens: [
        {
          token: "bound-node",
          subject: "bound",
          scopes: ["hub:node"],
          node_id: "win-main",
        },
        {
          token: "free-node",
          subject: "free",
          scopes: ["hub:node"],
        },
        {
          token: "ui",
          subject: "ui",
          scopes: ["hub:ui"],
        },
      ],
    });
    try {
      const bound = await httpJson(
        boundHub.baseUrl,
        "/api/nodes/identity",
        { token: "bound-node" },
      );
      expect(bound).toEqual({ status: 200, body: { node_id: "win-main" } });

      const free = await httpJson(boundHub.baseUrl, "/api/nodes/identity", {
        token: "free-node",
      });
      expect(free).toEqual({ status: 200, body: { node_id: null } });

      const forbidden = await httpJson(
        boundHub.baseUrl,
        "/api/nodes/identity",
        { token: "ui" },
      );
      expect(forbidden.status).toBe(403);
    } finally {
      await boundHub.close();
    }
  });

  it("appends and reads canonical events without exposing mutation routes", async () => {
    const event = makeEvent({ text: "through http" });
    const created = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      body: event,
    });
    expect(created.status).toBe(201);
    expect(created.body).toEqual({ event_id: event.event_id });

    const duplicate = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      body: event,
    });
    expect(duplicate.status).toBe(409);
    expect(duplicate.body).toMatchObject({
      error: { code: "duplicate_event" },
    });

    const listed = await httpJson(
      testHub.baseUrl,
      "/api/events?session_id=session-1",
    );
    expect(listed.status).toBe(200);
    expect(listed.body).toMatchObject({
      events: [{ event_id: event.event_id }],
    });

    const searched = await httpJson(
      testHub.baseUrl,
      "/api/events/search?q=through",
    );
    expect(searched.status).toBe(200);
    expect(searched.body).toMatchObject({
      events: [{ event_id: event.event_id }],
    });

    const later = makeEvent({ text: "later through http" });
    await testHub.hub.appendEvent(later);
    const preceding = await httpJson(
      testHub.baseUrl,
      "/api/events?session_id=session-1&before_seq=2",
    );
    expect(preceding.status).toBe(200);
    expect(preceding.body).toMatchObject({
      events: [{ event_id: event.event_id }],
    });

    const update = await httpJson(
      testHub.baseUrl,
      `/api/events/${event.event_id}`,
      { method: "PUT", body: { text: "mutate" } },
    );
    expect(update.status).toBe(404);
  });

  it("rejects invalid events with a validation error", async () => {
    const response = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      body: { event_id: "not-an-event" },
    });
    expect(response.status).toBe(400);
    expect(response.body).toMatchObject({
      error: { code: "invalid_request" },
    });
  });

  it("creates projects, resolves aliases, and appends aliases", async () => {
    const created = await httpJson(testHub.baseUrl, "/api/projects", {
      method: "POST",
      body: {
        name: "PiNest",
        aliases: ["git@github.com:Foo/Bar.git"],
      },
    });
    expect(created.status).toBe(201);
    const project = (created.body as { project: { project_id: string } })
      .project;
    expect(project.project_id).toBeTruthy();

    const resolved = await httpJson(
      testHub.baseUrl,
      "/api/projects/resolve?alias=ssh%3A%2F%2Fgit%40github.com%2FFoo%2FBar.git",
    );
    expect(resolved.status).toBe(200);
    expect(resolved.body).toMatchObject({
      project: { project_id: project.project_id },
    });

    const added = await httpJson(
      testHub.baseUrl,
      `/api/projects/${project.project_id}/aliases`,
      {
        method: "POST",
        body: { alias: "https://gitlab.com/team/other.git" },
      },
    );
    expect(added.status).toBe(200);
    expect(added.body).toMatchObject({
      project: {
        aliases: [
          "https://github.com/foo/bar",
          "https://gitlab.com/team/other",
        ],
      },
    });
  });

  it("lists global and project memory state as a read-only projection", async () => {
    const projects = [
      await testHub.hub.createProject({ name: "Alpha" }),
      await testHub.hub.createProject({ name: "Beta" }),
    ];
    const ordered = [...projects].sort((left, right) =>
      left.project_id < right.project_id ? -1 : 1,
    );

    await testHub.hub.blobs.put(
      stateKey(),
      Buffer.from(
        JSON.stringify(
          memoryState({
            scope: "global",
            revision: 3,
            units: [
              storedUnit(
                "unit-global",
                "global",
                "global policy",
                2,
                "unit-global-2",
              ),
              storedUnit("unit-global-2", "global", "updated policy", 1),
            ],
            tombstones: [
              {
                id: "unit-retired",
                reason: "superseded",
                retired_at: RETIRED_AT,
              },
            ],
            patches: 2,
          }),
        ),
        "utf8",
      ),
    );
    for (const project of ordered) {
      await testHub.hub.blobs.put(
        stateKey(project.project_id),
        Buffer.from(
          JSON.stringify(
            memoryState({
              scope: `project:${project.project_id}`,
              revision: 1,
              units: [
                storedUnit(
                  `unit-${project.name}`,
                  `project:${project.project_id}`,
                  `${project.name} policy`,
                  1,
                ),
              ],
            }),
          ),
          "utf8",
        ),
      );
    }

    const response = await httpJson(testHub.baseUrl, "/api/memory");
    expect(response).toEqual({
      status: 200,
      body: {
        scopes: [
          {
            scope: "global",
            revision: 3,
            updated_at: STATE_UPDATED_AT,
            units: [
              memoryUnitView(
                "unit-global",
                "global policy",
                2,
                "unit-global-2",
              ),
              memoryUnitView("unit-global-2", "updated policy", 1),
            ],
            tombstones: [
              {
                id: "unit-retired",
                reason: "superseded",
                retired_at: RETIRED_AT,
              },
            ],
            applied_patches: 2,
          },
          ...ordered.map((project) => ({
            scope: `project:${project.project_id}`,
            revision: 1,
            updated_at: STATE_UPDATED_AT,
            units: [
              memoryUnitView(
                `unit-${project.name}`,
                `${project.name} policy`,
                1,
              ),
            ],
            tombstones: [],
            applied_patches: 0,
          })),
        ],
      },
    });
  });

  it("reports empty memory scopes when the store has no state", async () => {
    const project = await testHub.hub.createProject({ name: "Empty" });

    const response = await httpJson(testHub.baseUrl, "/api/memory");
    expect(response).toEqual({
      status: 200,
      body: {
        scopes: [
          emptyScopeView("global"),
          emptyScopeView(`project:${project.project_id}`),
        ],
      },
    });
  });

  it("resolves memory source session and actor from the canonical event log", async () => {
    const sourceEvent = makeEvent({
      event_id: "unit-traced-event-1",
      session_id: "sess-origin",
      actor: "user",
      ts: UNIT_TIME,
    });
    await testHub.hub.appendEvent(sourceEvent);

    await testHub.hub.blobs.put(
      stateKey(),
      Buffer.from(
        JSON.stringify(
          memoryState({
            scope: "global",
            revision: 1,
            units: [storedUnit("unit-traced", "global", "traced rule", 2)],
          }),
        ),
        "utf8",
      ),
    );

    const response = await httpJson(testHub.baseUrl, "/api/memory");
    expect(response.status).toBe(200);
    expect(response.body).toMatchObject({
      scopes: [
        {
          scope: "global",
          units: [
            {
              id: "unit-traced",
              sources: [
                {
                  event_id: "unit-traced-event-1",
                  session_id: "sess-origin",
                  actor: "user",
                  stated_at: UNIT_TIME,
                  quote: "evidence 1",
                },
                {
                  event_id: "unit-traced-event-2",
                  session_id: null,
                  actor: null,
                  stated_at: UNIT_TIME,
                  quote: "evidence 2",
                },
              ],
            },
          ],
        },
      ],
    });
  });

  it("requires a read scope to read memory state", async () => {
    await testHub.close();
    testHub = await startTestHub({
      tokens: [
        {
          token: "writer",
          subject: "writer",
          scopes: ["hub:write"],
        },
      ],
    });

    const forbidden = await httpJson(testHub.baseUrl, "/api/memory", {
      token: "writer",
    });
    expect(forbidden.status).toBe(403);
    expect(forbidden.body).toMatchObject({ error: { code: "forbidden" } });

    const unauthenticated = await httpJson(testHub.baseUrl, "/api/memory", {
      token: null,
    });
    expect(unauthenticated.status).toBe(401);
  });

  it("fails loudly when a memory state blob is corrupt", async () => {
    await testHub.hub.blobs.put(
      stateKey(),
      Buffer.from("{ not json", "utf8"),
    );

    const response = await httpJson(testHub.baseUrl, "/api/memory");
    expect(response.status).toBe(500);
    expect(response.body).toMatchObject({
      error: {
        code: "memory_state_corrupt",
        message: expect.stringContaining(
          "Memory state for global is not readable:",
        ),
      },
    });
  });

  it("rejects non-GET methods on the memory route", async () => {
    const response = await httpJson(testHub.baseUrl, "/api/memory", {
      method: "POST",
      body: {},
    });
    expect(response).toEqual({
      status: 405,
      body: {
        error: { code: "method_not_allowed", message: "Method not allowed" },
      },
    });
  });

  it("lets a memory credential read, keep cursors, and record Memory Runner runs only in the runner history", async () => {
    await testHub.close();
    testHub = await startTestHub({
      tokens: [
        {
          token: "admin",
          subject: "admin",
          scopes: ["hub:read", "hub:write", "hub:node", "hub:ui"],
        },
        {
          token: "memory",
          subject: "memory",
          scopes: ["hub:read", "hub:memory"],
        },
      ],
    });
    const event = makeEvent({
      ts: "2026-01-01T00:00:00.000Z",
      text: "memory read",
    });
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/events", {
          method: "POST",
          token: "admin",
          body: event,
        })
      ).status,
    ).toBe(201);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/events", {
          method: "POST",
          token: "memory",
          body: makeEvent({ ts: "2026-01-01T00:00:01.000Z" }),
        })
      ).status,
    ).toBe(403);
    const runRecord = {
      run_id: "memory-1-4",
      status: "completed",
      from_seq: 1,
      to_seq: 4,
      from_event_id: "ev-1",
      from_session_id: "s-1",
      to_event_id: "ev-4",
      event_count: 4,
      session_count: 1,
      started_at: "2026-01-01T00:00:00.000Z",
      finished_at: "2026-01-01T00:00:02.000Z",
      turn: { model: "test-model", total_tokens: 10, tools: {} },
    };
    const appended = await httpJson(testHub.baseUrl, "/api/memory-runs", {
      method: "POST",
      token: "memory",
      body: runRecord,
    });
    expect(appended.status).toBe(201);
    expect(appended.body).toMatchObject({
      run: { run_id: "memory-1-4", seq: 1, status: "completed" },
    });
    const runs = await httpJson(testHub.baseUrl, "/api/memory-runs", {
      token: "admin",
    });
    expect(runs.status).toBe(200);
    expect(runs.body).toMatchObject({
      runs: [{ run_id: "memory-1-4", event_count: 4 }],
    });
    const changes = await httpJson(
      testHub.baseUrl,
      "/api/memory-runs/memory-1-4/changes",
      { token: "admin" },
    );
    expect(changes).toEqual({ status: 200, body: { changes: [] } });
    const eventList = await httpJson(testHub.baseUrl, "/api/events?after_seq=0", {
      token: "memory",
    });
    expect(eventList.status).toBe(200);
    expect(
      (eventList.body as { events: { kind: string }[] }).events.map(
        (item) => item.kind,
      ),
    ).toEqual(["user_message"]);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/cursors/memory%2Fglobal", {
          method: "PUT",
          token: "memory",
          body: {
            last_processed_event_id: event.event_id,
            expected_event_id: null,
          },
        })
      ).status,
    ).toBe(200);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/blobs/memory%2Fv1%2Fstate.json", {
          method: "PUT",
          token: "memory",
          body: { state: true },
        })
      ).status,
    ).toBe(201);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/blobs/events%2Fs1%2Fpayload.json", {
          method: "PUT",
          token: "memory",
          body: { state: true },
        })
      ).status,
    ).toBe(403);
  });

  it("says which Hub it is and since when", async () => {
    await testHub.close();
    const before = Date.now();
    testHub = await startTestHub({
      tokens: [{ token: "ui", subject: "gui", scopes: ["hub:ui"] }],
    });
    const read = await httpJson(testHub.baseUrl, "/api/hub", { token: "ui" });
    expect(read.status).toBe(200);
    const info = read.body as { version: string; started_at: string };
    expect(info.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(Date.parse(info.started_at)).toBeGreaterThanOrEqual(before - 1000);
    expect(
      (await httpJson(testHub.baseUrl, "/api/hub", { token: null })).status,
    ).toBe(401);
  });

  it("lets a hub:ui reader see where the runner stands", async () => {
    // The GUI's token is hub:ui only; the ops screen reads this cursor, and the
    // route used to answer 403 to it (the GUI then showed a silent dash).
    await testHub.close();
    testHub = await startTestHub({
      tokens: [
        {
          token: "admin",
          subject: "admin",
          scopes: ["hub:read", "hub:write", "hub:node"],
        },
        { token: "ui", subject: "gui", scopes: ["hub:ui"] },
      ],
    });
    const first = makeEvent({ ts: "2026-01-01T00:00:00.000Z" });
    await testHub.hub.appendEvent(first);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/cursors/memory%2Fglobal", {
          method: "PUT",
          token: "admin",
          body: {
            last_processed_event_id: first.event_id,
            expected_event_id: null,
          },
        })
      ).status,
    ).toBe(200);
    const read = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory%2Fglobal",
      { token: "ui" },
    );
    expect(read.status).toBe(200);
    expect((read.body as { cursor: { seq: number } }).cursor.seq).toBe(
      first.seq ?? 1,
    );
  });

  it("stores runner cursors and enforces monotonicity", async () => {
    const first = makeEvent({ ts: "2026-01-01T00:00:00.000Z" });
    const second = makeEvent({ ts: "2026-01-01T00:00:01.000Z" });
    await testHub.hub.appendEvent(first);
    await testHub.hub.appendEvent(second);

    const missing = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
    );
    expect(missing.status).toBe(404);

    const created = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
      {
        method: "PUT",
        body: {
          last_processed_event_id: first.event_id,
          expected_event_id: null,
        },
      },
    );
    expect(created.status).toBe(200);
    expect(created.body).toMatchObject({
      cursor: {
        name: "memory-runner",
        last_processed_event_id: first.event_id,
        seq: 1,
      },
    });

    const advanced = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
      {
        method: "PUT",
        body: {
          last_processed_event_id: second.event_id,
          expected_event_id: first.event_id,
        },
      },
    );
    expect(advanced.status).toBe(200);

    const read = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
    );
    expect(read.body).toMatchObject({
      cursor: {
        name: "memory-runner",
        last_processed_event_id: second.event_id,
        seq: 2,
      },
    });

    const stale = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
      {
        method: "PUT",
        body: {
          last_processed_event_id: first.event_id,
          expected_event_id: null,
        },
      },
    );
    expect(stale.status).toBe(409);
    expect(stale.body).toMatchObject({
      error: { code: "cursor_conflict" },
    });

    const regressed = await httpJson(
      testHub.baseUrl,
      "/api/cursors/memory-runner",
      {
        method: "PUT",
        body: {
          last_processed_event_id: first.event_id,
          expected_event_id: second.event_id,
        },
      },
    );
    expect(regressed.status).toBe(409);
    expect(regressed.body).toMatchObject({
      error: { code: "cursor_regression" },
    });
  });
});

describe("context snapshots", () => {
  it("stores a digest once, verifies reads and refuses replacement or deletion", async () => {
    const data = Buffer.from(JSON.stringify({ messages: [{ role: "user", text: "hello" }] }));
    const digest = createHash("sha256").update(data).digest("hex");
    const url = `${testHub.baseUrl}/api/snapshots/${digest}`;
    const auth = { Authorization: "Bearer test-token" };
    const put = await fetch(url, { method: "PUT", headers: auth, body: data });
    expect(put.status).toBe(201);
    expect(await put.json()).toMatchObject({ digest, existed: false });

    const again = await fetch(url, { method: "PUT", headers: auth, body: data });
    expect(again.status).toBe(200);
    expect(await again.json()).toMatchObject({ digest, existed: true });

    const read = await fetch(url, { headers: auth });
    expect(read.status).toBe(200);
    expect(Buffer.from(await read.arrayBuffer())).toEqual(data);

    const mismatch = await fetch(url, { method: "PUT", headers: auth, body: Buffer.from("other") });
    expect(mismatch.status).toBe(400);
    expect(await mismatch.json()).toMatchObject({ error: { code: "digest_mismatch" } });

    const remove = await fetch(url, { method: "DELETE", headers: auth });
    expect(remove.status).toBe(405);

    const blobKey = encodeURIComponent(`snapshots/v1/${digest}`);
    expect((await fetch(`${testHub.baseUrl}/api/blobs/${blobKey}`, { headers: auth })).status).toBe(403);
    expect(
      (await fetch(`${testHub.baseUrl}/api/blobs/${blobKey}`, { method: "PUT", headers: auth, body: "x" })).status,
    ).toBe(403);
  });
});
