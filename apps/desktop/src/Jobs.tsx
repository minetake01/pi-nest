import { For, Show, createSignal, onSettled } from "solid-js";
import { Spinner, relativeTime } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { rpc, type RunningJob } from "./hub";

/** Ends a job. The button stays pressed until the job is gone from the list. */
export function StopJob(props: { sessionId: string; job: RunningJob; onError: (cause: unknown) => void }) {
  const [stopping, setStopping] = createSignal(false);
  const label = () => `ジョブ ${props.job.id} を停止`;
  async function stop() {
    setStopping(true);
    try {
      await rpc("jobs.stop", { session_id: props.sessionId, job_id: props.job.id });
    } catch (cause) {
      setStopping(false);
      props.onError(cause);
    }
  }
  return (
    <button class="icon-btn stop-job" aria-label={label()} title={label()} disabled={stopping()} onClick={() => void stop()}>
      <Icon name="stop" size={14} />
    </button>
  );
}

/** One line of the list, which opens to the whole command. */
function JobRow(props: { sessionId: string; job: RunningJob; now: number; onError: (cause: unknown) => void }) {
  const [open, setOpen] = createSignal(false);
  return (
    <div>
      <div class="job-row">
        <button class="job-toggle row-btn" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}>
          <Disclosure />
          <span class="job-command">{props.job.command}</span>
          <span class="dim">{relativeTime(props.job.since, props.now)}</span>
        </button>
        <StopJob sessionId={props.sessionId} job={props.job} onError={props.onError} />
      </div>
      <Show when={open()}>
        <pre class="tool-detail output">{props.job.command}</pre>
      </Show>
    </div>
  );
}

/** The jobs of the open session that run now, to look at and to stop. */
export function JobsMenu(props: { sessionId: string; jobs: RunningJob[]; onError: (cause: unknown) => void }) {
  const [now, setNow] = createSignal(Date.now());
  onSettled(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  });
  return (
    <>
      <button class="badge jobs-button" popovertarget="jobs-menu" title="実行中のジョブ" onClick={() => setNow(Date.now())}>
        <Spinner />
        ジョブ {props.jobs.length}
        <Icon name="chevron-down" size={14} />
      </button>
      <section id="jobs-menu" class="jobs-menu" popover="auto" aria-label="実行中のジョブ">
        <div class="jobs-head">実行中のジョブ</div>
        <For each={props.jobs} keyed={(job) => job.id}>
          {(job) => <JobRow sessionId={props.sessionId} job={job()} now={now()} onError={props.onError} />}
        </For>
      </section>
    </>
  );
}
