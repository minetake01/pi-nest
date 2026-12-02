import { describe, expect, it } from "vitest";
import {
  HubClientError,
  createCanonicalEvent,
  type CanonicalEvent,
  type EventBlobDigest,
  type EventReadQuery,
  type EventSearchQuery,
  type HubBlobStore,
  type HubReader,
  type MemoryEvidence,
  type MemoryPatch,
  type MemoryPatchOp,
  type MemoryScope,
  type MemoryUnit,
  type SessionSummary,
} from "@pi-nest/shared";
import {
  BlobMemoryProvider,
  MemoryEvidenceError,
} from "../src/index.js";

let patchSequence = 0;

function patch(
  ops: MemoryPatchOp[],
  patchId = `test-patch-${++patchSequence}`,
): MemoryPatch {
  return { patch_id: patchId, ops };
}

class FakeReader implements HubReader {
  private readonly events = new Map<string, CanonicalEvent>();
  sessions: SessionSummary[] = [];

  add(event: CanonicalEvent): CanonicalEvent {
    this.events.set(event.event_id, event);
    return event;
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    return this.events.get(eventId) ?? null;
  }

  async readEvents(_query: EventReadQuery = {}): Promise<CanonicalEvent[]> {
    return [...this.events.values()];
  }

  async searchEvents(_query: EventSearchQuery): Promise<CanonicalEvent[]> {
    return [...this.events.values()];
  }

  async listSessions(query?: {
    project_id?: string | null;
    status?: string;
    needs_human?: boolean;
    limit?: number;
  }): Promise<SessionSummary[]> {
    return this.sessions.filter(
      (session) =>
        query?.project_id === undefined ||
        session.project_id === query.project_id,
    );
  }
}

