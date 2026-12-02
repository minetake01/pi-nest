import { describe, expect, it } from "vitest";
import type { ExtensionContext } from "@earendil-works/pi-coding-agent";
import {
  createCanonicalEvent,
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type HubReader,
  type MemoryProvider,
  type MemoryQuery,
  type MemoryScope,
  type MemoryUnit,
  type ProxyDecisionPayload,
  type ProxyEventNotification,
  type ProxyEventSink,
  type ProxyNeedsHumanNotification,
  type ProxyNeedsHumanPayload,
  type ProxyNotifier,
  type ProxySteerSink,
  type SessionSummary,
  type Stage1Signal,
  type SteeringEvidence,
} from "@pi-nest/shared";
import {
  createObserverExtension,
  type ObserverDependencies,
  type ObserverJudge,
  type Stage1Request,
  type Stage1Result,
  type Stage2Request,
  type Stage2Result,
} from "../src/index.js";

let sequence = 0;

function eventWithSeq(event: CanonicalEvent): CanonicalEvent {
  return { ...event, seq: (sequence += 1) };
}

function sessionEvent(options: {
  id: string;
  session_id?: string;
  actor?: CanonicalEvent["actor"];
  kind?: CanonicalEvent["kind"];
  payload?: unknown;
  text?: string;
  ts?: string;
}): CanonicalEvent {
  const ts = options.ts ?? "2026-01-01T00:00:00.000Z";
  const text = options.text ?? "previous";
  const entryPayload = {
    entry: {
      type: "message",
      id: options.id,
      parentId: null,
      timestamp: ts,
      message: {
        role: options.actor === "user" ? "user" : "assistant",
        content: [{ type: "text", text }],
      },
    },
    blob: null,
    text,
    entry_id: options.id,
    entry_type: "message",
    parent_id: null,
    timestamp: ts,
    evidence: [],
  };
  return eventWithSeq(
    createCanonicalEvent({
      event_id: options.id,
      session_id: options.session_id ?? "session-1",
      actor: options.actor ?? "agent",
      kind: options.kind ?? "entry",
      payload: options.payload ?? entryPayload,
      ts,
      meta: {
        node_id: "node-1",
        host_os: "linux",
        project_id: "p1",
        git_head: null,
        generation: 1,
      },
    }),
  );
}

function steerEvent(options: {
  id: string;
  text: string;
  evidence: SteeringEvidence[];
}): CanonicalEvent {
  const ts = "2026-01-01T00:00:00.000Z";
  const entryId = `entry-${options.id}`;
  return sessionEvent({
    id: options.id,
    actor: "proxy",
    kind: "steer",
    ts,
    payload: {
      entry: {
        type: "message",
        id: entryId,
        parentId: null,
        timestamp: ts,
        message: {
          role: "user",
          content: [{ type: "text", text: options.text }],
          timestamp: 1,
        },
      },
      blob: null,
      text: options.text,
      entry_id: entryId,
      entry_type: "message",
      parent_id: null,
      timestamp: ts,
      evidence: options.evidence,
    },
  });
}

class FakeReader implements HubReader {
  readonly events = new Map<string, CanonicalEvent>();
  readonly crossSession: CanonicalEvent[] = [];

  add(event: CanonicalEvent): CanonicalEvent {
    this.events.set(event.event_id, event);
    return event;
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    return this.events.get(eventId) ?? null;
  }

  async readEvents(query: EventReadQuery = {}): Promise<CanonicalEvent[]> {
    let events = [...this.events.values()].sort(
      (left, right) => (left.seq ?? 0) - (right.seq ?? 0),
    );
    if (query.session_id !== undefined) {
      events = events.filter(
        (event) => event.session_id === query.session_id,
      );
    }
    if (query.after_event_id !== undefined) {
      const cursor = this.events.get(query.after_event_id);
      const seq = cursor?.seq ?? 0;
      events = events.filter((event) => (event.seq ?? 0) > seq);
    }
    return events.slice(0, query.limit ?? 500);
  }

  async searchEvents(_query: EventSearchQuery): Promise<CanonicalEvent[]> {
    return this.crossSession;
  }

  async listSessions(_query?: {
    project_id?: string | null;
    status?: string;
    needs_human?: boolean;
    limit?: number;
  }): Promise<SessionSummary[]> {
    return [];
  }
}

