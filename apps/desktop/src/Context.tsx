import { For, Match, Show, Switch, createEffect, createMemo, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Badge, Note, Section, TaskNote } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { httpGet, rpc } from "./hub";
import { createTask } from "./task";
import Thumbnail from "./Thumbnail";

/** One step in the growth of the context, as the node logs it. */
type ContextRecord = { time: string } & (
  | { kind: "system" | "tools" | "message"; digest: string }
  | { kind: "rewind"; keep?: number }
  | { kind: "call"; call: { model: ModelRef; thinking_level?: string } }
  | { kind: "response"; digest: string; response: { usage: { input_tokens: number; output_tokens: number } } }
);
type ModelRef = { provider: string; model: string };

/** Digests of what is in the context. */
type Contents = { system?: string; tools?: string; messages: string[] };

type Call = {
  number: number;
  /** Where the call stands in the log; the context it got is what comes before. */
  position: number;
  record: Extract<ContextRecord, { kind: "call" }>;
  added: Contents;
  /** How many messages stayed when later ones were taken out. */
  kept?: number;
  response?: Extract<ContextRecord, { kind: "response" }>;
};

function callsOf(records: ContextRecord[]): Call[] {
  const calls: Call[] = [];
  let added: Contents = { messages: [] };
  let kept: number | undefined;
  records.forEach((record, position) => {
    switch (record.kind) {
      case "system":
      case "tools":
        added[record.kind] = record.digest;
        break;
      case "message":
        added.messages.push(record.digest);
        break;
      case "rewind":
        kept = record.keep ?? 0;
        break;
      case "call":
        calls.push({ number: calls.length + 1, position, record, added, kept });
        added = { messages: [] };
        kept = undefined;
        break;
      case "response":
        calls.at(-1)!.response = record;
    }
  });
  return calls;
}

function contextBefore(records: ContextRecord[], position: number): Contents {
  const contents: Contents = { messages: [] };
  for (const record of records.slice(0, position)) {
    if (record.kind === "system" || record.kind === "tools") contents[record.kind] = record.digest;
    if (record.kind === "message" || record.kind === "response") contents.messages.push(record.digest);
    if (record.kind === "rewind") contents.messages.length = record.keep ?? 0;
  }
  return contents;
}

function Part(props: { part: any }) {
  const part = () => props.part;
  return (
    <Switch>
      <Match when={part().type === "text"}>
        <pre class="tool-detail output">{part().text}</pre>
      </Match>
      <Match when={part().type === "thinking"}>
        <pre class="tool-detail">{part().thinking}</pre>
      </Match>
      <Match when={part().type === "image"}>
        <Thumbnail image={part().image} />
      </Match>
      <Match when={part().type === "tool_call"}>
        <pre class="tool-detail">
          {part().tool_call.name} {JSON.stringify(part().tool_call.arguments, null, 2)}
        </pre>
      </Match>
      <Match when={part().type === "tool_result"}>
        <pre class="tool-detail output">
          {part().tool_result.name} <Icon name="arrow-right" size={14} /> {part().tool_result.text}
        </pre>
        <For each={part().tool_result.images ?? []}>
          {(image: any) => <Thumbnail image={image} />}
        </For>
      </Match>
    </Switch>
  );
}

function Message(props: { message: any }) {
  return (
    <div class="context-message">
      <Badge>{props.message.role}</Badge>
      <For each={props.message.content ?? []}>{(part: any) => <Part part={part} />}</For>
    </div>
  );
}

type Read = (digest: string) => Promise<any>;

/** A part of the context, read when it is shown. */
function Stored(props: { digest: string; read: Read; children: (value: any) => JSX.Element }) {
  const [value, setValue] = createSignal<{ is: any } | null>(null);
  const task = createTask();
  createEffect(
    () => props.digest,
    (digest) => void task.run(async () => setValue({ is: await props.read(digest) })),
  );
  return (
    <>
      <TaskNote task={task} />
      <Show when={value()}>{(loaded) => props.children(loaded().is)}</Show>
    </>
  );
}

function summary(call: Call) {
  const parts = [];
  if (call.added.system) parts.push("システムプロンプト");
  if (call.added.tools) parts.push("ツール");
  if (call.added.messages.length) parts.push(`メッセージ ${call.added.messages.length} 件`);
  const added = parts.length ? `追加: ${parts.join("、")}` : "追加なし";
  return call.kept === undefined ? added : `文脈を組み直し · ${added}`;
}