class FakeBlobs implements HubBlobStore {
  readonly objects = new Map<string, Uint8Array>();

  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    this.objects.set(key, data);
    return {
      key,
      sha256: "0".repeat(64),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(key: string): Promise<Uint8Array> {
    const value = this.objects.get(key);
    if (value === undefined) {
      throw new HubClientError(`blob ${key} does not exist`, { status: 404 });
    }
    return value;
  }

  readJson(key: string): unknown {
    const value = this.objects.get(key);
    if (value === undefined) {
      return undefined;
    }
    return JSON.parse(Buffer.from(value).toString("utf8")) as unknown;
  }

  writeJson(key: string, value: unknown): void {
    this.objects.set(key, Buffer.from(JSON.stringify(value), "utf8"));
  }
}

let sequence = 0;

function textEvent(options: {
  id: string;
  text: string;
  ts: string;
  project_id?: string | null;
  session_id?: string;
  seq?: number;
}): CanonicalEvent {
  sequence += 1;
  const event = createCanonicalEvent({
    event_id: options.id,
    session_id: options.session_id ?? "session-1",
    actor: "agent",
    kind: "entry",
    payload: {
      entry: {
        type: "message",
        id: options.id,
        parentId: null,
        timestamp: options.ts,
        message: { role: "assistant", content: [{ type: "text", text: options.text }] },
      },
      blob: null,
      text: options.text,
      entry_id: options.id,
      entry_type: "message",
      parent_id: null,
      timestamp: options.ts,
      evidence: [],
    },
    ts: options.ts,
    meta: {
      node_id: "node-1",
      host_os: "linux",
      project_id: options.project_id ?? null,
      git_head: null,
      generation: 1,
    },
  });
  return { ...event, seq: options.seq ?? sequence };
}

function evidence(event: CanonicalEvent, quote: string): MemoryEvidence {
  return { event_id: event.event_id, stated_at: event.ts, quote };
}

function unit(
  id: string,
  scope: MemoryScope,
  content: string,
  sources: MemoryEvidence[],
  supersedes: string[] = [],
): MemoryUnit {
  return { id, scope, content, sources, supersedes };
}

function setup(options: { projectId?: string | null } = {}): {
  reader: FakeReader;
  blobs: FakeBlobs;
  provider: BlobMemoryProvider;
} {
  const reader = new FakeReader();
  const blobs = new FakeBlobs();
  const provider = new BlobMemoryProvider({
    reader,
    blobs,
    projectId: () => options.projectId ?? null,
    now: () => "2026-02-01T00:00:00.000Z",
  });
  return { reader, blobs, provider };
}

describe("BlobMemoryProvider evidence verification", () => {
  it("refuses a meta run record as evidence", async () => {
    const { reader, provider } = setup();
    const record = reader.add({
      ...createCanonicalEvent({
        event_id: "meta-event-1",
        session_id: "meta/runner",
        actor: "system",
        kind: "meta_run",
        payload: {
          run_id: "meta-1-4",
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
          memory_ops: [],
          harness: "none",
          test: "skipped",
          shadow: "skipped",
          promotion: "none",
        },
        ts: "2026-01-01T00:00:02.000Z",
        meta: {
          node_id: "meta-runner",
          host_os: "linux",
          project_id: null,
          git_head: null,
          generation: 1,
        },
      }),
      seq: 99,
    });

    await expect(
      provider.applyPatch(
        patch([
          {
            op: "put",
            unit: unit("unit-meta", "global", "The runner decided this.", [
              evidence(record, "meta-1-4"),
            ]),
          },
        ]),
      ),
    ).rejects.toThrow(/meta run record/);
  });

  it("stores a unit whose source exists, matches stated_at, and contains the quote", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "Prefer explicit failures over silent fallbacks.",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );

    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit(
          "unit-1",
          "global",
          "Prefer explicit failures.",
          [evidence(source, "explicit failures")],
        ),
      },
    ]));

    expect(await provider.getGlobalCore()).toEqual([
      expect.objectContaining({ id: "unit-1" }),
    ]);
  });

  it("treats a replayed patch id as a no-op and rejects conflicting reuse", async () => {
    const { reader, blobs, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "Prefer explicit failures.",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    const firstPatch = patch(
      [
        {
          op: "put",
          unit: unit("unit-1", "global", "explicit", [
            evidence(source, "explicit"),
          ]),
        },
      ],
      "patch-1",
    );
    expect(await provider.applyPatch(firstPatch)).toEqual({
      patch_id: "patch-1",
      applied: true,
    });
    expect(await provider.applyPatch(firstPatch)).toEqual({
      patch_id: "patch-1",
      applied: false,
    });
    expect(await provider.getGlobalCore()).toHaveLength(1);
    const state = blobs.readJson("memory/v1/scopes/global/state.json") as {
      history: Array<{ patch_id: string }>;
    };
    expect(state.history.map((entry) => entry.patch_id)).toEqual(["patch-1"]);

    await expect(
      provider.applyPatch(
        patch(
          [
            {
              op: "put",
              unit: unit("unit-2", "global", "different", [
                evidence(source, "explicit"),
              ]),
            },
          ],
          "patch-1",
        ),
      ),
    ).rejects.toThrow(/different operations/);
  });

  it("rejects a missing event, a mismatched stated_at, and an absent quote", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "the exact words",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [
            { event_id: "missing", stated_at: source.ts, quote: "words" },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [
            {
              event_id: source.event_id,
              stated_at: "2026-01-01T00:00:01.000Z",
              quote: "words",
            },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [
            { event_id: source.event_id, stated_at: source.ts, quote: "not there" },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);
  });

  it("does not normalize whitespace in a quote", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "one two",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [
            { event_id: source.event_id, stated_at: source.ts, quote: "one  two" },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);
  });

  it("requires project evidence to belong to the project scope", async () => {
    const { reader, provider } = setup({ projectId: "p1" });
    const other = reader.add(
      textEvent({
        id: "event-1",
        text: "project two policy",
        ts: "2026-01-01T00:00:00.000Z",
        project_id: "p2",
        session_id: "session-other",
      }),
    );

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "project:p1", "x", [
            { event_id: other.event_id, stated_at: other.ts, quote: "policy" },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);
  });

  it("accepts pre-bind evidence from a session the project owns", async () => {
    const { reader, provider } = setup({ projectId: "p1" });
    const beforeBind = reader.add(
      textEvent({
        id: "event-pre",
        text: "decided while unattached",
        ts: "2026-01-01T00:00:00.000Z",
        session_id: "session-promoted",
      }),
    );
    reader.sessions = [
      {
        session_id: "session-promoted",
        parent_session_id: null,
        project_id: "p1",
        node_id: "node-1",
        status: "idle",
        needs_human: false,
        updated_at: "2026-01-01T00:00:00.000Z",
        cwd: "/work",
        title: null,
      },
    ];

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "project:p1", "x", [
            {
              event_id: beforeBind.event_id,
              stated_at: beforeBind.ts,
              quote: "unattached",
            },
          ]),
        },
      ])),
    ).resolves.toMatchObject({ applied: true });
  });

  it("refuses pre-bind evidence from a session another project owns", async () => {
    const { reader, provider } = setup({ projectId: "p1" });
    const stranger = reader.add(
      textEvent({
        id: "event-stranger",
        text: "decided while unattached",
        ts: "2026-01-01T00:00:00.000Z",
        session_id: "session-stranger",
      }),
    );
    reader.sessions = [
      {
        session_id: "session-stranger",
        parent_session_id: null,
        project_id: "p2",
        node_id: "node-1",
        status: "idle",
        needs_human: false,
        updated_at: "2026-01-01T00:00:00.000Z",
        cwd: "/work",
        title: null,
      },
    ];

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "project:p1", "x", [
            {
              event_id: stranger.event_id,
              stated_at: stranger.ts,
              quote: "unattached",
            },
          ]),
        },
      ])),
    ).rejects.toBeInstanceOf(MemoryEvidenceError);
  });

  it("rejects a unit without evidence", async () => {
    const { provider } = setup();
    await expect(
      provider.applyPatch(patch([
        { op: "put", unit: unit("unit-1", "global", "x", []) },
      ])),
    ).rejects.toThrow(/at least one evidence/);
  });
});

