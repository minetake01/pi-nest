import { For, Match, Show, Switch, createMemo, createSignal } from "solid-js";
import { Badge, Spinner } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import type { CanonicalEvent, StoredImage } from "./hub";
import Markdown from "./Markdown";
import Thumbnail from "./Thumbnail";

/** A tool call and the result that answers it, read as one line. */
type ToolItem = { kind: "tool"; id: string; call: CanonicalEvent; result?: CanonicalEvent };
/** Which rows the user opened; it outlives a row rebuilt by a late result. */
type Opened = { has: (id: string) => boolean; set: (id: string, open: boolean) => void };

type Item = { kind: "event"; id: string; event: CanonicalEvent } | ToolItem;

const toolItem = (item: Item) => (item.kind === "tool" ? item : null);

function items(events: CanonicalEvent[]): Item[] {
  const out: Item[] = [];
  const calls = new Map<string, ToolItem>();
  for (const event of events) {
    if (event.kind === "tool_call") {
      const item: ToolItem = { kind: "tool", id: event.event_id, call: event };
      calls.set(event.payload.tool_call_id, item);
      out.push(item);
    } else if (event.kind === "tool_result" && calls.has(event.payload.tool_call_id)) {
      calls.get(event.payload.tool_call_id)!.result = event;
    } else {
      out.push({ kind: "event", id: event.event_id, event });
    }
  }
  return out;
}

/** "0.8s" — tenths under a minute, where calls live. */
function callDuration(from: string, to: string): string {
  const seconds = Math.max(0, (Date.parse(to) - Date.parse(from)) / 1000);
  if (seconds < 60) return `${seconds.toFixed(1)}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m${String(Math.floor(seconds % 60)).padStart(2, "0")}s`;
  return `${Math.floor(seconds / 3600)}h${String(Math.floor((seconds % 3600) / 60)).padStart(2, "0")}m`;
}

/** What a call was about, in the words its input already has. */
function toolSummary(payload: Record<string, any>): string {
  if (payload.title && payload.title !== payload.name) return String(payload.title);
  const input = payload.input;
  if (input && typeof input === "object") {
    for (const key of ["command", "path", "file_path", "pattern", "query", "url"]) {
      if (typeof input[key] === "string") return input[key];
    }
    return JSON.stringify(input);
  }
  return input === undefined ? "" : String(input);
}

function ToolLine(props: { item: ToolItem; opened: Opened }) {
  const open = () => props.opened.has(props.item.id);
  const setOpen = (value: boolean) => props.opened.set(props.item.id, value);
  const failed = () => props.item.result?.payload.status === "failed";
  const cancelled = () => props.item.result?.payload.status === "cancelled";
  return (
    <div class="tool">
      <button class={`tool-line${failed() ? " failed" : ""}`} aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
        <Disclosure />
        <span class="tool-name">{props.item.call.payload.name ?? "tool"}</span>
        <span class="tool-summary">{toolSummary(props.item.call.payload)}</span>
        <Show when={props.item.result} fallback={<Spinner />}>
          <span class="dim">{callDuration(props.item.call.ts, props.item.result!.ts)}</span>
        </Show>
        <Show when={failed()}>
          <Badge tone="error">失敗</Badge>
        </Show>
        <Show when={cancelled()}>
          <Badge>中断</Badge>
        </Show>
      </button>
      <Show when={open()}>
        <pre class="tool-detail">{JSON.stringify(props.item.call.payload.input ?? {}, null, 2)}</pre>
        <Show when={props.item.result?.payload.text}>
          <pre class={`tool-detail output${failed() ? " failed" : ""}`}>{props.item.result!.payload.text}</pre>
        </Show>
        <Show when={(props.item.result?.payload.images ?? []).length > 0}>
          <div class="attachments tool-images">
            <For each={props.item.result!.payload.images}>{(image: StoredImage) => <Thumbnail image={image} />}</For>
          </div>
        </Show>
      </Show>
    </div>
  );
}

/** The end of a command that had moved to the background. */
function JobLine(props: { event: CanonicalEvent; opened: Opened }) {
  const open = () => props.opened.has(props.event.event_id);
  const p = () => props.event.payload;
  const failed = () => p().status === "failed";
  return (
    <div class="tool">
      <button
        class={`tool-line${failed() ? " failed" : ""}`}
        aria-expanded={open() ? "true" : "false"}
        onClick={() => props.opened.set(props.event.event_id, !open())}
      >
        <Disclosure />
        <span class="tool-name">{p().job_id} 終了</span>
        <span class="tool-summary">{p().command}</span>
        <Show when={failed()}>
          <Badge tone="error">失敗</Badge>
        </Show>
        <Show when={p().status === "stopped"}>
          <Badge>停止</Badge>
        </Show>
      </button>
      <Show when={open()}>
        <pre class="tool-detail output">{p().text}</pre>
      </Show>
    </div>
  );
}

function Thought(props: { event: CanonicalEvent; opened: Opened }) {
  const open = () => props.opened.has(props.event.event_id);
  const setOpen = (value: boolean) => props.opened.set(props.event.event_id, value);
  const text = () => String(props.event.payload.text ?? "");
  return (
    <div class="thought">
      <button class="thought-head" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
        <Disclosure />
        <span>思考 · {text().length} 文字</span>
      </button>
      <Show when={open()}>
        <div class="thought-body">{text()}</div>
      </Show>
    </div>
  );
}

