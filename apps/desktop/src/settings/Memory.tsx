import { For, Show, createMemo, createSignal, onSettled } from "solid-js";
import { Badge, Kv, Note, Quote, SearchField, Section, TaskNote } from "../design/components";
import { Disclosure } from "../design/icons";
import { createTask, httpGet, type EventTarget } from "../hub";
import MemoryRunner from "./MemoryRunner";

type Source = { event_id: string; session_id: string | null; stated_at: string; quote: string };
type Unit = { id: string; content: string; sources: Source[]; superseded_by: string | null; unit_time: string };
type Scope = {
  scope: string;
  units: Unit[];
  tombstones: { id: string; reason: string; retired_at: string }[];
};
type Run = {
  run_id: string;
  status: "completed" | "failed";
  event_count: number;
  session_count: number;
  started_at: string;
  finished_at: string;
  turn?: { model: string; total_tokens: number };
  error?: string;
};
type Change = {
  scope: string;
  patch_id: string;
  ops: ({ op: "put"; unit: { content: string } } | { op: "retire"; id: string; reason: string })[];
};

const when = (ts: string) => new Date(ts).toLocaleString();

function RunRow(props: { run: Run; scopeName: (scope: string) => string }) {
  const [open, setOpen] = createSignal(false);
  const [changes, setChanges] = createSignal<Change[] | null>(null);
  const task = createTask();
  const toggle = () => {
    setOpen(!open());
    if (!changes()) {
      void task.run(async () => {
        const result = await httpGet<{ changes: Change[] }>(`/api/memory-runs/${encodeURIComponent(props.run.run_id)}/changes`);
        setChanges(result.changes);
      });
    }
  };
  return (
    <div class="list-item">
      <button class="list-row row-btn" aria-expanded={open() ? "true" : "false"} onClick={toggle}>
        <Disclosure />
        <span class="list-desc base">{when(props.run.started_at)}</span>
        <span class="dim">発言 {props.run.event_count} 件</span>
        <Badge tone={props.run.status === "failed" ? "error" : "ok"}>{props.run.status === "failed" ? "失敗" : "完了"}</Badge>
      </button>
      <Show when={open()}>
        <div class="list-form">
          <Kv
            rows={[
              { key: "所要", value: `${((Date.parse(props.run.finished_at) - Date.parse(props.run.started_at)) / 1000).toFixed(1)} 秒` },
              { key: "セッション", value: `${props.run.session_count} 件` },
              ...(props.run.turn
                ? [
                    { key: "モデル", value: props.run.turn.model },
                    { key: "トークン", value: props.run.turn.total_tokens.toLocaleString() },
                  ]
                : []),
            ]}
          />
          <Show when={props.run.error}>
            <Note tone="error">{props.run.error}</Note>
          </Show>
          <TaskNote task={task} />
          <For each={changes() ?? []} fallback={<Show when={changes()}><Note>記憶の変更はありませんでした</Note></Show>}>
            {(change) => (
              <For each={change.ops}>
                {(op) => (
                  <Quote source={`${props.scopeName(change.scope)} · ${op.op === "put" ? "追加・更新" : "廃止"}`}>
                    {op.op === "put" ? op.unit.content : `${op.id}: ${op.reason}`}
                  </Quote>
                )}
              </For>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

function UnitRow(props: { unit: Unit; onOpenEvent: (target: EventTarget) => void }) {
  const [open, setOpen] = createSignal(false);
  return (
    <div class="list-item">
      <button class="list-row row-btn" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
        <Disclosure />
        <span class="list-desc base">{props.unit.content}</span>
        <Show when={props.unit.superseded_by}>
          <Badge>置き換え済み</Badge>
        </Show>
      </button>
      <Show when={open()}>
        <div class="list-form">
          <span class="dim mono">{props.unit.id}</span>
          <For each={props.unit.sources}>
            {(source) => (
              <div class="source-row">
                <Quote source={when(source.stated_at)}>{source.quote}</Quote>
                <Show when={source.session_id}>
                  <button
                    class="btn sm"
                    onClick={() => props.onOpenEvent({ sessionId: source.session_id!, eventId: source.event_id })}
                  >
                    元の会話を開く
                  </button>
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

export default function Memory(props: {
  projectName: (projectId: string | null) => string;
  onOpenEvent: (target: EventTarget) => void;
  onOpenHub: (section: "models" | "subscriptions") => void;
}) {
  const [scopes, setScopes] = createSignal<Scope[]>([]);
  const [runs, setRuns] = createSignal<Run[]>([]);
  const [loaded, setLoaded] = createSignal(false);
  const [query, setQuery] = createSignal("");
  const task = createTask();
  const load = () =>
    task.run(async () => {
      const [memory, runResult] = await Promise.all([
        httpGet<{ scopes: Scope[] }>("/api/memory"),
        httpGet<{ runs: Run[] }>("/api/memory-runs?limit=100"),
      ]);
      setScopes(memory.scopes);
      setRuns(runResult.runs);
      setLoaded(true);
    });
  onSettled(() => void load());
  const scopeName = (scope: string) => (scope === "global" ? "全体" : props.projectName(scope.replace(/^project:/, "")));
  const shown = createMemo(() => {
    const needle = query().trim().toLowerCase();
    return scopes()
      .map((scope) => ({
        ...scope,
        units: scope.units.filter((unit) => !needle || unit.content.toLowerCase().includes(needle)),
        tombstones: needle ? [] : scope.tombstones,
      }))
      .filter((scope) => scope.units.length > 0 || scope.tombstones.length > 0);
  });

  return (
    <>
      <MemoryRunner onFinished={() => void load()} onOpenHub={props.onOpenHub} />
      <TaskNote task={task} />
      <Show when={loaded()}>
        <Section label="いまの記憶" />
        <SearchField value={query()} placeholder="記憶を絞り込む" onInput={setQuery} />
        <For each={shown()} keyed={(scope) => scope.scope} fallback={<Note>{query().trim() ? "一致する記憶はありません" : "記憶はまだありません"}</Note>}>
          {(scope) => (
            <>
              <Section label={scopeName(scope().scope)} count={scope().units.length} />
              <div class="list">
                <For each={scope().units} keyed={(unit) => unit.id}>{(unit) => <UnitRow unit={unit()} onOpenEvent={props.onOpenEvent} />}</For>
                <For each={scope().tombstones}>
                  {(tombstone) => (
                    <div class="list-row">
                      <span class="list-desc">
                        {tombstone.id}: {tombstone.reason}
                      </span>
                      <Badge>廃止</Badge>
                    </div>
                  )}
                </For>
              </div>
            </>
          )}
        </For>
        <Section label="整理の記録" count={runs().length} />
        <div class="list">
          <For each={runs()} keyed={(run) => run.run_id} fallback={<div class="list-empty dim">ありません</div>}>
            {(run) => <RunRow run={run()} scopeName={scopeName} />}
          </For>
        </div>
      </Show>
    </>
  );
}
