import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Chart, { duration, type Series } from "./Chart";
import ContextStat from "./ContextStat";
import {
  currentQuota,
  firstTokenOf,
  isSubscription,
  remaining,
  speedOf,
  summarize,
  totalOf,
  type Activity,
  type Cost,
  type Quota,
  type Summary,
} from "./activity";
import { Kv, Note } from "./design/components";
import { Icon, type IconName } from "./design/icons";
import { rpc } from "./hub";

/** An account is also used by other sessions and programs. */
const QUOTA_INTERVAL = 60_000;

const compact = (value: number) =>
  value >= 1_000_000 ? `${(value / 1_000_000).toFixed(1)}M` : value >= 1000 ? `${(value / 1000).toFixed(1)}k` : value.toFixed(1);
const tokens = (value: number) => `${compact(value)} tok`;
const speed = (value: number) => `${value < 10 ? value.toFixed(1) : Math.round(value)} tok/s`;
/** A single call often costs less than a cent. */
const dollars = (value: number) => `$${value.toFixed(value > 0 && value < 0.1 ? 4 : 2)}`;
const percent = (value: number) => `${Math.floor(value)}%`;
/** "direct:openai:gpt-5" and "direct:openai/gpt-5" both name the model last. */
const modelName = (reference: string) => reference.replace(/^[^:]+:[^:/]+[:/]/, "");

/** A fact under the composer that opens what is behind it. */
function Stat(props: { id: string; icon: IconName; label: string; title: string; aside?: string; children: JSX.Element }) {
  return (
    <>
      <button class="stat" popovertarget={props.id} title={props.title}>
        <Icon name={props.icon} size={14} />
        {props.label}
      </button>
      <section id={props.id} class="stat-panel" popover="auto" aria-label={props.title}>
        <header>
          <Icon name={props.icon} />
          <span>{props.title}</span>
          <span class="aside">{props.aside}</span>
        </header>
        {props.children}
      </section>
    </>
  );
}

/** Marks where the model changed, over the charts of the session. */
function ModelChanges(props: { summary: Summary }) {
  return (
    <Show when={props.summary.changes.length > 0}>
      <div class="changes">
        <i />
        <span>
          モデルを変更:{" "}
          {[props.summary.calls[0].model, ...props.summary.changes.map((change) => change.model)].map(modelName).join(" → ")}
        </span>
      </div>
    </Show>
  );
}

function windowName(window: Quota["windows"][number]): string {
  const hours = window.seconds / 3600;
  const span =
    hours === 0 ? "上限" : hours === 168 ? "週間" : hours % 24 === 0 ? `${hours / 24}日間` : `${Math.round(hours * 10) / 10}時間`;
  return window.scope ? `${span}（${window.scope}）` : span;
}

const resetTime = (value: string) =>
  new Date(value).toLocaleString("ja-JP", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });

function Gauges(props: { quota: Quota }) {
  return (
    <Show when={!props.quota.problem} fallback={<Note>残量を取得できません: {props.quota.problem}</Note>}>
      <For each={props.quota.windows} fallback={<Note>このアカウントには残量の情報がありません</Note>}>
        {(window) => {
          const left = Math.min(100, Math.max(0, 100 - window.used_percent));
          return (
            <div class="gauge">
              <div class="gauge-text">
                <span>{windowName(window)}</span>
                <span class="dim">{window.resets_at ? `${resetTime(window.resets_at)} に回復` : ""}</span>
                <span class="left">残り {percent(left)}</span>
              </div>
              <div class="track">
                <div class={`fill${left < 10 ? " low" : left < 30 ? " warn" : ""}`} style={{ width: `${left}%` }} />
              </div>
            </div>
          );
        }}
      </For>
    </Show>
  );
}

