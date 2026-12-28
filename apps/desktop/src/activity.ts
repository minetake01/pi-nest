/** What a session ran, as the Hub's record tells it; times are in milliseconds. */
export type Activity = { event_id: string; kind: string; payload: Record<string, any> };

type Span = { start: number; end: number };

type Call = Span & {
  model: string;
  turn: number;
  /** Null when the call had no output. */
  firstToken: number | null;
  /** Includes what was read from the cache. */
  input: number;
  cached: number;
  output: number;
  /** Null when the price is unknown or nothing is charged per token. */
  cost: number | null;
  account: string;
  /** When it ended, on the clock that only runs while a model or a tool does; picks the recent calls. */
  at: number;
};

export type Summary = {
  turns: number;
  calls: Call[];
  modelTime: number;
  toolTime: number;
  /** Over the last minutes of the clock; null without a call in them. */
  speed: number | null;
  firstToken: number | null;
  tokens: { input: number; cached: number; output: number };
  /** Where the model changed, by the index of the first call with the new one. */
  changes: { step: number; model: string }[];
  cost: Cost;
  /** The same for the calls beside the conversation, by what they were for; only what there is. */
  side: { purpose: string; cost: Cost }[];
};

/** What the calls with an API key cost, and how many of them have no known price. */
export type Cost = { usd: number; calls: number; unpriced: number };

const RECENT = 5 * 60_000;

/** Only what was measured can be placed in time. */
export const isMeasured = (event: Activity) =>
  ["turn_usage", "side_usage", "tool_result"].includes(event.kind) && event.payload.started_at !== undefined;

function spanOf(event: Activity): Span {
  const start = Date.parse(event.payload.started_at);
  return { start, end: start + event.payload.duration_ms };
}

function merged(spans: Span[]): Span[] {
  const result: Span[] = [];
  for (const span of [...spans].sort((a, b) => a.start - b.start)) {
    const last = result.at(-1);
    if (last && span.start <= last.end) last.end = Math.max(last.end, span.end);
    else result.push({ ...span });
  }
  return result;
}

const sum = <T>(items: T[], value: (item: T) => number) => items.reduce((total, item) => total + value(item), 0);

const elapsed = (spans: Span[], until = Infinity) => sum(spans, (span) => Math.max(0, Math.min(span.end, until) - span.start));

export const isSubscription = (model: string) => model.startsWith("sidecar:");

/** Tokens per second once the output had begun. */
export function speedOf(calls: Call[]): number | null {
  const timed = calls.filter((call) => call.firstToken !== null && call.end - call.start > call.firstToken);
  if (timed.length === 0) return null;
  return (sum(timed, (call) => call.output) / sum(timed, (call) => call.end - call.start - call.firstToken!)) * 1000;
}

export function firstTokenOf(calls: Call[]): number | null {
  const timed = calls.filter((call) => call.firstToken !== null);
  return timed.length === 0 ? null : sum(timed, (call) => call.firstToken!) / timed.length;
}

function costOf(calls: { model: string; cost: number | null }[]): Cost {
  const charged = calls.filter((call) => !isSubscription(call.model));
  return {
    usd: sum(charged, (call) => call.cost ?? 0),
    calls: charged.length,
    unpriced: charged.filter((call) => call.cost === null).length,
  };
}

export const totalOf = (costs: Cost[]): Cost => ({
  usd: sum(costs, (cost) => cost.usd),
  calls: sum(costs, (cost) => cost.calls),
  unpriced: sum(costs, (cost) => cost.unpriced),
});

export function summarize(measured: Activity[]): Summary {
  // What runs beside the conversation takes none of its time.
  const activity = measured.filter((event) => event.kind !== "side_usage");
  const beside = Map.groupBy(
    measured.filter((event) => event.kind === "side_usage"),
    (event) => String(event.payload.purpose),
  );
  const spans = merged(activity.map(spanOf));
  const runTime = elapsed(spans);
  const usage = activity.filter((event) => event.kind === "turn_usage");
  const calls = usage
    .map((event): Call => {
      const p = event.payload;
      const span = spanOf(event);
      return {
        ...span,
        model: p.model,
        turn: p.turn,
        firstToken: p.first_token_ms,
        input: p.input_tokens,
        cached: p.cache_read_tokens,
        output: p.output_tokens,
        cost: p.cost_usd,
        account: p.account ?? "",
        at: elapsed(spans, span.end),
      };
    })
    .sort((a, b) => a.start - b.start);
  const recent = calls.filter((call) => call.at >= runTime - RECENT);
  return {
    turns: new Set(calls.map((call) => call.turn)).size,
    calls,
    modelTime: elapsed(merged(usage.map(spanOf))),
    toolTime: elapsed(merged(activity.filter((event) => event.kind === "tool_result").map(spanOf))),
    speed: speedOf(recent),
    firstToken: firstTokenOf(recent),
    tokens: {
      input: sum(calls, (call) => call.input),
      cached: sum(calls, (call) => call.cached),
      output: sum(calls, (call) => call.output),
    },
    changes: calls.flatMap((call, index) =>
      index > 0 && calls[index - 1].model !== call.model ? [{ step: index, model: call.model }] : [],
    ),
    cost: costOf(calls),
    side: [...beside].map(([purpose, events]) => ({
      purpose,
      cost: costOf(events.map(({ payload }) => ({ model: payload.model, cost: payload.cost_usd }))),
    })),
  };
}

export type Quota = {
  account: string;
  name: string;
  provider: string;
  windows: { seconds: number; scope: string; used_percent: number; resets_at: string | null }[];
  problem?: string;
};

/** The account the session used last, of those that serve the model now. */
export function currentQuota(quotas: Quota[], calls: Call[]): Quota | undefined {
  const used = calls.findLast((call) => quotas.some((quota) => quota.account === call.account));
  return quotas.find((quota) => quota.account === used?.account);
}

const plain = (text: string) => text.toLowerCase().replace(/[^a-z0-9]/g, "");

/** What is left in the window that runs out first for the model; null when nothing is known. */
export function remaining(quota: Quota, modelId: string): number | null {
  const windows = quota.windows.filter((window) => plain(modelId).includes(plain(window.scope)));
  return windows.length === 0 ? null : Math.max(0, 100 - Math.max(...windows.map((window) => window.used_percent)));
}
