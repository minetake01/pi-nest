import { Show, createSignal, onSettled } from "solid-js";
import { Badge, Field, Kv, Note, Section, Select, TaskNote } from "../design/components";
import { createTask, modelOptions, type ModelInfo } from "../hub";
import { HUB, callHost } from "./node-settings";

type Settings = { enabled: boolean; model: string; interval_ms: number; only_when_idle: boolean };
type Status = Settings & { running: boolean; finished_runs: number; last_error: string };

/** The Hub's own upkeep of the memory: whether, how often and with what model. */
export default function MemoryRunner(props: {
  /** A run ended, so what the page shows may be out of date. */
  onFinished: () => void;
  onOpenHub: (section: "models" | "subscriptions") => void;
}) {
  const [status, setStatus] = createSignal<Status | null>(null);
  const [draft, setDraft] = createSignal<Settings | null>(null);
  const [models, setModels] = createSignal<ModelInfo[]>([]);
  const task = createTask();
  const show = (next: Status) => {
    const before = status();
    setStatus(next);
    if (before && before.finished_runs !== next.finished_runs) props.onFinished();
  };
  const read = () => callHost<Status>(HUB, "memory_runner");
  onSettled(() => {
    void task.run(async () => {
      const [current, available] = await Promise.all([read(), callHost<{ models: ModelInfo[] }>(HUB, "models")]);
      show(current);
      setDraft({
        enabled: current.enabled,
        model: current.model,
        interval_ms: current.interval_ms,
        only_when_idle: current.only_when_idle,
      });
      setModels(available.models);
    });
    const timer = setInterval(() => {
      if (status()) read().then(show, () => undefined);
    }, 3000);
    return () => clearInterval(timer);
  });
  const edit = (patch: Partial<Settings>) => setDraft((current) => current && { ...current, ...patch });
  const save = () =>
    task.run(async () => show(await callHost<Status>(HUB, "set_memory_runner", { ...draft()! })), "保存しました");

  return (
    <>
      <Section label="自動の整理（Memory Runner）" />
      <Show when={draft() && status()}>
        <Kv
          formKeys
          rows={[
            {
              key: "状態",
              value: status()!.running ? (
                <Badge tone="ok">整理しています</Badge>
              ) : status()!.enabled ? (
                <Badge tone="ok">オン</Badge>
              ) : (
                <Badge>オフ</Badge>
              ),
            },
          ]}
        />
        <Show when={status()!.enabled && status()!.last_error}>
          <Note tone="error">{status()!.last_error}</Note>
        </Show>
        <Field label="整理">
          <label class="check">
            <input type="checkbox" checked={draft()!.enabled} onChange={(e) => edit({ enabled: e.currentTarget.checked })} />
            会話での発言から、残すべきことを自動で記憶する
          </label>
        </Field>
        <Field label="モデル" hint="Hub に設定したモデルから選びます">
          <Select
            label="整理のモデル"
            placeholder={models().length > 0 ? "選択してください" : "Hub で使えるモデルがありません"}
            value={draft()!.model}
            options={modelOptions(models())}
            onChange={(model) => edit({ model })}
          />
        </Field>
        <Show when={models().length === 0}>
          <Field label="モデルの準備">
            <div class="inline-fields">
              <button class="btn sm" onClick={() => props.onOpenHub("models")}>
                API キーを設定
              </button>
              <button class="btn sm" onClick={() => props.onOpenHub("subscriptions")}>
                サブスクリプションでログイン
              </button>
            </div>
          </Field>
        </Show>
        <Field label="間隔（秒）">
          <input
            class="input"
            type="number"
            min="1"
            aria-label="整理の間隔"
            value={draft()!.interval_ms / 1000}
            onInput={(e) => edit({ interval_ms: Math.round(Number(e.currentTarget.value) * 1000) })}
          />
        </Field>
        <Field label="実行する時">
          <label class="check">
            <input type="checkbox" checked={draft()!.only_when_idle} onChange={(e) => edit({ only_when_idle: e.currentTarget.checked })} />
            実行中のセッションがない時だけ
          </label>
        </Field>
      </Show>
      <TaskNote task={task} />
      <Show when={draft()}>
        <div class="actions">
          <button class="btn primary" disabled={task.busy() || (draft()!.enabled && !draft()!.model)} onClick={() => void save()}>
            保存
          </button>
        </div>
      </Show>
    </>
  );
}
