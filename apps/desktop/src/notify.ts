import type { PermissionRequest, SessionSummary } from "./hub";

/** What the lists said the last time the screens read them. */
export type Seen = {
  /** Waiting approvals, as `session_id:request_id`. */
  waiting: ReadonlySet<string>;
  /** The status of each session then, by id. */
  statuses: ReadonlyMap<string, SessionSummary["status"]>;
};

export type Notice = {
  title: string;
  body: string;
  sessionId: string;
  /** The approval that is asked for; without one the notice tells of an end. */
  requestId?: string;
};

type Session = Pick<SessionSummary, "session_id" | "title" | "status">;
type Request = Pick<PermissionRequest, "session_id" | "request_id" | "tool_name">;

const keyOf = (request: Request) => `${request.session_id}:${request.request_id}`;

const nameOf = (session: Session | undefined, sessionId: string) =>
  session?.title || session?.session_id || sessionId;

/**
 * What a fresh read of the sessions and approvals adds to the last one. The
 * first read only remembers what is there: what waits already was asked for
 * before this GUI was watching.
 */
export function review(
  before: Seen | null,
  sessions: Session[],
  permissions: Request[],
): { state: Seen; notices: Notice[] } {
  const state: Seen = {
    waiting: new Set(permissions.map(keyOf)),
    statuses: new Map(sessions.map((session) => [session.session_id, session.status])),
  };
  if (before === null) return { state, notices: [] };

  const byId = new Map(sessions.map((session) => [session.session_id, session]));
  const notices: Notice[] = [];
  for (const request of permissions) {
    if (before.waiting.has(keyOf(request))) continue;
    notices.push({
      title: "承認が求められています",
      body: `${nameOf(byId.get(request.session_id), request.session_id)}（${request.tool_name}）`,
      sessionId: request.session_id,
      requestId: request.request_id,
    });
  }
  for (const session of sessions) {
    const was = before.statuses.get(session.session_id);
    if (was !== undefined && was !== "idle" && session.status === "idle") {
      notices.push({ title: "作業が終わりました", body: nameOf(session, session.session_id), sessionId: session.session_id });
    }
  }
  return { state, notices };
}

/** Who touched nothing for this long while a session worked is not at the window. */
const AWAY = 10 * 60_000;
/** What nobody reacted to is told again after this time, and again. */
const REMIND = 5 * 60_000;

const idOf = (notice: Notice) => `${notice.sessionId}:${notice.requestId ?? ""}`;

const holds = (notice: Notice, state: Seen) =>
  notice.requestId === undefined ? state.statuses.get(notice.sessionId) === "idle" : state.waiting.has(idOf(notice));

/**
 * Tells each notice at once, and again every few minutes until someone uses the
 * window or it no longer holds. `away` says that nobody seems to be there, so
 * that a window in front does not mean its session is seen.
 */
export function createReminders(tell: (notice: Notice, away: boolean) => void) {
  const waiting = new Map<string, { notice: Notice; timer: ReturnType<typeof setTimeout> }>();
  let usedAt = Date.now();

  function drop(id: string) {
    clearTimeout(waiting.get(id)?.timer);
    waiting.delete(id);
  }

  function remindLater(notice: Notice) {
    const id = idOf(notice);
    drop(id);
    const timer = setTimeout(() => {
      tell(notice, true);
      remindLater(notice);
    }, REMIND);
    waiting.set(id, { notice, timer });
  }

  return {
    /** Takes what a fresh read of the lists says, and what it adds. */
    update(state: Seen, notices: Notice[]) {
      for (const [id, { notice }] of waiting) if (!holds(notice, state)) drop(id);
      for (const notice of notices) {
        tell(notice, Date.now() - usedAt >= AWAY);
        remindLater(notice);
      }
    },
    /** Someone is at the window, and sees there what was told. */
    used() {
      usedAt = Date.now();
      for (const id of waiting.keys()) drop(id);
    },
  };
}
