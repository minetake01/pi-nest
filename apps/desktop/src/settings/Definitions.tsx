import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { open } from "@tauri-apps/plugin-dialog";
import { ConfirmButton, Field, Section, Select, TaskNote } from "../design/components";
import { link } from "../hub";
import { createTask } from "../task";
import { parsePairs } from "./node-settings";

type FileInfo = { path: string; size: number };
type Skill = {
  id: string;
  name: string;
  description: string;
  source: "folder" | "command";
  install_command: string | null;
  archive?: string;
  files: FileInfo[];
  version: number;
};
type McpServer = {
  id: string;
  name: string;
  command: string[];
  env: Record<string, string>;
  url: string | null;
  headers: Record<string, string>;
  /** Missing while the usual time holds. */
  timeout_seconds?: number;
  archive?: string;
  files: FileInfo[];
  version: number;
};

const SAVED = "保存しました。各ノードに配布されます";
const put = (kind: "skill" | "mcp", id: string, value: Record<string, unknown>) => link("put_definition", { kind, id, value });

async function pickFolder(title: string): Promise<{ name: string; path: string; files: FileInfo[] } | null> {
  const path = await open({ directory: true, title });
  if (!path) return null;
  const info = await link<{ name: string; files: FileInfo[] }>("inspect_folder", { path });
  return { path, ...info };
}

function SkillCommandForm(props: { skill: Skill | null; onSaved: () => void; onCancel: () => void }) {
  const skill = untrack(() => props.skill);
  const [id, setId] = createSignal(skill?.id ?? "");
  const [description, setDescription] = createSignal(skill?.description ?? "");
  const [command, setCommand] = createSignal(skill?.install_command ?? "");
  const task = createTask();
  return (
    <div class="form">
      <Show when={!skill}>
        <Field label="ID" hint="英数字と . _ -">
          <input class="input" aria-label="スキルの ID" value={id()} onInput={(e) => setId(e.currentTarget.value)} />
        </Field>
      </Show>
      <Field label="説明">
        <input class="input" aria-label="スキルの説明" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
      </Field>
      <Field label="コマンド" hint="各ノードの空のフォルダで実行し、できた SKILL.md を登録します">
        <textarea class="textarea short" aria-label="インストールコマンド" value={command()} onInput={(e) => setCommand(e.currentTarget.value)} />
      </Field>
      <TaskNote task={task} />
      <div class="actions">
        <button class="btn ghost muted" onClick={() => props.onCancel()}>
          キャンセル
        </button>
        <button
          class="btn primary"
          disabled={task.busy() || !id().trim() || !command().trim()}
          onClick={() =>
            void task.run(async () => {
              await put("skill", id().trim(), {
                name: skill?.name ?? id().trim(),
                description: description().trim(),
                source: "command",
                install_command: command().trim(),
                archive: skill?.archive ?? "",
                files: skill?.files ?? [],
              });
              props.onSaved();
            })
          }
        >
          保存
        </button>
      </div>
    </div>
  );
}

const lines = (pairs: Record<string, string>, separator: string) =>
  Object.entries(pairs)
    .map(([key, value]) => `${key}${separator}${value}`)
    .join("\n");

