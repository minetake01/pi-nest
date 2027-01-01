import { For, createSignal } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { save } from "@tauri-apps/plugin-dialog";
import { Note, TaskNote } from "./design/components";
import { createTask } from "./task";

/** Shows the codes the one time they exist, and lets go only when they are kept. */
export default function BackupCodes(props: { codes: string[]; onKept: () => void }) {
  const [kept, setKept] = createSignal(false);
  const task = createTask();
  const text = () =>
    ["Pod Harness バックアップコード", `作成: ${new Date().toLocaleDateString("ja-JP")}`, "1 個につき 1 回だけ使えます。", "", ...props.codes, ""].join("\r\n");
  return (
    <div class="backup-codes">
      <Note>
        GUI をすべて失ったときに、どれか 1 個で復旧できます。1 個につき 1 回使えます。この画面を閉じると、もう表示できません。
      </Note>
      <Note>コードを手に入れた人は、登録済みのすべてのノードを操作できます。パスワード管理アプリや紙など、この PC とは別の場所に保管してください。</Note>
      <ol class="code-sheet">
        <For each={props.codes}>{(code) => <li class="mono">{code}</li>}</For>
      </ol>
      <div class="inline-fields">
        <button class="btn sm" onClick={() => void task.run(() => navigator.clipboard.writeText(text()), "コピーしました")}>
          コピー
        </button>
        <button
          class="btn sm"
          onClick={() =>
            void task.run(
              async () => {
                const path = await save({ defaultPath: "pod-harness-backup-codes.txt", filters: [{ name: "テキスト", extensions: ["txt"] }] });
                if (path) await invoke("write_text", { path, text: text() });
                return path;
              },
              (path) => (path ? "保存しました" : ""),
            )
          }
        >
          ファイルに保存
        </button>
        <button class="btn sm" onClick={() => window.print()}>
          印刷
        </button>
      </div>
      <TaskNote task={task} />
      <label class="check">
        <input type="checkbox" checked={kept()} onChange={(e) => setKept(e.currentTarget.checked)} />
        コードを控えました
      </label>
      <div class="connect-actions">
        <button class="btn primary" disabled={!kept()} onClick={() => props.onKept()}>
          完了
        </button>
      </div>
    </div>
  );
}
