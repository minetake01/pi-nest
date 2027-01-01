import { For, Show, createSignal, onSettled } from "solid-js";
import { Badge, Kv, Note, Quote, Section, TaskNote } from "../design/components";
import { Disclosure } from "../design/icons";
import { isSubscription } from "../activity";
import { dollars, duration } from "../format";
import { httpGet, type CanonicalEvent, type EventTarget } from "../hub";
import { scopeName } from "../MemoryPage";
import { createTask } from "../task";
import MemoryRunner from "./MemoryRunner";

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

/** How memories are made from what is said. The memories themselves have a page of their own. */
export default function Memory(props: {
  projectName: (projectId: string | null) => string;
  onOpenEvent: (target: EventTarget) => void;
  onOpenHub: (section: "models" | "subscriptions") => void;
}) {
  const [runs, setRuns] = createSignal<Run[] | null>(null);
  const task = createTask();
  const load = () => task.run(async () => setRuns((await httpGet<{ runs: Run[] }>("/api/memory-runs?limit=100")).runs));
  onSettled(() => void load());

  return (
    <>
      <MemoryRunner onFinished={() => void load()} onOpenHub={props.onOpenHub} />
      <TaskNote task={task} />
      <Show when={runs()}>
        {(shown) => (
          <>
            <Section label="整理の記録" count={shown().length} />
            <div class="list">
              <For each={shown()} keyed={(run) => run.run_id} fallback={<div class="list-empty dim">ありません</div>}>
                {(run) => <RunRow run={run()} scopeName={(scope) => scopeName(scope, props.projectName)} onOpenEvent={props.onOpenEvent} />}
              </For>
            </div>
          </>
        )}
      </Show>
    </>
  );
}
