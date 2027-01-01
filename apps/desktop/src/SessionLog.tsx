import { Show, createEffect, onSettled } from "solid-js";
import type { OpenedSession } from "./openedSession";
import Transcript from "./Transcript";

/** The record of the open session, which stays at its end while that is in view. */
export default function SessionLog(props: {
  opened: OpenedSession;
  /** Whether an approval request takes a part of the page. */
  asking: boolean;
  onOpenUrl: (url: string) => void;
  onError: (cause: unknown) => void;
}) {
  let scroller: HTMLDivElement | undefined;
  const toEnd = () => {
    if (scroller && props.opened.atEnd) scroller.scrollTop = scroller.scrollHeight;
  };

  onSettled(() => {
    requestAnimationFrame(toEnd);
    // An image grows the page when it arrives. Its load event does not bubble.
    scroller?.addEventListener("load", toEnd, true);
  });

  createEffect(
    () =>
      [props.opened.streaming(), props.opened.thinking(), props.opened.outputs(), props.opened.running(), props.asking] as const,
    toEnd,
  );

  createEffect(
    () => [props.opened.events(), props.opened.marked()] as const,
    ([loaded, target]) => {
      toEnd();
      if (target && loaded.length > 0 && !props.opened.atEnd) {
        scroller?.querySelector(`[data-events~="${CSS.escape(target)}"]`)?.scrollIntoView({ block: "center" });
      }
    },
  );

  const loadOlder = () =>
    props.opened.loadOlder(() => {
      if (!scroller) return;
      const fromEnd = scroller.scrollHeight - scroller.scrollTop;
      props.opened.atEnd = false;
      requestAnimationFrame(() => {
        if (scroller) scroller.scrollTop = scroller.scrollHeight - fromEnd;
      });
    });

  return (
    <div
      class="scroll"
      ref={(element) => {
        scroller = element;
      }}
      onScroll={(e) => {
        const element = e.currentTarget;
        props.opened.atEnd = element.scrollHeight - element.scrollTop - element.clientHeight < 40;
      }}
    >
      <Show when={props.opened.hasOlder()}>
        <div class="older">
          <button class="btn sm" onClick={() => void loadOlder()}>
            以前の記録を読み込む
          </button>
        </div>
      </Show>
      <Transcript
        events={props.opened.events()}
        running={props.opened.running()}
        streaming={props.opened.streaming()}
        thinking={props.opened.thinking()}
        outputs={props.opened.outputs()}
        jobs={props.opened.jobs()}
        marked={props.opened.marked()}
        onOpenUrl={props.onOpenUrl}
        onError={props.onError}
      />
    </div>
  );
}