describe("BlobMemoryProvider ordering", () => {
  it("orders by max stated_at and then by hub seq", async () => {
    const { reader, provider } = setup();
    const first = reader.add(
      textEvent({
        id: "event-1",
        text: "first policy",
        ts: "2026-01-01T00:00:00.000Z",
        seq: 1,
      }),
    );
    const second = reader.add(
      textEvent({
        id: "event-2",
        text: "second policy",
        ts: "2026-01-01T00:00:00.000Z",
        seq: 2,
      }),
    );
    const older = reader.add(
      textEvent({
        id: "event-3",
        text: "older policy",
        ts: "2025-12-31T00:00:00.000Z",
        seq: 99,
      }),
    );

    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-1", "global", "first", [evidence(first, "first")]),
      },
      {
        op: "put",
        unit: unit("unit-2", "global", "second", [evidence(second, "second")]),
      },
      {
        op: "put",
        unit: unit("unit-3", "global", "older", [evidence(older, "older")]),
      },
    ]));

    expect((await provider.getGlobalCore()).map((item) => item.id)).toEqual([
      "unit-2",
      "unit-1",
      "unit-3",
    ]);
  });

  it("uses the latest source of a unit, not the newest write", async () => {
    const { reader, provider } = setup();
    const old = reader.add(
      textEvent({
        id: "event-1",
        text: "old words",
        ts: "2026-01-01T00:00:00.000Z",
        seq: 1,
      }),
    );
    const recent = reader.add(
      textEvent({
        id: "event-2",
        text: "recent words",
        ts: "2026-01-02T00:00:00.000Z",
        seq: 2,
      }),
    );

    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-1", "global", "policy", [
          evidence(old, "old"),
          evidence(recent, "recent"),
        ]),
      },
    ]));
    const state = (await provider.getGlobalCore())[0]!;
    expect(state.id).toBe("unit-1");
  });
});

describe("BlobMemoryProvider supersedes and retire", () => {
  async function seed(): Promise<{
    reader: FakeReader;
    provider: BlobMemoryProvider;
    first: CanonicalEvent;
    second: CanonicalEvent;
  }> {
    const { reader, provider } = setup();
    const first = reader.add(
      textEvent({
        id: "event-1",
        text: "old policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    const second = reader.add(
      textEvent({
        id: "event-2",
        text: "new policy",
        ts: "2026-01-02T00:00:00.000Z",
      }),
    );
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-1", "global", "old", [evidence(first, "old")]),
      },
    ]));
    return { reader, provider, first, second };
  }

  it("excludes a superseded unit from reads", async () => {
    const { provider, second } = await seed();
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-2", "global", "new", [evidence(second, "new")], [
          "unit-1",
        ]),
      },
    ]));

    expect((await provider.getGlobalCore()).map((item) => item.id)).toEqual([
      "unit-2",
    ]);
    expect(await provider.getById("unit-1")).toBeNull();
  });

  it("retires a unit without revival", async () => {
    const { provider, first } = await seed();
    await provider.applyPatch(patch([
      { op: "retire", id: "unit-1", reason: "no longer applicable" },
    ]));
    expect(await provider.getGlobalCore()).toEqual([]);
    expect(await provider.getById("unit-1")).toBeNull();

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "back", [evidence(first, "old")]),
        },
      ])),
    ).rejects.toThrow(/already exists/);
    await expect(
      provider.applyPatch(patch([
        { op: "retire", id: "unit-1", reason: "again" },
      ])),
    ).rejects.toThrow(/does not exist/);
  });

  it("rejects unknown supersedes targets, self references, and same-batch targets", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [evidence(source, "policy")], [
            "missing",
          ]),
        },
      ])),
    ).rejects.toThrow(/does not exist in global/);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [evidence(source, "policy")], [
            "unit-1",
          ]),
        },
      ])),
    ).rejects.toThrow(/cannot supersede itself/);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [evidence(source, "policy")]),
        },
        {
          op: "put",
          unit: unit("unit-2", "global", "y", [evidence(source, "policy")], [
            "unit-1",
          ]),
        },
      ])),
    ).rejects.toThrow(/same patch/);
  });

  it("rejects a cycle already present in the stored state", async () => {
    const { reader, blobs, provider } = setup();
    const first = reader.add(
      textEvent({
        id: "event-1",
        text: "a",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-a", "global", "a", [evidence(first, "a")]),
      },
    ]));
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-b", "global", "b", [evidence(first, "a")], [
          "unit-a",
        ]),
      },
    ]));

    const key = "memory/v1/scopes/global/state.json";
    const state = blobs.readJson(key) as {
      units: Array<{ unit: MemoryUnit }>;
    };
    const a = state.units.find((item) => item.unit.id === "unit-a")!;
    a.unit.supersedes = ["unit-b"];
    blobs.writeJson(key, state);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-c", "global", "c", [evidence(first, "a")]),
        },
      ])),
    ).rejects.toThrow(/cycle detected/);
  });

  it("rejects duplicate ids and duplicate ids inside a batch", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-1", "global", "x", [evidence(source, "policy")]),
      },
    ]));

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "y", [evidence(source, "policy")]),
        },
      ])),
    ).rejects.toThrow(/already exists/);

    await expect(
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-2", "global", "x", [evidence(source, "policy")]),
        },
        {
          op: "put",
          unit: unit("unit-2", "global", "y", [evidence(source, "policy")]),
        },
      ])),
    ).rejects.toThrow(/more than once/);
  });
});

