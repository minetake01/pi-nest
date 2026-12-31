import { For, createSignal, onSettled } from "solid-js";
import { Spinner, relativeTime } from "./design/components";
import { Icon } from "./design/icons";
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

/** The jobs of the open session that run now, to look at and to stop. */
export function JobsMenu(props: { sessionId: string; jobs: RunningJob[]; onError: (cause: unknown) => void }) {
  const [now, setNow] = createSignal(Date.now());
  onSettled(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  });
  return (
    <>
      <button class="badge active jobs-button" popovertarget="jobs-menu" title="実行中のジョブ" onClick={() => setNow(Date.now())}>
        <Spinner />
        ジョブ {props.jobs.length}
        <Icon name="chevron-down" size={14} />
      </button>
      <section id="jobs-menu" class="jobs-menu" popover="auto" aria-label="実行中のジョブ">
        <div class="jobs-head">実行中のジョブ</div>
        <For each={props.jobs} keyed={(job) => job.id}>
          {(job) => (
            <div class="job-row">
              <span class="job-command" title={job().command}>
                {job().command}
              </span>
              <span class="dim">{relativeTime(job().since, now())}</span>
              <StopJob sessionId={props.sessionId} job={job()} onError={props.onError} />
            </div>
          )}
        </For>
      </section>
    </>
  );
}
