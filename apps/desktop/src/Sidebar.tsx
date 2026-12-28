import { For, Match, Show, Switch, createEffect, createMemo, createSignal, onSettled } from "solid-js";
import { Dot, SearchField, Section, Spinner, relativeTime } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { httpGet, titleOf, type CanonicalEvent, type NodeSummary, type SessionSummary } from "./hub";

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

/** Sessions shown under a project before the first press of "show more". */
const PROJECT_PAGE = 5;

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

function snippet(event: CanonicalEvent, query: string): string {
  const p = event.payload;
  const text = String(p.text ?? p.content ?? p.summary ?? p.command ?? JSON.stringify(p.input ?? p.title ?? "")).replace(/\s+/g, " ");
  const at = text.toLowerCase().indexOf(query.toLowerCase());
  return at > 20 ? `…${text.slice(at - 12, at + 80)}` : text.slice(0, 90);
}

export default function Sidebar(props: {
  sessions: SessionSummary[];
  nodes: NodeSummary[];
  projectName: (projectId: string | null) => string;
  selected: string | null;
  hasOtherNodes: boolean;
  /** Whether the screens can be used, and whether the Hub is among the connections. */
  connected: boolean;
  hub: boolean;
  busy: boolean;
  changingConnection: boolean;
  onOpen: (sessionId: string, eventId?: string) => void;
  /** Without a project the place stays what it was. */
  onNew: (projectId?: string) => void;
  onProject: (projectId: string) => void;
  onManage: (sessionId: string) => void;
  onConnection: () => void;
  onSettings: () => void;
  onError: (cause: unknown) => void;
}) {
  const [query, setQuery] = createSignal("");
  const [hits, setHits] = createSignal<CanonicalEvent[]>([]);
  createEffect(
    () => (props.connected ? query().trim() : ""),
    (text) => {
      setHits([]);
      if (!text) return;
      const timer = setTimeout(() => {
        httpGet<{ events: CanonicalEvent[] }>(`/api/events/search?q=${encodeURIComponent(text)}&limit=100`)
          .then((result) => {
            if (query().trim() === text) setHits(result.events.filter((event) => SEARCHED_KINDS.has(event.kind)));
          })
          .catch(props.onError);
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
    const matching = props.sessions.filter((item) => !needle || titleOf(item).toLowerCase().includes(needle));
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
          group = { key, name: props.projectName(item.project_id), sessions: [] };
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

  const online = () => props.nodes.filter((node) => node.online);
  const nodeSummary = () => {
    if (online().length === props.nodes.length) return props.nodes.map((node) => node.node_id).join(", ");
    return `オンライン ${online().length}/${props.nodes.length}`;
  };

  return (
    <aside class="sidebar">
      <div class="sidebar-top">
        <button class="btn" disabled={!props.connected} onClick={() => props.onNew()}>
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
                        disabled={!props.connected}
                        onClick={() => props.onProject(project().key)}
                      >
                        <Icon name="more" />
                      </button>
                    </Show>
                    <button
                      class="icon-btn"
                      aria-label={`${project().name} で新規セッション`}
                      title={`${project().name} で新規セッション`}
                      disabled={!props.connected}
                      onClick={() => props.onNew(project().key)}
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
                      props.selected === item().session.session_id ? " selected" : ""
                    }`}
                  >
                    <button
                      class="session-open row-btn"
                      disabled={!props.connected}
                      onClick={() => props.onOpen(item().session.session_id)}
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
                      disabled={!props.connected}
                      onClick={() => props.onManage(item().session.session_id)}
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
              <button class="hit-row row-btn" onClick={() => props.onOpen(event.session_id, event.event_id)}>
                <span class="hit-text">{snippet(event, query().trim())}</span>
                <span class="dim">
                  {relativeTime(event.ts, now())} ·{" "}
                  {props.sessions.find((item) => item.session_id === event.session_id)?.title ?? event.session_id}
                </span>
              </button>
            )}
          </For>
        </Show>
        <Show when={props.connected && inbox().length === 0 && hits().length === 0}>
          <div class="inbox-empty dim">{query().trim() ? "一致するものはありません" : "セッションはまだありません"}</div>
        </Show>
      </div>
      <footer class="sidebar-foot">
        <button
          class="foot-status row-btn"
          title={
            props.connected && !props.hub
              ? "Hub に接続していません。直接つながるノードでの作業は続けられ、記録は次につながったときに送ります。押すと接続先を変更できます"
              : "接続先を変更"
          }
          aria-label="接続先を変更"
          disabled={!props.connected || props.changingConnection}
          onClick={() => props.onConnection()}
        >
          <Dot tone={props.connected && props.hub ? "ok" : "warn"} />
          <span class="muted">
            {props.connected ? (props.hub ? "接続中" : "Hub に未接続") : props.busy ? "接続しています" : "未接続"}
          </span>
        </button>
        <span class="foot-nodes">
          <Show when={props.hasOtherNodes}>
            <Dot tone={online().length > 0 ? "ok" : undefined} />
            <span class="muted">{nodeSummary()}</span>
          </Show>
        </span>
        <button class="icon-btn" aria-label="設定" title="設定" disabled={!props.connected} onClick={() => props.onSettings()}>
          <Icon name="gear" size={18} />
        </button>
      </footer>
    </aside>
  );
}
