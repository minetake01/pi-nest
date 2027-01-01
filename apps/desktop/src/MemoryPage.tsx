import { For, Show, createEffect, createMemo, createSignal, onSettled, untrack } from "solid-js";
import { ConfirmButton, Note, Quote, SearchField, Section, Select, TaskNote, TitleBar } from "./design/components";
import { Icon } from "./design/icons";
import { httpGet, type EventTarget } from "./hub";
import { MemoryRow, changeMemory, inUse, type Memory } from "./MemoryRow";
import { matcher } from "./search";
import { readSessionMemory } from "./SessionMemory";
import { createTask } from "./task";

type Source = { event_id: string; session_id: string | null; stated_at: string; quote: string };
type Kept = Memory & { sources: Source[]; time: string };
type Scope = {
  scope: string;
  units: { id: string; content: string; sources: Source[]; superseded_by: string | null; unit_time: string; edited_at?: string }[];
  tombstones: { id: string; content: string | null; retired_at: string }[];
};

const when = (ts: string) => new Date(ts).toLocaleString();
const day = (ts: string) => new Date(ts).toLocaleDateString([], { month: "numeric", day: "numeric" });

export const scopeName = (scope: string, projectName: (projectId: string | null) => string) =>
  scope === "global" ? "全プロジェクト共通" : projectName(scope.replace(/^project:/, ""));

export type MemoryView = ReturnType<typeof createMemoryView>;

/** What the page shows. It outlives the page, so that one comes back to the same place from a conversation. */
export function createMemoryView() {
  const [memories, setMemories] = createSignal<Kept[] | null>(null);
  const [query, setQuery] = createSignal("");
  /** Empty for all of them. */
  const [scope, setScope] = createSignal("");
  const [unused, setUnused] = createSignal(false);
  /** Only what had to do with this session. */
  const [session, setSession] = createSignal<{ id: string; title: string; memories: ReadonlySet<string> | null } | null>(null);
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set());
  const view = {
    memories,
    setMemories,
    query,
    setQuery,
    scope,
    setScope,
    unused,
    setUnused,
    session,
    setSession,
    open,
    toggle: (id: string) =>
      setOpen((current) => {
        const next = new Set(current);
        if (!next.delete(id)) next.add(id);
        return next;
      }),
    scrollTop: 0,
    /** The session that was opened from the page, which one comes back from. */
    leftFor: null as string | null,
    /** Begins anew. */
    show(scope: string, session: { id: string; title: string } | null) {
      setQuery("");
      setScope(scope);
      setSession(session && { ...session, memories: null });
      setOpen(new Set<string>());
      view.scrollTop = 0;
      view.leftFor = null;
    },
  };
  return view;
}

