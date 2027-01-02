import { For, Match, Show, Switch, createSignal, untrack } from "solid-js";
import { Dialog, Field, Note, Select, tabGroup, tabStart } from "../design/components";
import { Icon } from "../design/icons";
import type { EventTarget, NodeSummary } from "../hub";
import Access from "./Access";
import Approval from "./Approval";
import Connection, { type HubConnection } from "./Connection";
import Definitions from "./Definitions";
import Devices from "./Devices";
import Memory from "./Memory";
import Models from "./Models";
import Subscriptions from "./Subscriptions";
import Voice from "./Voice";
import { HUB } from "./node-settings";

const SECTIONS = [
  { id: "models", icon: "cube", label: "モデル", perNode: true, hub: true, lead: "モデルと API キーです。各ノードはセッションに、Hub は記憶の整理に使い、それぞれ別に設定します。保存した変更はすぐに反映されます。" },
  {
    id: "approval",
    icon: "shield",
    label: "承認と監視",
    perNode: true,
    hub: false,
    lead: "コマンドや外部ツールを実行する前の確認と、実行中のターンへの記憶の補足です。承認の変更は実行中のターンにもすぐに、補足の変更は次のターンから反映されます。",
  },
  {
    id: "subscriptions",
    icon: "card",
    label: "サブスクリプション",
    perNode: true,
    hub: true,
    lead: "ChatGPT や Claude などの契約でモデルを使うための任意の部品（CLIProxyAPI）です。認証情報はログインした先の外に出ません。",
  },
  {
    id: "voice",
    icon: "mic",
    label: "音声入力",
    perNode: true,
    hub: false,
    lead: "話した内容を、入力欄に文字で入れます。声は手元のノードの設定で文字にし、手元のノードに設定がなければ、セッションを実行するノードの設定を使います。",
  },
  { id: "definitions", icon: "blocks", label: "スキルと MCP", perNode: false, hub: false, lead: "Hub に保存した定義は、すべてのノードに配布されます。" },
  { id: "memory", icon: "memory", label: "記憶", perNode: false, hub: false, lead: "会話から記憶を作る、自動の整理の設定と記録です。記憶そのものは、サイドバーの「記憶」で見たり直したりできます。" },
  { id: "connection", icon: "link", label: "接続", perNode: false, hub: false, lead: "会話の記録と記憶を保存する Hub への接続です。" },
  { id: "devices", icon: "computer", label: "機器", perNode: false, hub: false, lead: "この Pod Harness を使える機器です。ここに登録された機器だけが、記録を読み、ノードに指示を出せます。" },
  { id: "access", icon: "key", label: "外部ツール", perNode: false, hub: false, lead: "Pod Harness 以外のツールから、会話の記録と記憶を読むためのトークンです。ノードへの指示や記録の追加はできません。" },
] as const;

export type SectionId = (typeof SECTIONS)[number]["id"];

export default function Settings(props: {
  section: SectionId;
  nodes: NodeSummary[];
  initialNode: string;
  projectName: (projectId: string | null) => string;
  onOpenEvent: (target: EventTarget) => void;
  hub: HubConnection;
  /** Opens the page where another Hub is chosen. */
  onConnection: () => void;
  hasOtherNodes: boolean;
  /** Why there is no node to set up. */
  unavailable: string;
  onClose: () => void;
}) {
  const [sectionId, setSectionId] = createSignal<SectionId>(untrack(() => props.section));
  const [chosenNode, setChosenNode] = createSignal(untrack(() => props.initialNode));
  const section = () => SECTIONS.find((item) => item.id === sectionId())!;
  const [onHub, setOnHub] = createSignal(false);
  /** A node, the Hub, or null while there is nothing to choose. */
  const target = () => {
    if (section().hub && onHub()) return HUB;
    if (props.nodes.some((node) => node.node_id === chosenNode())) return chosenNode();
    return props.nodes[0]?.node_id ?? (section().hub ? HUB : null);
  };
  const chooseTarget = (next: string) => {
    setOnHub(next === HUB);
    if (next !== HUB) setChosenNode(next);
  };
  const open = (id: "models" | "subscriptions", hub: boolean) => {
    setOnHub(hub);
    setSectionId(id);
  };

  return (
    <Dialog title="設定" onClose={() => props.onClose()}>
      <div class="settings-body">
        <div class="settings-nav" role="tablist" aria-label="設定の項目" aria-orientation="vertical" {...tabGroup("block")}>
          <For each={SECTIONS}>
            {(item) => (
              <button
                class={`settings-nav-row row-btn${sectionId() === item.id ? " on" : ""}`}
                role="tab"
                aria-selected={sectionId() === item.id ? "true" : "false"}
                onClick={() => setSectionId(item.id)}
                {...tabStart(sectionId() === item.id)}
              >
                <Icon name={item.icon} />
                {item.label}
              </button>
            )}
          </For>
        </div>
        <div class="settings-page" role="tabpanel" aria-label={section().label}>
          <div class="settings-content">
            <div class="settings-title">{section().label}</div>
            <p class="lead">{section().lead}</p>
            <Show when={section().perNode}>
              <Show when={section().hub || props.hasOtherNodes}>
                <Field label="対象">
                  <Select
                    label="対象"
                    placeholder="オンラインのノードがありません"
                    value={target() ?? ""}
                    options={[
                      ...props.nodes.map((node) => ({ value: node.node_id, label: `${node.node_id}（${node.host_os}）` })),
                      ...(section().hub ? [{ value: HUB, label: "Hub（記憶の整理）" }] : []),
                    ]}
                    onChange={chooseTarget}
                  />
                </Field>
              </Show>
              {/* Wrapped, because the Hub's own value is an empty string. */}
              <For each={target() === null ? [] : [target()!]} fallback={<Note>{props.unavailable}</Note>}>
                {(id) => (
                  <Switch>
                    <Match when={sectionId() === "models"}>
                      <Models target={id} />
                    </Match>
                    <Match when={sectionId() === "approval"}>
                      <Approval nodeId={id} onOpen={(section) => open(section, false)} />
                    </Match>
                    <Match when={sectionId() === "subscriptions"}>
                      <Subscriptions target={id} />
                    </Match>
                    <Match when={sectionId() === "voice"}>
                      <Voice nodeId={id} onOpenModels={() => open("models", false)} />
                    </Match>
                  </Switch>
                )}
              </For>
            </Show>
            <Switch>
              <Match when={sectionId() === "definitions"}>
                <Definitions />
              </Match>
              <Match when={sectionId() === "connection"}>
                <Connection hub={props.hub} onChange={props.onConnection} />
              </Match>
              <Match when={sectionId() === "devices"}>
                <Devices />
              </Match>
              <Match when={sectionId() === "access"}>
                <Access />
              </Match>
              <Match when={sectionId() === "memory"}>
                <Memory projectName={props.projectName} onOpenEvent={props.onOpenEvent} onOpenHub={(section) => open(section, true)} />
              </Match>
            </Switch>
          </div>
        </div>
      </div>
    </Dialog>
  );
}
