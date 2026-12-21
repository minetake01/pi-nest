import { For, Show, createSignal, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { open } from "@tauri-apps/plugin-dialog";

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

  return (
    <div class="settings">
      <div class="settings-head">
        <strong>設定</strong>
        <button onClick={() => props.onClose()}>閉じる</button>
      </div>
      <div class="settings-tabs">
        <button class={section() === "connection" ? "tab active" : "tab"} onClick={() => setSection("connection")}>
          接続
        </button>
        <button class={section() === "node" ? "tab active" : "tab"} onClick={() => setSection("node")}>
          ローカルノード
        </button>
        <button class={section() === "sidecar" ? "tab active" : "tab"} onClick={() => setSection("sidecar")}>
          サイドカー
        </button>
        <button class={section() === "definitions" ? "tab active" : "tab"} onClick={() => setSection("definitions")}>
          スキルとMCP
        </button>
        <button class={section() === "memory" ? "tab active" : "tab"} onClick={() => setSection("memory")}>
          メモリ
        </button>
      </div>
      <div style={{ display: section() === "connection" ? "block" : "none" }}>
        <div class="settings-body">
          <p>接続先の Hub と UI トークンを変えて再接続します。</p>
          <input placeholder="Hub URL" value={connectUrl()} onInput={(e) => setConnectUrl(e.currentTarget.value)} />
          <input placeholder="UI token" type="password" value={connectToken()} onInput={(e) => setConnectToken(e.currentTarget.value)} />
          <div class="row">
            <button onClick={() => props.onConnect(connectUrl(), connectToken())}>再接続</button>
          </div>
        </div>
      </div>
      <div style={{ display: section() === "node" ? "block" : "none" }}>
        <div class="settings-body">
          <p>この PC で Go の実行ノードを起動します。ノードのトークンは Hub の設定で発行したものを入力してください。</p>
          <Show when={nodeError()}><div class="error">{nodeError()}</div></Show>
          <Show when={nodeStatus()}>
            <div class="notice">
              状態: {nodeStatus()!.message}
              {nodeStatus()!.pid ? ` (pid ${nodeStatus()!.pid})` : ""}
            </div>
          </Show>
          <input placeholder="ノードトークン" type="password" value={nodeToken()} onInput={(e) => setNodeToken(e.currentTarget.value)} />
          <input
            placeholder="ノード ID"
            value={nodeIdInput()}
            onInput={(e) => {
              setNodeIdInput(e.currentTarget.value);
              localStorage.setItem("pinest.nodeId", e.currentTarget.value);
            }}
          />
          <input
            placeholder="状態ディレクトリ（省略可）"
            value={nodeStateDir()}
            onInput={(e) => {
              setNodeStateDir(e.currentTarget.value);
              localStorage.setItem("pinest.nodeStateDir", e.currentTarget.value);
            }}
          />
          <label>
            承認モード:
            <select
              value={approvalMode()}
              onChange={(e) => {
                setApprovalMode(e.currentTarget.value);
                localStorage.setItem("pinest.approvalMode", e.currentTarget.value);
              }}
            >
              <option value="auto_safe">auto_safe</option>
              <option value="supervised">supervised</option>
              <option value="allow_all">allow_all</option>
            </select>
          </label>
          <div class="row">
            <button onClick={() => void startLocalNode()}>起動</button>
            <button onClick={() => void stopLocalNode()}>停止</button>
            <button onClick={() => void refreshLocalNode()}>状態を確認</button>
          </div>
        </div>
      </div>
      <div style={{ display: section() === "sidecar" ? "block" : "none" }}>
        <div class="settings-body">
          <p>CLIProxyAPI はサブスクリプションのモデルを使うための任意のサイドカーです。ノードがインストール・起動・更新と認証情報の管理を行います。</p>
          <Show when={sidecarError()}><div class="error">{sidecarError()}</div></Show>
          <Show when={sidecarNotice()}><div class="notice">{sidecarNotice()}</div></Show>
          <Show when={status()}>
            <table class="kv">
              <tbody>
                <tr><th>バージョン</th><td>{status()!.version || "未インストール"}</td></tr>
                <tr><th>状態</th><td>{status()!.running ? "稼働中" : "停止"}</td></tr>
                <tr><th>最新</th><td>{status()!.latest || "不明"}{status()!.update_available ? "（更新あり）" : ""}</td></tr>
              </tbody>
            </table>
          </Show>
          <div class="row">
            <button disabled={busy()} onClick={() => void refreshSidecar()}>更新を確認</button>
            <button disabled={busy() || !!status()?.installed} onClick={() => void runSidecar("nodes.sidecar_install", "インストールしました")}>インストール</button>
            <button disabled={busy() || !status()?.update_available} onClick={() => void runSidecar("nodes.sidecar_update", "更新しました")}>更新を適用</button>
          </div>
          <h4>サブスクリプション</h4>
          <Show when={!oauthUrl()}>
            <button disabled={busy()} onClick={() => void startOAuth()}>Codex でログイン</button>
          </Show>
          <Show when={oauthUrl()}>
            <div class="oauth-url">{oauthUrl()}</div>
            <div class="row">
              <button onClick={() => void invoke("open_url", { url: oauthUrl() })}>ブラウザで開く</button>
              <button onClick={() => void pollOAuth()}>状態を確認</button>
              <button onClick={() => void cancelOAuth()}>キャンセル</button>
            </div>
            <input placeholder="ブラウザで遷移した先の URL" value={redirect()} onInput={(e) => setRedirect(e.currentTarget.value)} />
            <button onClick={() => void submitRedirect()}>この URL を送る</button>
          </Show>
          <Show when={oauthMessage()}><div class="notice">{oauthMessage()}</div></Show>
        </div>
      </div>
      <div style={{ display: section() === "definitions" ? "block" : "none" }}>
        <div class="settings-body">
          <p>Hub に保存したスキルと MCP サーバーの定義は、すべてのノードに配布されます。</p>
          <Show when={defError()}><div class="error">{defError()}</div></Show>
          <Show when={defNotice()}><div class="notice">{defNotice()}</div></Show>
          <div class="row">
            <button onClick={() => void loadDefinitions()}>一覧を更新</button>
            <button onClick={() => void uploadSkillFolder()}>フォルダからスキルを追加</button>
          </div>
          <h4>スキル</h4>
          <For each={skills()}>
            {(skill) => (
              <div class="definition-row">
                <span>{skill.name} — {skill.description}</span>
                <span class="dim">v{skill.version} / {skill.source} / ファイル{skill.files}</span>
                <button onClick={() => void deleteDefinition("skills", skill.id)}>削除</button>
              </div>
            )}
          </For>
          <h4>MCP サーバー</h4>
          <For each={mcps()}>
            {(server) => (
              <div class="definition-row">
                <span>{server.name} — {server.url || server.command.join(" ")}</span>
                <span class="dim">v{server.version} / ファイル{server.files}</span>
                <button onClick={() => void deleteDefinition("mcp-servers", server.id)}>削除</button>
              </div>
            )}
          </For>
          <h4>定義を追加・置き換え</h4>
          <input placeholder="ID（英数字の短い名前）" value={defId()} onInput={(e) => setDefId(e.currentTarget.value)} />
          <textarea placeholder="定義の JSON を貼り付け" value={defJson()} onInput={(e) => setDefJson(e.currentTarget.value)} />
          <div class="row">
            <button onClick={() => void saveDefinition("skills")}>スキルとして保存</button>
            <button onClick={() => void saveDefinition("mcp-servers")}>MCP として保存</button>
          </div>
        </div>
      </div>
      <div style={{ display: section() === "memory" ? "block" : "none" }}>
        <div class="settings-body">
          <p>Hub が保持する記憶と Memory Runner の実行記録です。</p>
          <Show when={memoryError()}><div class="error">{memoryError()}</div></Show>
          <div class="row"><button onClick={() => void loadMemory()}>読み直す</button></div>
          <For each={memoryScopes()}>
            {(scope: any) => (
              <div>
                <h4>
                  {scope.scope} <span class="dim">版 {scope.revision} / パッチ {scope.applied_patches}</span>
                </h4>
                <For each={scope.units ?? []}>
                  {(unit: any) => (
                    <div class="definition-row">
                      <span>{unit.content}</span>
                      <span class="dim">{unit.id}</span>
                    </div>
                  )}
                </For>
                <Show when={(scope.units ?? []).length === 0}>
                  <div class="dim">記憶はありません</div>
                </Show>
              </div>
            )}
          </For>
          <h4>Memory Runner の実行</h4>
          <For each={memoryRuns()}>
            {(run: any) => (
              <div class="definition-row">
                <span>{run.run_id}</span>
                <span class="dim">{run.status} / {run.event_count} 件</span>
              </div>
            )}
          </For>
        </div>
      </div>
    </div>
  );
}