function McpForm(props: { server: McpServer | null; onSaved: () => void; onCancel: () => void }) {
  const server = untrack(() => props.server);
  const [id, setId] = createSignal(server?.id ?? "");
  const [name, setName] = createSignal(server?.name ?? "");
  const [kind, setKind] = createSignal(server?.url ? "url" : "command");
  const [command, setCommand] = createSignal(server?.command.join("\n") ?? "");
  const [env, setEnv] = createSignal(lines(server?.env ?? {}, "="));
  const [url, setUrl] = createSignal(server?.url ?? "");
  const [headers, setHeaders] = createSignal(lines(server?.headers ?? {}, ": "));
  const [timeout, setTimeout] = createSignal(server?.timeout_seconds ? String(server.timeout_seconds) : "");
  const [files, setFiles] = createSignal<FileInfo[]>(server?.files ?? []);
  const [archive, setArchive] = createSignal(server?.archive ?? "");
  const [folderPath, setFolderPath] = createSignal("");
  const task = createTask();
  return (
    <div class="form">
      <Show when={!server}>
        <Field label="ID" hint="英数字と . _ -。ツール名の先頭に付きます">
          <input class="input" aria-label="MCP の ID" value={id()} onInput={(e) => setId(e.currentTarget.value)} />
        </Field>
      </Show>
      <Field label="表示名" hint="空なら ID を使います">
        <input class="input" aria-label="MCP の表示名" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
      </Field>
      <Field label="つなぎ方">
        <Select
          label="つなぎ方"
          value={kind()}
          options={[
            { value: "command", label: "各ノードでコマンドを起動する" },
            { value: "url", label: "URL に接続する" },
          ]}
          onChange={setKind}
        />
      </Field>
      <Show
        when={kind() === "command"}
        fallback={
          <>
            <Field label="URL">
              <input class="input" aria-label="MCP の URL" value={url()} onInput={(e) => setUrl(e.currentTarget.value)} />
            </Field>
            <Field label="ヘッダー" hint="1 行に 1 つ、名前: 値">
              <textarea class="textarea short" aria-label="MCP のヘッダー" value={headers()} onInput={(e) => setHeaders(e.currentTarget.value)} />
            </Field>
          </>
        }
      >
        <Field label="コマンド" hint="1 行に 1 つ。1 行目がプログラム、2 行目からが引数です">
          <textarea class="textarea short" aria-label="MCP のコマンド" value={command()} onInput={(e) => setCommand(e.currentTarget.value)} />
        </Field>
        <Field label="環境変数" hint="1 行に 1 つ、名前=値">
          <textarea class="textarea short" aria-label="MCP の環境変数" value={env()} onInput={(e) => setEnv(e.currentTarget.value)} />
        </Field>
        <Field label="同梱ファイル" hint="コマンドの中では ${MCP_DIR} が展開先のフォルダになります">
          <div class="inline-fields">
            <span class="muted">{files().length > 0 ? `${files().length} ファイル` : "なし"}</span>
            <button
              class="btn sm"
              onClick={() =>
                void task.run(async () => {
                  const picked = await pickFolder("MCP サーバーのフォルダを選択");
                  if (picked) {
                    setFiles(picked.files);
                    setArchive("");
                    setFolderPath(picked.path);
                  }
                })
              }
            >
              フォルダを選ぶ
            </button>
            <Show when={files().length > 0}>
              <button
                class="btn sm ghost muted"
                onClick={() => {
                  setFiles([]);
                  setArchive("");
                  setFolderPath("");
                }}
              >
                外す
              </button>
            </Show>
          </div>
        </Field>
      </Show>
      <Field label="タイムアウト（秒）" hint="応答も進捗の通知もないまま、この時間がたった呼び出しを打ち切ります。空なら 60 秒です。進捗が続いても 30 分で打ち切ります">
        <input
          class="input"
          type="number"
          min="1"
          max="1800"
          placeholder="60"
          aria-label="MCP のタイムアウト（秒）"
          value={timeout()}
          onInput={(e) => setTimeout(e.currentTarget.value)}
        />
      </Field>
      <TaskNote task={task} />
      <div class="actions">
        <button class="btn ghost muted" onClick={() => props.onCancel()}>
          キャンセル
        </button>
        <button
          class="btn primary"
          disabled={task.busy() || !id().trim()}
          onClick={() =>
            void task.run(async () => {
              const transport =
                kind() === "command"
                  ? {
                      command: command().split("\n").map((part) => part.trim()).filter(Boolean),
                      env: parsePairs(env(), "="),
                      archive: archive(),
                      files: files(),
                      ...(folderPath() ? { folder_path: folderPath() } : {}),
                    }
                  : { url: url().trim(), headers: parsePairs(headers(), ":") };
              const seconds = Number(timeout());
              if (timeout() && (!Number.isInteger(seconds) || seconds < 1 || seconds > 1800)) {
                throw new Error("タイムアウトは 1 から 1800 秒の整数で入力してください");
              }
              await put("mcp", id().trim(), {
                name: name().trim(),
                ...transport,
                ...(timeout() ? { timeout_seconds: seconds } : {}),
              });
              props.onSaved();
            })
          }
        >
          保存
        </button>
      </div>
    </div>
  );
}

