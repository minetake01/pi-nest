import { For, Show, createSignal, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { open } from "@tauri-apps/plugin-dialog";
import { Badge, Dialog, Dot, Field, Kv, Note, Quote, Section } from "./design/components";
import { Icon } from "./design/icons";

type SidecarStatus = {
  installed: boolean;
  version: string;
  running: boolean;
  latest: string;
  update_available: boolean;
};

type SkillRow = {
  id: string;
  name: string;
  description: string;
  source: string;
  version: number;
  files: number;
};

type McpRow = {
  id: string;
  name: string;
  command: string[];
  url: string;
  version: number;
  files: number;
};

async function rpc<T>(method: string, params: Record<string, unknown> = {}): Promise<T> {
  return (await invoke("rpc", { method, params })) as T;
}

export default function Settings(props: {
  nodeId: string;
  hubUrl: string;
  token: string;
  onConnect: (hubUrl: string, token: string) => void;
  onClose: () => void;
}) {
  const [section, setSection] = createSignal<"connection" | "node" | "sidecar" | "definitions" | "memory">("connection");
  const [connectUrl, setConnectUrl] = createSignal(props.hubUrl);
  const [connectToken, setConnectToken] = createSignal(props.token);

  const [nodeToken, setNodeToken] = createSignal("");
  const [nodeIdInput, setNodeIdInput] = createSignal(localStorage.getItem("pinest.nodeId") ?? "gui-local");
  const [nodeStateDir, setNodeStateDir] = createSignal(localStorage.getItem("pinest.nodeStateDir") ?? "");
  const [approvalMode, setApprovalMode] = createSignal(localStorage.getItem("pinest.approvalMode") ?? "auto_safe");
  const [nodeStatus, setNodeStatus] = createSignal<{ running: boolean; pid: number | null; message: string } | null>(null);
  const [nodeError, setNodeError] = createSignal("");

  async function refreshLocalNode() {
    try {
      setNodeStatus(await invoke("local_node_status"));
    } catch (cause) {
      setNodeError(String(cause));
    }
  }

  async function startLocalNode() {
    setNodeError("");
    try {
      setNodeStatus(
        await invoke("start_local_node", {
          nodeToken: nodeToken(),
          nodeId: nodeIdInput(),
          stateDir: nodeStateDir(),
          approvalMode: approvalMode(),
        }),
      );
    } catch (cause) {
      setNodeError(String(cause));
    }
  }

  async function stopLocalNode() {
    setNodeError("");
    try {
      setNodeStatus(await invoke("stop_local_node"));
    } catch (cause) {
      setNodeError(String(cause));
    }
  }

  const [status, setStatus] = createSignal<SidecarStatus | null>(null);
  const [sidecarError, setSidecarError] = createSignal("");
  const [sidecarNotice, setSidecarNotice] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [oauthUrl, setOauthUrl] = createSignal("");
  const [oauthState, setOauthState] = createSignal("");
  const [oauthMessage, setOauthMessage] = createSignal("");
  const [redirect, setRedirect] = createSignal("");

  const [skills, setSkills] = createSignal<SkillRow[]>([]);
  const [mcps, setMcps] = createSignal<McpRow[]>([]);
  const [defError, setDefError] = createSignal("");
  const [defNotice, setDefNotice] = createSignal("");
  const [defId, setDefId] = createSignal("");
  const [defJson, setDefJson] = createSignal("");

  const [memoryScopes, setMemoryScopes] = createSignal<any[]>([]);
  const [memoryRuns, setMemoryRuns] = createSignal<any[]>([]);
  const [memoryError, setMemoryError] = createSignal("");

  async function loadMemory() {
    setMemoryError("");
    try {
      const [memory, runs] = await Promise.all([
        invoke<any>("http_get", { path: "/api/memory" }),
        invoke<any>("http_get", { path: "/api/memory-runs?limit=20" }),
      ]);
      setMemoryScopes(memory.scopes ?? []);
      setMemoryRuns(runs.runs ?? []);
    } catch (cause) {
      setMemoryError(String(cause));
    }
  }

  async function refreshSidecar() {
    setBusy(true);
    setSidecarError("");
    try {
      setStatus(await rpc<SidecarStatus>("nodes.sidecar_status", { node_id: props.nodeId }));
    } catch (cause) {
      setSidecarError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  async function runSidecar(method: string, notice: string) {
    setBusy(true);
    setSidecarError("");
    setSidecarNotice("");
    try {
      setStatus(await rpc<SidecarStatus>(method, { node_id: props.nodeId }));
      setSidecarNotice(notice);
    } catch (cause) {
      setSidecarError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  async function startOAuth() {
    setBusy(true);
    setSidecarError("");
    setSidecarNotice("");
    setOauthMessage("");
    try {
      const start = await rpc<{ url: string; state: string }>("nodes.sidecar_oauth_start", {
        node_id: props.nodeId,
        provider: "codex",
      });
      setOauthUrl(start.url);
      setOauthState(start.state);
      setOauthMessage("ブラウザで認証を完了し、遷移先の URL を貼り付けてください");
    } catch (cause) {
      setSidecarError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  async function pollOAuth() {
    try {
      const result = await rpc<any>("nodes.sidecar_oauth_status", {
        node_id: props.nodeId,
        state: oauthState(),
      });
      setOauthMessage(result?.status === "ok" ? "認証の完了を確認しています" : JSON.stringify(result));
    } catch (cause) {
      setSidecarError(String(cause));
    }
  }

  async function submitRedirect() {
    setSidecarError("");
    try {
      const result = await rpc<any>("nodes.sidecar_oauth_callback", {
        node_id: props.nodeId,
        redirect_url: redirect(),
      });
      setOauthMessage(result?.status === "ok" ? "ログインが完了しました" : JSON.stringify(result));
    } catch (cause) {
      setSidecarError(String(cause));
    }
  }

  async function cancelOAuth() {
    try {
      await rpc("nodes.sidecar_oauth_cancel", { node_id: props.nodeId, state: oauthState() });
      setOauthUrl("");
      setOauthState("");
      setOauthMessage("");
      setSidecarNotice("ログインをキャンセルしました");
    } catch (cause) {
      setSidecarError(String(cause));
    }
  }

  async function loadDefinitions() {
    setDefError("");
    try {
      const result = await invoke<any>("http_get", { path: "/api/definitions" });
      // The manifest carries the file list; the rows show only how many files
      // a definition has.
      setSkills(
        (result.skills ?? []).map((skill: any) => ({
          ...skill,
          files: Array.isArray(skill.files) ? skill.files.length : Number(skill.files ?? 0),
        })),
      );
      setMcps(
        (result.mcp_servers ?? []).map((server: any) => ({
          ...server,
          files: Array.isArray(server.files) ? server.files.length : Number(server.files ?? 0),
        })),
      );
    } catch (cause) {
      setDefError(String(cause));
    }
  }

  async function saveDefinition(kind: "skills" | "mcp-servers") {
    setDefError("");
    setDefNotice("");
    let parsed: unknown;
    try {
      parsed = JSON.parse(defJson());
    } catch {
      setDefError("JSON として読めません");
      return;
    }
    try {
      await invoke("http_json", {
        method: "PUT",
        path: `/api/definitions/${kind}/${defId()}`,
        body: parsed,
      });
      setDefNotice("保存しました");
      setDefJson("");
      await loadDefinitions();
    } catch (cause) {
      setDefError(String(cause));
    }
  }

  async function deleteDefinition(kind: "skills" | "mcp-servers", id: string) {
    setDefError("");
    setDefNotice("");
    try {
      await invoke("http_json", {
        method: "DELETE",
        path: `/api/definitions/${kind}/${id}`,
        body: null,
      });
      setDefNotice("削除しました");
      await loadDefinitions();
    } catch (cause) {
      setDefError(String(cause));
    }
  }

  async function uploadSkillFolder() {
    setDefError("");
    setDefNotice("");
    try {
      const selected = await open({ directory: true, multiple: false, title: "スキルのフォルダを選択" });
      if (typeof selected !== "string") return;
      const files = await invoke<{ path: string; content_base64: string }[]>("read_folder", {
        path: selected,
      });
      const name = selected.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? "skill";
      const id = name.toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "");
      if (!id) throw new Error("フォルダ名を ID に使えません");
      let description = "";
      const skillFile = files.find((file) => file.path.toLowerCase() === "skill.md");
      if (skillFile) {
        const bytes = Uint8Array.from(atob(skillFile.content_base64), (c) => c.charCodeAt(0));
        const content = new TextDecoder().decode(bytes);
        const match = content.match(/^description:\s*(.+)$/m);
        if (match) description = match[1].trim();
      }
      await invoke("http_json", {
        method: "PUT",
        path: `/api/definitions/skills/${id}`,
        body: { name, description, source: "folder", install_command: null, files },
      });
      setDefNotice(`スキル ${id} をアップロードしました`);
      await loadDefinitions();
    } catch (cause) {
      setDefError(String(cause));
    }
  }

  onSettled(() => {
    void refreshSidecar();
    void loadDefinitions();
    void refreshLocalNode();
    void loadMemory();
  });

  const sections = [
    { id: "connection", label: "接続" },
    { id: "node", label: "ローカルノード" },
    { id: "sidecar", label: "サイドカー" },
    { id: "definitions", label: "スキルと MCP" },
    { id: "memory", label: "メモリ" },
  ] as const;
  const title = () => sections.find((item) => item.id === section())!.label;

  return (
    <Dialog title="設定" onClose={() => props.onClose()}>
      <div class="settings-body">
        <nav class="settings-nav" role="tablist">
          <For each={sections}>
            {(item) => (
              <button
                class={`settings-nav-row row-btn${section() === item.id ? " on" : ""}`}
                role="tab"
                aria-selected={section() === item.id ? "true" : "false"}
                onClick={() => setSection(item.id)}
              >
                {item.label}
              </button>
            )}
          </For>
        </nav>
        <div class="settings-page">
          <div class="settings-content">
            <div class="settings-title">{title()}</div>
            <Show when={section() === "connection"}>
              <p class="lead">接続先の Hub と UI トークンを変えて再接続します。</p>
              <Field label="Hub URL">
                <input class="input" value={connectUrl()} onInput={(e) => setConnectUrl(e.currentTarget.value)} />
              </Field>
              <Field label="UI トークン">
                <input class="input" type="password" value={connectToken()} onInput={(e) => setConnectToken(e.currentTarget.value)} />
              </Field>
              <div class="actions">
                <button class="btn primary" onClick={() => props.onConnect(connectUrl(), connectToken())}>
                  再接続
                </button>
              </div>
            </Show>
            <Show when={section() === "node"}>
              <p class="lead">この PC で Go の実行ノードを起動します。ノードのトークンは Hub の設定で発行したものを入力してください。</p>
              <Show when={nodeStatus()}>
                <Kv
                  keyWidth={128}
                  rows={[
                    {
                      key: "状態",
                      value: (
                        <span class="inline">
                          <Dot tone={nodeStatus()!.running ? "ok" : undefined} />
                          {nodeStatus()!.message}
                          {nodeStatus()!.pid ? ` (pid ${nodeStatus()!.pid})` : ""}
                        </span>
                      ),
                    },
                  ]}
                />
              </Show>
              <Field label="ノードトークン">
                <input class="input" type="password" value={nodeToken()} onInput={(e) => setNodeToken(e.currentTarget.value)} />
              </Field>
              <Field label="ノード ID">
                <input
                  class="input"
                  value={nodeIdInput()}
                  onInput={(e) => {
                    setNodeIdInput(e.currentTarget.value);
                    localStorage.setItem("pinest.nodeId", e.currentTarget.value);
                  }}
                />
              </Field>
              <Field label="状態ディレクトリ" hint="空なら既定の場所を使います">
                <input
                  class="input"
                  value={nodeStateDir()}
                  onInput={(e) => {
                    setNodeStateDir(e.currentTarget.value);
                    localStorage.setItem("pinest.nodeStateDir", e.currentTarget.value);
                  }}
                />
              </Field>
              <Field label="承認モード">
                <select
                  class="select"
                  value={approvalMode()}
                  onChange={(e) => {
                    setApprovalMode(e.currentTarget.value);
                    localStorage.setItem("pinest.approvalMode", e.currentTarget.value);
                  }}
                >
                  <option value="auto_safe">安全なものは自動で許可（auto_safe）</option>
                  <option value="supervised">すべて確認する（supervised）</option>
                  <option value="allow_all">すべて許可（allow_all）</option>
                </select>
              </Field>
              <Show when={nodeError()}>
                <Note tone="error">{nodeError()}</Note>
              </Show>
              <div class="actions">
                <button class="btn ghost muted" onClick={() => void refreshLocalNode()}>
                  状態を確認
                </button>
                <button class="btn danger" onClick={() => void stopLocalNode()}>
                  停止
                </button>
                <button class="btn primary" onClick={() => void startLocalNode()}>
                  起動
                </button>
              </div>
            </Show>
            <Show when={section() === "sidecar"}>
              <p class="lead">CLIProxyAPI はサブスクリプションのモデルを使うための任意のサイドカーです。ノードがインストール・起動・更新と認証情報の管理を行います。</p>
              <Show when={status()}>
                <Kv
                  keyWidth={128}
                  rows={[
                    { key: "バージョン", value: status()!.version || "未インストール" },
                    {
                      key: "状態",
                      value: status()!.running ? <Badge tone="ok">稼働中</Badge> : <Badge>停止</Badge>,
                    },
                    {
                      key: "最新",
                      value: (
                        <span class="inline">
                          {status()!.latest || "不明"}
                          <Show when={status()!.update_available}>
                            <Badge tone="active">更新あり</Badge>
                          </Show>
                        </span>
                      ),
                    },
                  ]}
                />
              </Show>
              <div class="actions start">
                <button class="btn" disabled={busy()} onClick={() => void refreshSidecar()}>
                  更新を確認
                </button>
                <button class="btn" disabled={busy() || !!status()?.installed} onClick={() => void runSidecar("nodes.sidecar_install", "インストールしました")}>
                  インストール
                </button>
                <button class="btn" disabled={busy() || !status()?.update_available} onClick={() => void runSidecar("nodes.sidecar_update", "更新しました")}>
                  更新を適用
                </button>
              </div>
              <Show when={sidecarError()}>
                <Note tone="error">{sidecarError()}</Note>
              </Show>
              <Show when={sidecarNotice()}>
                <Note tone="ok">{sidecarNotice()}</Note>
              </Show>
              <Section label="サブスクリプション" />
              <Show
                when={oauthUrl()}
                fallback={
                  <div class="actions start">
                    <button class="btn" disabled={busy()} onClick={() => void startOAuth()}>
                      Codex でログイン
                    </button>
                  </div>
                }
              >
                <Quote source="ブラウザで開いて認証を完了してください">
                  <span class="mono">{oauthUrl()}</span>
                </Quote>
                <div class="actions start">
                  <button class="btn" onClick={() => void invoke("open_url", { url: oauthUrl() })}>
                    ブラウザで開く
                  </button>
                  <button class="btn ghost muted" onClick={() => void pollOAuth()}>
                    状態を確認
                  </button>
                  <button class="btn ghost muted" onClick={() => void cancelOAuth()}>
                    キャンセル
                  </button>
                </div>
                <Field label="遷移先の URL">
                  <input class="input" value={redirect()} onInput={(e) => setRedirect(e.currentTarget.value)} />
                </Field>
                <div class="actions">
                  <button class="btn primary" disabled={!redirect().trim()} onClick={() => void submitRedirect()}>
                    この URL を送る
                  </button>
                </div>
              </Show>
              <Show when={oauthMessage()}>
                <Note>{oauthMessage()}</Note>
              </Show>
            </Show>
            <Show when={section() === "definitions"}>
              <p class="lead">Hub に保存したスキルと MCP サーバーの定義は、すべてのノードに配布されます。</p>
              <div class="actions start">
                <button class="btn" onClick={() => void uploadSkillFolder()}>
                  <Icon name="folder" size={13} />
                  フォルダからスキルを追加
                </button>
                <button class="btn ghost muted" onClick={() => void loadDefinitions()}>
                  一覧を更新
                </button>
              </div>
              <Show when={defError()}>
                <Note tone="error">{defError()}</Note>
              </Show>
              <Show when={defNotice()}>
                <Note tone="ok">{defNotice()}</Note>
              </Show>
              <Section label="スキル" count={skills().length} />
              <div class="list">
                <For each={skills()} fallback={<div class="list-empty dim">ありません</div>}>
                  {(skill) => (
                    <div class="list-row">
                      <div class="list-main">
                        <span class="list-name">{skill.name}</span>
                        <span class="list-desc">{skill.description}</span>
                      </div>
                      <span class="dim">
                        v{skill.version} · {skill.source} · ファイル {skill.files}
                      </span>
                      <button class="btn sm ghost danger" onClick={() => void deleteDefinition("skills", skill.id)}>
                        削除
                      </button>
                    </div>
                  )}
                </For>
              </div>
              <Section label="MCP サーバー" count={mcps().length} />
              <div class="list">
                <For each={mcps()} fallback={<div class="list-empty dim">ありません</div>}>
                  {(server) => (
                    <div class="list-row">
                      <div class="list-main">
                        <span class="list-name">{server.name}</span>
                        <span class="list-desc mono">{server.url || server.command.join(" ")}</span>
                      </div>
                      <span class="dim">
                        v{server.version} · ファイル {server.files}
                      </span>
                      <button class="btn sm ghost danger" onClick={() => void deleteDefinition("mcp-servers", server.id)}>
                        削除
                      </button>
                    </div>
                  )}
                </For>
              </div>
              <Section label="定義を追加・置き換え" />
              <Field label="ID" hint="英数字の短い名前">
                <input class="input" value={defId()} onInput={(e) => setDefId(e.currentTarget.value)} />
              </Field>
              <Field label="定義の JSON">
                <textarea class="textarea" value={defJson()} onInput={(e) => setDefJson(e.currentTarget.value)} />
              </Field>
              <div class="actions">
                <button class="btn" disabled={!defId().trim()} onClick={() => void saveDefinition("mcp-servers")}>
                  MCP として保存
                </button>
                <button class="btn" disabled={!defId().trim()} onClick={() => void saveDefinition("skills")}>
                  スキルとして保存
                </button>
              </div>
            </Show>
            <Show when={section() === "memory"}>
              <p class="lead">Hub が保持する記憶と Memory Runner の実行記録です。</p>
              <div class="actions start">
                <button class="btn ghost muted" onClick={() => void loadMemory()}>
                  読み直す
                </button>
              </div>
              <Show when={memoryError()}>
                <Note tone="error">{memoryError()}</Note>
              </Show>
              <For each={memoryScopes()}>
                {(scope: any) => (
                  <>
                    <div class="section">
                      <span>{scope.scope}</span>
                      <span class="count">
                        版 {scope.revision} · パッチ {scope.applied_patches}
                      </span>
                    </div>
                    <div class="list">
                      <For each={scope.units ?? []} fallback={<div class="list-empty dim">記憶はありません</div>}>
                        {(unit: any) => (
                          <div class="list-row">
                            <span class="list-desc base">{unit.content}</span>
                            <span class="dim mono">{unit.id}</span>
                          </div>
                        )}
                      </For>
                    </div>
                  </>
                )}
              </For>
              <Section label="Memory Runner の実行" count={memoryRuns().length} />
              <div class="list">
                <For each={memoryRuns()} fallback={<div class="list-empty dim">ありません</div>}>
                  {(run: any) => (
                    <div class="list-row">
                      <span class="list-desc mono base">{run.run_id}</span>
                      <Badge tone={run.status === "failed" ? "error" : run.status === "completed" ? "ok" : "plain"}>{run.status}</Badge>
                      <span class="dim">{run.event_count} 件</span>
                    </div>
                  )}
                </For>
              </div>
            </Show>
          </div>
        </div>
      </div>
    </Dialog>
  );
}