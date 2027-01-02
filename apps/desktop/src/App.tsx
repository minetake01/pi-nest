import { Show, createMemo, createSignal, flush, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import { open } from "@tauri-apps/plugin-dialog";
import Composer, { type Attachment } from "./Composer";
import type { HeardCall } from "./VoiceInput";
import { reasonOf } from "./format";
import Connect, { type Enrollment } from "./Connect";
import FolderDialog from "./FolderDialog";
import ImageViewer, { closeImage } from "./ImageViewer";
import MemoryPage, { MemoryTitle, createMemoryView } from "./MemoryPage";
import NewSession, { createNewPlace } from "./NewSession";
import PermissionCard from "./PermissionCard";
import MoveDialog from "./MoveDialog";
import ProjectDialog from "./ProjectDialog";
import SessionDialog from "./SessionDialog";
import SessionLog from "./SessionLog";
import SessionMemory from "./SessionMemory";
import SessionStats from "./SessionStats";
import SessionTitle, { type SessionTab } from "./SessionTitle";
import Settings, { type SectionId } from "./settings/Settings";
import Sidebar from "./Sidebar";
import WindowBar from "./WindowBar";
import { Banner } from "./design/components";
import { Icon } from "./design/icons";
import {
  CODES_PENDING,
  link,
  rpc,
  titleOf,
  type EventTarget,
  type HubEvent,
  type Links,
  type Pairing,
  type PermissionRequest,
} from "./hub";
import { createLists } from "./lists";
import { createOpenedSession } from "./openedSession";
import { createRunConfig } from "./runConfig";

export default function App() {
  const [hubUrl, setHubUrl] = createSignal("");
  const [setupCode, setSetupCode] = createSignal("");
  const [started, setStarted] = createSignal(false);
  /** What this GUI has to do before the Hub takes it. */
  const [enrollment, setEnrollment] = createSignal<Enrollment | null>(null);
  const [codesPending, setCodesPending] = createSignal(false);
  const [pairings, setPairings] = createSignal<Pairing[]>([]);
  const [hubVersion, setHubVersion] = createSignal("");
  /** Whether the screens can be used. With a node in reach that needs no Hub. */
  const [connected, setConnected] = createSignal(false);
  const [links, setLinks] = createSignal<Links>({ hub: false, nodes: {} });
  const [editConnection, setEditConnection] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const [showSettings, setShowSettings] = createSignal<SectionId | null>(null);
  /** The node the settings open with; empty for the one in use. */
  const [settingsNode, setSettingsNode] = createSignal("");
  const [openProject, setOpenProject] = createSignal<string | null>(null);
  /** The session whose settings are open, which need not be the selected one. */
  const [managedSession, setManagedSession] = createSignal<string | null>(null);
  /** The session that is being given another project. */
  const [movedSession, setMovedSession] = createSignal<string | null>(null);
  /** The node this app runs on this PC; null when it was started without one. */
  const [localNodeId, setLocalNodeId] = createSignal<string | null>(null);
  /** Why that node stopped; empty while it starts or runs. */
  const [localProblem, setLocalProblem] = createSignal("");
  const [tab, setTab] = createSignal<SessionTab>("chat");
  /** Whether the page of all memories stands in place of the session. */
  const [memoryOpen, setMemoryOpen] = createSignal(false);
  const memoryView = createMemoryView();
  /** The other node whose folders are being walked, and who waits for the answer. */
  const [picking, setPicking] = createSignal<{ nodeId: string; done: (path: string | null) => void } | null>(null);

  const fail = (cause: unknown) => setError(reasonOf(cause));

  const lists = createLists({
    links,
    selected: () => (memoryOpen() ? null : opened.selected()),
    onRead: (sessions) => {
      if (sessions.find((item) => item.session_id === opened.selected())?.status === "idle") opened.clearLive();
    },
    fail,
  });
  const opened = createOpenedSession({
    sessions: lists.sessions,
    onOpen: () => {
      setError("");
      setEditConnection(false);
      setTab("chat");
      setMemoryOpen(false);
    },
    fail,
  });
  const onlineNodes = createMemo(() => lists.nodes().filter((node) => node.online));
  const place = createNewPlace({ onlineNodes, localNodeId, pickFolder, fail });
  /** Whether the next session is kept out of memory. */
  const [noMemory, setNoMemory] = createSignal(false);
  /** Whether what is on the page, begun or not, is kept out of memory. */
  const unremembered = () =>
    connected() && !editConnection() && !memoryOpen() && (opened.selected() ? opened.session()?.no_memory === true : noMemory());

  /** What was heard before the session it is for exists. */
  const heardEarly: HeardCall[] = [];
  function recordHeard(sessionId: string | null, call: HeardCall) {
    if (sessionId) rpc("sessions.record_speech", { session_id: sessionId, call }).catch(fail);
    else heardEarly.push(call);
  }

  /** Changes with what the memory tab shows, and when the Hub has got it. */
  const memoryProgress = () => {
    const shown = opened.events().filter(
      ({ kind, payload }) =>
        kind === "user_message" || kind === "session_monitor_note" || (kind === "tool_result" && String(payload.name).startsWith("memory_")),
    );
    return `${shown.length} ${opened.session()?.status} ${lists.sync().waiting > 0} ${links().hub}`;
  };

  /** Goes on where a conversation was opened from, or begins with the project in use. */
  function openMemory() {
    if (memoryView.leftFor === null || memoryView.leftFor !== opened.selected()) {
      const project = opened.selected() ? opened.session()?.project_id : place.project();
      memoryView.show(project ? `project:${project}` : "", null);
    }
    setEditConnection(false);
    setMemoryOpen(true);
  }

  const permission = () => lists.permissions().find((request) => request.session_id === opened.selected());
  const targetNode = createMemo(() => (opened.selected() ? (opened.session()?.node_id ?? "") : place.node()));
  const targetFolder = () => (opened.selected() ? (opened.session()?.cwd ?? "") : place.folder());
  /** With only this PC there is nothing to tell apart, so no screen names it. */
  const hasOtherNodes = createMemo(() => lists.nodes().some((node) => node.node_id !== localNodeId()));
  const targetOnline = createMemo(() => onlineNodes().some((node) => node.node_id === targetNode()));
  /** Speech is heard on this PC when it can be, and else where the session is. */
  const voiceNodes = createMemo(() =>
    [...new Set([localNodeId(), targetNode()])].filter((id): id is string => onlineNodes().some((node) => node.node_id === id)),
  );
  const run = createRunConfig({
    ready: () => connected() && !showSettings() && targetOnline(),
    nodeId: targetNode,
    sessionId: opened.selected,
    fail,
  });
  /** Why nothing can be sent. */
  const blocked = () => {
    if (opened.selected() ? targetOnline() : targetNode()) return "";
    if (opened.selected() && !opened.session() && !links().hub) return "Hub に接続していないため、このセッションは使えません";
    if (localNodeId() !== null && (!opened.selected() || targetNode() === localNodeId())) {
      return localProblem() ? "この PC のノードでは実行できない状態です" : "この PC のノードの準備をしています";
    }
    return opened.selected() ? `このセッションのノード ${targetNode()} に接続できません` : "オンラインのノードがありません";
  };

  function closeSettings() {
    setShowSettings(null);
    setSettingsNode("");
    setCodesPending(localStorage.getItem(CODES_PENDING) !== null);
  }

  const readPairings = async () => {
    setPairings((await link<{ pairings: Pairing[] }>("pairings")).pairings);
  };

  async function greetHub() {
    const [hello] = await Promise.all([rpc<{ version: string }>("hello"), readPairings()]);
    setHubVersion(hello.version);
  }

  async function followLinks(next: Links) {
    const before = links();
    setLinks(next);
    if (!next.hub && Object.keys(next.nodes).length === 0) lists.forgetSeen();
    if (!connected()) return;
    if (!next.hub) setPairings([]);
    lists.queueRefresh();
    if (next.hub && !before.hub) greetHub().catch(fail);
    await opened.follow(before, next);
  }

  async function connect(url: string) {
    setBusy(true);
    setError("");
    setLocalProblem("");
    try {
      const reached = await invoke<{ state: string; hub_url: string; notice: string; online: boolean }>("connect", { url });
      setHubUrl(reached.hub_url);
      if (reached.state !== "connected") {
        setConnected(false);
        setEnrollment({ state: reached.state as Enrollment["state"], hubUrl: reached.hub_url, notice: reached.notice });
        return;
      }
      setEnrollment(null);
      opened.forgetSubscription();
      lists.forgetSeen();
      setLinks((current) => ({ ...current, hub: reached.online }));
      flush();
      await Promise.all([lists.refresh(), reached.online ? greetHub() : undefined]);
      setCodesPending(localStorage.getItem(CODES_PENDING) !== null);
      setConnected(true);
      setEditConnection(false);
      const again = opened.selected();
      if (again && lists.sessions().some((item) => item.session_id === again)) await opened.open(again);
      else opened.close();
    } catch (cause) {
      setConnected(false);
      fail(cause);
    } finally {
      setBusy(false);
    }
  }

  async function restartNode() {
    setLocalProblem("");
    await invoke("restart_node").catch(fail);
  }

  /** Opens the session of a notification that was clicked, with nothing left in front of it. */
  function openNotified(sessionId: string) {
    lists.windowUsed();
    closeImage();
    closeSettings();
    setOpenProject(null);
    setManagedSession(null);
    setMovedSession(null);
    endPicking(null);
    void opened.open(sessionId);
  }

  function newSession(projectId?: string) {
    opened.close();
    setEditConnection(false);
    setMemoryOpen(false);
    if (projectId !== undefined) void place.choose(projectId);
  }

  /** The system's picker sees only this PC, so another PC's folders are walked by asking its node. */
  function pickFolder(nodeId: string): Promise<string | null> {
    if (nodeId === localNodeId()) return open({ directory: true });
    return new Promise((done) => setPicking({ nodeId, done }));
  }

  function endPicking(path: string | null) {
    const current = picking();
    setPicking(null);
    current?.done(path);
  }

  async function send(text: string, images: Attachment[]): Promise<boolean> {
    setError("");
    try {
      let sessionId = opened.selected();
      if (opened.running() && sessionId) {
        const result = await rpc<{ accepted: boolean }>("sessions.steer", { session_id: sessionId, text });
        if (!result.accepted) setError("ターンが終わったため、介入は届きませんでした。もう一度送ってください");
        return result.accepted;
      }
      if (!sessionId) {
        if (place.lacksFolder()) {
          throw new Error(`${targetNode()} での ${lists.projectName(place.project())} のフォルダを選択してください`);
        }
        const { model, thinking } = run.config();
        const created = await rpc<{ session_id: string; project_id: string | null }>("sessions.create", {
          node_id: targetNode(),
          ...place.params(),
          ...(model ? { model } : {}),
          ...(thinking ? { thinking_level: thinking } : {}),
          no_memory: noMemory(),
        });
        sessionId = created.session_id;
        for (const call of heardEarly.splice(0)) recordHeard(sessionId, call);
        place.begun(created.project_id);
        await lists.refresh();
        await opened.open(sessionId);
        // Only now: when something above fails, the next try must not forget it.
        setNoMemory(false);
      }
      opened.atEnd = true;
      // The prompt RPC answers when the turn ends, so it must not hold the
      // composer: the user needs to steer or cancel while it is running.
      rpc("sessions.prompt", {
        session_id: sessionId,
        blocks: [
          ...(text ? [{ type: "text", text }] : []),
          ...images.map(({ name, mime_type, data }) => ({ type: "image", name, mime_type, data })),
        ],
      }).catch(fail);
      return true;
    } catch (cause) {
      fail(cause);
      return false;
    }
  }

  async function respond(request: PermissionRequest, decision: "allow_once" | "reject_once") {
    lists.answered(request.request_id);
    await rpc("permissions.respond", {
      session_id: request.session_id,
      request_id: request.request_id,
      decision,
    }).catch(fail);
  }

  function heard({ method, params }: HubEvent) {
    switch (method) {
      case "session.event":
        opened.apply(params.event);
        break;
      case "session.stream":
        opened.stream(params);
        break;
      case "session.jobs":
        opened.runs(params);
        break;
      case "session.turn_settled":
        // Only of a turn that this GUI did not ask for: no request waits for its error.
        if (params.session_id === opened.selected() && params.error) setError(params.error);
        break;
      case "nodes.changed":
      case "sessions.changed":
      case "projects.changed":
      case "node_record.changed":
        lists.queueRefresh();
        break;
      case "pairings.changed":
        readPairings().catch(fail);
    }
  }

  onSettled(() => {
    for (const kind of ["pointerdown", "keydown", "wheel"]) {
      window.addEventListener(kind, lists.windowUsed, { capture: true, passive: true });
    }
    // Not captured: that would also hear of elements that the page itself focuses.
    window.addEventListener("focus", lists.windowUsed);
    void (async () => {
      await listen<HubEvent>("hub-event", ({ payload }) => heard(payload));
      await listen<Links>("links", ({ payload }) => void followLinks(payload).catch(fail));
      await listen<string | null>("hub-closed", ({ payload: reason }) => {
        setConnected(false);
        setLinks({ hub: false, nodes: {} });
        lists.forgetSeen();
        closeSettings();
        setOpenProject(null);
        setManagedSession(null);
        endPicking(null);
        setError(reason || "Hub との接続が切れました");
      });
      await listen<string>("open-session", ({ payload: sessionId }) => openNotified(sessionId));
      await listen<string>("node-stopped", ({ payload: reason }) => setLocalProblem(reason));
      await listen<string>("local-node", ({ payload: name }) => setLocalNodeId(name));
      await listen<string>("problem", ({ payload: reason }) => setError(reason));
      const args = await invoke<{ hubUrl: string; setupCode: string; localNodeId: string | null }>("startup");
      setLocalNodeId(args.localNodeId);
      setHubUrl(args.hubUrl);
      setSetupCode(args.setupCode);
      if (args.hubUrl) await connect(args.hubUrl);
    })()
      .catch(fail)
      .finally(() => setStarted(true));
  });

  return (
    <div class="app">
      <WindowBar onError={fail} />
      <Sidebar
        sessions={lists.sessions()}
        nodes={lists.nodes()}
        projectName={lists.projectName}
        selected={memoryOpen() ? null : opened.selected()}
        memoryOpen={memoryOpen()}
        hasOtherNodes={hasOtherNodes()}
        connected={connected()}
        hub={links().hub}
        busy={busy()}
        onOpen={(sessionId, eventId) => void opened.open(sessionId, eventId)}
        onNew={newSession}
        onProject={setOpenProject}
        onManage={setManagedSession}
        onMemory={openMemory}
        onConnection={() => setShowSettings("connection")}
        onSettings={() => setShowSettings("models")}
        onError={fail}
      />
      <main class={`main${unremembered() ? " unremembered" : ""}`}>
        <Show
          when={connected() && !editConnection()}
          fallback={
            <Show when={started()}>
              <Connect
                hubUrl={hubUrl()}
                setupCode={setupCode()}
                connected={connected()}
                hubVersion={links().hub ? hubVersion() : ""}
                busy={busy()}
                error={error()}
                enrollment={enrollment()}
                onConnect={(url) => void connect(url)}
                onEnrolled={(recovered) =>
                  void connect(hubUrl()).then(() => {
                    if (recovered && connected()) setShowSettings("devices");
                  })
                }
                onCancel={() => setEditConnection(false)}
                onBack={() => setEnrollment(null)}
              />
            </Show>
          }
        >
          <Show when={memoryOpen()}>
            <MemoryTitle onClose={() => setMemoryOpen(false)} />
          </Show>
          <Show when={!memoryOpen() && !opened.selected()}>
            <div class="draft-bar">
              <span class={`no-memory-note${noMemory() ? " shown" : ""}`}>このセッションは記憶が残りません</span>
              <button
                class="icon-btn"
                aria-label="記憶に残さない"
                aria-pressed={noMemory() ? "true" : "false"}
                title={
                  noMemory()
                    ? "この会話は記憶に残しません。会話の記録は残り、今ある記憶は使います。始めた後は変えられません"
                    : "押すと、この会話を記憶に残しません"
                }
                onClick={() => setNoMemory(!noMemory())}
              >
                <Icon name={noMemory() ? "memory-off" : "memory"} size={18} />
              </button>
            </div>
          </Show>
          <Show when={!memoryOpen() && opened.session()}>
            {(session) => (
              <SessionTitle
                session={session()}
                jobs={opened.jobs()}
                localNodeId={localNodeId()}
                tab={tab()}
                onTab={(next) => {
                  opened.atEnd = true;
                  setTab(next);
                }}
                onError={fail}
              />
            )}
          </Show>
          <Show when={pairings().some((item) => item.state === "new")}>
            <Banner
              tone="warn"
              action={
                <button class="btn sm ghost" onClick={() => setShowSettings("devices")}>
                  確認
                </button>
              }
            >
              登録を待っている機器があります: {pairings().filter((item) => item.state === "new").map((item) => item.name).join(", ")}
            </Banner>
          </Show>
          <Show when={codesPending()}>
            <Banner
              tone="warn"
              action={
                <button class="btn sm ghost" onClick={() => setShowSettings("devices")}>
                  作り直す
                </button>
              }
            >
              バックアップコードを控えたことを確認できていません。控えていなければ、作り直してください
            </Banner>
          </Show>
          <Show when={localProblem()}>
            <Banner
              tone="error"
              action={
                <button class="btn sm ghost" onClick={() => void restartNode()}>
                  再開
                </button>
              }
            >
              この PC のノードで実行できません: {localProblem()}
            </Banner>
          </Show>
          <Show when={links().hub && (lists.sync().problem || lists.sync().refused)}>
            <Banner tone="warn">
              {lists.sync().problem || `Hub が受け取らなかった記録があります。記録はこの PC に残っています: ${lists.sync().refused}`}
            </Banner>
          </Show>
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
          <Show
            when={!memoryOpen() && (!opened.selected() || tab() === "chat")}
            fallback={
              <Show
                when={memoryOpen()}
                fallback={
                  <div class="scroll">
                    <SessionMemory
                      sessionId={opened.selected()!}
                      noMemory={opened.session()?.no_memory === true}
                      progress={memoryProgress()}
                      onOpenMessage={(eventId) => void opened.open(opened.selected()!, eventId)}
                      onOpenAll={() => {
                        const session = opened.session();
                        memoryView.show("", { id: opened.selected()!, title: session ? titleOf(session) : opened.selected()! });
                        setMemoryOpen(true);
                      }}
                    />
                  </div>
                }
              >
                <MemoryPage
                  view={memoryView}
                  hub={links().hub}
                  projectName={lists.projectName}
                  onOpenEvent={(target) => {
                    memoryView.leftFor = target.sessionId;
                    void opened.open(target.sessionId, target.eventId);
                  }}
                />
              </Show>
            }
          >
            <div class={`stage${opened.selected() ? "" : " drafting"}`}>
              <Show
                when={opened.selected()}
                fallback={
                  <NewSession place={place} onlineNodes={onlineNodes()} projects={lists.projects()} hasOtherNodes={hasOtherNodes()} />
                }
              >
                <SessionLog
                  opened={opened}
                  asking={permission() !== undefined}
                  onOpenUrl={(url) => void invoke("open_url", { url }).catch(fail)}
                  onError={fail}
                />
              </Show>
              <div class="lane composer-lane">
                <Show when={permission()}>
                  {(request) => <PermissionCard request={request()} onAnswer={(decision) => void respond(request(), decision)} />}
                </Show>
                <Composer
                  running={opened.running()}
                  blocked={blocked()}
                  nodeId={targetNode()}
                  cwd={targetFolder()}
                  sessionId={opened.selected()}
                  voiceNodes={voiceNodes()}
                  onVoiceSetUp={(nodeId) => {
                    setSettingsNode(nodeId);
                    setShowSettings("voice");
                  }}
                  onHeard={recordHeard}
                  models={run.models()}
                  config={run.config()}
                  onConfig={(next) => void run.change(next)}
                  onSend={send}
                  onStop={() => void rpc("sessions.cancel", { session_id: opened.selected()! }).catch(fail)}
                  onError={setError}
                />
                <Show when={opened.selected()}>
                  <SessionStats
                    sessionId={opened.selected()!}
                    activity={opened.activity()}
                    model={run.config().model}
                    nodeId={targetNode()}
                    online={targetOnline()}
                    progress={`${opened.events().length} ${opened.session()?.status} ${run.changes()}`}
                  />
                </Show>
              </div>
            </div>
          </Show>
        </Show>
      </main>
      <Show when={lists.projects().find((project) => project.project_id === openProject())}>
        {(project) => (
          <ProjectDialog
            project={project()}
            nodes={lists.nodes()}
            hasOtherNodes={hasOtherNodes()}
            pickFolder={pickFolder}
            onClose={() => setOpenProject(null)}
          />
        )}
      </Show>
      <Show when={lists.sessions().find((item) => item.session_id === managedSession())}>
        {(item) => (
          <SessionDialog
            session={item()}
            title={titleOf(item())}
            projectName={lists.projectName(item().project_id)}
            hasOtherNodes={hasOtherNodes()}
            onMove={() => {
              setMovedSession(item().session_id);
              setManagedSession(null);
            }}
            onClose={() => setManagedSession(null)}
          />
        )}
      </Show>
      <Show when={lists.sessions().find((item) => item.session_id === movedSession())}>
        {(item) => (
          <MoveDialog
            session={item()}
            node={onlineNodes().find((node) => node.node_id === item().node_id)}
            projects={lists.projects()}
            projectName={lists.projectName}
            hub={links().hub}
            pickFolder={pickFolder}
            onClose={() => setMovedSession(null)}
          />
        )}
      </Show>
      <Show when={picking()}>{(request) => <FolderDialog nodeId={request().nodeId} onClose={endPicking} />}</Show>
      <Show when={showSettings()} keyed>
        {(section) => (
          <Settings
            section={section}
            nodes={onlineNodes()}
            initialNode={settingsNode() || targetNode()}
            projectName={lists.projectName}
            onOpenEvent={(target: EventTarget) => {
              closeSettings();
              void opened.open(target.sessionId, target.eventId);
            }}
            hub={{ url: hubUrl(), online: links().hub, version: hubVersion() }}
            onConnection={() => {
              closeSettings();
              setEditConnection(true);
            }}
            hasOtherNodes={hasOtherNodes()}
            unavailable={blocked() || "オンラインのノードがありません"}
            onClose={() => closeSettings()}
          />
        )}
      </Show>
      <ImageViewer />
    </div>
  );
}
