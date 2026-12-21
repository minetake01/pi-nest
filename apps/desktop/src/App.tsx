import { For, Show, createMemo, createSignal, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import Settings from "./Settings";
import Transcript, { type CanonicalEvent, usageLine } from "./Transcript";
import { Badge, Banner, Dot, Field, Note, SearchField, Section, Spinner, StatusBadge, TitleBar, relativeTime } from "./design/components";
import { Icon } from "./design/icons";

type NodeSummary = {
  node_id: string;
  host_os?: string;
  online?: boolean;
  name?: string;
};

type SessionSummary = {
  session_id: string;
  node_id: string;
  project_id?: string | null;
  title?: string | null;
  status?: string;
  updated_at?: string;
};

type ProjectSummary = {
  project_id: string;
  name: string;
};

type InboxRow =
  | { kind: "section"; label: string; count?: number; warn?: boolean }
  | { kind: "project"; key: string; name: string; count: number; collapsed: boolean }
  | { kind: "session"; session: SessionSummary; sub: boolean };

const titleOf = (session: SessionSummary) => session.title || session.session_id;

type PermissionRequest = {
  session_id: string;
  request_id: string;
  tool_name: string;
  title?: string;
  command?: string;
};

type ModelInfo = {
  provider: string;
  id: string;
  name?: string;
};

export default function App() {
  const [hubUrl, setHubUrl] = createSignal(localStorage.getItem("pinest.hubUrl") ?? "http://127.0.0.1:8080");
  const [token, setToken] = createSignal(localStorage.getItem("pinest.token") ?? "");
  const [connected, setConnected] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const [nodes, setNodes] = createSignal<NodeSummary[]>([]);
  const [sessions, setSessions] = createSignal<SessionSummary[]>([]);
  const [projects, setProjects] = createSignal<ProjectSummary[]>([]);
  const [collapsedProjects, setCollapsedProjects] = createSignal<ReadonlySet<string>>(new Set());
  const [selected, setSelected] = createSignal<string | null>(null);
  const [events, setEvents] = createSignal<CanonicalEvent[]>([]);
  const [input, setInput] = createSignal("");
  const [permission, setPermission] = createSignal<PermissionRequest | null>(null);
  const [streaming, setStreaming] = createSignal("");
  const [sending, setSending] = createSignal(false);
  const [models, setModels] = createSignal<ModelInfo[]>([]);
  const [currentModel, setCurrentModel] = createSignal("");
  const [showSettings, setShowSettings] = createSignal(false);

  const nodeId = () => nodes()[0]?.node_id ?? "";
  const running = () => {
    const session = sessions().find((item) => item.session_id === selected());
    return session?.status === "active" || session?.status === "awaiting_approval";
  };

  async function call<T>(method: string, params: Record<string, unknown> = {}): Promise<T> {
    return (await invoke("rpc", { method, params })) as T;
  }

  async function refreshLists() {
    const [nodeResult, sessionResult, projectResult] = await Promise.all([
      call<{ nodes: NodeSummary[] }>("nodes.list"),
      call<{ sessions: SessionSummary[] }>("sessions.list"),
      invoke<{ projects: ProjectSummary[] }>("http_get", { path: "/api/projects" }),
    ]);
    setNodes(nodeResult.nodes ?? []);
    setSessions(sessionResult.sessions ?? []);
    setProjects(projectResult.projects ?? []);
  }

  async function loadModels(node: string) {
    if (!node) return;
    try {
      const result = await call<any>("nodes.models", { node_id: node });
      setModels(result.models ?? []);
      const defaults = result.defaults;
      if (!currentModel() && defaults?.provider && defaults?.model) {
        setCurrentModel(`${defaults.provider}/${defaults.model}`);
      }
    } catch (cause) {
      setError(String(cause));
    }
  }

  async function changeModel(value: string) {
    setCurrentModel(value);
    const sessionId = selected();
    if (!sessionId) return;
    try {
      await call("sessions.set_config", {
        session_id: sessionId,
        config_id: "model",
        value,
      });
    } catch (cause) {
      setError(String(cause));
    }
  }

  async function connect(overrideUrl?: string, overrideToken?: string) {
    const url = overrideUrl ?? hubUrl();
    const uiToken = overrideToken ?? token();
    setBusy(true);
    setError("");
    try {
      localStorage.setItem("pinest.hubUrl", url);
      localStorage.setItem("pinest.token", uiToken);
      await invoke("connect", { hubUrl: url, token: uiToken });
      await call("hub.hello");
      setConnected(true);
      await refreshLists();
      await loadModels(nodeId());
    } catch (cause) {
      setError(String(cause));
      setConnected(false);
    } finally {
      setBusy(false);
    }
  }

  async function selectSession(sessionId: string) {
    setSelected(sessionId);
    setPermission(null);
    setStreaming("");
    try {
      const result = await invoke<{ events: CanonicalEvent[] }>("http_get", {
        path: `/api/events?session_id=${encodeURIComponent(sessionId)}&limit=500`,
      });
      setEvents(result.events ?? []);
      await call("sessions.subscribe", { session_id: sessionId });
      const session = sessions().find((item) => item.session_id === sessionId);
      if (session) await loadModels(session.node_id);
    } catch (cause) {
      setError(String(cause));
    }
  }

  async function createSession() {
    const node = nodes()[0];
    if (!node) {
      setError("ノードがありません");
      return;
    }
    try {
      const created = await call<{ session_id: string }>("sessions.create", {
        node_id: node.node_id,
        ...(currentModel() ? { model: currentModel() } : {}),
      });
      await refreshLists();
      await selectSession(created.session_id);
    } catch (cause) {
      setError(String(cause));
    }
  }

  async function send() {
    const text = input().trim();
    if (!text || sending()) return;
    setSending(true);
    setError("");
    try {
      let sessionId = selected();
      if (!sessionId) {
        const node = nodes()[0];
        if (!node) throw new Error("ノードがありません");
        const created = await call<{ session_id: string }>("sessions.create", {
          node_id: node.node_id,
          ...(currentModel() ? { model: currentModel() } : {}),
        });
        sessionId = created.session_id;
        setSelected(sessionId);
        await refreshLists();
      }
      setInput("");
      setStreaming("");
      if (running()) {
        await call("sessions.steer", { session_id: sessionId, text });
        await refreshLists();
      } else {
        // The prompt RPC answers when the turn ends, so it must not hold the
        // composer: the user needs to steer or cancel while it is running.
        void call("sessions.prompt", {
          session_id: sessionId,
          blocks: [{ type: "text", text }],
        })
          .catch((cause) => setError(String(cause)))
          .finally(() => void refreshLists());
        await refreshLists();
      }
    } catch (cause) {
      setError(String(cause));
    } finally {
      setSending(false);
    }
  }

  async function cancelTurn() {
    const sessionId = selected();
    if (!sessionId) return;
    try {
      await call("sessions.cancel", { session_id: sessionId });
      await refreshLists();
    } catch (cause) {
      setError(String(cause));
    }
  }

  async function respond(decision: "allow_once" | "reject_once") {
    const request = permission();
    if (!request) return;
    setPermission(null);
    try {
      await call("permissions.respond", {
        session_id: request.session_id,
        request_id: request.request_id,
        decision,
      });
    } catch (cause) {
      setError(String(cause));
    }
  }

  function applyEvent(event: CanonicalEvent) {
    if (event.session_id !== selected()) return;
    // The complete message replaces the transient streamed text.
    if (event.kind === "assistant_message") setStreaming("");
    setEvents((current) => {
      if (current.some((item) => item.event_id === event.event_id)) return current;
      return [...current, event];
    });
    if (event.kind === "assistant_message" || event.kind === "turn_usage" || event.kind === "permission") {
      void refreshLists();
    }
  }

  onSettled(() => {
    void (async () => {
      await listen<any>("hub-event", (payload) => {
        const message = payload.payload;
        if (message.method === "hub.event" && message.params?.event) {
          applyEvent(message.params.event as CanonicalEvent);
        } else if (message.method === "session.permission_requested") {
          const request = message.params as PermissionRequest;
          if (request.session_id === selected()) setPermission(request);
        } else if (message.method === "session.stream") {
          const params = message.params;
          if (params.session_id === selected() && params.kind === "text") {
            setStreaming((current) => current + (params.text ?? ""));
          }
        }
      });
      await listen("hub-closed", () => {
        setConnected(false);
        setError("Hub との接続が切れました");
      });
      try {
        const args = await invoke<{ hubUrl: string; token: string; nodeId: string }>("startup_args");
        if (args.hubUrl && args.token && !connected()) {
          setHubUrl(args.hubUrl);
          setToken(args.token);
          await connect(args.hubUrl, args.token);
        }
      } catch (cause) {
        setError(String(cause));
      }
    })();
  });

  const [query, setQuery] = createSignal("");
  const [now, setNow] = createSignal(Date.now());
  onSettled(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  });

  const selectedSession = () => sessions().find((item) => item.session_id === selected());
  const projectName = (projectId: string | null) =>
    projectId === null
      ? "プロジェクトなし"
      : (projects().find((project) => project.project_id === projectId)?.name ?? projectId);

  function toggleProject(key: string) {
    setCollapsedProjects((current) => {
      const next = new Set(current);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  /**
   * 要対応, 実行中, then 最近: what needs a person first. Only 最近 is folded
   * by project; the action queues stay one press away however many projects
   * there are.
   */
  const inbox = createMemo<InboxRow[]>(() => {
    const needle = query().trim().toLowerCase();
    const matching = sessions()
      .filter((session) => !needle || titleOf(session).toLowerCase().includes(needle))
      .sort((a, b) => (b.updated_at ?? "").localeCompare(a.updated_at ?? ""));
    const waiting = matching.filter((session) => session.status === "awaiting_approval");
    const running = matching.filter((session) => session.status === "active");
    const recent = matching.filter(
      (session) => session.status !== "active" && session.status !== "awaiting_approval",
    );

    const rows: InboxRow[] = [];
    if (waiting.length > 0) {
      rows.push({ kind: "section", label: "要対応", warn: true, count: waiting.length });
      for (const session of waiting) rows.push({ kind: "session", session, sub: false });
    }
    if (running.length > 0) {
      rows.push({ kind: "section", label: "実行中", count: running.length });
      for (const session of running) rows.push({ kind: "session", session, sub: false });
    }
    if (recent.length > 0) {
      rows.push({ kind: "section", label: "最近" });
      // The first encounter is the most recently updated session, so groups
      // stand in the same recency order as the sessions they hold.
      const groups = new Map<string, { key: string; name: string; sessions: SessionSummary[] }>();
      for (const session of recent) {
        const key = session.project_id ?? "";
        let group = groups.get(key);
        if (group === undefined) {
          group = { key, name: projectName(session.project_id ?? null), sessions: [] };
          groups.set(key, group);
        }
        group.sessions.push(session);
      }
      for (const group of groups.values()) {
        const collapsed = collapsedProjects().has(group.key);
        rows.push({ kind: "project", key: group.key, name: group.name, count: group.sessions.length, collapsed });
        if (!collapsed) {
          for (const session of group.sessions) rows.push({ kind: "session", session, sub: true });
        }
      }
    }
    return rows;
  });

  const onlineNodes = () => nodes().filter((node) => node.online !== false);
  const nodeSummary = () => {
    const up = onlineNodes().length;
    const all = nodes().length;
    if (all === 0) return "ノードなし";
    if (up === all) return onlineNodes().map((node) => node.name ?? node.node_id).join(", ");
    return `オンライン ${up}/${all}`;
  };

  return (
    <div class="app">
      <aside class="sidebar">
        <div class="brand">
          <span class="brand-name">PiNest</span>
          <button class="btn" disabled={!connected()} onClick={() => void createSession()}>
            ＋ 新規
          </button>
        </div>
        <div class="sidebar-search">
          <SearchField value={query()} placeholder="セッションを検索" onInput={setQuery} />
        </div>
        <div class="inbox">
          <For each={inbox()}>
            {(row) => {
              switch (row.kind) {
                case "section":
                  return <Section label={row.label} count={row.count} warn={row.warn} />;
                case "project":
                  return (
                    <button
                      class="project-row row-btn"
                      aria-expanded={row.collapsed ? "false" : "true"}
                      onClick={() => toggleProject(row.key)}
                    >
                      <Icon name={row.collapsed ? "triangle-right" : "triangle-down"} size={10} />
                      <span class="project-name">{row.name}</span>
                      <Show when={row.collapsed}>
                        <span class="project-count">{row.count}</span>
                      </Show>
                    </button>
                  );
                case "session":
                  return (
                    <button
                      class={`session-row row-btn${row.sub ? " sub" : ""}${
                        selected() === row.session.session_id ? " selected" : ""
                      }`}
                      onClick={() => void selectSession(row.session.session_id)}
                    >
                      <Show when={row.session.status === "awaiting_approval" || row.session.status === "active"}>
                        <span class="mark">
                          <Show when={row.session.status === "awaiting_approval"} fallback={<Spinner />}>
                            <Dot tone="warn" />
                          </Show>
                        </span>
                      </Show>
                      <span class="session-title">{titleOf(row.session)}</span>
                      <span class="time">{relativeTime(row.session.updated_at, now())}</span>
                    </button>
                  );
                default:
                  return null;
              }
            }}
          </For>
          <Show when={connected() && sessions().length === 0}>
            <div class="inbox-empty dim">セッションはまだありません</div>
          </Show>
        </div>
        <footer class="sidebar-foot">
          <Dot tone={connected() ? "ok" : "warn"} />
          <span class="muted">{connected() ? "接続中" : busy() ? "接続しています" : "未接続"}</span>
          <span class="faint">·</span>
          <span class="foot-nodes">
            <Dot tone={onlineNodes().length > 0 ? "ok" : undefined} />
            <span class="muted">{nodeSummary()}</span>
          </span>
          <button class="icon-btn" aria-label="一覧を更新" disabled={!connected()} onClick={() => void refreshLists()}>
            <Icon name="refresh" size={12} />
          </button>
          <button class="icon-btn" aria-label="設定" disabled={!connected()} onClick={() => setShowSettings(true)}>
            <Icon name="gear" size={12} />
          </button>
        </footer>
      </aside>
      <main class="main">
        <Show
          when={connected()}
          fallback={
            <div class="connect">
              <div class="connect-card">
                <div class="connect-title">Hub に接続</div>
                <Field label="Hub URL">
                  <input class="input" value={hubUrl()} onInput={(e) => setHubUrl(e.currentTarget.value)} />
                </Field>
                <Field label="UI トークン" hint="hub:ui スコープのトークン">
                  <input class="input" type="password" value={token()} onInput={(e) => setToken(e.currentTarget.value)} />
                </Field>
                <Show when={error()}>
                  <Note tone="error">{error()}</Note>
                </Show>
                <div class="connect-actions">
                  <button class="btn primary" disabled={busy()} onClick={() => void connect()}>
                    接続
                  </button>
                </div>
              </div>
            </div>
          }
        >
          <TitleBar
            title={selectedSession() ? titleOf(selectedSession()!) : "新規セッション"}
            describe={
              <Show when={selectedSession()}>
                <StatusBadge status={selectedSession()!.status} />
                <span class="describe">{selectedSession()!.node_id}</span>
              </Show>
            }
          />
          <Show when={error()}>
            <Banner
              tone="error"
              action={
                <button class="btn sm ghost" onClick={() => setError("")}>
                  閉じる
                </button>
              }
            >
              {error()}
            </Banner>
          </Show>
          <div class="scroll">
            <Show
              when={selected()}
              fallback={<div class="empty-hint">最初の指示を送ると新しいセッションが始まります</div>}
            >
              <Transcript events={events()} streaming={streaming()} />
            </Show>
          </div>
          <div class="lane composer-lane">
            <Show when={permission()}>
              <div class="approval">
                <div class="approval-head">
                  <Badge tone="warn">承認待ち</Badge>
                  <span class="mono">{permission()!.tool_name}</span>
                </div>
                <Show when={permission()!.title}>
                  <div>{permission()!.title}</div>
                </Show>
                <Show when={permission()!.command}>
                  <pre class="approval-command">{permission()!.command}</pre>
                </Show>
                <div class="approval-actions">
                  <button class="btn primary sm" onClick={() => void respond("allow_once")}>
                    許可
                  </button>
                  <button class="btn danger sm" onClick={() => void respond("reject_once")}>
                    拒否
                  </button>
                </div>
              </div>
            </Show>
            <div class="composer">
              <textarea
                class="composer-input"
                rows={2}
                placeholder={running() ? "実行中です。追加の指示は介入として送られます" : "指示を入力…"}
                value={input()}
                onInput={(e) => setInput(e.currentTarget.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
                    e.preventDefault();
                    void send();
                  }
                }}
              />
              <div class="composer-bar">
                <Show when={models().length > 0}>
                  <select
                    class="model-picker"
                    disabled={running()}
                    value={currentModel()}
                    onChange={(e) => void changeModel(e.currentTarget.value)}
                  >
                    <For each={models()}>
                      {(item) => <option value={`${item.provider}/${item.id}`}>{item.name ?? item.id}</option>}
                    </For>
                  </select>
                </Show>
                <span class="spacer" />
                <Show
                  when={running()}
                  fallback={
                    <button
                      class="send"
                      aria-label="送信"
                      disabled={sending() || !input().trim()}
                      onClick={() => void send()}
                    >
                      <Icon name="arrow-up" size={14} />
                    </button>
                  }
                >
                  <button class="btn danger sm" onClick={() => void cancelTurn()}>
                    停止
                  </button>
                  <button class="send" aria-label="介入として送る" disabled={sending() || !input().trim()} onClick={() => void send()}>
                    <Icon name="arrow-up" size={14} />
                  </button>
                </Show>
              </div>
            </div>
            <Show when={selected()}>
              <div class="under">
                <For each={usageLine(events())}>{(fact) => <span>{fact}</span>}</For>
              </div>
            </Show>
          </div>
        </Show>
      </main>
      <Show when={showSettings()}>
        <Settings
          nodeId={nodeId()}
          hubUrl={hubUrl()}
          token={token()}
          onConnect={(url, value) => {
            setHubUrl(url);
            setToken(value);
            setShowSettings(false);
            void connect(url, value);
          }}
          onClose={() => setShowSettings(false)}
        />
      </Show>
    </div>
  );
}