/** Everything that is remembered, to look through and put right. */
export default function MemoryPage(props: {
  view: MemoryView;
  /** Whether the Hub, which has the memories, can be reached. */
  hub: boolean;
  projectName: (projectId: string | null) => string;
  onOpenEvent: (target: EventTarget) => void;
}) {
  const view = untrack(() => props.view);
  const task = createTask();
  let scroller: HTMLDivElement | undefined;
  const read = async () => {
    const session = view.session();
    const [memory, used] = await Promise.all([
      httpGet<{ scopes: Scope[] }>("/api/memory"),
      session ? readSessionMemory(session.id) : null,
    ]);
    view.setMemories(
      memory.scopes.flatMap(({ scope, units, tombstones }) => [
        ...units.map((unit) => ({ ...unit, scope, deleted: false, time: unit.unit_time })),
        ...tombstones.map((gone) => ({ ...gone, scope, deleted: true, superseded_by: null, sources: [], time: gone.retired_at })),
      ]),
    );
    if (used) {
      const memories = new Set(used.units.map((unit) => unit.id));
      view.setSession((current) => (current?.id === session!.id ? { ...current, memories } : current));
    }
  };
  createEffect(
    () => props.hub,
    () => void task.run(read),
  );
  onSettled(() => {
    const at = view.scrollTop;
    requestAnimationFrame(() => scroller?.scrollTo({ top: at }));
  });

  const name = (scope: string) => scopeName(scope, props.projectName);
  const scopes = createMemo(() => {
    const all = (view.memories() ?? []).map((memory) => memory.scope);
    return [...new Set([...all, ...(view.scope() ? [view.scope()] : [])])];
  });
  const groups = createMemo(() => {
    const matches = matcher(view.query());
    const session = view.session();
    const shown = (view.memories() ?? []).filter(
      (memory) =>
        (view.unused() || inUse(memory)) &&
        // What is common to all projects counts in each of them.
        (!view.scope() || memory.scope === view.scope() || memory.scope === "global") &&
        (!session || session.memories?.has(memory.id)) &&
        matches(memory.content ?? ""),
    );
    return scopes()
      .map((scope) => ({
        scope,
        memories: shown.filter((memory) => memory.scope === scope).sort((a, b) => Date.parse(b.time) - Date.parse(a.time)),
      }))
      .filter((group) => group.memories.length > 0);
  });
  const loaded = () => view.memories() !== null && (!view.session() || view.session()!.memories !== null);

  return (
    <div
      class="scroll"
      ref={(element) => {
        scroller = element;
      }}
      onScroll={(e) => {
        // The event can come after the page is gone, which then stands at 0.
        if (e.currentTarget.isConnected) view.scrollTop = e.currentTarget.scrollTop;
      }}
    >
      <div class="lane memory-page">
        <div class="memory-filters">
          <SearchField value={view.query()} placeholder="記憶を検索" onInput={view.setQuery} />
          <Select
            label="プロジェクト"
            value={view.scope()}
            options={[{ value: "", label: "すべてのプロジェクト" }, ...scopes().map((scope) => ({ value: scope, label: name(scope) }))]}
            onChange={view.setScope}
          />
        </div>
        <Show when={view.session()}>
          {(session) => (
            <div class="memory-session">
              <span class="muted">次の会話で覚えたか、使われた記憶だけを表示しています:</span>
              <span class="memory-said">{session().title}</span>
              <button class="btn sm ghost" onClick={() => view.setSession(null)}>
                絞り込みを解除
              </button>
            </div>
          )}
        </Show>
        <label class="check">
          <input type="checkbox" checked={view.unused()} onChange={(e) => view.setUnused(e.currentTarget.checked)} />
          置き換えた記憶と忘れた記憶も表示する
        </label>
        <TaskNote task={task} />
        <Show when={loaded()}>
          <For
            each={groups()}
            keyed={(group) => group.scope}
            fallback={<Note>{view.query().trim() || view.session() ? "一致する記憶はありません" : "記憶はまだありません"}</Note>}
          >
            {(group) => (
              <>
                <Section label={name(group().scope)} count={group().memories.length} />
                <div class="list">
                  <For each={group().memories} keyed={(memory) => memory.id}>
                    {(memory) => (
                      <MemoryRow
                        memory={memory()}
                        open={view.open().has(memory().id)}
                        onToggle={() => view.toggle(memory().id)}
                        onChanged={read}
                        details={<Details memory={memory()} onOpenEvent={props.onOpenEvent} onErased={read} />}
                      >
                        <span class="dim memory-day">{day(memory().time)}</span>
                      </MemoryRow>
                    )}
                  </For>
                </div>
              </>
            )}
          </For>
        </Show>
      </div>
    </div>
  );
}

/** Where a memory comes from, and the way to be rid of it for good. */
function Details(props: { memory: Kept; onOpenEvent: (target: EventTarget) => void; onErased: () => Promise<unknown> }) {
  const task = createTask();
  return (
    <div class="memory-details">
      <Show when={props.memory.edited_at}>{(at) => <span class="dim">{when(at())} に編集。下は編集前の出典です。</span>}</Show>
      <For each={props.memory.sources}>
        {(source) => (
          <div class="source-row">
            <Quote source={when(source.stated_at)}>{source.quote}</Quote>
            <Show when={source.session_id}>
              {(sessionId) => (
                <button class="btn sm" onClick={() => props.onOpenEvent({ sessionId: sessionId(), eventId: source.event_id })}>
                  元の会話を開く
                </button>
              )}
            </Show>
          </div>
        )}
      </For>
      <TaskNote task={task} />
      <div class="memory-erase">
        <span class="dim">「完全に消去」は、変更の履歴と整理の記録からも消します。元の会話は残ります。</span>
        <ConfirmButton
          label="完全に消去"
          confirm="元に戻せません。消去する"
          disabled={task.busy()}
          onConfirm={() =>
            void task.run(async () => {
              await changeMemory("erase", props.memory);
              await props.onErased();
            })
          }
        />
      </div>
    </div>
  );
}

export function MemoryTitle(props: { onClose: () => void }) {
  return (
    <TitleBar
      title="記憶"
      actions={
        <button class="icon-btn" aria-label="記憶を閉じる" title="閉じる" onClick={() => props.onClose()}>
          <Icon name="close" />
        </button>
      }
    />
  );
}
