import { For, Show, createMemo, createSignal, onSettled } from "solid-js";
import { Badge, ConfirmButton, Kv, Note, Quote, SearchField, Section, TaskNote } from "../design/components";
import { Disclosure } from "../design/icons";
import { isSubscription } from "../activity";
import { dollars, duration } from "../format";
import { httpGet, rpc, type CanonicalEvent, type EventTarget } from "../hub";
import { createTask } from "../task";
import MemoryRunner from "./MemoryRunner";

type Source = { event_id: string; session_id: string | null; stated_at: string; quote: string };
type Unit = {
  id: string;
  content: string;
  sources: Source[];
  superseded_by: string | null;
  unit_time: string;
  edited_at?: string;
};
/** One deleted before the Hub kept deleted memories has no content and cannot return. */
type Deleted = { id: string; content: string | null; reason: string; retired_at: string };
type Scope = {
  scope: string;
  units: Unit[];
  tombstones: Deleted[];
};
type Run = {
  run_id: string;
  status: "completed" | "failed";
  event_count: number;
  session_count: number;
  started_at: string;
  finished_at: string;
  /** The cost is null, or missing in older runs, when it is not known. */
  turn?: { model: string; total_tokens: number; cost_usd?: number | null };
  left_out?: { event_id: string; reason: string }[];
  error?: string;
};
type Change = {
  scope: string;
  patch_id: string;
  ops: ({ op: "put"; unit: { content: string } } | { op: "retire"; id: string; reason: string })[];
};

const when = (ts: string) => new Date(ts).toLocaleString();

/** What a person does to one memory; the row that asks shows how it went. */
type Act = (operation: "edit" | "delete" | "restore" | "erase", id: string, content?: string) => Promise<void>;

