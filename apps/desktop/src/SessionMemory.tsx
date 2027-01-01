import { For, Show, createEffect, createMemo, createSignal, untrack } from "solid-js";
import { Note, TaskNote } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { httpGet } from "./hub";
import { MemoryRow, inUse, type Memory } from "./MemoryRow";
import { createTask } from "./task";

/** What a message of the user had to do with memory; the memories are named by id. */
type Message = {
  event_id: string;
  ts: string;
  text: string;
  /** Whether the Memory Runner has worked through it. */
  done: boolean;
  left_out: string[];
  learned: string[];
  given: string[];
  looked_up: string[];
};

export type SessionMemoryView = {
  runner_enabled: boolean;
  messages: Message[];
  units: (Memory & { replaces: string[] })[];
};

export const readSessionMemory = (sessionId: string) =>
  httpGet<SessionMemoryView>(`/api/memory/sessions/${encodeURIComponent(sessionId)}`);

/** How often to look whether the Memory Runner got to what still waits for it. */
const WAITING_MS = 10_000;

const timeOf = (ts: string) => new Date(ts).toLocaleString([], { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });

/** What was remembered from the open session, and which memories its agent got, message by message. */
export default function SessionMemory(props: {
  sessionId: string;
  /** Nothing said in it becomes a memory. */
  noMemory: boolean;
  /** Changes when something happened that the page shows, or the Hub came back. */
  progress: string;
  onOpenMessage: (eventId: string) => void;
  onOpenAll: () => void;
}) {
  const [view, setView] = createSignal<SessionMemoryView | null>(null);
  const [lookedOpen, setLookedOpen] = createSignal<ReadonlySet<string>>(new Set());
  const task = createTask();
  const sessionId = untrack(() => props.sessionId);
  let latest = 0;
  const read = async () => {
    const reading = ++latest;
    const result = await readSessionMemory(sessionId);
    if (reading === latest) setView(result);
  };
  createEffect(
    () => props.progress,
    () => void task.run(read),
  );
  const waiting = createMemo(() => !props.noMemory && view()?.runner_enabled === true && view()!.messages.some((message) => !message.done));
  createEffect(waiting, (waits) => {
    if (!waits) return;
    // A failure shows when the page is read for another reason.
    const timer = setInterval(() => void read().catch(() => undefined), WAITING_MS);
    return () => clearInterval(timer);
  });

  const units = createMemo(() => new Map((view()?.units ?? []).map((unit) => [unit.id, unit])));
  const count = (pick: (message: Message) => string[]) => new Set((view()?.messages ?? []).flatMap(pick)).size;
  const learnedCount = () =>
    (view()?.messages ?? []).flatMap((message) => message.learned).filter((id) => inUse(units().get(id)!)).length;
  /** In a session that is not remembered, only what its agent got is of interest. */
  const messages = () =>
    (view()?.messages ?? []).filter((message) => !props.noMemory || message.given.length > 0 || message.looked_up.length > 0);
  /** Why nothing was learned from a message; each line on its own. */
  const nothing = (message: Message): string[] => {
    if (props.noMemory) return [];
    if (!message.done) return [view()!.runner_enabled ? "まだ整理していません" : "自動の整理がオフのため、整理していません"];
    if (message.left_out.length > 0) return message.left_out;
    return message.learned.length > 0 ? [] : ["新しく覚えたことはありません"];
  };
  const toggleLooked = (id: string) =>
    setLookedOpen((current) => {
      const next = new Set(current);
      if (!next.delete(id)) next.add(id);
      return next;
    });

  const learned = createMemo(() => new Set((view()?.messages ?? []).flatMap((message) => message.learned)));
  /** What a memory took the place of, unless that stands on this page itself. */
  const replaced = (unit: { replaces: string[] }) =>
    unit.replaces.filter((id) => !learned().has(id)).map((id) => units().get(id)?.content).filter((content) => content != null);

  const row = (id: string, label: string, monitor = false) => (
    <Show
      when={units().get(id)}
      fallback={
        <div class="memory-row unused">
          <span class={`memory-label${monitor ? " monitor" : ""}`}>{label}</span>
          <div class="memory-body">消去された記憶</div>
        </div>
      }
    >
      {(unit) => (
        <MemoryRow memory={unit()} label={label} monitor={monitor} onChanged={read}>
          <For each={replaced(unit())}>{(content) => <span class="dim">置き換え前: {content}</span>}</For>
        </MemoryRow>
      )}
    </Show>
  );

  return (
    <div class="lane">
      <TaskNote task={task} />
      <Show when={view()}>
        <div class="memory-summary">
          <span>
            この会話で{props.noMemory ? "" : ` 覚えた ${learnedCount()} ·`} 監視が伝達 {count((message) => message.given)} · エージェントが調べた{" "}
            {count((message) => message.looked_up)}
          </span>
          <button class="btn sm ghost" onClick={() => props.onOpenAll()}>
            記憶画面で開く
            <Icon name="arrow-right" size={14} />
          </button>
        </div>
        <Show when={props.noMemory}>
          <Note>この会話は、記憶に残さない設定で始めました。</Note>
        </Show>
        <For
          each={messages()}
          keyed={(message) => message.event_id}
          fallback={<Note>{props.noMemory ? "使われた記憶はありません" : "まだ発言がありません"}</Note>}
        >
          {(message) => (
            <section class="memory-message">
              <header>
                <span class="memory-said">{message().text.trim() || "（画像のみ）"}</span>
                <span class="dim">{timeOf(message().ts)}</span>
                <button class="btn sm ghost muted" onClick={() => props.onOpenMessage(message().event_id)}>
                  会話で見る
                </button>
              </header>
              <div class="list">
                <For each={message().learned}>{(id, index) => row(id, index() === 0 ? "覚えた" : "")}</For>
                <For each={nothing(message())}>
                  {(reason) => (
                    <div class="memory-row unused">
                      <span class="memory-label">{message().done ? "覚えず" : "整理待ち"}</span>
                      <div class="memory-body">{reason}</div>
                    </div>
                  )}
                </For>
                <For each={message().given}>{(id, index) => row(id, index() === 0 ? "監視が伝達" : "", true)}</For>
                <Show when={message().looked_up.length > 0}>
                  <button
                    class="memory-row row-btn"
                    aria-expanded={lookedOpen().has(message().event_id) ? "true" : "false"}
                    onClick={() => toggleLooked(message().event_id)}
                  >
                    <span class="memory-label">調べた</span>
                    <span class="memory-body">エージェントが検索して読んだ記憶 {message().looked_up.length} 件</span>
                    <Disclosure />
                  </button>
                  <Show when={lookedOpen().has(message().event_id)}>
                    <For each={message().looked_up}>{(id) => row(id, "")}</For>
                  </Show>
                </Show>
              </div>
            </section>
          )}
        </For>
      </Show>
    </div>
  );
}
