import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { makeEvent } from "./support/events.js";
import {
  httpJson,
  startTestHub,
  type TestHub,
} from "./support/server.js";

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
    const event = makeEvent({ payload: { text: "through http" } });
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

  it("limits hub:meta to reads, cursors, and memory blobs", async () => {
    await testHub.close();
    testHub = await startTestHub({
      tokens: [
        {
          token: "admin",
          subject: "admin",
          scopes: ["hub:read", "hub:write", "hub:node", "hub:ui"],
        },
        {
          token: "meta",
          subject: "meta",
          scopes: ["hub:read", "hub:meta"],
        },
      ],
    });
    const event = makeEvent({
      ts: "2026-01-01T00:00:00.000Z",
      payload: { text: "meta read" },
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
          token: "meta",
          body: makeEvent({ ts: "2026-01-01T00:00:01.000Z" }),
        })
      ).status,
    ).toBe(403);
    const runRecord = makeEvent({
      ts: "2026-01-01T00:00:02.000Z",
      session_id: "meta/runner",
      actor: "system",
      kind: "meta_run",
      payload: {
        run_id: "meta-1-4",
        status: "completed",
        from_seq: 1,
        to_seq: 4,
        event_count: 4,
        started_at: "2026-01-01T00:00:00.000Z",
        finished_at: "2026-01-01T00:00:02.000Z",
        memory_put_ids: [],
        memory_retired_ids: [],
        harness: "none",
        test: "skipped",
        shadow: "skipped",
      },
    });
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/events", {
          method: "POST",
          token: "meta",
          body: runRecord,
        })
      ).status,
    ).toBe(201);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/events?after_seq=0", {
          token: "meta",
        })
      ).status,
    ).toBe(200);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/cursors/meta%2Fglobal", {
          method: "PUT",
          token: "meta",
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
          token: "meta",
          body: { state: true },
        })
      ).status,
    ).toBe(201);
    expect(
      (
        await httpJson(testHub.baseUrl, "/api/blobs/events%2Fs1%2Fpayload.json", {
          method: "PUT",
          token: "meta",
          body: { state: true },
        })
      ).status,
    ).toBe(403);
  });

  it("stores runner cursors and enforces monotonicity", async () => {
    const first = makeEvent({ ts: "2026-01-01T00:00:00.000Z" });
    const second = makeEvent({ ts: "2026-01-01T00:00:01.000Z" });
    await testHub.hub.appendEvent(first);
    await testHub.hub.appendEvent(second);

    const missing = await httpJson(
      testHub.baseUrl,
      "/api/cursors/meta-runner",
    );
    expect(missing.status).toBe(404);

    const created = await httpJson(
      testHub.baseUrl,
      "/api/cursors/meta-runner",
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
        name: "meta-runner",
        last_processed_event_id: first.event_id,
        seq: 1,
      },
    });

    const advanced = await httpJson(
      testHub.baseUrl,
      "/api/cursors/meta-runner",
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
      "/api/cursors/meta-runner",
    );
    expect(read.body).toMatchObject({
      cursor: {
        name: "meta-runner",
        last_processed_event_id: second.event_id,
        seq: 2,
      },
    });

    const stale = await httpJson(
      testHub.baseUrl,
      "/api/cursors/meta-runner",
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
      "/api/cursors/meta-runner",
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
