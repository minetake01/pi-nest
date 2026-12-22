import { Show, createSignal, onSettled, untrack } from "solid-js";
import { Field, Section, Select, TaskNote } from "../design/components";
import { createTask, modelOptions, rpc, type ModelInfo } from "../hub";
import { readModels, readSettings, type NodeSettings } from "./node-settings";

export default function Approval(props: { nodeId: string }) {
  const nodeId = untrack(() => props.nodeId);
  const [draft, setDraft] = createSignal<NodeSettings | null>(null);
  const [models, setModels] = createSignal<ModelInfo[]>([]);
  const task = createTask();
  onSettled(() => {
    void task.run(async () => {
      const [settings, available] = await Promise.all([readSettings(nodeId), readModels(nodeId)]);
      setModels(available.models);
      setDraft(settings);
    });
  });
  const edit = (patch: Partial<NodeSettings>) => setDraft((current) => current && { ...current, ...patch });
  const monitor = () => draft()!.session_monitor;
  const editMonitor = (patch: Partial<NodeSettings["session_monitor"]>) => edit({ session_monitor: { ...monitor(), ...patch } });

  const save = () =>
    task.run(async () => {
      const { approval_mode, judge_model, session_monitor } = draft()!;
      setDraft(
        await rpc<NodeSettings>("nodes.update_settings", { node_id: nodeId, approval_mode, judge_model, session_monitor }),
      );
    }, "保存しました");

  return (
    <>
      <Show when={draft()}>
        <Section label="実行前の承認" />
        <Field label="承認モード">
          <Select
            label="承認モード"
            value={draft()!.approval_mode}
            options={[
              { value: "auto_safe", label: "安全と判断したものは自動で許可" },
              { value: "supervised", label: "すべて人が確認する" },
              { value: "allow_all", label: "すべて許可する（確認しない）" },
            ]}
            onChange={(approval_mode) => edit({ approval_mode })}
          />
        </Field>
        <Show when={draft()!.approval_mode === "auto_safe"}>
          <Field label="判断モデル" hint={draft()!.judge_model ? undefined : "未設定の間は、すべて人に確認します"}>
            <Select
              label="判断モデル"
              value={draft()!.judge_model}
              options={[{ value: "", label: "使わない" }, ...modelOptions(models())]}
              onChange={(judge_model) => edit({ judge_model })}
            />
          </Field>
        </Show>
        <Section label="実行中の補足（Session Monitor）" />
        <Field label="方式" hint="プロジェクトの記憶から、いまのターンに役立つものを選んで渡します">
          <Select
            label="監視の方式"
            value={monitor().type}
            options={[
              { value: "", label: "使わない" },
              { value: "llm", label: "チャットモデルが抜粋を選ぶ" },
              { value: "decision", label: "判断専用モデルが候補を選ぶ" },
            ]}
            onChange={(type) => editMonitor({ type, model: "" })}
          />
        </Field>
        <Show when={monitor().type}>
          <Field label="監視のモデル" hint={monitor().type === "decision" ? "例: direct:opencode-go/jev-1.14" : undefined}>
            <Show
              when={monitor().type === "llm"}
              fallback={
                <input
                  class="input"
                  aria-label="監視のモデル"
                  value={monitor().model}
                  onInput={(e) => editMonitor({ model: e.currentTarget.value.trim() })}
                />
              }
            >
              <Select label="監視のモデル" value={monitor().model} options={modelOptions(models())} onChange={(model) => editMonitor({ model })} />
            </Show>
          </Field>
          <Field label="間隔（秒）">
            <input
              class="input"
              type="number"
              min="1"
              aria-label="監視の間隔"
              value={monitor().interval_ms / 1000}
              onInput={(e) => editMonitor({ interval_ms: Math.round(Number(e.currentTarget.value) * 1000) })}
            />
          </Field>
        </Show>
      </Show>
      <TaskNote task={task} />
      <Show when={draft()}>
        <div class="actions">
          <button class="btn primary" disabled={task.busy()} onClick={() => void save()}>
            保存
          </button>
        </div>
      </Show>
    </>
  );
}
