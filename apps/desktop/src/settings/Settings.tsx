import { For, Match, Show, Switch, createSignal, untrack } from "solid-js";
import { Dialog, Field, Note, Select } from "../design/components";
import { Icon } from "../design/icons";
import type { EventTarget, NodeSummary } from "../hub";
import Approval from "./Approval";
import Definitions from "./Definitions";
import LocalPrograms from "./LocalPrograms";
import Memory from "./Memory";
import Models from "./Models";
import Subscriptions from "./Subscriptions";

const SECTIONS = [
  { id: "models", icon: "cube", label: "モデル", perNode: true, lead: "このノードで使うモデルと API キーです。変更はすぐに反映されます。" },
  {
    id: "approval",
    icon: "shield",
    label: "承認と監視",
    perNode: true,
    lead: "このノードがコマンドや外部ツールを実行する前の確認と、実行中のターンへの記憶の補足です。次のターンから反映されます。",
  },
  {
    id: "subscriptions",
    icon: "card",
    label: "サブスクリプション",
    perNode: true,
    lead: "ChatGPT や Claude などの契約でモデルを使うための任意の部品（CLIProxyAPI）です。認証情報はノードの外に出ません。",
  },
  { id: "definitions", icon: "blocks", label: "スキルと MCP", perNode: false, lead: "Hub に保存した定義は、すべてのノードに配布されます。" },
  { id: "memory", icon: "memory", label: "記憶", perNode: false, lead: "Hub が保持する記憶と、それを整理した実行の記録です。" },
  { id: "local", icon: "computer", label: "この PC", perNode: false, lead: "この PC で動かすプログラムです。PiNest を閉じると止まります。" },
] as const;

export default function Settings(props: {
  nodes: NodeSummary[];
  initialNode: string;
  projectName: (projectId: string | null) => string;
  onOpenEvent: (target: EventTarget) => void;
  onLocalNode: (nodeId: string) => void;
  onClose: () => void;
}) {
  const [sectionId, setSectionId] = createSignal<(typeof SECTIONS)[number]["id"]>("models");
  const [chosenNode, setChosenNode] = createSignal(untrack(() => props.initialNode));
  const section = () => SECTIONS.find((item) => item.id === sectionId())!;
  const nodeId = () =>
    props.nodes.some((node) => node.node_id === chosenNode()) ? chosenNode() : (props.nodes[0]?.node_id ?? "");

  return (
    <Dialog title="設定" onClose={() => props.onClose()}>
      <div class="settings-body">
        <nav class="settings-nav" role="tablist">
          <For each={SECTIONS}>
            {(item) => (
              <button
                class={`settings-nav-row row-btn${sectionId() === item.id ? " on" : ""}`}
                role="tab"
                aria-selected={sectionId() === item.id ? "true" : "false"}
                onClick={() => setSectionId(item.id)}
              >
                <Icon name={item.icon} />
                {item.label}
              </button>
            )}
          </For>
        </nav>
        <div class="settings-page">
          <div class="settings-content">
            <div class="settings-title">{section().label}</div>
            <p class="lead">{section().lead}</p>
            <Show when={section().perNode}>
              <Field label="対象のノード">
                <Select
                  label="対象のノード"
                  placeholder="オンラインのノードがありません"
                  value={nodeId()}
                  options={props.nodes.map((node) => ({ value: node.node_id, label: `${node.node_id}（${node.host_os}）` }))}
                  onChange={setChosenNode}
                />
              </Field>
              <Show when={nodeId()} keyed fallback={<Note>「この PC」でノードを起動すると設定できます</Note>}>
                {(id: string) => (
                  <Switch>
                    <Match when={sectionId() === "models"}>
                      <Models nodeId={id} />
                    </Match>
                    <Match when={sectionId() === "approval"}>
                      <Approval nodeId={id} />
                    </Match>
                    <Match when={sectionId() === "subscriptions"}>
                      <Subscriptions nodeId={id} />
                    </Match>
                  </Switch>
                )}
              </Show>
            </Show>
            <Switch>
              <Match when={sectionId() === "definitions"}>
                <Definitions />
              </Match>
              <Match when={sectionId() === "memory"}>
                <Memory projectName={props.projectName} onOpenEvent={props.onOpenEvent} />
              </Match>
              <Match when={sectionId() === "local"}>
                <LocalPrograms onLocalNode={props.onLocalNode} />
              </Match>
            </Switch>
          </div>
        </div>
      </div>
    </Dialog>
  );
}
