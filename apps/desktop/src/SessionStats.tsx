import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Chart, { duration, type Series } from "./Chart";
import {
  currentQuota,
  firstTokenOf,
  isSubscription,
  remaining,
  slots,
  speedOf,
  summarize,
  type Activity,
  type Quota,
  type Summary,
} from "./activity";
import { Kv, Note } from "./design/components";
import { Icon, type IconName } from "./design/icons";
import { rpc } from "./hub";

/** How many parts of the running time a chart tells apart. */
const PARTS = 54;
/** An account is also used by other sessions and programs. */
const QUOTA_INTERVAL = 60_000;

const compact = (value: number) =>
  value >= 1_000_000 ? `${(value / 1_000_000).toFixed(1)}M` : value >= 1000 ? `${(value / 1000).toFixed(1)}k` : `${Math.round(value)}`;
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
    setProblem(key ? "" : "この会話の PC がオフラインです");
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
  const label = () => {
    if (problem()) return "残量 不明";
    if (quotas() === null) return "残量 …";
    const quota = current();
    if (!quota) return "残量 未使用";
    const left = remaining(quota, props.modelId);
    return left === null ? "残量 不明" : `残り ${percent(left)}`;
  };
  return (
    <Stat id="stat-quota" icon="card" label={label()} title="クォータの残量">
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
    </Stat>
  );
}

function CostStat(props: { summary: Summary }) {
  const cost = () => props.summary.cost;
  const label = () => {
    if (cost().calls > 0 && cost().unpriced === cost().calls) return "料金 不明";
    return `${dollars(cost().usd)}${cost().unpriced > 0 ? " + 不明分" : ""}`;
  };
  const course = () => {
    let spent = 0;
    return slots(props.summary, PARTS).map((calls) => {
      for (const call of calls) spent += call.cost ?? 0;
      return spent;
    });
  };
  return (
    <Stat id="stat-cost" icon="card" label={label()} title="API 料金" aside={label()}>
      <Show
        when={cost().usd > 0}
        fallback={<Note>{cost().calls > 0 ? "料金の分かる呼び出しがありません" : "API キーでの呼び出しはまだありません"}</Note>}
      >
        <Chart
          title="料金の累計"
          series={[{ name: "料金", tone: "main", shape: "line", values: course() }]}
          runTime={props.summary.runTime}
          changes={props.summary.changes}
          format={(value) => dollars(value)}
        />
        <ModelChanges summary={props.summary} />
      </Show>
      <Show when={cost().unpriced > 0}>
        <Note>価格が分からない呼び出しが {cost().unpriced} 回あり、合計に含まれていません</Note>
      </Show>
      <div class="dim">models.dev の価格表から計算した目安です</div>
    </Stat>
  );
}

/** The numbers of one session, and how they came about. */
export default function SessionStats(props: { activity: Activity[]; model: string; nodeId: string; online: boolean }) {
  const summary = createMemo(() => summarize(props.activity));
  const parts = createMemo(() => slots(summary(), PARTS));
  const each = (value: (calls: Summary["calls"]) => number | null) =>
    parts().map((calls) => (calls.length === 0 ? null : value(calls)));
  const mean = (value: (call: Summary["calls"][number]) => number) =>
    each((calls) => calls.reduce((total, call) => total + value(call), 0) / calls.length);
  const counts = () => `${summary().turns}ターン ${summary().calls.length}ステップ`;
  const total = () => summary().tokens.input + summary().tokens.output;
  const share = () => (summary().tokens.input > 0 ? Math.round((summary().tokens.cached / summary().tokens.input) * 100) : 0);
  const speeds = () => each(speedOf);
  const waits = () => each(firstTokenOf);
  const tokenSeries = createMemo<Series[]>(() => [
    { name: "キャッシュ", tone: "soft", shape: "area", values: mean((call) => call.cached) },
    { name: "キャッシュ以外", tone: "main", shape: "area", values: mean((call) => call.input - call.cached) },
    { name: "出力", tone: "third", shape: "line", own: true, values: mean((call) => call.output) },
  ]);
  /** Input as a whole beside its cached part, then what the model wrote. */
  const tokenReading = (at: number | null): string[] => {
    const [cached, uncached, output] = tokenSeries();
    const added = (index: number) => (cached.values[index] ?? 0) + (uncached.values[index] ?? 0);
    let input = 0;
    if (at === null) {
      cached.values.forEach((value, index) => {
        if (value !== null) input = Math.max(input, added(index));
      });
    } else {
      input = added(at);
    }
    const cache = at === null ? Math.max(...cached.values.map((value) => value ?? 0)) : (cached.values[at] ?? 0);
    const writing = at === null ? Math.max(...output.values.map((value) => value ?? 0)) : (output.values[at] ?? 0);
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
            { key: "平均初回トークン時間（TTFT）", value: summary().firstToken === null ? "—" : duration(summary().firstToken!) },
            { key: "毎秒トークン数（TPS）", value: summary().speed === null ? "—" : speed(summary().speed!) },
          ]}
        />
        <div class="dim">TTFT と TPS は、実行時間で直近 5 分間の平均です</div>
        <Show when={summary().calls.length > 0} fallback={<Note>計測した呼び出しがまだありません</Note>}>
          <Show when={speeds().some((value) => value !== null)}>
            <Chart
              title="速度"
              height={44}
              series={[{ name: "速度", tone: "main", shape: "line", values: speeds() }]}
              runTime={summary().runTime}
              changes={summary().changes}
              format={(value) => speed(value)}
            />
          </Show>
          <Show when={waits().some((value) => value !== null)}>
            <Chart
              title="TTFT"
              height={44}
              series={[{ name: "TTFT", tone: "third", shape: "line", values: waits() }]}
              runTime={summary().runTime}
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
            { key: "入力", value: tokens(summary().tokens.input) },
            { key: "うちキャッシュ", value: `${tokens(summary().tokens.cached)}（${share()}%）` },
            { key: "出力", value: tokens(summary().tokens.output) },
          ]}
        />
        <Show when={summary().calls.length > 0} fallback={<Note>計測した呼び出しがまだありません</Note>}>
          <Chart
            title="トークン数"
            height={64}
            series={tokenSeries()}
            readout={tokenReading}
            runTime={summary().runTime}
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
    </div>
  );
}
