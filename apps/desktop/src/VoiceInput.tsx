import { Match, Show, Switch, createEffect, createSignal, onSettled } from "solid-js";
import { Spinner } from "./design/components";
import { Icon } from "./design/icons";
import { reasonOf } from "./format";
import { rpc } from "./hub";
import { MAX_SECONDS, record, type Recording } from "./recorder";

type Term = { text: string; reading?: string };
type Phase = "idle" | "starting" | "recording" | "writing" | "failed";

/** What a provider was asked to hear, as the record of a session keeps it. */
export type HeardCall = Record<string, unknown>;

/** Where the speech is about: its node knows the words, whoever hears it. */
export type VoiceContext = { nodeId: string; sessionId: string | null; cwd: string };

const clock = (seconds: number) => `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, "0")}`;

/** The microphone of the composer, and what takes its place while one speaks. */
export default function VoiceInput(props: {
  /** The nodes that may turn the speech into text; the first that is set up does. */
  nodes: string[];
  context: VoiceContext;
  disabled: boolean;
  /** What the composer holds, and the part of it that is selected. */
  written: () => { text: string; selected: string };
  /** Hands over the text. `replaced` is what the speech said how to change. */
  onText: (text: string, replaced: string) => void;
  /** A call was made that may cost something, for the session the speech began in. */
  onHeard: (sessionId: string | null, call: HeardCall) => void;
  onBusy: (busy: boolean) => void;
  onSetUp: (nodeId: string) => void;
  onError: (message: string) => void;
}) {
  const [phase, setPhase] = createSignal<Phase>("idle");
  const [seconds, setSeconds] = createSignal(0);
  const [level, setLevel] = createSignal(0);
  let recording: Recording | null = null;
  /** What is being written, kept until it is: nobody wants to say it twice. */
  let spoken: { nodeId: string; sessionId: string | null; audio: string; terms: Promise<Term[]>; source: string } | null = null;
  /** Which attempt is current, so that a cancelled one leaves no trace. */
  let attempt = 0;

  /** The session the microphone is for; moving to another one leaves it, and its words with it. */
  let belonged: string | null | undefined;
  createEffect(
    () => props.context.sessionId,
    (now) => {
      if (belonged !== undefined && belonged !== now) reset();
      belonged = now;
    },
  );

  function enter(next: Phase) {
    setPhase(next);
    props.onBusy(next !== "idle");
  }

  function reset() {
    attempt += 1;
    recording?.cancel();
    recording = null;
    spoken = null;
    enter("idle");
  }

  function fail(cause: unknown, next: Phase) {
    props.onError(reasonOf(cause));
    if (next === "idle") reset();
    else enter(next);
  }

  async function start() {
    const turn = ++attempt;
    const context = { ...props.context };
    const { text, selected } = props.written();
    enter("starting");
    try {
      let chosen: { nodeId: string; edits: boolean } | null = null;
      for (const nodeId of props.nodes) {
        const answer = await rpc<{ ready: boolean; edits: boolean }>("nodes.voice_prepare", { node_id: nodeId });
        if (turn !== attempt) return;
        if (answer.ready) {
          chosen = { nodeId, edits: answer.edits };
          break;
        }
      }
      if (!chosen) {
        reset();
        props.onSetUp(props.nodes[0]);
        return;
      }
      const started = await record(
        (at, loud) => {
          setSeconds(at);
          setLevel(loud);
        },
        () => void finish(),
      );
      if (turn !== attempt) {
        started.cancel();
        return;
      }
      recording = started;
      const terms = rpc<{ terms: Term[] }>("nodes.voice_terms", {
        node_id: context.nodeId,
        session_id: context.sessionId ?? "",
        local_path: context.cwd,
        text,
      })
        .then((result) => result.terms)
        // Without them the text is only spelled less well.
        .catch(() => []);
      spoken = { nodeId: chosen.nodeId, sessionId: context.sessionId, audio: "", terms, source: chosen.edits ? selected : "" };
      setSeconds(0);
      setLevel(0);
      enter("recording");
    } catch (cause) {
      if (turn === attempt) fail(cause, "idle");
    }
  }

  async function finish() {
    if (!recording || !spoken) return;
    spoken.audio = recording.finish().toBase64();
    recording = null;
    await write();
  }

  async function write() {
    if (!spoken) return;
    const turn = attempt;
    const { nodeId, sessionId, audio, terms, source } = spoken;
    enter("writing");
    try {
      const { text, call } = await rpc<{ text: string; call: HeardCall | null }>("nodes.voice_transcribe", {
        node_id: nodeId,
        audio,
        terms: await terms,
        source_text: source,
      });
      // Also when nobody waits for the text any more.
      if (call) props.onHeard(sessionId, call);
      if (turn !== attempt) return;
      reset();
      // An order to delete the selected text leaves none.
      if (text || source) props.onText(text, source);
      else props.onError("声を聞き取れませんでした");
    } catch (cause) {
      if (turn === attempt) fail(cause, "failed");
    }
  }

  onSettled(() => () => {
    attempt += 1;
    recording?.cancel();
  });

  return (
    <Show
      when={phase() !== "idle"}
      fallback={
        <button
          class="icon-btn"
          aria-label="音声で入力"
          title="音声で入力"
          disabled={props.disabled || props.nodes.length === 0}
          onClick={() => void start()}
        >
          <Icon name="mic" size={18} />
        </button>
      }
    >
      <div class="voice" role="group" aria-label="音声入力">
        <button class="icon-btn" aria-label="音声入力をやめる" title="やめる" onClick={reset}>
          <Icon name="close" />
        </button>
        <Switch>
          <Match when={phase() === "recording"}>
            <span class="voice-level" aria-hidden="true">
              <span style={{ transform: `scaleX(${level()})` }} />
            </span>
            <span class="voice-time" title={`${clock(MAX_SECONDS)} まで録音できます`}>
              {clock(seconds())}
            </span>
            <button class="icon-btn voice-done" aria-label="文字にする" title="文字にする" onClick={() => void finish()}>
              <Icon name="check" size={18} />
            </button>
          </Match>
          <Match when={phase() === "failed"}>
            <button class="btn sm" onClick={() => void write()}>
              もう一度文字にする
            </button>
          </Match>
          <Match when={true}>
            <Spinner />
            <span class="voice-time">{phase() === "starting" ? "準備しています" : "文字にしています"}</span>
          </Match>
        </Switch>
      </div>
    </Show>
  );
}
