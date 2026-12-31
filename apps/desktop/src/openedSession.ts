import { createMemo, createSignal, type Accessor } from "solid-js";
import { isMeasured, type Activity } from "./activity";
import { httpGet, rpc, viaOf, type CanonicalEvent, type Links, type RunningJob, type SessionSummary } from "./hub";
import { withPiece, type LiveOutputs, type OutputPiece } from "./liveOutput";

const PAGE = 500;

/** The events before the given one, or the last ones. */
const readPage = (sessionId: string, before?: CanonicalEvent) =>
  httpGet<{ events: CanonicalEvent[] }>(
    `/api/events?session_id=${encodeURIComponent(sessionId)}&limit=${PAGE}&${
      before ? `before_event_id=${encodeURIComponent(before.event_id)}` : `before_seq=${Number.MAX_SAFE_INTEGER}`
    }`,
  ).then((result) => result.events);

export type OpenedSession = ReturnType<typeof createOpenedSession>;

/** The session that is shown: its record as far as it is loaded, and what arrives. */
export function createOpenedSession(options: {
  sessions: Accessor<SessionSummary[]>;
  /** Runs before a session is shown, also when it is shown anew. */
  onOpen: () => void;
  fail: (cause: unknown) => void;
}) {
  const [selected, setSelected] = createSignal<string | null>(null);
  const [events, setEvents] = createSignal<CanonicalEvent[]>([]);
  /** Of the whole session, however little of its transcript is loaded. */
  const [activity, setActivity] = createSignal<Activity[]>([]);
  const [hasOlder, setHasOlder] = createSignal(false);
  const [marked, setMarked] = createSignal<string | null>(null);
  const [streaming, setStreaming] = createSignal("");
  const [thinking, setThinking] = createSignal("");
  /** Of the commands that run, also as jobs after the turn. */
  const [outputs, setOutputs] = createSignal<LiveOutputs>(new Map());
  const [jobs, setJobs] = createSignal<RunningJob[]>([]);
  const session = createMemo(() => options.sessions().find((item) => item.session_id === selected()));

  /** The session this connection is subscribed to; a second subscription is refused. */
  let subscribed: string | null = null;
  /** The node of the opened session, also while no list has it. */
  let openedOn = "";
  /** Which opening is current, so a slow one cannot overwrite a later one. */
  let opening = 0;

  /** A cancelled answer never becomes a message that would replace these. */
  function clearLive() {
    setStreaming("");
    setThinking("");
  }

  async function open(sessionId: string, eventId?: string) {
    const turn = ++opening;
    options.onOpen();
    setSelected(sessionId);
    openedOn = options.sessions().find((item) => item.session_id === sessionId)?.node_id ?? openedOn;
    setEvents([]);
    setActivity([]);
    setHasOlder(false);
    setMarked(eventId ?? null);
    clearLive();
    setOutputs(new Map());
    setJobs([]);
    opened.atEnd = eventId === undefined;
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
      if (turn === opening) options.fail(cause);
    }
  }

  function close() {
    opening += 1;
    setSelected(null);
    setEvents([]);
    setActivity([]);
    setJobs([]);
  }

  /** `adding` runs just before the page grows at its top. */
  async function loadOlder(adding: () => void) {
    const sessionId = selected();
    const first = events()[0];
    if (!sessionId || !first) return;
    try {
      const page = await readPage(sessionId, first);
      if (selected() !== sessionId) return;
      adding();
      setEvents((current) => [...page, ...current]);
      setHasOlder(page.length === PAGE);
    } catch (cause) {
      options.fail(cause);
    }
  }

  /** Goes on where the connections that are left, or came back, allow it. */
  async function follow(before: Links, next: Links) {
    const sessionId = selected();
    openedOn = session()?.node_id ?? openedOn;
    if (!sessionId || !viaOf(next, openedOn) || viaOf(next, openedOn) === viaOf(before, openedOn)) return;
    const last = events().at(-1);
    if (subscribed !== sessionId || !last) return open(sessionId);
    // The subscription begins with what still runs, and its output.
    setOutputs(new Map());
    setJobs([]);
    try {
      await rpc("sessions.subscribe", { session_id: sessionId, after_event_id: last.event_id });
    } catch {
      // The Hub may not have the latest yet. What is shown stays until the node is back.
      if (selected() === sessionId && next.nodes[openedOn]) await open(sessionId);
    }
  }

  function apply(event: CanonicalEvent) {
    if (event.session_id !== selected()) return;
    // The complete record replaces the transient streamed text.
    if (event.kind === "assistant_message") setStreaming("");
    if (event.kind === "thought") setThinking("");
    // The answer starts over.
    if (event.kind === "retry") clearLive();
    const added = <T extends { event_id: string }>(current: T[], item: T) =>
      current.some((known) => known.event_id === item.event_id) ? current : [...current, item];
    setEvents((current) => added(current, event));
    if (isMeasured(event)) setActivity((current) => added<Activity>(current, event));
  }

  function stream(piece: { session_id: string; kind: string; text: string } & Partial<OutputPiece>) {
    if (piece.session_id !== selected()) return;
    if (piece.kind === "text") setStreaming((current) => current + piece.text);
    if (piece.kind === "thought") setThinking((current) => current + piece.text);
    if (piece.kind === "tool_output") setOutputs((current) => withPiece(current, piece as OutputPiece));
  }

  function runs(told: { session_id: string; jobs: RunningJob[] }) {
    if (told.session_id === selected()) setJobs(told.jobs);
  }

  const opened = {
    selected,
    session,
    running: () => session()?.status === "active" || session()?.status === "awaiting_approval",
    events,
    activity,
    hasOlder,
    marked,
    streaming,
    thinking,
    outputs,
    jobs,
    /** Whether the end stays in view as the session grows. */
    atEnd: true,
    open,
    close,
    loadOlder,
    follow,
    apply,
    stream,
    runs,
    clearLive,
    /** A new connection knows nothing of the subscription. */
    forgetSubscription: () => {
      subscribed = null;
    },
  };
  return opened;
}
