import { For, Match, Show, Switch, createEffect, createSignal, untrack } from "solid-js";
import { Badge, Note, Section, TaskNote } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { createTask, httpGet, rpc } from "./hub";

type Snapshot = { time: string; turn: number; kind: "request" | "response"; digest: string };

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
        <img class="context-image" alt={part().image.name ?? "添付画像"} src={`data:${part().image.mime_type};base64,${part().image.data}`} />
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
          {(image: any) => <img class="context-image" alt="ツールが返した画像" src={`data:${image.mime_type};base64,${image.data}`} />}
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

function SnapshotRow(props: { snapshot: Snapshot }) {
  const [open, setOpen] = createSignal(false);
  const [body, setBody] = createSignal<any>(null);
  const task = createTask();
  const toggle = () => {
    setOpen(!open());
    if (!body()) void task.run(async () => setBody(await httpGet(`/api/snapshots/${props.snapshot.digest}`)));
  };
  return (
    <div class="tool">
      <button class="tool-line" aria-expanded={open() ? "true" : "false"} onClick={toggle}>
        <Disclosure />
        <span class="tool-name">呼び出し {props.snapshot.turn + 1}</span>
        <span class="tool-summary">{props.snapshot.kind === "request" ? "モデルに渡した内容" : "モデルの応答"}</span>
        <span class="dim">{new Date(props.snapshot.time).toLocaleString()}</span>
      </button>
      <Show when={open()}>
        <TaskNote task={task} />
        <Show when={body()}>
          <Show when={body().System}>
            <Section label="システムプロンプト" />
            <pre class="tool-detail output">{body().System}</pre>
          </Show>
          <Show when={body().Tools}>
            <Section label="ツール" count={body().Tools.length} />
            <For each={body().Tools}>
              {(tool: any) => (
                <pre class="tool-detail">
                  {tool.name}: {tool.description}
                </pre>
              )}
            </For>
          </Show>
          <Section label="メッセージ" />
          <For each={body().Messages ?? [body().Message]}>{(message: any) => <Message message={message} />}</For>
        </Show>
      </Show>
    </div>
  );
}

/** What each model call was given and answered, from the write-once store. */
export default function Context(props: {
  sessionId: string;
  /** Changes whenever the session may have called the model again. */
  progress: string;
}) {
  const [snapshots, setSnapshots] = createSignal<Snapshot[] | null>(null);
  const task = createTask();
  const sessionId = untrack(() => props.sessionId);
  let latest = 0;
  createEffect(
    () => props.progress,
    () => {
      const reading = ++latest;
      void task.run(async () => {
        const result = await rpc<{ snapshots: Snapshot[] }>("sessions.snapshots", { session_id: sessionId });
        if (reading === latest) setSnapshots(result.snapshots.toReversed());
      });
    },
  );
  return (
    <div class="lane">
      <TaskNote task={task} />
      <For each={snapshots() ?? []} keyed={(snapshot) => `${snapshot.time} ${snapshot.kind}`} fallback={<Show when={snapshots()}><Note>まだモデルを呼び出していません</Note></Show>}>
        {(snapshot) => <SnapshotRow snapshot={snapshot()} />}
      </For>
    </div>
  );
}
