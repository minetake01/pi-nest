import { Show, createSignal, onSettled, untrack } from "solid-js";
import { Field, Section, Select, TaskNote } from "../design/components";
import { rpc, type ModelList } from "../hub";
import { createTask } from "../task";
import ModelSelect, { ModelSetup } from "../ModelSelect";
import { readDecisionModels, readModels, readSettings, type NodeSettings } from "./node-settings";

export default function Approval(props: { nodeId: string; onOpen: (section: "models" | "subscriptions") => void }) {
  const nodeId = untrack(() => props.nodeId);
  const [draft, setDraft] = createSignal<NodeSettings | null>(null);
  const [models, setModels] = createSignal<ModelList | null>(null);
  const [decisionModels, setDecisionModels] = createSignal<ModelList | null>(null);
  const task = createTask();
  /** Apart, so that a provider that is down does not keep the mode from being changed. */
  const listing = createTask();
  onSettled(() => {
    void listing.run(async () => {
      const available = await readDecisionModels(nodeId);
      setDecisionModels(available);
      if (available.problem) throw new Error(available.problem);
    });
    void task.run(async () => {
      const [settings, available] = await Promise.all([readSettings(nodeId), readModels(nodeId)]);
      setModels(available);
      setDraft(settings);
    });
  });
  const edit = (patch: Partial<NodeSettings>) => setDraft((current) => current && { ...current, ...patch });
  const monitor = () => draft()!.session_monitor;
  const monitorModels = () => (monitor().type === "llm" ? models() : decisionModels());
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
            <ModelSelect
              label="判断モデル"
              optional
              value={draft()!.judge_model}
              list={decisionModels()}
              onChange={(judge_model) => edit({ judge_model })}
            />
          </Field>
          <ModelSetup list={decisionModels()} onOpen={props.onOpen} />
          <TaskNote task={listing} />
        </Show>
        <Section label="実行中の補足（Session Monitor）" />
        <Field label="方式" hint="記憶から、いまのターンに必要なことを渡します">
          <Select
            label="監視の方式"
            value={monitor().type}
            options={[
              { value: "", label: "使わない" },
              { value: "llm", label: "チャットモデルが必要なことだけをまとめる" },
              { value: "decision", label: "判断専用モデルが記憶を選ぶ" },
            ]}
            onChange={(type) => editMonitor({ type, model: "" })}
          />
        </Field>
        <Show when={monitor().type}>
          <Field label="監視のモデル">
            <ModelSelect label="監視のモデル" value={monitor().model} list={monitorModels()} onChange={(model) => editMonitor({ model })} />
          </Field>
          <ModelSetup list={monitorModels()} onOpen={props.onOpen} />
          <Show when={monitor().type === "decision"}>
            <TaskNote task={listing} />
          </Show>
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
          <button class="btn primary" disabled={task.busy() || (monitor().type !== "" && !monitor().model)} onClick={() => void save()}>
            保存
          </button>
        </div>
      </Show>
    </>
  );
}