function RunRow(props: { run: Run; scopeName: (scope: string) => string; onOpenEvent: (target: EventTarget) => void }) {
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
  const openMessage = (id: string) =>
    void task.run(async () => {
      const { event } = await httpGet<{ event: CanonicalEvent }>(`/api/events/${encodeURIComponent(id)}`);
      props.onOpenEvent({ sessionId: event.session_id, eventId: id });
    });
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
              { key: "所要", value: duration(Date.parse(props.run.finished_at) - Date.parse(props.run.started_at)) },
              { key: "セッション", value: `${props.run.session_count} 件` },
              ...(props.run.turn
                ? [
                    { key: "モデル", value: props.run.turn.model },
                    { key: "トークン", value: props.run.turn.total_tokens.toLocaleString() },
                    ...(isSubscription(props.run.turn.model)
                      ? []
                      : [{ key: "API 料金", value: props.run.turn.cost_usd == null ? "不明" : dollars(props.run.turn.cost_usd) }]),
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
          <For each={props.run.left_out ?? []}>
            {(left) => (
              <div class="source-row">
                <Quote source="記憶しなかった発言">{left.reason}</Quote>
                <button class="btn sm" disabled={task.busy()} onClick={() => openMessage(left.event_id)}>
                  元の会話を開く
                </button>
              </div>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

function EraseButton(props: { disabled: boolean; onConfirm: () => void }) {
  return <ConfirmButton label="完全に消去" confirm="元に戻せません。消去する" disabled={props.disabled} onConfirm={props.onConfirm} />;
}

const ERASE_HINT = "「完全に消去」は、変更の履歴と整理の記録からも消します。元の会話は残ります。";

function UnitRow(props: { unit: Unit; act: Act; onOpenEvent: (target: EventTarget) => void }) {
  const [open, setOpen] = createSignal(false);
  const [draft, setDraft] = createSignal<string | null>(null);
  const task = createTask();
  const act = (...change: Parameters<Act>) => void task.run(() => props.act(...change));
  const save = () =>
    void task.run(async () => {
      await props.act("edit", props.unit.id, draft()!.trim());
      setDraft(null);
    }, "保存しました");
  return (
    <div class="list-item">
      <button class="list-row row-btn" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
        <Disclosure />
        <span class="list-desc base">{props.unit.content}</span>
        <Show when={props.unit.edited_at}>
          <Badge>編集済み</Badge>
        </Show>
        <Show when={props.unit.superseded_by}>
          <Badge>置き換え済み</Badge>
        </Show>
      </button>
      <Show when={open()}>
        <div class="list-form">
          <Show when={draft() !== null}>
            <textarea
              class="textarea short prose"
              aria-label="記憶の内容"
              value={draft()!}
              onInput={(e) => setDraft(e.currentTarget.value)}
            />
            <div class="actions">
              <button class="btn sm ghost muted" onClick={() => setDraft(null)}>
                キャンセル
              </button>
              <button class="btn sm primary" disabled={task.busy() || !draft()!.trim()} onClick={save}>
                保存
              </button>
            </div>
          </Show>
          <Show when={draft() === null}>
            <div class="actions start">
              <Show when={!props.unit.superseded_by}>
                <button class="btn sm" disabled={task.busy()} onClick={() => setDraft(props.unit.content)}>
                  編集
                </button>
                <ConfirmButton label="削除" confirm="削除する" disabled={task.busy()} onConfirm={() => act("delete", props.unit.id)} />
              </Show>
              <EraseButton disabled={task.busy()} onConfirm={() => act("erase", props.unit.id)} />
            </div>
          </Show>
          <TaskNote task={task} />
          <span class="dim">
            {props.unit.edited_at ? `${when(props.unit.edited_at)} に編集。下は編集前の出典です。` : ""}
            {draft() === null ? ERASE_HINT : ""}
          </span>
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

function DeletedRow(props: { memory: Deleted; act: Act }) {
  const task = createTask();
  const act = (...change: Parameters<Act>) => void task.run(() => props.act(...change));
  return (
    <div class="list-item">
      <div class="list-row">
        <span class="list-desc">{props.memory.content ?? `${props.memory.id}: ${props.memory.reason}`}</span>
        <Badge>削除済み</Badge>
        <Show when={props.memory.content !== null}>
          <button class="btn sm" disabled={task.busy()} onClick={() => act("restore", props.memory.id)}>
            元に戻す
          </button>
        </Show>
        <EraseButton disabled={task.busy()} onConfirm={() => act("erase", props.memory.id)} />
      </div>
      <Show when={task.error()}>
        <div class="list-form">
          <TaskNote task={task} />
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
  const [unused, setUnused] = createSignal(false);
  const task = createTask();
  const read = async () => {
    const [memory, runResult] = await Promise.all([
      httpGet<{ scopes: Scope[] }>("/api/memory"),
      httpGet<{ runs: Run[] }>("/api/memory-runs?limit=100"),
    ]);
    setScopes(memory.scopes);
    setRuns(runResult.runs);
    setLoaded(true);
  };
  const load = () => task.run(read);
  const actIn =
    (scope: string): Act =>
    async (operation, id, content) => {
      await rpc(`memory.${operation}`, { scope, id, content });
      await read();
    };
  onSettled(() => void load());
  const scopeName = (scope: string) => (scope === "global" ? "全体" : props.projectName(scope.replace(/^project:/, "")));
  const shown = createMemo(() => {
    const needle = query().trim().toLowerCase();
    return scopes()
      .map((scope) => ({
        ...scope,
        units: scope.units.filter(
          (unit) => (unused() || !unit.superseded_by) && (!needle || unit.content.toLowerCase().includes(needle)),
        ),
        tombstones: unused() ? scope.tombstones.filter((memory) => !needle || memory.content?.toLowerCase().includes(needle)) : [],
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
        <label class="check">
          <input type="checkbox" checked={unused()} onChange={(e) => setUnused(e.currentTarget.checked)} />
          置き換えた記憶と削除した記憶も表示する
        </label>
        <For each={shown()} keyed={(scope) => scope.scope} fallback={<Note>{query().trim() ? "一致する記憶はありません" : "記憶はまだありません"}</Note>}>
          {(scope) => (
            <>
              <Section label={scopeName(scope().scope)} count={scope().units.filter((unit) => !unit.superseded_by).length} />
              <div class="list">
                <For each={scope().units} keyed={(unit) => unit.id}>{(unit) => <UnitRow unit={unit()} act={actIn(scope().scope)} onOpenEvent={props.onOpenEvent} />}</For>
                <For each={scope().tombstones} keyed={(memory) => memory.id}>{(memory) => <DeletedRow memory={memory()} act={actIn(scope().scope)} />}</For>
              </div>
            </>
          )}
        </For>
        <Section label="整理の記録" count={runs().length} />
        <div class="list">
          <For each={runs()} keyed={(run) => run.run_id} fallback={<div class="list-empty dim">ありません</div>}>
            {(run) => <RunRow run={run()} scopeName={scopeName} onOpenEvent={props.onOpenEvent} />}
          </For>
        </div>
      </Show>
    </>
  );
}
