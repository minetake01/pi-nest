import { For, Match, Show, Switch, createEffect, createMemo, createSignal, flush, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import { open } from "@tauri-apps/plugin-dialog";
import { isMeasured, type Activity } from "./activity";
import Composer, { type Attachment, type RunConfig } from "./Composer";
import Connect, { type Enrollment } from "./Connect";
import Context from "./Context";
import FolderDialog from "./FolderDialog";
import ProjectDialog from "./ProjectDialog";
import SessionDialog from "./SessionDialog";
import SessionStats from "./SessionStats";
import Settings, { type SectionId } from "./settings/Settings";
import Transcript from "./Transcript";
import WindowBar from "./WindowBar";
import {
  Badge,
  Banner,
  Dot,
  SearchField,
  Section,
  Select,
  Spinner,
  StatusBadge,
  TabStrip,
  TitleBar,
  relativeTime,
} from "./design/components";
import { BrandMark, Disclosure, Icon } from "./design/icons";
import { review, type Seen } from "./notify";
import {
  CODES_PENDING,
  defaultModelRef,
  folderName,
  httpGet,
  link,
  projectFolder,
  rpc,
  viaOf,
  type CanonicalEvent,
  type EventTarget,
  type HubEvent,
  type Links,
  type ModelList,
  type NodeModels,
  type NodeSummary,
  type Pairing,
  type PermissionRequest,
  type ProjectSummary,
  type SessionSummary,
  type SyncState,
} from "./hub";

type InboxRow =
  | { kind: "section"; label: string; count?: number; warn?: boolean }
  | { kind: "project"; key: string; name: string; count: number; collapsed: boolean }
  | { kind: "more"; project: string; remaining: number }
  | { kind: "archive"; count: number; collapsed: boolean }
  | { kind: "session"; session: SessionSummary; sub: boolean };

/** Rows keep their element across a re-read, so a press never lands on a replaced one. */
function rowKey(row: InboxRow): string {
  switch (row.kind) {
    case "section":
      return `section:${row.label}`;
    case "project":
      return `project:${row.key}`;
    case "more":
      return `more:${row.project}`;
    case "archive":
      return "archive";
    case "session":
      return `session:${row.session.session_id}`;
  }
}
const sectionRow = (row: InboxRow) => (row.kind === "section" ? row : null);
const projectRow = (row: InboxRow) => (row.kind === "project" ? row : null);
const moreRow = (row: InboxRow) => (row.kind === "more" ? row : null);
const archiveRow = (row: InboxRow) => (row.kind === "archive" ? row : null);
const sessionRow = (row: InboxRow) => (row.kind === "session" ? row : null);

const PAGE = 500;
/** Sessions shown under a project before the first press of "show more". */
const PROJECT_PAGE = 5;
const NO_PROJECT = "";
/** A folder picked for a project that begins with the first message. */
const PICKED_FOLDER = "folder";
/** Not a place but the way to one: choosing it opens the folder picker. */
const NEW_PROJECT = "new";

/** The kinds whose recorded text a person would search for. */
const SEARCHED_KINDS = new Set([
  "user_message",
  "assistant_message",
  "thought",
  "tool_call",
  "tool_result",
  "compaction",
  "session_monitor_note",
  "permission",
  "job_ended",
]);

const titleOf = (session: SessionSummary) => session.title || session.session_id;

function snippet(event: CanonicalEvent, query: string): string {
  const p = event.payload;
  const text = String(p.text ?? p.content ?? p.summary ?? p.command ?? JSON.stringify(p.input ?? p.title ?? "")).replace(/\s+/g, " ");
  const at = text.toLowerCase().indexOf(query.toLowerCase());
  return at > 20 ? `…${text.slice(at - 12, at + 80)}` : text.slice(0, 90);
}

/** The events before the given one, or the last ones. */
const readPage = (sessionId: string, before?: CanonicalEvent) =>
  httpGet<{ events: CanonicalEvent[] }>(
    `/api/events?session_id=${encodeURIComponent(sessionId)}&limit=${PAGE}&${
      before ? `before_event_id=${encodeURIComponent(before.event_id)}` : `before_seq=${Number.MAX_SAFE_INTEGER}`
    }`,
  ).then((result) => result.events);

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
  const [sync, setSync] = createSignal<SyncState>({ waiting: 0, refused: "", problem: "" });
  const [editConnection, setEditConnection] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const [showSettings, setShowSettings] = createSignal<SectionId | null>(null);
  /** The node the settings open with; empty for the one in use. */
  const [settingsNode, setSettingsNode] = createSignal("");
  const [openProject, setOpenProject] = createSignal<string | null>(null);
  /** The session whose settings are open, which need not be the selected one. */
  const [managedSession, setManagedSession] = createSignal<string | null>(null);

  const [nodes, setNodes] = createSignal<NodeSummary[]>([]);
  const [sessions, setSessions] = createSignal<SessionSummary[]>([]);
  const [projects, setProjects] = createSignal<ProjectSummary[]>([]);
  const [permissions, setPermissions] = createSignal<PermissionRequest[]>([]);
  /** The node this app runs on this PC; null when it was started without one. */
  const [localNodeId, setLocalNodeId] = createSignal<string | null>(null);
  /** Why that node stopped; empty while it starts or runs. */
  const [localProblem, setLocalProblem] = createSignal("");

  const [selected, setSelected] = createSignal<string | null>(null);
  const [tab, setTab] = createSignal<"chat" | "context">("chat");
  const [events, setEvents] = createSignal<CanonicalEvent[]>([]);
  /** Of the whole session, however little of its transcript is loaded. */
  const [activity, setActivity] = createSignal<Activity[]>([]);
  const [hasOlder, setHasOlder] = createSignal(false);
  const [marked, setMarked] = createSignal<string | null>(null);
  const [streaming, setStreaming] = createSignal("");
  const [thinking, setThinking] = createSignal("");
  const [renaming, setRenaming] = createSignal<string | null>(null);

  const [draftNode, setDraftNode] = createSignal("");
  const [chosenPlace, setChosenPlace] = createSignal(NO_PROJECT);
  const [pickedFolder, setPickedFolder] = createSignal<{ nodeId: string; path: string } | null>(null);
  /** The other node whose folders are being walked, and who waits for the answer. */
  const [picking, setPicking] = createSignal<{ nodeId: string; done: (path: string | null) => void } | null>(null);
  const [models, setModels] = createSignal<ModelList | null>(null);
  const [config, setConfig] = createSignal<RunConfig>({ model: "", thinking: "" });

  let scroller: HTMLDivElement | undefined;
  let atEnd = true;
  /** The session this connection is subscribed to; the Hub refuses a second one. */
  let subscribed: string | null = null;
  /** The node of the opened session, also while no list has it. */
  let openedOn = "";
  /** Which opening is current, so a slow one cannot overwrite a later one. */
  let opening = 0;
  /** What the last lists said, to tell what a new read adds to them. */
  let seen: Seen | null = null;

  const fail = (cause: unknown) => setError(cause instanceof Error ? cause.message : String(cause));
  const onlineNodes = createMemo(() => nodes().filter((node) => node.online));
  const session = createMemo(() => sessions().find((item) => item.session_id === selected()));
  const running = () => session()?.status === "active" || session()?.status === "awaiting_approval";
  const permission = () => permissions().find((request) => request.session_id === selected());

  const targetNode = createMemo(() => {
    if (selected()) return session()?.node_id ?? "";
    const online = onlineNodes();
    const preferred = [draftNode(), localNodeId()].find((id) => online.some((node) => node.node_id === id));
    return preferred ?? online[0]?.node_id ?? "";
  });
  /** With only this PC there is nothing to tell apart, so no screen names it. */
  const hasOtherNodes = createMemo(() => nodes().some((node) => node.node_id !== localNodeId()));
  const targetOnline = createMemo(() => onlineNodes().some((node) => node.node_id === targetNode()));
  /** Speech is heard on this PC when it can be, and else where the session is. */
  const voiceNodes = createMemo(() =>
    [...new Set([localNodeId(), targetNode()])].filter((id): id is string => onlineNodes().some((node) => node.node_id === id)),
  );
  /** A picked folder exists only on the node it was picked on. */
  const newFolder = () => {
    const picked = pickedFolder();
    return picked?.nodeId === targetNode() ? picked.path : "";
  };
  const draftPlace = () => (chosenPlace() === PICKED_FOLDER && !newFolder() ? NO_PROJECT : chosenPlace());
  const draftProject = () => (draftPlace() === NO_PROJECT || draftPlace() === PICKED_FOLDER ? null : draftPlace());
  const targetFolder = () => {
    if (selected()) return session()?.cwd ?? "";
    if (draftPlace() === PICKED_FOLDER) return newFolder();
    return projectFolder(
      nodes().find((node) => node.node_id === targetNode()),
      draftPlace(),
    );
  };
  /** The project is chosen, but this node has not been told where it is. */
  const lacksFolder = () => draftProject() !== null && !targetFolder();
  const blocked = () => {
    if (selected() ? targetOnline() : targetNode()) return "";
    if (selected() && !session() && !links().hub) return "Hub に接続していないため、このセッションは使えません";
    if (localNodeId() !== null && (!selected() || targetNode() === localNodeId())) {
      return localProblem() ? "この PC のノードでは実行できない状態です" : "この PC のノードの準備をしています";
    }
    return selected() ? `このセッションのノード ${targetNode()} に接続できません` : "オンラインのノードがありません";
  };

  const projectName = (projectId: string | null) =>
    projectId === null
      ? "プロジェクトなし"
      : (projects().find((project) => project.project_id === projectId)?.name ?? projectId);

  /** Reads overlap, and an older answer that comes late must not undo a newer one. */
  let lastRead = 0;
  let shownRead = 0;
  async function refreshLists() {
    if (!links().hub && Object.keys(links().nodes).length === 0) {
      setNodes((current) => current.map((node) => ({ ...node, online: false, direct: false })));
      return;
    }
    const read = ++lastRead;
    const [nodeResult, sessionResult, projectResult, permissionResult, syncResult] = await Promise.all([
      rpc<{ nodes: NodeSummary[] }>("nodes.list"),
      rpc<{ sessions: SessionSummary[] }>("sessions.list", { limit: 1000 }),
      httpGet<{ projects: ProjectSummary[] }>("/api/projects"),
      rpc<{ permissions: PermissionRequest[] }>("permissions.list"),
      rpc<SyncState>("node_record.sync"),
    ]);
    if (read < shownRead) return;
    shownRead = read;
    setNodes(nodeResult.nodes);
    setSessions(sessionResult.sessions);
    setProjects(projectResult.projects);
    setPermissions(permissionResult.permissions);
    setSync(syncResult);
    const reviewed = review(seen, sessionResult.sessions, permissionResult.permissions);
    seen = reviewed.state;
    for (const notice of reviewed.notices) {
      void invoke("notify", { ...notice, openSession: selected() }).catch(() => {});
    }
    if (sessionResult.sessions.find((item) => item.session_id === selected())?.status === "idle") {
      // A cancelled answer never becomes a message that would replace these.
      setStreaming("");
      setThinking("");
    }
  }

  // The Hub announces every change; a burst of them needs one re-read.
  let refreshQueued = false;
  function queueRefresh() {
    if (refreshQueued) return;
    refreshQueued = true;
    setTimeout(() => {
      refreshQueued = false;
      refreshLists().catch(fail);
    }, 50);
  }

  createEffect(
    () => (connected() && !showSettings() && targetOnline() ? `${targetNode()}\n${selected() ?? ""}` : ""),
    (key) => {
      if (!key) return;
      const [nodeId, sessionId] = key.split("\n");
      const current = () => targetNode() === nodeId && (selected() ?? "") === sessionId;
      void (async () => {
        try {
          const available = await rpc<NodeModels>("nodes.models", { node_id: nodeId });
          if (!current()) return;
          setModels(available);
          if (!sessionId) {
            setConfig({ model: defaultModelRef(available), thinking: available.defaults.thinking_level });
            return;
          }
          const result = await rpc<{ config_options: { id: string; current_value: string }[] }>("sessions.get_config", {
            session_id: sessionId,
          });
          if (!current()) return;
          const value = (id: string) => result.config_options.find((option) => option.id === id)?.current_value ?? "";
          setConfig({ model: value("model"), thinking: value("thought_level") });
        } catch (cause) {
          if (current()) fail(cause);
        }
      })();
    },
  );

  function closeSettings() {
    setShowSettings(null);
    setSettingsNode("");
    setCodesPending(localStorage.getItem(CODES_PENDING) !== null);
  }

  const readPairings = async () => {
    setPairings((await link<{ pairings: Pairing[] }>("pairings")).pairings);
  };

  async function greetHub() {
    const [hello] = await Promise.all([rpc<{ hub_version: string }>("hub.hello"), readPairings()]);
    setHubVersion(hello.hub_version);
  }

  /** Goes on where the connections that are left, or came back, allow it. */
  async function followLinks(next: Links) {
    const before = links();
    setLinks(next);
    // Without a connection there is no way to tell what ended while it was away.
    if (!next.hub && Object.keys(next.nodes).length === 0) seen = null;
    if (!connected()) return;
    if (!next.hub) setPairings([]);
    queueRefresh();
    if (next.hub && !before.hub) greetHub().catch(fail);
    const sessionId = selected();
    openedOn = session()?.node_id ?? openedOn;
    if (!sessionId || !viaOf(next, openedOn) || viaOf(next, openedOn) === viaOf(before, openedOn)) return;
    const last = events().at(-1);
    if (subscribed !== sessionId || !last) return openSession(sessionId);
    try {
      await rpc("sessions.subscribe", { session_id: sessionId, after_event_id: last.event_id });
    } catch {
      // The Hub may not have the latest yet. What is shown stays until the node is back.
      if (selected() === sessionId && next.nodes[openedOn]) await openSession(sessionId);
    }
  }

  async function changeConfig(next: RunConfig) {
    const before = config();
    const sessionId = selected();
    setConfig(next);
    if (!sessionId) return;
    try {
      const [id, value] = next.model !== before.model ? ["model", next.model] : ["thought_level", next.thinking];
      await rpc("sessions.set_config", { session_id: sessionId, config_id: id, value });
    } catch (cause) {
      setConfig(before);
      fail(cause);
    }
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
      subscribed = null;
      seen = null;
      setLinks((current) => ({ ...current, hub: reached.online }));
      flush();
      await Promise.all([refreshLists(), reached.online ? greetHub() : undefined]);
      setCodesPending(localStorage.getItem(CODES_PENDING) !== null);
      setConnected(true);
      setEditConnection(false);
      const again = selected();
      if (again && sessions().some((item) => item.session_id === again)) await openSession(again);
      else setSelected(null);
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

  async function openSession(sessionId: string, eventId?: string) {
    const turn = ++opening;
    setError("");
    setSelected(sessionId);
    openedOn = sessions().find((item) => item.session_id === sessionId)?.node_id ?? openedOn;
    setEditConnection(false);
    setTab("chat");
    setEvents([]);
    setActivity([]);
    setHasOlder(false);
    setMarked(eventId ?? null);
    setStreaming("");
    setThinking("");
    setRenaming(null);
    atEnd = eventId === undefined;
    try {
      let page = await readPage(sessionId);
      let loaded = page;
      while (eventId && page.length === PAGE && !loaded.some((event) => event.event_id === eventId)) {
        page = await readPage(sessionId, page[0]);
        loaded = [...page, ...loaded];
      }
      if (turn !== opening) return;
      // The subscription repeats what came after the page, so nothing falls between.
      const ran = await httpGet<{ activity: Activity[] }>(`/api/sessions/${encodeURIComponent(sessionId)}/activity`);
      if (turn !== opening) return;
      setActivity(ran.activity);
      setEvents(loaded);
      setHasOlder(page.length === PAGE);
      const previous = subscribed;
      subscribed = null;
      if (previous) await rpc("sessions.unsubscribe", { session_id: previous });
      if (turn !== opening) return;
      subscribed = sessionId;
      const last = loaded.at(-1);
      await rpc("sessions.subscribe", { session_id: sessionId, ...(last ? { after_event_id: last.event_id } : {}) });
    } catch (cause) {
      if (turn === opening) fail(cause);
    }
  }

  async function loadOlder() {
    const sessionId = selected();
    const first = events()[0];
    if (!sessionId || !first) return;
    try {
      const page = await readPage(sessionId, first);
      if (selected() !== sessionId || !scroller) return;
      const fromEnd = scroller.scrollHeight - scroller.scrollTop;
      atEnd = false;
      setEvents((current) => [...page, ...current]);
      setHasOlder(page.length === PAGE);
      requestAnimationFrame(() => {
        if (scroller) scroller.scrollTop = scroller.scrollHeight - fromEnd;
      });
    } catch (cause) {
      fail(cause);
    }
  }

  function newSession() {
    opening += 1;
    setSelected(null);
    setEvents([]);
    setActivity([]);
    setRenaming(null);
    setEditConnection(false);
  }

  function newSessionIn(place: string) {
    newSession();
    setChosenPlace(place);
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

  async function choosePlace(place: string) {
    if (place !== NEW_PROJECT) {
      setChosenPlace(place);
      return;
    }
    const nodeId = targetNode();
    try {
      const path = await pickFolder(nodeId);
      if (!path) return;
      setPickedFolder({ nodeId, path });
      setChosenPlace(PICKED_FOLDER);
    } catch (cause) {
      fail(cause);
    }
  }

  async function setProjectFolder(projectId: string) {
    const nodeId = targetNode();
    try {
      const path = await pickFolder(nodeId);
      if (path) await rpc("nodes.set_project_folder", { node_id: nodeId, project_id: projectId, local_path: path });
    } catch (cause) {
      fail(cause);
    }
  }

  async function send(text: string, images: Attachment[]): Promise<boolean> {
    setError("");
    try {
      const steering = running();
      let sessionId = selected();
      if (steering && sessionId) {
        const result = await rpc<{ accepted: boolean }>("sessions.steer", { session_id: sessionId, text });
        if (!result.accepted) setError("ターンが終わったため、介入は届きませんでした。もう一度送ってください");
        return result.accepted;
      }
      if (!sessionId) {
        if (lacksFolder()) throw new Error(`${targetNode()} での ${projectName(draftProject())} のフォルダを選択してください`);
        const created = await rpc<{ session_id: string; project_id: string | null }>("sessions.create", {
          node_id: targetNode(),
          ...(draftPlace() === PICKED_FOLDER
            ? { local_path: newFolder() }
            : draftProject()
              ? { project_id: draftProject() }
              : {}),
          ...(config().model ? { model: config().model } : {}),
          ...(config().thinking ? { thinking_level: config().thinking } : {}),
        });
        sessionId = created.session_id;
        // The picked folder is a project from now on.
        if (draftPlace() === PICKED_FOLDER) setChosenPlace(created.project_id ?? NO_PROJECT);
        await refreshLists();
        await openSession(sessionId);
      }
      atEnd = true;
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

  async function rename() {
    const title = renaming()?.trim();
    const sessionId = selected();
    setRenaming(null);
    if (!title || !sessionId) return;
    await rpc("sessions.set_title", { session_id: sessionId, title }).catch(fail);
  }

  async function respond(request: PermissionRequest, decision: "allow_once" | "reject_once") {
    setPermissions((current) => current.filter((item) => item.request_id !== request.request_id));
    await rpc("permissions.respond", {
      session_id: request.session_id,
      request_id: request.request_id,
      decision,
    }).catch(fail);
  }

  function applyEvent(event: CanonicalEvent) {
    if (event.session_id !== selected()) return;
    // The complete record replaces the transient streamed text.
    if (event.kind === "assistant_message") setStreaming("");
    if (event.kind === "thought") setThinking("");
    const added = <T extends { event_id: string }>(current: T[], item: T) =>
      current.some((known) => known.event_id === item.event_id) ? current : [...current, item];
    setEvents((current) => added(current, event));
    if (isMeasured(event)) setActivity((current) => added<Activity>(current, event));
  }

  onSettled(() => {
    void (async () => {
      await listen<HubEvent>("hub-event", ({ payload: message }) => {
        switch (message.method) {
          case "hub.event":
            applyEvent(message.params.event);
            break;
          case "hub.nodes_changed":
          case "hub.sessions_changed":
          case "hub.projects_changed":
          case "node_record.changed":
            queueRefresh();
            break;
          case "hub.pairings_changed":
            readPairings().catch(fail);
            break;
          case "session.stream":
            if (message.params.session_id !== selected()) break;
            if (message.params.kind === "text") setStreaming((current) => current + message.params.text);
            if (message.params.kind === "thought") setThinking((current) => current + message.params.text);
            break;
          case "session.turn_settled":
            // Only of a turn that this GUI did not ask for: no request waits for its error.
            if (message.params.session_id === selected() && message.params.error) setError(message.params.error);
        }
      });
      await listen<Links>("links", ({ payload }) => void followLinks(payload).catch(fail));
      await listen<string | null>("hub-closed", ({ payload: reason }) => {
        setConnected(false);
        setLinks({ hub: false, nodes: {} });
        seen = null;
        closeSettings();
        setOpenProject(null);
        setManagedSession(null);
        endPicking(null);
        setError(reason || "Hub との接続が切れました");
      });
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

  createEffect(
    () => [events(), marked(), streaming(), thinking(), permission()] as const,
    ([loaded, target]) => {
      if (!scroller) return;
      if (atEnd) scroller.scrollTop = scroller.scrollHeight;
      if (target && loaded.length > 0 && !atEnd) {
        scroller.querySelector(`[data-events~="${CSS.escape(target)}"]`)?.scrollIntoView({ block: "center" });
      }
    },
  );

  const [query, setQuery] = createSignal("");
  const [hits, setHits] = createSignal<CanonicalEvent[]>([]);
  createEffect(
    () => (connected() ? query().trim() : ""),
    (text) => {
      setHits([]);
      if (!text) return;
      const timer = setTimeout(() => {
        httpGet<{ events: CanonicalEvent[] }>(`/api/events/search?q=${encodeURIComponent(text)}&limit=100`)
          .then((result) => {
            if (query().trim() === text) setHits(result.events.filter((event) => SEARCHED_KINDS.has(event.kind)));
          })
          .catch(fail);
      }, 250);
      return () => clearTimeout(timer);
    },
  );

  const [now, setNow] = createSignal(Date.now());
  onSettled(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  });

  const [collapsedProjects, setCollapsedProjects] = createSignal<ReadonlySet<string>>(new Set());
  function toggleProject(key: string) {
    setCollapsedProjects((current) => {
      const next = new Set(current);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  const [archiveOpen, setArchiveOpen] = createSignal(false);
  /** How many sessions each project currently shows; absent means PROJECT_PAGE. */
  const [shownInProjects, setShownInProjects] = createSignal<ReadonlyMap<string, number>>(new Map());
  const shownInProject = (key: string) => shownInProjects().get(key) ?? PROJECT_PAGE;
  function showMoreInProject(key: string) {
    setShownInProjects((current) => {
      const next = new Map(current);
      next.set(key, (next.get(key) ?? PROJECT_PAGE) + PROJECT_PAGE);
      return next;
    });
  }

  /**
   * 要対応, 実行中, then 最近: what needs a person first. An archived session
   * stands last, but not while it runs. Only 最近 is folded
   * by project; the action queues stay one press away however many projects
   * there are.
   */
  const inbox = createMemo<InboxRow[]>(() => {
    const needle = query().trim().toLowerCase();
    const matching = sessions().filter((item) => !needle || titleOf(item).toLowerCase().includes(needle));
    const waiting = matching.filter((item) => item.status === "awaiting_approval");
    const active = matching.filter((item) => item.status === "active");
    const recent = matching.filter((item) => item.status === "idle" && !item.archived);
    const archived = matching.filter((item) => item.status === "idle" && item.archived);

    const rows: InboxRow[] = [];
    if (waiting.length > 0) {
      rows.push({ kind: "section", label: "要対応", warn: true, count: waiting.length });
      for (const item of waiting) rows.push({ kind: "session", session: item, sub: false });
    }
    if (active.length > 0) {
      rows.push({ kind: "section", label: "実行中", count: active.length });
      for (const item of active) rows.push({ kind: "session", session: item, sub: false });
    }
    if (recent.length > 0) {
      rows.push({ kind: "section", label: "最近" });
      // The first encounter is the most recently updated session, so groups
      // stand in the same recency order as the sessions they hold.
      const groups = new Map<string, { key: string; name: string; sessions: SessionSummary[] }>();
      for (const item of recent) {
        const key = item.project_id ?? "";
        let group = groups.get(key);
        if (group === undefined) {
          group = { key, name: projectName(item.project_id), sessions: [] };
          groups.set(key, group);
        }
        group.sessions.push(item);
      }
      for (const group of groups.values()) {
        const collapsed = collapsedProjects().has(group.key);
        rows.push({ kind: "project", key: group.key, name: group.name, count: group.sessions.length, collapsed });
        if (!collapsed) {
          const shown = shownInProject(group.key);
          for (const item of group.sessions.slice(0, shown)) rows.push({ kind: "session", session: item, sub: true });
          if (group.sessions.length > shown) {
            rows.push({ kind: "more", project: group.key, remaining: group.sessions.length - shown });
          }
        }
      }
    }
    if (archived.length > 0) {
      // A search shows what it finds, wherever that was put away.
      const collapsed = !archiveOpen() && !needle;
      rows.push({ kind: "archive", count: archived.length, collapsed });
      if (!collapsed) {
        for (const item of archived) rows.push({ kind: "session", session: item, sub: false });
      }
    }
    return rows;
  });

  const nodeSummary = () => {
    if (onlineNodes().length === nodes().length) return nodes().map((node) => node.node_id).join(", ");
    return `オンライン ${onlineNodes().length}/${nodes().length}`;
  };

  return (
    <div class="app">
      <WindowBar onError={fail} />
      <aside class="sidebar">
        <div class="sidebar-top">
          <button class="btn" disabled={!connected()} onClick={newSession}>
            <Icon name="plus" />
            新規セッション
          </button>
          <SearchField value={query()} placeholder="名前と本文を検索" onInput={setQuery} />
        </div>
        <div class="inbox">
          <For each={inbox()} keyed={rowKey}>
            {(row) => (
              <Switch>
                <Match when={sectionRow(row())}>
                  {(section) => <Section label={section().label} count={section().count} warn={section().warn} />}
                </Match>
                <Match when={projectRow(row())}>
                  {(project) => (
                    <div class="project-row">
                      <button
                        class="project-toggle row-btn"
                        aria-expanded={project().collapsed ? "false" : "true"}
                        onClick={() => toggleProject(project().key)}
                      >
                        <Icon name={project().collapsed ? "folder" : "folder-open"} />
                        <span class="project-name">{project().name}</span>
                        <Show when={project().collapsed}>
                          <span class="project-count">{project().count}</span>
                        </Show>
                      </button>
                      <Show when={project().key}>
                        <button
                          class="icon-btn"
                          aria-label={`${project().name} の設定`}
                          title={`${project().name} の設定`}
                          disabled={!connected()}
                          onClick={() => setOpenProject(project().key)}
                        >
                          <Icon name="more" />
                        </button>
                      </Show>
                      <button
                        class="icon-btn"
                        aria-label={`${project().name} で新規セッション`}
                        title={`${project().name} で新規セッション`}
                        disabled={!connected()}
                        onClick={() => newSessionIn(project().key)}
                      >
                        <Icon name="plus" />
                      </button>
                    </div>
                  )}
                </Match>
                <Match when={moreRow(row())}>
                  {(more) => (
                    <button class="more-row row-btn" onClick={() => showMoreInProject(more().project)}>
                      さらに{more().remaining}件のセッションを表示
                    </button>
                  )}
                </Match>
                <Match when={archiveRow(row())}>
                  {(archive) => (
                    <button
                      class="archive-toggle row-btn"
                      aria-expanded={archive().collapsed ? "false" : "true"}
                      disabled={query().trim() !== ""}
                      onClick={() => setArchiveOpen(!archiveOpen())}
                    >
                      <Section label="アーカイブ" count={archive().count} />
                      <Disclosure />
                    </button>
                  )}
                </Match>
                <Match when={sessionRow(row())}>
                  {(item) => (
                    <div
                      class={`session-row${item().sub ? " sub" : ""}${
                        selected() === item().session.session_id ? " selected" : ""
                      }`}
                    >
                      <button
                        class="session-open row-btn"
                        disabled={!connected()}
                        onClick={() => void openSession(item().session.session_id)}
                      >
                        <Show when={item().session.status !== "idle"}>
                          <span class="mark">
                            <Show when={item().session.status === "awaiting_approval"} fallback={<Spinner />}>
                              <Dot tone="warn" />
                            </Show>
                          </span>
                        </Show>
                        <span class="session-title">{titleOf(item().session)}</span>
                        <span class="time">{relativeTime(item().session.updated_at, now())}</span>
                      </button>
                      <button
                        class="icon-btn"
                        aria-label={`${titleOf(item().session)} の設定`}
                        title="名前の変更・アーカイブなど"
                        disabled={!connected()}
                        onClick={() => setManagedSession(item().session.session_id)}
                      >
                        <Icon name="more" />
                      </button>
                    </div>
                  )}
                </Match>
              </Switch>
            )}
          </For>
          <Show when={hits().length > 0}>
            <Section label="本文の一致" count={hits().length} />
            <For each={hits()}>
              {(event) => (
                <button class="hit-row row-btn" onClick={() => void openSession(event.session_id, event.event_id)}>
                  <span class="hit-text">{snippet(event, query().trim())}</span>
                  <span class="dim">
                    {relativeTime(event.ts, now())} ·{" "}
                    {sessions().find((item) => item.session_id === event.session_id)?.title ?? event.session_id}
                  </span>
                </button>
              )}
            </For>
          </Show>
          <Show when={connected() && inbox().length === 0 && hits().length === 0}>
            <div class="inbox-empty dim">{query().trim() ? "一致するものはありません" : "セッションはまだありません"}</div>
          </Show>
        </div>
        <footer class="sidebar-foot">
          <button
            class="foot-status row-btn"
            title={
              connected() && !links().hub
                ? "Hub に接続していません。直接つながるノードでの作業は続けられ、記録は次につながったときに送ります。押すと接続先を変更できます"
                : "接続先を変更"
            }
            aria-label="接続先を変更"
            disabled={!connected() || editConnection()}
            onClick={() => setEditConnection(true)}
          >
            <Dot tone={connected() && links().hub ? "ok" : "warn"} />
            <span class="muted">
              {connected() ? (links().hub ? "接続中" : "Hub に未接続") : busy() ? "接続しています" : "未接続"}
            </span>
          </button>
          <span class="foot-nodes">
            <Show when={hasOtherNodes()}>
              <Dot tone={onlineNodes().length > 0 ? "ok" : undefined} />
              <span class="muted">{nodeSummary()}</span>
            </Show>
          </span>
          <button class="icon-btn" aria-label="設定" title="設定" disabled={!connected()} onClick={() => setShowSettings("models")}>
            <Icon name="gear" size={18} />
          </button>
        </footer>
      </aside>
      <main class="main">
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
          <Show when={session()}>
            <TitleBar
              title={
                <Show when={renaming() !== null} fallback={titleOf(session()!)}>
                  <input
                    class="input rename"
                    aria-label="セッション名"
                    ref={(element) => queueMicrotask(() => element.select())}
                    value={renaming() ?? ""}
                    onInput={(e) => setRenaming(e.currentTarget.value)}
                    onBlur={() => setRenaming(null)}
                    onKeyDown={(e) => {
                      if (e.isComposing) return;
                      if (e.key === "Enter") void rename();
                      if (e.key === "Escape") setRenaming(null);
                    }}
                  />
                </Show>
              }
              describe={
                <>
                  <Show when={renaming() === null}>
                    <button
                      class="icon-btn"
                      aria-label="名前を変更"
                      title="名前を変更"
                      onClick={() => setRenaming(titleOf(session()!))}
                    >
                      <Icon name="pencil" />
                    </button>
                  </Show>
                  <StatusBadge status={session()!.status} />
                  <span class="describe where" title={session()!.cwd ?? ""}>
                    {[session()!.node_id === localNodeId() ? "" : session()!.node_id, session()!.cwd].filter(Boolean).join(" · ")}
                  </span>
                </>
              }
              actions={
                <TabStrip
                  tabs={[
                    { id: "chat", label: "会話" },
                    { id: "context", label: "モデルに渡した文脈" },
                  ]}
                  selected={tab()}
                  onSelect={(next) => {
                    atEnd = true;
                    setTab(next);
                  }}
                />
              }
            />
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
          <Show when={links().hub && (sync().problem || sync().refused)}>
            <Banner tone="warn">
              {sync().problem || `Hub が受け取らなかった記録があります。記録はこの PC に残っています: ${sync().refused}`}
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
          <Show when={!selected() || tab() === "chat"} fallback={<div class="scroll"><Context sessionId={selected()!} progress={`${events().length} ${session()?.status}`} /></div>}>
            <div class={`stage${selected() ? "" : " drafting"}`}>
              <Show
                when={selected()}
                fallback={
                  <div class="lane">
                    <h1 class="draft-title">
                      <BrandMark size={30} />
                      どこから始めますか
                    </h1>
                    <div class="draft-place">
                      <Show when={hasOtherNodes()}>
                        <span class="place">
                          <Icon name="computer" />
                          <Select
                            class="picker"
                            label="ノード"
                            placeholder="オンラインのノードがありません"
                            value={targetNode()}
                            options={onlineNodes().map((node) => ({ value: node.node_id, label: `${node.node_id}（${node.host_os}）` }))}
                            onChange={setDraftNode}
                          />
                        </span>
                      </Show>
                      <span class="place">
                        <Icon name="folder" />
                        <Select
                          class="picker"
                          label="作業場所"
                          value={draftPlace()}
                          options={[
                            { value: NO_PROJECT, label: "プロジェクトなし" },
                            ...projects().map((project) => ({ value: project.project_id, label: project.name })),
                            ...(newFolder() ? [{ value: PICKED_FOLDER, label: folderName(newFolder()) }] : []),
                            { value: NEW_PROJECT, label: "新規プロジェクト" },
                          ]}
                          disabled={!targetNode()}
                          onChange={(place) => void choosePlace(place)}
                        />
                      </span>
                      <Show
                        when={targetNode() && lacksFolder()}
                        fallback={
                          <span class="draft-path dim" title={targetFolder()}>
                            {targetFolder() || "空の作業フォルダを新しく作ります"}
                          </span>
                        }
                      >
                        <span class="draft-unset">
                          <span class="dim">{hasOtherNodes() ? `${targetNode()} ではフォルダが未設定です` : "フォルダが未設定です"}</span>
                          <button class="btn sm" onClick={() => void setProjectFolder(draftProject()!)}>
                            フォルダを選択
                          </button>
                        </span>
                      </Show>
                    </div>
                  </div>
                }
              >
                <div
                  class="scroll"
                  ref={(element) => {
                    scroller = element;
                    // An image grows the page when it arrives. Its load event does not bubble.
                    element.addEventListener(
                      "load",
                      () => {
                        if (atEnd) element.scrollTop = element.scrollHeight;
                      },
                      true,
                    );
                    requestAnimationFrame(() => {
                      if (atEnd) element.scrollTop = element.scrollHeight;
                    });
                  }}
                  onScroll={(e) => {
                    const element = e.currentTarget;
                    atEnd = element.scrollHeight - element.scrollTop - element.clientHeight < 40;
                  }}
                >
                  <Show when={hasOlder()}>
                    <div class="older">
                      <button class="btn sm" onClick={() => void loadOlder()}>
                        以前の記録を読み込む
                      </button>
                    </div>
                  </Show>
                  <Transcript
                    events={events()}
                    streaming={streaming()}
                    thinking={thinking()}
                    marked={marked()}
                    onOpenUrl={(url) => void invoke("open_url", { url }).catch(fail)}
                  />
                </div>
              </Show>
              <div class="lane composer-lane">
                <Show when={permission()}>
                  {(request) => (
                    <div class="approval">
                      <div class="approval-head">
                        <Badge tone="warn">承認待ち</Badge>
                        <span class="mono">{request().tool_name}</span>
                      </div>
                      <Show when={![request().tool_name, request().command].includes(request().title)}>
                        <div>{request().title}</div>
                      </Show>
                      <Show when={request().description}>
                        <div class="muted">{request().description}</div>
                      </Show>
                      <Show when={request().command}>
                        <pre class="approval-command">{request().command}</pre>
                      </Show>
                      <div class="approval-actions">
                        <button class="btn primary sm" onClick={() => void respond(request(), "allow_once")}>
                          許可
                        </button>
                        <button class="btn danger sm" onClick={() => void respond(request(), "reject_once")}>
                          拒否
                        </button>
                      </div>
                    </div>
                  )}
                </Show>
                <Composer
                  running={running()}
                  blocked={blocked()}
                  nodeId={targetNode()}
                  cwd={targetFolder()}
                  sessionId={selected()}
                  voiceNodes={voiceNodes()}
                  onVoiceSetUp={(nodeId) => {
                    setSettingsNode(nodeId);
                    setShowSettings("voice");
                  }}
                  models={models()}
                  config={config()}
                  onConfig={(next) => void changeConfig(next)}
                  onSend={send}
                  onStop={() => void rpc("sessions.cancel", { session_id: selected()! }).catch(fail)}
                  onError={setError}
                />
                <Show when={selected()}>
                  <SessionStats activity={activity()} model={config().model} nodeId={targetNode()} online={targetOnline()} />
                </Show>
              </div>
            </div>
          </Show>
        </Show>
      </main>
      <Show when={projects().find((project) => project.project_id === openProject())}>
        {(project) => (
          <ProjectDialog project={project()} nodes={nodes()} hasOtherNodes={hasOtherNodes()} pickFolder={pickFolder} onClose={() => setOpenProject(null)} />
        )}
      </Show>
      <Show when={sessions().find((item) => item.session_id === managedSession())}>
        {(item) => (
          <SessionDialog
            session={item()}
            title={titleOf(item())}
            projectName={projectName(item().project_id)}
            hasOtherNodes={hasOtherNodes()}
            onClose={() => setManagedSession(null)}
          />
        )}
      </Show>
      <Show when={picking()}>{(request) => <FolderDialog nodeId={request().nodeId} onClose={endPicking} />}</Show>
      <Show when={showSettings()} keyed>
        {(section) => <Settings
          section={section}
          nodes={onlineNodes()}
          initialNode={settingsNode() || targetNode()}
          projectName={projectName}
          onOpenEvent={(target: EventTarget) => {
            closeSettings();
            void openSession(target.sessionId, target.eventId);
          }}
          hasOtherNodes={hasOtherNodes()}
          unavailable={blocked() || "オンラインのノードがありません"}
          onClose={() => closeSettings()}
        />}
      </Show>
    </div>
  );
}
