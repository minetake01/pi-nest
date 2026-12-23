import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { open } from "@tauri-apps/plugin-dialog";
import { ConfirmButton, Field, Section, Select, TaskNote } from "../design/components";
import { createTask, httpGet, httpWrite } from "../hub";
import { parsePairs } from "./node-settings";

type DefinitionFile = { path: string; content_base64: string };
type Skill = {
  id: string;
  name: string;
  description: string;
  source: "folder" | "command";
  install_command: string | null;
  files: DefinitionFile[];
  version: number;
};
type McpServer = {
  id: string;
  name: string;
  command: string[];
  env: Record<string, string>;
  url: string | null;
  headers: Record<string, string>;
  files: DefinitionFile[];
  version: number;
};

const SAVED = "保存しました。ノードに配布されます";
const skillPath = (id: string) => `/api/definitions/skills/${encodeURIComponent(id)}`;
const mcpPath = (id: string) => `/api/definitions/mcp-servers/${encodeURIComponent(id)}`;

async function pickFolder(title: string): Promise<{ name: string; files: DefinitionFile[] } | null> {
  const path = await open({ directory: true, title });
  if (!path) return null;
  const files = await invoke<DefinitionFile[]>("read_folder", { path });
  return { name: path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? "", files };
}

/** A folder skill describes itself in SKILL.md, so that is what the list shows. */
function describeSkill(files: DefinitionFile[], fallback: string): { name: string; description: string } {
  const file = files.find((item) => item.path === "SKILL.md");
  if (!file) throw new Error("フォルダの直下に SKILL.md がありません");
  const text = new TextDecoder().decode(Uint8Array.from(atob(file.content_base64), (c) => c.charCodeAt(0)));
  const front = text.match(/^---\r?\n([\s\S]*?)\r?\n---/)?.[1] ?? "";
  const field = (key: string) =>
    front.match(new RegExp(`^${key}:\\s*(.+)$`, "m"))?.[1].trim().replace(/^(["'])(.*)\1$/, "$2") ?? "";
  return { name: field("name") || fallback, description: field("description") };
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
              await httpWrite("PUT", skillPath(id().trim()), {
                name: skill?.name ?? id().trim(),
                description: description().trim(),
                source: "command",
                install_command: command().trim(),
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
  const [files, setFiles] = createSignal<DefinitionFile[]>(server?.files ?? []);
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
            { value: "command", label: "ノードでコマンドを起動する" },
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
                  if (picked) setFiles(picked.files);
                })
              }
            >
              フォルダを選ぶ
            </button>
            <Show when={files().length > 0}>
              <button class="btn sm ghost muted" onClick={() => setFiles([])}>
                外す
              </button>
            </Show>
          </div>
        </Field>
      </Show>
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
                      files: files(),
                    }
                  : { url: url().trim(), headers: parsePairs(headers(), ":") };
              await httpWrite("PUT", mcpPath(id().trim()), { name: name().trim(), ...transport });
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
    const result = await httpGet<{ skills: Skill[]; mcp_servers: McpServer[] }>("/api/definitions");
    setSkills(result.skills);
    setServers(result.mcp_servers);
    setEditing(null);
  }
  onSettled(() => void task.run(load));
  const saved = () => void task.run(load, SAVED);
  const remove = (path: string) =>
    void task.run(async () => {
      await httpWrite("DELETE", path);
      await load();
    }, "削除しました");

  /** Without an id the folder's own name becomes one. */
  const uploadSkill = (existing?: string) =>
    void task.run(async () => {
      const picked = await pickFolder("スキルのフォルダを選択");
      if (!picked) return false;
      const id = existing ?? picked.name.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^[-._]+/, "");
      if (!id) throw new Error("フォルダ名を ID に使えません");
      await httpWrite("PUT", skillPath(id), {
        ...describeSkill(picked.files, picked.name),
        source: "folder",
        install_command: null,
        files: picked.files,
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
                      第 {skill.version} 版 · {skill.source === "command" ? "コマンドで導入" : `${skill.files.length} ファイル`}
                    </span>
                  </div>
                  <button
                    class="btn sm"
                    aria-label={`スキル ${skill.name} を変更`}
                    onClick={() => (skill.source === "command" ? setEditing(`skill:${skill.id}`) : uploadSkill(skill.id))}
                  >
                    {skill.source === "command" ? "変更" : "差し替え"}
                  </button>
                  <ConfirmButton label="削除" confirm="スキルを削除する" onConfirm={() => remove(skillPath(skill.id))} />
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
                    <span class="dim">第 {server.version} 版</span>
                  </div>
                  <button class="btn sm" aria-label={`MCP ${server.name} を変更`} onClick={() => setEditing(`mcp:${server.id}`)}>
                    変更
                  </button>
                  <ConfirmButton label="削除" confirm="サーバーを削除する" onConfirm={() => remove(mcpPath(server.id))} />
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