describe("BlobMemoryProvider scopes, history, and concurrency", () => {
  it("keeps global core and project units separate", async () => {
    const { reader, provider } = setup({ projectId: "p1" });
    const globalSource = reader.add(
      textEvent({
        id: "event-1",
        text: "global policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    const projectSource = reader.add(
      textEvent({
        id: "event-2",
        text: "project policy",
        ts: "2026-01-02T00:00:00.000Z",
        project_id: "p1",
      }),
    );

    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("global-1", "global", "global policy", [
          evidence(globalSource, "global"),
        ]),
      },
    ]));
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("project-1", "project:p1", "project policy", [
          evidence(projectSource, "project"),
        ]),
      },
    ]));

    expect((await provider.getGlobalCore()).map((item) => item.id)).toEqual([
      "global-1",
    ]);
    expect(
      (await provider.query({ scopes: ["global", "project:p1"], query: "policy" }))
        .map((item) => item.id),
    ).toEqual(["project-1", "global-1"]);
    expect(await provider.getById("project-1")).not.toBeNull();
  });

  it("keeps state and history in the scope blob", async () => {
    const { reader, blobs, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    await provider.applyPatch(patch([
      {
        op: "put",
        unit: unit("unit-1", "global", "x", [evidence(source, "policy")]),
      },
    ]));
    await provider.applyPatch(patch([
      { op: "retire", id: "unit-1", reason: "done" },
    ]));

    const state = blobs.readJson(
      "memory/v1/scopes/global/state.json",
    ) as { revision: number; history: unknown[]; tombstones: unknown[] };
    expect(state.revision).toBe(2);
    expect(state.history).toHaveLength(2);
    expect(state.tombstones).toHaveLength(1);
  });

  it("serializes concurrent patches so both units survive", async () => {
    const { reader, provider } = setup();
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    await Promise.all([
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [evidence(source, "policy")]),
        },
      ])),
      provider.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-2", "global", "y", [evidence(source, "policy")]),
        },
      ])),
    ]);
    expect((await provider.getGlobalCore()).map((item) => item.id)).toEqual([
      "unit-1",
      "unit-2",
    ]);
  });

  it("serializes concurrent patches across providers in one process", async () => {
    const reader = new FakeReader();
    const blobs = new FakeBlobs();
    const options = {
      reader,
      blobs,
      projectId: () => null,
      now: () => "2026-02-01T00:00:00.000Z",
    };
    const first = new BlobMemoryProvider(options);
    const second = new BlobMemoryProvider(options);
    const source = reader.add(
      textEvent({
        id: "event-1",
        text: "policy",
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );

    await Promise.all([
      first.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-1", "global", "x", [evidence(source, "policy")]),
        },
      ])),
      second.applyPatch(patch([
        {
          op: "put",
          unit: unit("unit-2", "global", "y", [evidence(source, "policy")]),
        },
      ])),
    ]);

    expect((await first.getGlobalCore()).map((item) => item.id)).toEqual([
      "unit-1",
      "unit-2",
    ]);
  });

  it("fails loudly on a corrupt state blob", async () => {
    const { blobs, provider } = setup();
    blobs.writeJson("memory/v1/scopes/global/state.json", {
      version: 99,
      scope: "global",
    });
    await expect(provider.getGlobalCore()).rejects.toThrow(/corrupt/);
  });
});

