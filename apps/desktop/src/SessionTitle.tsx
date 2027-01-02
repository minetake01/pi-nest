import { Show, createEffect, createMemo, createSignal } from "solid-js";
import { StatusBadge, TabStrip, TitleBar } from "./design/components";
import { Icon } from "./design/icons";
import { rpc, titleOf, type RunningJob, type SessionSummary } from "./hub";
import { JobsMenu } from "./Jobs";

export type SessionTab = "chat" | "memory";

/** Names the open session, and renames it in place. */
export default function SessionTitle(props: {
  session: SessionSummary;
  jobs: RunningJob[];
  localNodeId: string | null;
  tab: SessionTab;
  onTab: (tab: SessionTab) => void;
  onError: (cause: unknown) => void;
}) {
  const [renaming, setRenaming] = createSignal<string | null>(null);
  // Every re-read of the lists brings a new object for the same session.
  const sessionId = createMemo(() => props.session.session_id);
  createEffect(
    () => sessionId(),
    () => {
      setRenaming(null);
    },
  );

  async function rename() {
    const title = renaming()?.trim();
    setRenaming(null);
    if (!title) return;
    await rpc("sessions.set_title", { session_id: props.session.session_id, title }).catch(props.onError);
  }

  return (
    <TitleBar
      title={
        <Show when={renaming() !== null} fallback={titleOf(props.session)}>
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
              onClick={() => setRenaming(titleOf(props.session))}
            >
              <Icon name="pencil" />
            </button>
          </Show>
          <StatusBadge status={props.session.status} />
          <span class="describe where" title={props.session.cwd ?? ""}>
            {[props.session.node_id === props.localNodeId ? "" : props.session.node_id, props.session.cwd].filter(Boolean).join(" · ")}
          </span>
        </>
      }
      actions={
        <>
          <Show when={props.jobs.length > 0}>
            <JobsMenu sessionId={props.session.session_id} jobs={props.jobs} onError={props.onError} />
          </Show>
          <TabStrip
            label="表示"
            tabs={[
              { id: "chat", label: "会話" },
              { id: "memory", label: "記憶" },
            ]}
            selected={props.tab}
            onSelect={(next) => props.onTab(next)}
          />
        </>
      }
    />
  );
}
