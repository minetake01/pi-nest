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
  /** The skills command it came from, which also gets its newest version. */
  install_command: string | null;
  archive?: string;
  files: FileInfo[];
  version: number;
};
/** A skill that was fetched to this PC and is not registered yet. */
type FetchedSkill = { id: string; name: string; description: string; path: string; command: string; archive: string };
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

const fetchSkills = (command: string) => link<{ skills: FetchedSkill[]; named: boolean }>("fetch_skills", { command });
const putFetched = (skill: FetchedSkill) =>
  put("skill", skill.id, { source: "folder", install_command: skill.command, folder_path: skill.path });

/** Adds what a skills command names, and asks which when it names a whole repository. */
function SkillCommandForm(props: { skills: Skill[]; onSaved: () => void; onCancel: () => void }) {
  const [command, setCommand] = createSignal("");
  const [found, setFound] = createSignal<FetchedSkill[]>([]);
  const [chosen, setChosen] = createSignal<ReadonlySet<string>>(new Set());
  const task = createTask();
  const exists = (skill: FetchedSkill) => props.skills.some((other) => other.id === skill.id);
  const toggle = (id: string) =>
    setChosen((current) => {
      const next = new Set(current);
      if (!next.delete(id)) next.add(id);
      return next;
    });

  async function add(skills: FetchedSkill[]) {
    for (const skill of skills) await putFetched(skill);
    props.onSaved();
  }
  const submit = () =>
    void task.run(async () => {
      if (found().length > 0) return add(found().filter((skill) => chosen().has(skill.id)));
      const { skills, named } = await fetchSkills(command());
      const clear = named || skills.length === 1;
      if (clear && !skills.some(exists)) return add(skills);
      setChosen(new Set(clear ? skills.map((skill) => skill.id) : []));
      setFound(skills);
    });
  const ready = () => !task.busy() && (found().length > 0 ? chosen().size > 0 : command().trim() !== "");

  return (
    <div class="form">
      <Field label="取得元" hint="GitHub のリポジトリ（owner/repo）か、skills.sh などにある npx skills add のコマンドを入力します。この PC で取得するため、Node.js が必要です">
        <input
          class="input"
          aria-label="スキルの取得元（リポジトリまたはコマンド）"
          placeholder="owner/repo または npx skills add owner/repo"
          spellcheck={false}
          value={command()}
          disabled={task.busy()}
          onInput={(e) => {
            setCommand(e.currentTarget.value);
            setFound([]);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.isComposing && ready()) submit();
          }}
        />
      </Field>
      <Show when={found().length > 0}>
        <Section label="追加するスキル" count={chosen().size} />
        <div class="list">
          <For each={found()}>
            {(skill) => (
              <label class="list-row check pick-skill">
                <input type="checkbox" checked={chosen().has(skill.id)} disabled={task.busy()} onChange={() => toggle(skill.id)} />
                <span class="list-main">
                  <span class="list-name">{skill.name}</span>
                  <span class="list-desc">{skill.description}</span>
                  <Show when={exists(skill)}>
                    <span class="dim">追加済みです。選ぶと置き換えます</span>
                  </Show>
                </span>
              </label>
            )}
          </For>
        </div>
      </Show>
      <TaskNote task={task} />
      <div class="actions">
        <button class="btn ghost muted" disabled={task.busy()} onClick={() => props.onCancel()}>
          キャンセル
        </button>
        <button class="btn primary" disabled={!ready()} onClick={submit}>
          {task.busy() ? (found().length > 0 ? "追加しています…" : "取得しています…") : "追加"}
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
  const [updating, setUpdating] = createSignal("");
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

  const updateSkill = (skill: Skill) => {
    setUpdating(skill.id);
    void task
      .run(async () => {
        const { skills } = await fetchSkills(skill.install_command!);
        const newest = skills.find((other) => other.id === skill.id);
        if (!newest) throw new Error(`取得元に ${skill.name} がありません`);
        if (newest.archive === skill.archive) return false;
        await putFetched(newest);
        await load();
        return true;
      }, (changed) => (changed ? `${skill.name} を更新しました。各ノードに配布されます` : `${skill.name} は最新です`))
      .then(() => setUpdating(""));
  };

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
            <div class="list-row">
              <div class="list-main">
                <span class="list-name">{skill.name}</span>
                <span class="list-desc">{skill.description}</span>
                <span class="dim">
                  バージョン {skill.version} · {skill.files.length} ファイル
                  {skill.install_command ? ` · ${skill.install_command}` : ""}
                </span>
              </div>
              <Show
                when={skill.install_command}
                fallback={
                  <button class="btn sm" aria-label={`スキル ${skill.name} を差し替え`} disabled={task.busy()} onClick={() => uploadSkill(skill.id)}>
                    差し替え
                  </button>
                }
              >
                {/* A fetch lets go of the one before, which the form may still choose from. */}
                <button
                  class="btn sm"
                  aria-label={`スキル ${skill.name} を更新`}
                  disabled={task.busy() || editing() === "new-skill"}
                  onClick={() => updateSkill(skill)}
                >
                  {updating() === skill.id ? "確認中…" : "更新"}
                </button>
              </Show>
              <ConfirmButton label="削除" confirm="スキルを削除する" disabled={task.busy()} onConfirm={() => remove("skill", skill.id)} />
            </div>
          )}
        </For>
      </div>
      <Show
        when={editing() === "new-skill"}
        fallback={
          <div class="actions start">
            <button class="btn" disabled={task.busy()} onClick={() => uploadSkill()}>
              フォルダから追加
            </button>
            <button
              class="btn"
              disabled={task.busy()}
              onClick={() => {
                task.clear();
                setEditing("new-skill");
              }}
            >
              リポジトリかコマンドで追加
            </button>
          </div>
        }
      >
        {/* Some may have been added before one failed. */}
        <SkillCommandForm skills={skills()} onSaved={saved} onCancel={() => void task.run(load)} />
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
