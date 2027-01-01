import { Show, createSignal, untrack } from "solid-js";
import { Dialog, Field, Note, Section, StatusBadge, TaskNote } from "./design/components";
import { rpc, type SessionSummary } from "./hub";
import { createTask } from "./task";

export default function SessionDialog(props: {
  session: SessionSummary;
  title: string;
  projectName: string;
  hasOtherNodes: boolean;
  onMove: () => void;
  onClose: () => void;
}) {
  const sessionId = untrack(() => props.session.session_id);
  const [name, setName] = createSignal(untrack(() => props.title));
  const naming = createTask();
  const copying = createTask();
  const stopping = createTask();
  const archiving = createTask();
  const running = () => props.session.status !== "idle";
  const unchanged = () => !name().trim() || name().trim() === props.title;

  const rename = () =>
    void naming.run(() => rpc("sessions.set_title", { session_id: sessionId, title: name().trim() }), "名前を変更しました");

  return (
    <Dialog title="セッションの設定" compact onClose={() => props.onClose()}>
      <div class="project-settings settings-content">
        <Field label="名前">
          <div class="inline-fields">
            <input
              class="input"
              aria-label="セッションの名前"
              value={name()}
              onInput={(e) => setName(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.isComposing && !naming.busy() && !unchanged()) rename();
              }}
            />
            <button class="btn" disabled={naming.busy() || unchanged()} onClick={rename}>
              変更
            </button>
          </div>
        </Field>
        <TaskNote task={naming} />
        <Field label="状態">
          <div class="inline-fields">
            <StatusBadge status={props.session.status} />
            <Show when={running()}>
              <button
                class="btn sm"
                disabled={stopping.busy()}
                onClick={() => void stopping.run(() => rpc("sessions.cancel", { session_id: sessionId }))}
              >
                実行を停止
              </button>
            </Show>
          </div>
        </Field>
        <TaskNote task={stopping} />
        <Field label="プロジェクト">
          <div class="inline-fields">
            <span class="project-alias">{props.projectName}</span>
            <button class="btn sm" onClick={() => props.onMove()}>
              移動
            </button>
          </div>
        </Field>
        <Show when={props.hasOtherNodes}>
          <Field label="ノード">
            <span class="project-alias">{props.session.node_id}</span>
          </Field>
        </Show>
        <Show when={props.session.cwd}>
          <Field label="フォルダ">
            <span class="project-alias mono">{props.session.cwd}</span>
          </Field>
        </Show>
        <Show when={props.session.no_memory}>
          <Field label="記憶">
            <span class="project-alias">この会話は記憶に残しません</span>
          </Field>
        </Show>
        <Field label="ID">
          <div class="inline-fields">
            <span class="project-alias mono">{sessionId}</span>
            <button
              class="btn sm"
              onClick={() => void copying.run(() => navigator.clipboard.writeText(sessionId), "コピーしました")}
            >
              コピー
            </button>
          </div>
        </Field>
        <TaskNote task={copying} />
        <Section label="アーカイブ" />
        <Note>
          {props.session.archived
            ? "続きを送っても、元の一覧に戻ります。"
            : "一覧の下の「アーカイブ」に移します。会話はそのまま残り、検索でき、いつでも戻せます。"}
        </Note>
        <div class="actions start">
          <button
            class="btn sm"
            disabled={archiving.busy()}
            onClick={() =>
              void archiving.run(async () => {
                await rpc("sessions.set_archived", { session_id: sessionId, archived: !props.session.archived });
                props.onClose();
              })
            }
          >
            {props.session.archived ? "アーカイブから戻す" : "アーカイブする"}
          </button>
        </div>
        <TaskNote task={archiving} />
      </div>
    </Dialog>
  );
}