export default function Definitions() {
  const [skills, setSkills] = createSignal<Skill[]>([]);
  const [servers, setServers] = createSignal<McpServer[]>([]);
  const [editing, setEditing] = createSignal<string | null>(null);
  const task = createTask();

  async function load() {
    const result = await link<{ skills: Skill[]; mcp_servers: McpServer[] }>("definitions");
    setSkills(result.skills);
    setServers(result.mcp_servers);
    setEditing(null);
  }
  onSettled(() => void task.run(load));
  const saved = () => void task.run(load, SAVED);
  const remove = (kind: "skill" | "mcp", id: string) =>
    void task.run(async () => {
      await link("delete_definition", { kind, id });
      await load();
    }, "削除しました");

  /** Without an id the folder's own name becomes one. */
  const uploadSkill = (existing?: string) =>
    void task.run(async () => {
      const picked = await pickFolder("スキルのフォルダを選択");
      if (!picked) return false;
      const id = existing ?? picked.name.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^[-._]+/, "");
      if (!id) throw new Error("フォルダ名を ID に使えません");
      await put("skill", id, {
        source: "folder",
        install_command: null,
        folder_path: picked.path,
      });
      await load();
      return true;
    }, (saved) => (saved ? SAVED : ""));

  return (
    <>
      <TaskNote task={task} />
      <Section label="スキル" count={skills().length} />
      <div class="list">
        <For each={skills()} fallback={<div class="list-empty dim">ありません</div>}>
          {(skill) => (
            <Show
              when={editing() === `skill:${skill.id}`}
              fallback={
                <div class="list-row">
                  <div class="list-main">
                    <span class="list-name">{skill.name}</span>
                    <span class="list-desc">{skill.description}</span>
                    <span class="dim">
                      バージョン {skill.version} · {skill.source === "command" ? "コマンドで導入" : `${skill.files.length} ファイル`}
                    </span>
                  </div>
                  <button
                    class="btn sm"
                    aria-label={`スキル ${skill.name} を変更`}
                    onClick={() => (skill.source === "command" ? setEditing(`skill:${skill.id}`) : uploadSkill(skill.id))}
                  >
                    {skill.source === "command" ? "変更" : "差し替え"}
                  </button>
                  <ConfirmButton label="削除" confirm="スキルを削除する" onConfirm={() => remove("skill", skill.id)} />
                </div>
              }
            >
              <div class="list-form">
                <span class="list-name">{skill.name}</span>
                <SkillCommandForm skill={skill} onSaved={saved} onCancel={() => setEditing(null)} />
              </div>
            </Show>
          )}
        </For>
      </div>
      <Show
        when={editing() === "new-skill"}
        fallback={
          <div class="actions start">
            <button class="btn" onClick={() => uploadSkill()}>
              フォルダから追加
            </button>
            <button class="btn" onClick={() => setEditing("new-skill")}>
              コマンドで追加
            </button>
          </div>
        }
      >
        <SkillCommandForm skill={null} onSaved={saved} onCancel={() => setEditing(null)} />
      </Show>
      <Section label="MCP サーバー" count={servers().length} />
      <div class="list">
        <For each={servers()} fallback={<div class="list-empty dim">ありません</div>}>
          {(server) => (
            <Show
              when={editing() === `mcp:${server.id}`}
              fallback={
                <div class="list-row">
                  <div class="list-main">
                    <span class="list-name">{server.name}</span>
                    <span class="list-desc mono">{server.url ?? server.command.join(" ")}</span>
                    <span class="dim">バージョン {server.version}</span>
                  </div>
                  <button class="btn sm" aria-label={`MCP ${server.name} を変更`} onClick={() => setEditing(`mcp:${server.id}`)}>
                    変更
                  </button>
                  <ConfirmButton label="削除" confirm="サーバーを削除する" onConfirm={() => remove("mcp", server.id)} />
                </div>
              }
            >
              <div class="list-form">
                <span class="list-name">{server.id}</span>
                <McpForm server={server} onSaved={saved} onCancel={() => setEditing(null)} />
              </div>
            </Show>
          )}
        </For>
      </div>
      <Show
        when={editing() === "new-mcp"}
        fallback={
          <div class="actions start">
            <button class="btn" onClick={() => setEditing("new-mcp")}>
              MCP サーバーを追加
            </button>
          </div>
        }
      >
        <McpForm server={null} onSaved={saved} onCancel={() => setEditing(null)} />
      </Show>
    </>
  );
}