function EventRow(props: { event: CanonicalEvent; opened: Opened; onOpenUrl: (url: string) => void }) {
  const p = () => props.event.payload;
  return (
    <Switch fallback={<div class="system-line">{String(p().text ?? props.event.kind)}</div>}>
      <Match when={props.event.kind === "job_ended"}>
        <JobLine event={props.event} opened={props.opened} />
      </Match>
      <Match when={props.event.kind === "user_message"}>
        <div class="user-row">
          <div class="user-bubble">
            {p().text}
            <Show when={(p().attachments ?? []).length > 0}>
              <div class="attachments">
                <For each={p().attachments}>{(image: StoredImage) => <Thumbnail image={image} />}</For>
              </div>
            </Show>
          </div>
        </div>
      </Match>
      <Match when={props.event.kind === "assistant_message"}>
        <div class="assistant">
          <Markdown text={p().text} images={p().images ?? []} onOpenUrl={props.onOpenUrl} />
        </div>
      </Match>
      <Match when={props.event.kind === "thought"}>
        <Thought event={props.event} opened={props.opened} />
      </Match>
      <Match when={props.event.kind === "tool_result"}>
        <div class="system-line">
          {p().name ?? "tool"} <Icon name="arrow-right" size={14} /> {String(p().text ?? "").slice(0, 400)}
        </div>
      </Match>
      <Match when={props.event.kind === "permission" && p().decision !== "allow"}>
        {/* A refused call never ran: the reason sits on a red card. */}
        <div class="guard-note">
          <span class="who guard">guard</span>
          <span>
            <span class="mono">{p().command ?? p().tool_name}</span> は{p().decision === "reject" ? "拒否" : "取消"}されました
            {p().reason ? `（${p().reason}）` : ""}
            <span class="dim"> · {p().decided_by === "user" ? "ユーザー" : "ゲート"}</span>
          </span>
        </div>
      </Match>
      <Match when={props.event.kind === "permission"}>
        <div class="meta-line">
          <span class="who">承認</span>
          <span>
            {p().title || p().tool_name} · {p().decided_by === "user" ? "ユーザーが許可" : "ゲートが許可"}
          </span>
        </div>
      </Match>
      <Match when={props.event.kind === "session_monitor_note"}>
        <div class="monitor-note">
          <div class="meta-line">
            <span class="who monitor">監視</span>
            <span class="muted">{p().content}</span>
          </div>
          <div class="dim">
            {p().phase === "initial" ? "初回" : "定期"} · {p().model_type === "llm" ? "LLM" : "判定"} / {p().model} ·{" "}
            {(Number(p().duration_ms ?? 0) / 1000).toFixed(1)}s
            {p().confidence !== undefined ? ` · 確信度 ${Math.round(p().confidence * 100)}%` : ""}
          </div>
          <Show when={(p().unit_ids ?? []).length > 0}>
            <div class="dim">Memory: {p().unit_ids.join(", ")}</div>
          </Show>
        </div>
      </Match>
      <Match when={props.event.kind === "compaction"}>
        <div class="boundary">
          <span class="rule" />
          <span class="label" title={p().summary}>
            compaction · {String(p().summary ?? "").replace(/\s+/g, " ")}
          </span>
          <span class="rule" />
        </div>
      </Match>
      <Match when={props.event.kind === "session_meta"}>
        <div class="meta-line">
          <span class="who">開始</span>
          <span class="mono faint">{[p().cwd, p().model, p().git_branch].filter(Boolean).join(" · ")}</span>
        </div>
      </Match>
      <Match when={props.event.kind === "turn_usage"}>
        <div />
      </Match>
    </Switch>
  );
}

export default function Transcript(props: {
  events: CanonicalEvent[];
  streaming: string;
  thinking: string;
  /** The event a search hit or a memory source points at. */
  marked: string | null;
  onOpenUrl: (url: string) => void;
}) {
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set());
  const opened: Opened = {
    has: (id) => open().has(id),
    set: (id, value) =>
      setOpen((current) => {
        const next = new Set(current);
        if (value) next.add(id);
        else next.delete(id);
        return next;
      }),
  };
  const rows = createMemo(() => items(props.events));
  const ids = (item: Item) => (item.kind === "tool" ? [item.id, item.result?.event_id ?? ""] : [item.id]);
  return (
    <div class="lane">
      <For each={rows()} keyed={(item) => item.id}>
        {(item) => (
          <div
            data-events={ids(item()).join(" ")}
            class={props.marked !== null && ids(item()).includes(props.marked) ? "marked" : undefined}
          >
            <Show
              when={toolItem(item())}
              fallback={<EventRow event={(item() as { event: CanonicalEvent }).event} opened={opened} onOpenUrl={props.onOpenUrl} />}
            >
              {(tool) => <ToolLine item={tool()} opened={opened} />}
            </Show>
          </div>
        )}
      </For>
      <Show when={props.thinking}>
        <div class="thought-body live">{props.thinking}</div>
      </Show>
      <Show when={props.streaming}>
        <div class="assistant streaming">
          <Markdown text={props.streaming} images={[]} onOpenUrl={props.onOpenUrl} />
        </div>
      </Show>
    </div>
  );
}
