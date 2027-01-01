import { For, Match, Show, Switch, createEffect, createMemo, createSignal } from "solid-js";
import { Spinner } from "./design/components";
import { Disclosure, Icon, type IconName } from "./design/icons";
import { dateTime, duration } from "./format";
import type { CanonicalEvent, RunningJob, StoredImage } from "./hub";
import { StopJob } from "./Jobs";
import { shownOutput, type LiveOutput, type LiveOutputs } from "./liveOutput";
import Markdown from "./Markdown";
import Thumbnail from "./Thumbnail";
import { answers, itemEvents, items, type Item, type ToolItem } from "./toolRows";

/** Which rows the user opened; it outlives a row rebuilt by a late result. */
type Opened = { has: (id: string) => boolean; set: (id: string, open: boolean) => void };

const toolItem = (item: Item) => (item.kind === "tool" ? item : null);

/** A mark on a tool row: its colour carries the tone, its tooltip the fact. */
function ToolMark(props: { icon: IconName; label: string; tone?: "ok" | "error" }) {
  return (
    <span
      class={`tool-mark${props.tone ? ` ${props.tone}` : ""}`}
      role="img"
      aria-label={props.label}
      title={props.label}
    >
      <Icon name={props.icon} size={14} />
    </span>
  );
}

/** What a running command writes. It stays at its end while that is in view. */
function RunningOutput(props: { output: LiveOutput }) {
  let element: HTMLPreElement | undefined;
  let atEnd = true;
  const text = () => props.output.text + props.output.line;
  createEffect(text, () => {
    if (element && atEnd) element.scrollTop = element.scrollHeight;
  });
  return (
    <pre
      class="tool-detail output live"
      ref={(created) => {
        element = created;
      }}
      onScroll={(e) => {
        const { scrollHeight, scrollTop, clientHeight } = e.currentTarget;
        atEnd = scrollHeight - scrollTop - clientHeight < 20;
      }}
    >
      {text()}
    </pre>
  );
}

