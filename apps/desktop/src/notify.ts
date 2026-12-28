import type { PermissionRequest, SessionSummary } from "./hub";

/** What the lists said the last time the screens read them. */
export type Seen = {
  /** Waiting approvals, as `session_id:request_id`. */
  waiting: ReadonlySet<string>;
  /** The status of each session then, by id. */
  statuses: ReadonlyMap<string, SessionSummary["status"]>;
};

export type Notice = { title: string; body: string; sessionId: string };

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