class FakeProxy implements ProxyEventSink {
  readonly decisions: ProxyDecisionPayload[] = [];
  readonly needsHumans: ProxyNeedsHumanPayload[] = [];
  readonly appended: CanonicalEvent[] = [];

  async appendProxyDecision(
    payload: ProxyDecisionPayload,
  ): Promise<CanonicalEvent> {
    const event = sessionEvent({
      id: `decision-${this.decisions.length + 1}`,
      actor: "proxy",
      kind: "proxy_decision",
      payload,
    });
    this.decisions.push(payload);
    this.appended.push(event);
    return event;
  }

  async appendNeedsHuman(
    payload: ProxyNeedsHumanPayload,
  ): Promise<CanonicalEvent> {
    const event = sessionEvent({
      id: `needs-${this.needsHumans.length + 1}`,
      actor: "proxy",
      kind: "needs_human",
      payload,
    });
    this.needsHumans.push(payload);
    this.appended.push(event);
    return event;
  }
}

class FakeNotifier implements ProxyNotifier {
  readonly proxyEvents: ProxyEventNotification[] = [];
  readonly needsHumanNotifications: ProxyNeedsHumanNotification[] = [];

  proxyEvent(notification: ProxyEventNotification): void {
    this.proxyEvents.push(notification);
  }

  needsHuman(notification: ProxyNeedsHumanNotification): void {
    this.needsHumanNotifications.push(notification);
  }
}

class FakeSteer implements ProxySteerSink {
  readonly calls: Array<{ content: string; evidence: SteeringEvidence[] }> = [];
  fail = false;
  failMessage = "steer failed";

  async steer(
    content: string,
    evidence: SteeringEvidence[],
  ): Promise<void> {
    if (this.fail) {
      throw new Error(this.failMessage);
    }
    this.calls.push({ content, evidence });
  }
}

class FakeMemory implements MemoryProvider {
  units: MemoryUnit[] = [];
  core: MemoryUnit[] = [];
  readonly queries: MemoryQuery[] = [];

  async getGlobalCore(): Promise<MemoryUnit[]> {
    return this.core;
  }

  async listActive(scopes: MemoryScope[]): Promise<MemoryUnit[]> {
    this.queries.push({ scopes, query: "*" });
    return this.units;
  }

  async query(params: MemoryQuery): Promise<MemoryUnit[]> {
    this.queries.push(params);
    return this.units;
  }

  async getById(): Promise<MemoryUnit | null> {
    return null;
  }

  async applyPatch(): Promise<{ patch_id: string; applied: boolean }> {
    return { patch_id: "test", applied: false };
  }
}

function unit(id: string, sourceEventId: string): MemoryUnit {
  return {
    id,
    scope: "project:p1",
    content: "Prefer explicit failures.",
    sources: [
      {
        event_id: sourceEventId,
        stated_at: "2026-01-01T00:00:00.000Z",
        quote: "explicit failures",
      },
    ],
    supersedes: [],
  };
}

function context(entries: unknown[] = []): ExtensionContext {
  return {
    sessionManager: {
      getBranch: () => entries,
      getEntries: () => entries,
    },
    modelRegistry: {},
    model: undefined,
    signal: undefined,
  } as unknown as ExtensionContext;
}

interface FakePi {
  handlers: Map<string, Array<(event: unknown, ctx: unknown) => unknown>>;
}

function fakePi(): FakePi & {
  on(event: string, handler: (event: unknown, ctx: unknown) => unknown): void;
} {
  const handlers = new Map<
    string,
    Array<(event: unknown, ctx: unknown) => unknown>
  >();
  return {
    handlers,
    on(event, handler) {
      const list = handlers.get(event) ?? [];
      list.push(handler);
      handlers.set(event, list);
    },
  };
}

async function fire(
  pi: FakePi,
  event: string,
  payload: unknown,
  ctx: ExtensionContext,
): Promise<void> {
  for (const handler of pi.handlers.get(event) ?? []) {
    await handler(payload, ctx);
  }
}