/** What is left of a subscription, and what the calls beside the conversation cost, if there are any. */
function QuotaStat(props: { summary: Summary; nodeId: string; online: boolean; modelId: string }) {
  const [quotas, setQuotas] = createSignal<Quota[] | null>(null);
  const [problem, setProblem] = createSignal("");
  const target = () => (props.online ? `${props.nodeId}\n${props.modelId}` : "");

  async function read(key: string) {
    const [nodeId, model] = key.split("\n");
    try {
      const result = await rpc<{ quotas: Quota[] }>("nodes.sidecar_quotas", { node_id: nodeId, model });
      if (target() !== key) return;
      setQuotas(result.quotas);
      setProblem("");
    } catch (cause) {
      if (target() !== key) return;
      setQuotas(null);
      setProblem(cause instanceof Error ? cause.message : String(cause));
    }
  }
  createEffect(target, (key) => {
    setQuotas(null);
    setProblem(key ? "" : "この会話のノードがオフラインです");
    if (!key) return;
    const timer = setInterval(() => void read(key), QUOTA_INTERVAL);
    return () => clearInterval(timer);
  });
  // The first reading, and one after every call.
  createEffect(
    () => [target(), props.summary.calls.length] as const,
    ([key]) => {
      if (key) void read(key);
    },
  );

  const current = () => currentQuota(quotas() ?? [], props.summary.calls);
  const others = () => (quotas() ?? []).filter((quota) => quota !== current());
  const charged = () => props.summary.side.some((part) => part.cost.calls > 0);
  const left = () => {
    if (problem()) return "残量 不明";
    if (quotas() === null) return "残量 …";
    const quota = current();
    if (!quota) return "残量 未使用";
    const share = remaining(quota, props.modelId);
    return share === null ? "残量 不明" : `残り ${percent(share)}`;
  };
  return (
    <Stat
      id="stat-quota"
      icon="card"
      label={charged() ? `${left()} · ${totalLabel(props.summary)}` : left()}
      title={charged() ? "クォータの残量と API 料金" : "クォータの残量"}
    >
      <Show when={problem()}>
        <Note>残量を取得できません: {problem()}</Note>
      </Show>
      <Show when={current()}>
        {(quota) => (
          <div class="account">
            <div class="account-name">
              <span>{quota().name}</span>
              <span class="dim">この会話で使用中</span>
            </div>
            <Gauges quota={quota()} />
          </div>
        )}
      </Show>
      <Show when={quotas() !== null && !current()}>
        <Note>{others().length > 0 ? "使うアカウントは、次に送信したときに決まります" : "このモデルを使えるアカウントがありません"}</Note>
      </Show>
      <Show when={others().length > 0}>
        <div class="others">
          <For each={others()}>
            {(quota) => {
              const left = remaining(quota, props.modelId);
              return (
                <details class="account">
                  <summary>
                    <span>{quota.name}</span>
                    <span class="dim">{left === null ? "不明" : `残り ${percent(left)}`}</span>
                  </summary>
                  <Gauges quota={quota} />
                </details>
              );
            }}
          </For>
        </div>
      </Show>
      <Show when={charged()}>
        <div class="charges">
          <div class="account-name">
            <span>API 料金</span>
            <span>{totalLabel(props.summary)}</span>
          </div>
          <CostDetails summary={props.summary} />
        </div>
      </Show>
    </Stat>
  );
}

const SIDE_NAMES: Record<string, string> = { session_monitor: "Session Monitor", approval: "承認の判断" };

const allUnknown = (cost: Cost) => cost.calls > 0 && cost.unpriced === cost.calls;

const costLabel = (cost: Cost) =>
  allUnknown(cost) ? "不明" : `${dollars(cost.usd)}${cost.unpriced > 0 ? " + 不明分" : ""}`;

const totalCost = (summary: Summary) => totalOf([summary.cost, ...summary.side.map((part) => part.cost)]);

const totalLabel = (summary: Summary) => {
  const total = totalCost(summary);
  return allUnknown(total) ? "料金 不明" : costLabel(total);
};

function CostDetails(props: { summary: Summary }) {
  const total = () => totalCost(props.summary);
  const side = () => props.summary.side.filter((part) => part.cost.calls > 0);
  const course = () => {
    let spent = 0;
    return props.summary.calls.map((call) => {
      spent += call.cost ?? 0;
      return spent;
    });
  };
  return (
    <>
      <Show when={side().length > 0}>
        <Kv
          rows={[
            { key: "会話", value: costLabel(props.summary.cost) },
            ...side().map((part) => ({ key: SIDE_NAMES[part.purpose] ?? part.purpose, value: costLabel(part.cost) })),
          ]}
        />
      </Show>
      <Show when={props.summary.cost.usd > 0}>
        <Chart
          title="会話の料金の累計"
          series={[{ name: "料金", tone: "main", shape: "line", values: course() }]}
          changes={props.summary.changes}
          format={(value) => dollars(value)}
        />
        <ModelChanges summary={props.summary} />
      </Show>
      <Show when={total().usd === 0}>
        <Note>{total().calls > 0 ? "料金の分かる呼び出しがありません" : "API キーでの呼び出しはまだありません"}</Note>
      </Show>
      <Show when={total().unpriced > 0}>
        <Note>料金が分からない呼び出しが {total().unpriced} 回あり、合計に含まれていません</Note>
      </Show>
      <div class="dim">models.dev の価格表から計算した目安です</div>
    </>
  );
}

function CostStat(props: { summary: Summary }) {
  const label = () => totalLabel(props.summary);
  return (
    <Stat id="stat-cost" icon="card" label={label()} title="API 料金" aside={label()}>
      <CostDetails summary={props.summary} />
    </Stat>
  );
}