function ToolLine(props: {
  item: ToolItem;
  output: LiveOutput | undefined;
  /** What the call's command became, while that runs. */
  running: RunningJob | undefined;
  opened: Opened;
  onError: (cause: unknown) => void;
}) {
  const open = () => props.opened.has(props.item.id);
  const setOpen = (value: boolean) => props.opened.set(props.item.id, value);
  /** How long the tool worked, without the wait before it. A call that never ran has none. */
  const ran = (): number | undefined => props.item.result?.payload.duration_ms;
  const failed = () => props.item.result?.payload.status === "failed";
  const cancelled = () => props.item.result?.payload.status === "cancelled";
  const approval = () => (props.item.approval?.payload.decided_by === "user" ? "ユーザーが許可" : "ゲートが許可");
  const output = () => shownOutput(props.output, props.item.result !== undefined);
  /** The call was answered, but its command goes on. */
  const job = () => props.item.result !== undefined && (props.running !== undefined || output() !== undefined);
  return (
    <div class="tool">
      <div class="tool-row">
        <button class={`tool-line${failed() ? " failed" : ""}`} aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
          <Disclosure />
          <span class="tool-name">{props.item.call.payload.name ?? "tool"}</span>
          <span class="tool-summary">{props.item.call.payload.title}</span>
          <Show when={props.item.result} fallback={<Spinner />}>
            <span class="dim">{ran() === undefined ? "" : duration(ran()!)}</span>
          </Show>
          <Show when={props.item.approval}>
            <ToolMark icon="check" tone="ok" label={approval()} />
          </Show>
          <Show when={failed()}>
            <ToolMark icon="circle-x" tone="error" label="失敗" />
          </Show>
          <Show when={cancelled()}>
            <ToolMark icon="circle-slash" label="中断" />
          </Show>
          {/* The last one, as the button that stops the job takes its place. */}
          <Show when={job()}>
            <span class="tool-mark job-mark" role="img" aria-label="バックグラウンドで実行中" title="バックグラウンドで実行中">
              <Spinner />
            </span>
          </Show>
        </button>
        <Show when={job() && props.running}>
          {(running) => <StopJob sessionId={props.item.call.session_id} job={running()} onError={props.onError} />}
        </Show>
      </div>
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
      {/* A job can run for as long as the session, so it shows its output only when asked. */}
      <Show when={(open() || !job()) && output()}>{(shown) => <RunningOutput output={shown()} />}</Show>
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
          <ToolMark icon="circle-x" tone="error" label="失敗" />
        </Show>
        <Show when={p().status === "stopped"}>
          <ToolMark icon="stop" label="停止" />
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

/** Where the context was compacted. It opens to the whole summary that took the place of what was said. */
function Compaction(props: { event: CanonicalEvent; opened: Opened; onOpenUrl: (url: string) => void }) {
  const open = () => props.opened.has(props.event.event_id);
  const summary = () => String(props.event.payload.summary ?? "");
  return (
    <div>
      <div class="boundary">
        <span class="rule" />
        <button
          class="label row-btn"
          aria-expanded={open() ? "true" : "false"}
          onClick={() => props.opened.set(props.event.event_id, !open())}
        >
          <Disclosure />
          <span class="label-text">compaction · {summary().replace(/\s+/g, " ")}</span>
        </button>
        <span class="rule" />
      </div>
      <Show when={open()}>
        <div class="compaction-body">
          <Markdown text={summary()} images={[]} onOpenUrl={props.onOpenUrl} />
        </div>
      </Show>
    </div>
  );
}

/** Copies an answer as it was written, in Markdown, and says when it was given. */
function AnswerFoot(props: { event: CanonicalEvent; onError: (cause: unknown) => void }) {
  const [copied, setCopied] = createSignal(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  const label = () => (copied() ? "コピーしました" : "返信をコピー");
  async function copy() {
    try {
      await navigator.clipboard.writeText(String(props.event.payload.text ?? ""));
      setCopied(true);
      clearTimeout(timer);
      timer = setTimeout(() => setCopied(false), 2000);
    } catch (cause) {
      props.onError(cause);
    }
  }
  return (
    <div class="answer-foot">
      <button class="icon-btn" aria-label={label()} title={label()} onClick={() => void copy()}>
        <Icon name={copied() ? "check" : "copy"} />
      </button>
      <time datetime={props.event.ts}>{dateTime(props.event.ts)}</time>
    </div>
  );
}

function EventRow(props: {
  event: CanonicalEvent;
  /** Whether it is a message that answers the user, not one on the way there. */
  answer: boolean;
  opened: Opened;
  onOpenUrl: (url: string) => void;
  onError: (cause: unknown) => void;
}) {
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
        <Show when={props.answer}>
          <AnswerFoot event={props.event} onError={props.onError} />
        </Show>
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
            {duration(p().duration_ms)}
          </div>
          <Show when={(p().unit_ids ?? []).length > 0}>
            <div class="dim">Memory: {p().unit_ids.join(", ")}</div>
          </Show>
        </div>
      </Match>
      <Match when={props.event.kind === "compaction"}>
        <Compaction event={props.event} opened={props.opened} onOpenUrl={props.onOpenUrl} />
      </Match>
    </Switch>
  );
}

export default function Transcript(props: {
  events: CanonicalEvent[];
  running: boolean;
  streaming: string;
  thinking: string;
  outputs: LiveOutputs;
  jobs: RunningJob[];
  /** The event a search hit or a memory source points at. */
  marked: string | null;
  onOpenUrl: (url: string) => void;
  onError: (cause: unknown) => void;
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
  const answered = createMemo((before?: Set<string>) => answers(props.events, props.running, before));
  return (
    <div class="lane">
      <For each={rows()} keyed={(item) => item.id}>
        {(item) => (
          <div
            data-events={itemEvents(item()).join(" ")}
            class={props.marked !== null && itemEvents(item()).includes(props.marked) ? "marked" : undefined}
          >
            <Show
              when={toolItem(item())}
              fallback={
                <EventRow
                  event={(item() as { event: CanonicalEvent }).event}
                  answer={answered().has(item().id)}
                  opened={opened}
                  onOpenUrl={props.onOpenUrl}
                  onError={props.onError}
                />
              }
            >
              {(tool) => (
                <ToolLine
                  item={tool()}
                  output={props.outputs.get(tool().call.payload.tool_call_id)}
                  running={props.jobs.find((job) => job.tool_call_id === tool().call.payload.tool_call_id)}
                  opened={opened}
                  onError={props.onError}
                />
              )}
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