async function waitFor(
  check: () => boolean,
  timeoutMs = 2000,
): Promise<void> {
  const started = Date.now();
  while (!check()) {
    if (Date.now() - started > timeoutMs) {
      throw new Error("timed out waiting for the observer");
    }
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

function turnEndMessage(text: string): unknown {
  return {
    role: "assistant",
    content: [{ type: "text", text }],
  };
}

function turnEndEvent(text: string): unknown {
  return {
    type: "turn_end",
    turnIndex: 0,
    message: turnEndMessage(text),
    toolResults: [],
    messageEntryId: "entry-current",
    toolResultEntryIds: [],
    outcome: "completed",
    entries: [],
    continue: false,
    context: {},
  };
}

function judgeWith(options: {
  stage1?: (request: Stage1Request) => Promise<Stage1Result>;
  stage2?: (request: Stage2Request) => Promise<Stage2Result>;
}): ObserverJudge & {
  stage1Calls: Stage1Request[];
  stage2Calls: Stage2Request[];
} {
  const stage1Calls: Stage1Request[] = [];
  const stage2Calls: Stage2Request[] = [];
  return {
    stage1Calls,
    stage2Calls,
    async stage1(request) {
      stage1Calls.push(request);
      return (
        options.stage1?.(request) ?? {
          signal: "none",
          reason: "",
        }
      );
    },
    async stage2(request) {
      stage2Calls.push(request);
      return (
        options.stage2?.(request) ?? {
          decision: "silent",
          reason: "",
          evidence: [],
          unit_ids: [],
        }
      );
    },
  };
}

function setup(options: {
  mode?: "shadow" | "active";
  judge?: ObserverJudge;
  units?: MemoryUnit[];
  core?: MemoryUnit[];
  events?: CanonicalEvent[];
  maxConsecutiveSteers?: number;
  steerFail?: boolean;
  timeoutMs?: number;
} = {}): {
  pi: FakePi & {
    on(event: string, handler: (event: unknown, ctx: unknown) => unknown): void;
  };
  reader: FakeReader;
  proxy: FakeProxy;
  notifier: FakeNotifier;
  steer: FakeSteer;
  memory: FakeMemory;
  judge: ObserverJudge;
  deps: ObserverDependencies;
} {
  const reader = new FakeReader();
  for (const event of options.events ?? []) {
    reader.add(event);
  }
  const proxy = new FakeProxy();
  const notifier = new FakeNotifier();
  const steer = new FakeSteer();
  steer.fail = options.steerFail ?? false;
  const memory = new FakeMemory();
  memory.units = options.units ?? [];
  memory.core = options.core ?? [];
  const judge = options.judge ?? judgeWith({});
  const deps: ObserverDependencies = {
    mode: options.mode ?? "active",
    judge,
    reader,
    memory,
    proxy,
    steer,
    notify: notifier,
    scopes: () => ["global", "project:p1"],
    session_id: "session-1",
    current_event_id: () => null,
    project_id: () => "p1",
    max_consecutive_steers: options.maxConsecutiveSteers ?? 3,
    timeout_ms: options.timeoutMs ?? 1000,
    history_limit: 20,
    max_units: 10,
    max_events: 10,
  };
  const pi = fakePi();
  createObserverExtension(deps)(pi as never);
  return { pi, reader, proxy, notifier, steer, memory, judge, deps };
}

const contradiction = (): Stage1Result => ({
  signal: "contradiction" as Stage1Signal,
  reason: "policy exists",
});

const steerResult: Stage2Result = {
  decision: "steer",
  reason: "policy exists",
  content: "Use explicit failures as the project policy says.",
  evidence: [{ event_id: "event-policy", quote: "explicit failures" }],
  unit_ids: ["unit-1"],
};

describe("observer decisions", () => {
  it("records one silent decision per turn when Stage 1 sees nothing", async () => {
    const judge = judgeWith({});
    const { pi, proxy, notifier, steer } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("thinking about it"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(judge.stage1Calls).toHaveLength(1);
    expect(proxy.decisions).toEqual([
      expect.objectContaining({
        mode: "active",
        stage: 1,
        decision: "silent",
        hook: "turn_end",
      }),
    ]);
    expect(steer.calls).toEqual([]);
    expect(notifier.proxyEvents).toEqual([
      expect.objectContaining({
        event_id: "decision-1",
        decision: "silent",
        stage: 1,
      }),
    ]);
  });

  it("steers only with grounded evidence and records the decision after delivery", async () => {
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => steerResult,
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, notifier, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([
      {
        content: steerResult.content,
        evidence: steerResult.evidence,
      },
    ]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "steer",
      mode: "active",
      stage: 2,
      unit_ids: ["unit-1"],
    });
    expect(notifier.proxyEvents[0]).toMatchObject({
      event_id: "decision-1",
      unit_ids: ["unit-1"],
      stage: 2,
    });
  });

  it("sends a needs_human event and notification for an ungrounded fork", async () => {
    const judge = judgeWith({
      stage1: async () => ({
        signal: "fork" as Stage1Signal,
        reason: "database choice",
      }),
      stage2: async () => ({
        decision: "needs_human",
        reason: "no policy",
        evidence: [],
        unit_ids: [],
        summary: "Choose a database.",
        options: ["sqlite", "postgres"],
      }),
    });
    const { pi, proxy, notifier } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("Which database?"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(proxy.needsHumans).toEqual([
      expect.objectContaining({ summary: "Choose a database." }),
    ]);
    expect(notifier.proxyEvents[0]).toMatchObject({
      event_id: "needs-1",
      decision: "needs_human",
      stage: 2,
    });
    expect(notifier.needsHumanNotifications).toEqual([
      {
        session_id: "session-1",
        summary: "Choose a database.",
        options: ["sqlite", "postgres"],
      },
    ]);
  });

  it("records a shadow steer without injecting it", async () => {
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => steerResult,
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, steer } = setup({
      mode: "shadow",
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      mode: "shadow",
      decision: "steer",
      stage: 2,
    });
  });

  it("suppresses a repeated evidence steer without touching the agent", async () => {
    const previousDecision = sessionEvent({
      id: "previous-decision",
      actor: "proxy",
      kind: "proxy_decision",
      payload: {
        mode: "active",
        stage: 2,
        decision: "steer",
        hook: "turn_end",
        content: "Already said.",
        evidence: [
          { event_id: "event-policy", quote: "explicit failures" },
        ],
        unit_ids: ["unit-1"],
      },
    });
    const previousSteer = steerEvent({
      id: "previous-steer",
      text: "Already said.",
      evidence: [
        { event_id: "event-policy", quote: "explicit failures" },
      ],
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    // The proxy steer is not human input, so the dedupe set survives.
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => steerResult,
    });
    const { pi, proxy, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source, previousDecision, previousSteer],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      suppressed: "duplicate_evidence",
    });
  });

  it("enforces the consecutive steer limit reconstructed from the log", async () => {
    const previousSteer = steerEvent({
      id: "previous-steer",
      text: "First steer.",
      evidence: [],
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => ({
        ...steerResult,
        evidence: [
          { event_id: "event-policy", quote: "Use explicit failures." },
        ],
      }),
    });
    const { pi, proxy, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source, previousSteer],
      maxConsecutiveSteers: 1,
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      suppressed: "steer_limit",
    });
  });

  it("fails open and records the error when Stage 1 throws", async () => {
    const judge = judgeWith({
      stage1: async () => {
        throw new Error("model exploded");
      },
    });
    const { pi, proxy, steer } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("output"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      error: expect.stringContaining("model exploded"),
    });
  });

  it("times out a hung judge and records a silent error", async () => {
    const judge = judgeWith({
      stage1: () => new Promise<Stage1Result>(() => undefined),
    });
    const { pi, proxy, steer } = setup({ judge, timeoutMs: 20 });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("output"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      error: expect.stringContaining("timed out"),
    });
  });

  it("records invalid evidence as silent instead of steering", async () => {
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => ({
        ...steerResult,
        evidence: [{ event_id: "event-policy", quote: "not in the text" }],
      }),
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("output"), ctx);
    await waitFor(() => proxy.decisions.length + proxy.needsHumans.length > 0);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      error: expect.stringContaining("Evidence quote"),
    });
  });

  it("returns before the judge finishes", async () => {
    let resolveStage1: ((result: Stage1Result) => void) | undefined;
    const judge = judgeWith({
      stage1: () =>
        new Promise<Stage1Result>((resolve) => {
          resolveStage1 = resolve;
        }),
    });
    const { pi, proxy } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("output"), ctx);

    expect(judge.stage1Calls).toHaveLength(1);
    expect(proxy.decisions).toEqual([]);
    resolveStage1?.({ signal: "none", reason: "" });
    await waitFor(() => proxy.decisions.length === 1);
    expect(proxy.decisions[0]).toMatchObject({ decision: "silent" });
  });

  it("records turn_ended instead of injecting into a finished turn", async () => {
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => steerResult,
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    steer.fail = true;
    steer.failMessage = "Session session-1 has no active turn to steer";
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => proxy.decisions.length === 1);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      suppressed: "turn_ended",
    });
  });

  it("applies the same evidence budget in shadow mode", async () => {
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: async () => steerResult,
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, steer } = setup({
      mode: "shadow",
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    for (let turn = 0; turn < 2; turn += 1) {
      await fire(pi, "turn_start", {}, ctx);
      await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
      await waitFor(() => proxy.decisions.length >= turn + 1);
    }

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      mode: "shadow",
      decision: "steer",
    });
    expect(proxy.decisions[1]).toMatchObject({
      decision: "silent",
      suppressed: "duplicate_evidence",
    });
  });

  it("suppresses the same unresolved fork twice", async () => {
    const judge = judgeWith({
      stage1: async () => ({
        signal: "fork" as Stage1Signal,
        reason: "database choice",
      }),
      stage2: async () => ({
        decision: "needs_human",
        reason: "no policy",
        evidence: [],
        unit_ids: [],
        summary: "Choose a database.",
      }),
    });
    const { pi, proxy, notifier } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    for (let turn = 0; turn < 2; turn += 1) {
      await fire(pi, "turn_start", {}, ctx);
      await fire(pi, "turn_end", turnEndEvent("Which database?"), ctx);
      await waitFor(
        () =>
          proxy.decisions.length + proxy.needsHumans.length >= turn + 1,
      );
    }

    expect(proxy.needsHumans).toHaveLength(1);
    expect(notifier.needsHumanNotifications).toHaveLength(1);
    expect(proxy.decisions.at(-1)).toMatchObject({
      decision: "silent",
      suppressed: "duplicate_fork",
    });
  });

  it("discards a decision whose step already advanced", async () => {
    let resolveStage2: ((result: Stage2Result) => void) | undefined;
    const judge = judgeWith({
      stage1: async () => contradiction(),
      stage2: () =>
        new Promise<Stage2Result>((resolve) => {
          resolveStage2 = resolve;
        }),
    });
    const source = sessionEvent({
      id: "event-policy",
      text: "Use explicit failures.",
    });
    const { pi, proxy, steer } = setup({
      judge,
      units: [unit("unit-1", "event-policy")],
      events: [source],
    });
    const ctx = context([source]);
    await fire(pi, "session_start", {}, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("I will add a fallback"), ctx);
    await waitFor(() => judge.stage2Calls.length === 1);
    await fire(pi, "turn_start", {}, ctx);
    resolveStage2?.(steerResult);
    await waitFor(() => proxy.decisions.length === 1);

    expect(steer.calls).toEqual([]);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      suppressed: "superseded",
    });
  });

  it("does not call the judge for token deltas", async () => {
    const judge = judgeWith({});
    const { pi } = setup({ judge });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);
    await fire(
      pi,
      "message_update",
      {
        type: "message_update",
        message: turnEndMessage("partial"),
        assistantMessageEvent: {
          type: "text_delta",
          contentIndex: 0,
          delta: "partial",
          partial: {},
        },
      },
      ctx,
    );
    expect(judge.stage1Calls).toEqual([]);
  });

  it("suppresses rephrased needs_human until human input and records stage 1 duration", async () => {
    let call = 0;
    const judge = judgeWith({
      stage1: async () => {
        call += 1;
        return call === 3
          ? { signal: "none", reason: "decision model chose none (confidence 0.90)" }
          : { signal: "fork", reason: "unresolved fork" };
      },
      stage2: async () => ({
        decision: "needs_human",
        reason: "needs choice",
        summary: call === 1 ? "First wording of the fork" : "Completely rephrased wording of the fork",
        evidence: [],
        unit_ids: [],
      }),
    });
    const { pi, proxy } = setup({ judge, mode: "active" });
    const ctx = context();
    await fire(pi, "session_start", {}, ctx);

    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("step 1"), ctx);
    await waitFor(() => proxy.needsHumans.length === 1);

    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("step 2"), ctx);
    await waitFor(() => proxy.decisions.length === 1);
    expect(proxy.needsHumans).toHaveLength(1);
    expect(proxy.decisions[0]).toMatchObject({
      decision: "silent",
      suppressed: "duplicate_fork",
    });

    await fire(pi, "input", { source: "interactive", text: "Go with option A" }, ctx);
    await fire(pi, "turn_start", {}, ctx);
    await fire(pi, "turn_end", turnEndEvent("step 3"), ctx);
    await waitFor(() => proxy.decisions.length === 2);
    expect(proxy.decisions[1]?.duration_ms).toBeTypeOf("number");
  });
});