/** The numbers of one session, and how they came about. */
export default function SessionStats(props: {
  sessionId: string;
  activity: Activity[];
  model: string;
  nodeId: string;
  online: boolean;
  /** Changes whenever the context or the model may have. */
  progress: string;
}) {
  const summary = createMemo(() => summarize(props.activity));
  const each = (value: (call: Summary["calls"][number]) => number | null) => summary().calls.map(value);
  const counts = () => `${summary().turns}ターン ${summary().calls.length}ステップ`;
  const total = () => summary().tokens.input + summary().tokens.output;
  const share = () => (summary().tokens.input > 0 ? Math.round((summary().tokens.cached / summary().tokens.input) * 100) : 0);
  const speeds = () => each((call) => speedOf([call]));
  const waits = () => each((call) => firstTokenOf([call]));
  const tokenSeries = createMemo<Series[]>(() => [
    { name: "キャッシュ", tone: "soft", shape: "area", values: each((call) => call.cached) },
    { name: "キャッシュ以外", tone: "main", shape: "area", values: each((call) => call.input - call.cached) },
    { name: "出力", tone: "third", shape: "line", own: true, values: each((call) => call.output) },
  ]);
  /** Input as a whole beside its cached part, then what the model wrote. */
  const tokenReading = (step: number | null): string[] => {
    const [cached, uncached, output] = tokenSeries();
    const added = (index: number) => (cached.values[index] ?? 0) + (uncached.values[index] ?? 0);
    let input = 0;
    if (step === null) {
      cached.values.forEach((value, index) => {
        if (value !== null) input = Math.max(input, added(index));
      });
    } else {
      input = added(step);
    }
    const cache = step === null ? Math.max(...cached.values.map((value) => value ?? 0)) : (cached.values[step] ?? 0);
    const writing = step === null ? Math.max(...output.values.map((value) => value ?? 0)) : (output.values[step] ?? 0);
    return [`入力 ${compact(input)} / キャッシュ ${compact(cache)}`, `出力 ${compact(writing)}`];
  };
  return (
    <div class="under">
      <Stat
        id="stat-speed"
        icon="gauge"
        label={summary().speed === null ? counts() : `${counts()} · ${speed(summary().speed!)}`}
        title="セッション統計"
        aside={counts()}
      >
        <Kv
          rows={[
            { key: "LLM時間", value: duration(summary().modelTime) },
            { key: "ツール時間", value: duration(summary().toolTime) },
            { key: "初回応答時間", value: summary().firstToken === null ? "—" : duration(summary().firstToken!) },
            { key: "出力速度", value: summary().speed === null ? "—" : speed(summary().speed!) },
          ]}
        />
        <div class="dim">初回応答時間と出力速度は実行時間で直近5分の平均です</div>
        <Show when={summary().calls.length > 0} fallback={<Note>計測した呼び出しがまだありません</Note>}>
          <Show when={speeds().some((value) => value !== null)}>
            <Chart
              title="出力速度"
              height={36}
              series={[{ name: "出力速度", tone: "main", shape: "line", values: speeds() }]}
              changes={summary().changes}
              format={(value) => speed(value)}
            />
          </Show>
          <Show when={waits().some((value) => value !== null)}>
            <Chart
              title="初回応答時間"
              height={36}
              series={[{ name: "初回応答時間", tone: "third", shape: "line", values: waits() }]}
              changes={summary().changes}
              format={(value) => duration(value)}
            />
          </Show>
          <ModelChanges summary={summary()} />
        </Show>
      </Stat>
      <Stat
        id="stat-tokens"
        icon="memory"
        label={`${tokens(total())} · キャッシュ ${share()}%`}
        title="トークン使用量"
        aside={tokens(total())}
      >
        <Kv
          rows={[
            { key: "入力(キャッシュ率)", value: `${tokens(summary().tokens.input)} (${share()}%)` },
            { key: "出力", value: tokens(summary().tokens.output) },
          ]}
        />
        <Show when={summary().calls.length > 0} fallback={<Note>計測した呼び出しがまだありません</Note>}>
          <Chart
            title="トークン数"
            height={64}
            series={tokenSeries()}
            readout={tokenReading}
            changes={summary().changes}
            format={compact}
          />
          <ModelChanges summary={summary()} />
        </Show>
      </Stat>
      <Show when={props.model}>
        <Show when={isSubscription(props.model)} fallback={<CostStat summary={summary()} />}>
          <QuotaStat summary={summary()} nodeId={props.nodeId} online={props.online} modelId={modelName(props.model)} />
        </Show>
      </Show>
      <ContextStat sessionId={props.sessionId} online={props.online} progress={props.progress} />
    </div>
  );
}
