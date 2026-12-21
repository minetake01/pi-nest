import { For, Show, createSignal, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import Settings from "./Settings";

type NodeSummary = {
  node_id: string;
  host_os?: string;
  online?: boolean;
  name?: string;
};

type SessionSummary = {
  session_id: string;
  node_id: string;
  title?: string | null;
  status?: string;
};

type CanonicalEvent = {
  event_id: string;
  session_id: string;
  ts: string;
  actor: string;
  kind: string;
  payload: Record<string, any>;
};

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
    const nodeResult = await call<{ nodes: NodeSummary[] }>("nodes.list");
    setNodes(nodeResult.nodes ?? []);
    const sessionResult = await call<{ sessions: SessionSummary[] }>("sessions.list");
    setSessions(sessionResult.sessions ?? []);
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

  function summary(event: CanonicalEvent): string {
    switch (event.kind) {
      case "tool_call":
        return `${event.payload.name ?? "tool"} ${JSON.stringify(event.payload.input ?? {}).slice(0, 200)}`;
      case "tool_result":
        return `${event.payload.name ?? "tool"} → ${String(event.payload.text ?? "").slice(0, 400)}`;
      case "permission":
        return `${event.payload.tool_name ?? "tool"}: ${event.payload.decision ?? ""} (${event.payload.decided_by ?? ""})`;
      case "turn_usage":
        return `usage ${event.payload.total_tokens ?? 0} tokens`;
      case "session_monitor_note":
        return `${event.payload.content ?? ""}\n(${event.payload.phase ?? ""} / ${event.payload.model ?? ""})`;
      case "compaction":
        return String(event.payload.summary ?? "");
      case "session_meta":
        return `${event.payload.cwd ?? ""} ${event.payload.model ?? ""}`.trim();
      case "thought":
        return event.payload.text ?? "";
      default:
        return event.payload.text ?? "";
    }
  }

  return (
    <div class="app">
      <header class="topbar">
        <strong>PiNest</strong>
        <Show when={!connected()}>
          <input placeholder="Hub URL" value={hubUrl()} onInput={(e) => setHubUrl(e.currentTarget.value)} />
          <input placeholder="UI token" type="password" value={token()} onInput={(e) => setToken(e.currentTarget.value)} />
          <button disabled={busy()} onClick={() => void connect()}>
            接続
          </button>
        </Show>
        <Show when={connected()}>
          <span class="status">接続中 · {nodes().length} ノード</span>
          <button onClick={() => setShowSettings(true)}>設定</button>
          <button onClick={() => void refreshLists()}>更新</button>
        </Show>
      </header>
      <Show when={error()}>
        <div class="error">{error()}</div>
      </Show>
      <div class="body">
        <aside class="sidebar">
          <button class="new" onClick={() => void createSession()}>
            + 新規セッション
          </button>
          <For each={sessions()}>
            {(session) => (
              <button
                class={selected() === session.session_id ? "session active" : "session"}
                onClick={() => void selectSession(session.session_id)}
              >
                <span class="session-title">{session.title ?? session.session_id}</span>
                <span class="session-status">{session.status ?? ""}</span>
              </button>
            )}
          </For>
        </aside>
        <main class="chat">
          <Show when={selected()} fallback={<div class="placeholder">セッションを選択してください</div>}>
            <div class="transcript">
              <For each={events()}>
                {(event) => (
                  <div class={`event ${event.kind} ${event.actor}`}>
                    <Show when={event.kind === "user_message" || event.kind === "assistant_message"}>
                      <div class="bubble">{event.payload.text}</div>
                    </Show>
                    <Show when={event.kind !== "user_message" && event.kind !== "assistant_message"}>
                      <div class="meta">{event.kind}</div>
                      <pre class="event-text">{summary(event)}</pre>
                    </Show>
                  </div>
                )}
              </For>
              <Show when={streaming()}>
                <div class="event assistant_message agent">
                  <div class="bubble">{streaming()}</div>
                </div>
              </Show>
            </div>
            <Show when={permission()}>
              <div class="permission">
                <strong>承認が必要です: {permission()!.tool_name}</strong>
                <div>{permission()!.title}</div>
                <pre>{permission()!.command}</pre>
                <button onClick={() => void respond("allow_once")}>許可</button>
                <button onClick={() => void respond("reject_once")}>拒否</button>
              </div>
            </Show>
            <div class="composer">
              <Show when={models().length > 0}>
                <select
                  value={currentModel()}
                  onChange={(e) => void changeModel(e.currentTarget.value)}
                >
                  <For each={models()}>
                    {(item) => (
                      <option value={`${item.provider}/${item.id}`}>
                        {item.name ?? item.id} ({item.provider})
                      </option>
                    )}
                  </For>
                </select>
              </Show>
              <textarea
                placeholder="指示を入力…"
                value={input()}
                onInput={(e) => setInput(e.currentTarget.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.shiftKey) {
                    e.preventDefault();
                    void send();
                  }
                }}
              />
              <Show when={running()}>
                <button onClick={() => void cancelTurn()}>停止</button>
              </Show>
              <button disabled={sending() || !input().trim()} onClick={() => void send()}>
                {running() ? "差し込み" : "送信"}
              </button>
            </div>
          </Show>
        </main>
      </div>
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
