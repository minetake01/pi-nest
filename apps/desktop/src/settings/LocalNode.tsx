import { Show, createSignal, onSettled } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { Dot, Field, Kv, TaskNote } from "../design/components";
import { Disclosure } from "../design/icons";
import { createTask } from "../hub";

type Status = { running: boolean; pid: number | null; message: string; log: string[] };

function stored(key: string, fallback: string) {
  const [value, setValue] = createSignal(localStorage.getItem(key) ?? fallback);
  return [
    value,
    (next: string) => {
      localStorage.setItem(key, next);
      setValue(next);
    },
  ] as const;
}

/** The node this app runs on this PC: its state, its settings and its output. */
export default function LocalNode(props: { onLocalNode: (nodeId: string) => void }) {
  const [token, setToken] = createSignal("");
  const [nodeId, setNodeId] = stored("pinest.nodeId", "gui-local");
  const [stateDir, setStateDir] = stored("pinest.nodeStateDir", "");
  const [status, setStatus] = createSignal<Status | null>(null);
  const task = createTask();
  onSettled(() => {
    const read = () => invoke<Status>("local_node_status").then(setStatus);
    void task.run(read);
    const timer = setInterval(() => void read().catch((cause) => void task.run(() => Promise.reject(cause))), 2000);
    return () => clearInterval(timer);
  });
  const start = () =>
    task.run(async () => {
      setStatus(await invoke<Status>("start_local_node", { nodeToken: token(), nodeId: nodeId(), stateDir: stateDir() }));
      props.onLocalNode(nodeId());
    });

  return (
    <Show when={status()} fallback={<TaskNote task={task} />}>
      <Kv
        formKeys
        rows={[
          {
            key: "状態",
            value: (
              <span class="inline">
                <Dot tone={status()!.running ? "ok" : undefined} />
                {status()!.message}
                {status()!.pid ? `（pid ${status()!.pid}）` : ""}
              </span>
            ),
          },
        ]}
      />
      <Show when={!status()!.running}>
        <Field label="ノードトークン" hint="Hub が発行した hub:node のトークン。保存しません">
          <input class="input" type="password" aria-label="ノードトークン" value={token()} onInput={(e) => setToken(e.currentTarget.value)} />
        </Field>
        <Field label="ノード ID">
          <input class="input" aria-label="ノード ID" value={nodeId()} onInput={(e) => setNodeId(e.currentTarget.value)} />
        </Field>
        <Field label="状態フォルダ" hint="空なら ~/.pi-nest/node">
          <input class="input" aria-label="状態フォルダ" value={stateDir()} onInput={(e) => setStateDir(e.currentTarget.value)} />
        </Field>
      </Show>
      <TaskNote task={task} />
      <div class="actions">
        <Show
          when={status()!.running}
          fallback={
            <button class="btn primary" aria-label="実行ノードを起動" disabled={task.busy()} onClick={() => void start()}>
              起動
            </button>
          }
        >
          <button
            class="btn danger"
            aria-label="実行ノードを停止"
            disabled={task.busy()}
            onClick={() => void task.run(async () => setStatus(await invoke<Status>("stop_local_node")))}
          >
            停止
          </button>
        </Show>
      </div>
      <Show when={status()!.log.length > 0}>
        <details>
          <summary class="log-title">
            <Disclosure />
            ログ
          </summary>
          <pre class="log">{status()!.log.join("\n")}</pre>
        </details>
      </Show>
    </Show>
  );
}
