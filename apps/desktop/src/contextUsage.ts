export type UsageItem = {
  kind: string;
  /** Tells items of one kind apart: a path, an MCP server, a tool. */
  name?: string;
  tokens: number;
  /** What it is made of, such as the tools whose results these are; the largest first. */
  parts?: UsageItem[];
};

export type UsageGroup = { kind: string; tokens: number; items: UsageItem[] };

/** How full the context of a session is, as its node measures it. The groups add up to `tokens`. */
export type ContextUsage = {
  tokens: number;
  /** Zero when the length the model can take is unknown. */
  window: number;
  groups: UsageGroup[];
};

const short = (value: number) => String(Number(value.toFixed(value < 100 ? 1 : 0)));

export function tokenCount(value: number): string {
  if (value >= 999_500) return `${short(value / 1_000_000)}M`;
  return value >= 1000 ? `${short(value / 1000)}K` : String(value);
}

/** May exceed 100, after a change to a model that takes less. Null when the length is unknown. */
export const usedPercent = (usage: ContextUsage): number | null =>
  usage.window > 0 ? Math.round((usage.tokens / usage.window) * 100) : null;

export function shareOf(whole: number, part: number): string {
  const share = (part / whole) * 100;
  return share > 0 && share < 0.05 ? "<0.1%" : `${share.toFixed(1)}%`;
}

/** In pixels, like all of the bar. */
export const BAR_WIDTH = 314;
/** What stays of each group beside an opened one. */
const EDGE = 5;
/** Between two groups. */
const GAP = 1;
/** The least that can still be seen. */
const LEAST = 2;

/** Divides the width by the weights, but gives each at least so much. */
export function spread(weights: number[], width: number, least: number): number[] {
  const small = new Set<number>();
  for (;;) {
    const rest = width - small.size * least;
    const sum = weights.reduce((total, weight, index) => (small.has(index) ? total : total + weight), 0);
    const next = weights.findIndex((weight, index) => !small.has(index) && (weight / sum) * rest < least);
    if (next < 0) return weights.map((weight, index) => (small.has(index) ? least : (weight / sum) * rest));
    small.add(next);
  }
}

/**
 * Where each group stands in a bar that is as long as the window, or as what is
 * in it when that is more. An opened group takes all but the edges of the others.
 */
export function barLayout(usage: ContextUsage, open: string): Record<string, { start: number; width: number }> {
  const parts = usage.groups.filter((group) => group.tokens > 0).map(({ kind, tokens }) => ({ kind, tokens }));
  if (usage.window > usage.tokens) parts.push({ kind: "free", tokens: usage.window - usage.tokens });
  const widths = open
    ? parts.map((part) => (part.kind === open ? BAR_WIDTH - EDGE * (parts.length - 1) : EDGE))
    : spread(
        parts.map((part) => part.tokens),
        BAR_WIDTH,
        LEAST + GAP,
      );
  let start = 0;
  return Object.fromEntries(
    parts.map((part, index) => {
      const place = { start, width: widths[index] - (index < parts.length - 1 ? GAP : 0) };
      start += widths[index];
      return [part.kind, place];
    }),
  );
}

export const GROUP_NAMES: Record<string, string> = {
  system: "システム",
  custom: "ユーザー定義",
  summary: "圧縮の要約",
  user: "ユーザーのメッセージ",
  agent: "エージェントのメッセージ",
};

const ITEM_NAMES: Record<string, string> = {
  base: "基本の指示",
  tools: "標準ツールの定義",
  skills: "スキルの一覧",
  added: "注入",
  memory: "記憶",
  skill: "スキル",
  job: "ジョブの通知",
  said: "発言",
  attached: "添付した画像",
  answers: "回答",
  thinking: "思考",
  calls: "ツールの呼び出し",
  results: "ツールの結果",
  result_images: "ツールが返した画像",
};

export function itemName(item: UsageItem): string {
  const name = item.name ?? "";
  // The folder tells one AGENTS.md from another.
  if (item.kind === "instructions") return name.split(/[\\/]/).filter(Boolean).slice(-2).join("/");
  if (item.kind === "mcp") return `MCP: ${name}`;
  return ITEM_NAMES[item.kind] ?? (name || item.kind);
}

export const itemKey = (item: UsageItem) => `${item.kind} ${item.name ?? ""}`;

/** The colours of a kind, so that it looks the same in every session. Several of one kind take turns. */
const SHADES: Record<string, number[]> = {
  base: [0],
  tools: [1],
  added: [2],
  instructions: [0, 1],
  skills: [2],
  mcp: [3, 4, 5, 6],
  said: [0],
  attached: [1],
  answers: [0],
  thinking: [1],
  calls: [2],
  results: [3],
  result_images: [4],
};

export function itemShade(items: UsageItem[], item: UsageItem): number {
  const shades = SHADES[item.kind] ?? [6];
  const alike = items.filter((other) => other.kind === item.kind);
  return shades[Math.max(0, alike.findIndex((other) => other.name === item.name)) % shades.length];
}

const SHOWN_PARTS = 5;

/** The largest parts, and the others as one. */
export function shownParts(item: UsageItem): UsageItem[] {
  const parts = (item.parts ?? []).filter((part) => part.tokens > 0);
  if (parts.length <= SHOWN_PARTS + 1) return parts;
  const others = parts.slice(SHOWN_PARTS);
  return [
    ...parts.slice(0, SHOWN_PARTS),
    { kind: "others", name: `ほか ${others.length} 種類`, tokens: others.reduce((sum, part) => sum + part.tokens, 0) },
  ];
}
