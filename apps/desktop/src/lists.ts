import { createSignal, type Accessor } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import {
  httpGet,
  rpc,
  type Links,
  type NodeSummary,
  type PermissionRequest,
  type ProjectSummary,
  type SessionSummary,
  type SyncState,
} from "./hub";
import { createReminders, review, type Seen } from "./notify";

/** What there is on all PCs, read anew whenever something is announced. */
export function createLists(options: {
  links: Accessor<Links>;
  /** The session that is open, of which no notification is needed while it is seen. */
  selected: Accessor<string | null>;
  onRead: (sessions: SessionSummary[]) => void;
  fail: (cause: unknown) => void;
}) {
  const [nodes, setNodes] = createSignal<NodeSummary[]>([]);
  const [sessions, setSessions] = createSignal<SessionSummary[]>([]);
  const [projects, setProjects] = createSignal<ProjectSummary[]>([]);
  const [permissions, setPermissions] = createSignal<PermissionRequest[]>([]);
  const [sync, setSync] = createSignal<SyncState>({ waiting: 0, refused: "", problem: "" });

  /** What the last lists said, to tell what a new read adds to them. */
  let seen: Seen | null = null;
  const reminders = createReminders(({ title, body, sessionId }, away) => {
    void invoke("notify", { title, body, sessionId, openSession: options.selected(), away }).catch(() => {});
  });
  /** Reads overlap, and an older answer that comes late must not undo a newer one. */
  let lastRead = 0;
  let shownRead = 0;

  async function refresh() {
    const links = options.links();
    if (!links.hub && Object.keys(links.nodes).length === 0) {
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
    reminders.update(reviewed.state, reviewed.notices);
    options.onRead(sessionResult.sessions);
  }

  // Every change is announced; a burst of them needs one re-read.
  let queued = false;
  function queueRefresh() {
    if (queued) return;
    queued = true;
    setTimeout(() => {
      queued = false;
      refresh().catch(options.fail);
    }, 50);
  }

  return {
    nodes,
    sessions,
    projects,
    permissions,
    sync,
    refresh,
    queueRefresh,
    /** After a time without a connection nobody can tell what ended meanwhile. */
    forgetSeen: () => {
      seen = null;
    },
    /** Someone uses the window, so nothing needs to be told again. */
    windowUsed: reminders.used,
    /** Takes an answered request away before the node says so. */
    answered: (requestId: string) => setPermissions((current) => current.filter((item) => item.request_id !== requestId)),
    projectName: (projectId: string | null) =>
      projectId === null
        ? "プロジェクトなし"
        : (projects().find((project) => project.project_id === projectId)?.name ?? projectId),
  };
}
