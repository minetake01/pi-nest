import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import { invoke } from "@tauri-apps/api/core";
import { Dot, Field, Kv, Section, TaskNote } from "../design/components";
import { Disclosure } from "../design/icons";
import { createTask, modelRef, type ModelInfo } from "../hub";
import { readModels } from "./node-settings";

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

/** One program: its state, the form it starts from, and its recent output. */
function Program(props: {
  label: string;
  program: "node" | "memory_runner";
  start: () => Promise<Status>;
  children: JSX.Element;
}) {
  const program = untrack(() => props.program);
  const [status, setStatus] = createSignal<Status | null>(null);
  const task = createTask();
  onSettled(() => {
    const read = () => invoke<Status>("local_process_status", { program }).then(setStatus);
    void task.run(read);
    const timer = setInterval(() => void read().catch((cause) => void task.run(() => Promise.reject(cause))), 2000);
    return () => clearInterval(timer);
  });
  return (
    <>
      <Section label={props.label} />
      <Show when={status()}>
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
        <Show when={!status()!.running}>{props.children}</Show>
        <TaskNote task={task} />
        <div class="actions">
          <Show
            when={status()!.running}
            fallback={
              <button
                class="btn primary"
                aria-label={`${props.label}を起動`}
                disabled={task.busy()}
                onClick={() => void task.run(async () => setStatus(await props.start()))}
              >
                起動
              </button>
            }
          >
            <button
              class="btn danger"
              aria-label={`${props.label}を停止`}
              disabled={task.busy()}
              onClick={() => void task.run(async () => setStatus(await invoke<Status>("stop_local_process", { program })))}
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
    </>
  );
}

export default function LocalPrograms(props: { onLocalNode: (nodeId: string) => void }) {
  const [nodeToken, setNodeToken] = createSignal("");
  const [nodeId, setNodeId] = stored("pinest.nodeId", "gui-local");
  const [stateDir, setStateDir] = stored("pinest.nodeStateDir", "");
  const [runnerToken, setRunnerToken] = createSignal("");
  const [runnerModel, setRunnerModel] = stored("pinest.memoryModel", "");
  const [runnerInterval, setRunnerInterval] = stored("pinest.memoryIntervalSeconds", "300");
  const [runnerIdle, setRunnerIdle] = stored("pinest.memoryOnlyWhenIdle", "true");
  const [models, setModels] = createSignal<ModelInfo[]>([]);
  onSettled(() => {
    // Suggestions only: the runner can use a model while the node is stopped.
    readModels(untrack(nodeId)).then(
      (result) => setModels(result.models.filter((model) => model.provider.startsWith("direct:"))),
      () => setModels([]),
    );
  });

  return (
    <>
      <Program
        label="実行ノード"
        program="node"
        start={async () => {
          const status = await invoke<Status>("start_local_node", { nodeToken: nodeToken(), nodeId: nodeId(), stateDir: stateDir() });
          props.onLocalNode(nodeId());
          return status;
        }}
      >
        <Field label="ノードトークン" hint="Hub が発行した hub:node のトークン。保存しません">
          <input class="input" type="password" aria-label="ノードトークン" value={nodeToken()} onInput={(e) => setNodeToken(e.currentTarget.value)} />
        </Field>
        <Field label="ノード ID">
          <input class="input" aria-label="ノード ID" value={nodeId()} onInput={(e) => setNodeId(e.currentTarget.value)} />
        </Field>
        <Field label="状態フォルダ" hint="空なら ~/.pi-nest/node">
          <input class="input" aria-label="状態フォルダ" value={stateDir()} onInput={(e) => setStateDir(e.currentTarget.value)} />
        </Field>
      </Program>
      <Program
        label="記憶の整理（Memory Runner）"
        program="memory_runner"
        start={() =>
          invoke<Status>("start_memory_runner", {
            token: runnerToken(),
            model: runnerModel().trim(),
            intervalMs: Math.round(Number(runnerInterval()) * 1000),
            onlyWhenIdle: runnerIdle() === "true",
            nodeStateDir: stateDir(),
          })
        }
      >
        <Field label="トークン" hint="hub:memory と hub:read のトークン。保存しません">
          <input class="input" type="password" aria-label="Memory Runner のトークン" value={runnerToken()} onInput={(e) => setRunnerToken(e.currentTarget.value)} />
        </Field>
        <Field label="モデル" hint="API キーは実行ノードに保存したものを使います。サブスクリプションのモデルは使えません">
          <input
            class="input"
            list="memory-models"
            aria-label="Memory Runner のモデル"
            placeholder="direct:openai/gpt-5"
            value={runnerModel()}
            onInput={(e) => setRunnerModel(e.currentTarget.value)}
          />
          <datalist id="memory-models">
            <For each={models()}>{(model) => <option value={modelRef(model)}>{model.name}</option>}</For>
          </datalist>
        </Field>
        <Field label="間隔（秒）">
          <input
            class="input"
            type="number"
            min="1"
            aria-label="Memory Runner の間隔"
            value={runnerInterval()}
            onInput={(e) => setRunnerInterval(e.currentTarget.value)}
          />
        </Field>
        <Field label="実行する時">
          <label class="check">
            <input type="checkbox" checked={runnerIdle() === "true"} onChange={(e) => setRunnerIdle(String(e.currentTarget.checked))} />
            実行中のセッションがない時だけ
          </label>
        </Field>
      </Program>
    </>
  );
}