function CallRow(props: { call: Call; records: ContextRecord[]; read: Read }) {
  const [open, setOpen] = createSignal(false);
  const [whole, setWhole] = createSignal(false);
  const shown = createMemo(() => (whole() ? contextBefore(props.records, props.call.position) : props.call.added));
  const settings = () => props.call.record.call;
  return (
    <div class="tool">
      <button class="tool-line" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
        <Disclosure />
        <span class="tool-name">呼び出し {props.call.number}</span>
        <span class="tool-summary">{summary(props.call)}</span>
        <span class="dim">{new Date(props.call.record.time).toLocaleString()}</span>
      </button>
      <Show when={open()}>
        <div class="context-call">
          <span class="dim">
            {settings().model.provider}/{settings().model.model}
            {settings().thinking_level ? ` · 思考 ${settings().thinking_level}` : ""}
          </span>
          <Show when={props.call.number > 1}>
            <button class="btn sm" onClick={() => setWhole(!whole())}>
              {whole() ? "追加された分だけを表示" : "渡した内容をすべて表示"}
            </button>
          </Show>
        </div>
        <Show when={!whole() && props.call.kept !== undefined}>
          <Note>
            {props.call.kept
              ? `先頭の ${props.call.kept} 件を残し、それより後のメッセージを入れ替えました`
              : "それまでのメッセージをすべて外し、下のメッセージに入れ替えました"}
          </Note>
        </Show>
        <Show when={shown().system} keyed>
          {(digest) => (
            <Stored digest={digest} read={props.read}>
              {(text) => (
                <>
                  <Section label="システムプロンプト" />
                  <pre class="tool-detail output">{text || "（なし）"}</pre>
                </>
              )}
            </Stored>
          )}
        </Show>
        <Show when={shown().tools} keyed>
          {(digest) => (
            <Stored digest={digest} read={props.read}>
              {(tools) => (
                <>
                  <Section label="ツール" count={tools?.length ?? 0} />
                  <For each={tools ?? []}>
                    {(tool: any) => (
                      <pre class="tool-detail">
                        {tool.name}: {tool.description}
                      </pre>
                    )}
                  </For>
                </>
              )}
            </Stored>
          )}
        </Show>
        <Show when={shown().messages.length}>
          <Section label={whole() ? "すべてのメッセージ" : "追加されたメッセージ"} count={shown().messages.length} />
          <For each={shown().messages}>
            {(digest) => <Stored digest={digest} read={props.read}>{(message) => <Message message={message} />}</Stored>}
          </For>
        </Show>
        <Section label="モデルの応答" />
        <Show when={props.call.response} fallback={<Note>応答は記録されていません</Note>}>
          {(response) => (
            <>
              <Stored digest={response().digest} read={props.read}>{(message) => <Message message={message} />}</Stored>
              <span class="dim">
                入力 {response().response.usage.input_tokens.toLocaleString()} · 出力{" "}
                {response().response.usage.output_tokens.toLocaleString()} トークン
              </span>
            </>
          )}
        </Show>
      </Show>
    </div>
  );
}

/** What each model call added to the context, was given, and answered. */
export default function Context(props: {
  sessionId: string;
  /** Changes whenever the session may have called the model again. */
  progress: string;
}) {
  const [records, setRecords] = createSignal<ContextRecord[] | null>(null);
  const calls = createMemo(() => callsOf(records() ?? []).reverse());
  const task = createTask();
  const sessionId = untrack(() => props.sessionId);
  // The calls of a session share most of their context.
  const parts = new Map<string, Promise<any>>();
  const read: Read = (digest) => {
    let part = parts.get(digest);
    if (!part) {
      part = httpGet(`/api/snapshots/${digest}`);
      parts.set(digest, part);
      part.catch(() => parts.delete(digest));
    }
    return part;
  };
  let latest = 0;
  createEffect(
    () => props.progress,
    () => {
      const reading = ++latest;
      void task.run(async () => {
        const result = await rpc<{ records: ContextRecord[] }>("sessions.context", { session_id: sessionId });
        if (reading === latest) setRecords(result.records);
      });
    },
  );
  return (
    <div class="lane">
      <TaskNote task={task} />
      <For each={calls()} keyed={(call) => call.number} fallback={<Show when={records()}><Note>まだモデルを呼び出していません</Note></Show>}>
        {(call) => <CallRow call={call()} records={records()!} read={read} />}
      </For>
    </div>
  );
}
