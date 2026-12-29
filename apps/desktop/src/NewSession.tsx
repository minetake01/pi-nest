import { Show, createMemo, createSignal, type Accessor } from "solid-js";
import { Select } from "./design/components";
import { BrandMark, Icon } from "./design/icons";
import { folderName, projectFolder, rpc, type NodeSummary, type ProjectSummary } from "./hub";

const NO_PROJECT = "";
/** A folder picked for a project that begins with the first message. */
const PICKED_FOLDER = "folder";
/** Not a place but the way to one: choosing it opens the folder picker. */
const NEW_PROJECT = "new";

export type NewPlace = ReturnType<typeof createNewPlace>;

/** Where the next session will run. */
export function createNewPlace(options: {
  onlineNodes: Accessor<NodeSummary[]>;
  localNodeId: Accessor<string | null>;
  pickFolder: (nodeId: string) => Promise<string | null>;
  fail: (cause: unknown) => void;
}) {
  const [chosenNode, setNode] = createSignal("");
  const [chosen, setChosen] = createSignal(NO_PROJECT);
  const [picked, setPicked] = createSignal<{ nodeId: string; path: string } | null>(null);

  const node = createMemo(() => {
    const online = options.onlineNodes();
    const preferred = [chosenNode(), options.localNodeId()].find((id) => online.some((item) => item.node_id === id));
    return preferred ?? online[0]?.node_id ?? "";
  });
  /** A picked folder exists only on the node it was picked on. */
  const newFolder = () => {
    const folder = picked();
    return folder?.nodeId === node() ? folder.path : "";
  };
  const choice = () => (chosen() === PICKED_FOLDER && !newFolder() ? NO_PROJECT : chosen());
  const project = () => (choice() === NO_PROJECT || choice() === PICKED_FOLDER ? null : choice());
  const folder = () =>
    choice() === PICKED_FOLDER
      ? newFolder()
      : projectFolder(
          options.onlineNodes().find((item) => item.node_id === node()),
          choice(),
        );

  async function pick(use: (nodeId: string, path: string) => void | Promise<unknown>) {
    const nodeId = node();
    try {
      const path = await options.pickFolder(nodeId);
      if (path) await use(nodeId, path);
    } catch (cause) {
      options.fail(cause);
    }
  }

  return {
    node,
    setNode,
    choice,
    project,
    folder,
    newFolder,
    /** The project is chosen, but this node has not been told where it is. */
    lacksFolder: () => project() !== null && !folder(),
    choose(place: string) {
      if (place !== NEW_PROJECT) {
        setChosen(place);
        return;
      }
      return pick((nodeId, path) => {
        setPicked({ nodeId, path });
        setChosen(PICKED_FOLDER);
      });
    },
    setProjectFolder: () =>
      pick((nodeId, path) => rpc("nodes.set_project_folder", { node_id: nodeId, project_id: project(), local_path: path })),
    /** What sessions.create needs to know of it. */
    params: () => (choice() === PICKED_FOLDER ? { local_path: newFolder() } : project() ? { project_id: project() } : {}),
    /** The picked folder is a project from now on. */
    begun(projectId: string | null) {
      if (choice() === PICKED_FOLDER) setChosen(projectId ?? NO_PROJECT);
    },
  };
}

export default function NewSession(props: {
  place: NewPlace;
  onlineNodes: NodeSummary[];
  projects: ProjectSummary[];
  hasOtherNodes: boolean;
}) {
  return (
    <div class="lane">
      <h1 class="draft-title">
        <BrandMark size={30} />
        どこから始めますか
      </h1>
      <div class="draft-place">
        <Show when={props.hasOtherNodes}>
          <span class="place">
            <Icon name="computer" />
            <Select
              class="picker"
              label="ノード"
              placeholder="オンラインのノードがありません"
              value={props.place.node()}
              options={props.onlineNodes.map((node) => ({ value: node.node_id, label: `${node.node_id}（${node.host_os}）` }))}
              onChange={props.place.setNode}
            />
          </span>
        </Show>
        <span class="place">
          <Icon name="folder" />
          <Select
            class="picker"
            label="作業場所"
            search={{ placeholder: "プロジェクトを検索…", nothing: "一致するプロジェクトはありません" }}
            value={props.place.choice()}
            options={[
              { value: NO_PROJECT, label: "プロジェクトなし" },
              ...props.projects.map((project) => ({ value: project.project_id, label: project.name, also: project.aliases.join(" ") })),
              ...(props.place.newFolder() ? [{ value: PICKED_FOLDER, label: folderName(props.place.newFolder()) }] : []),
              { value: NEW_PROJECT, label: "新規プロジェクト", always: true },
            ]}
            disabled={!props.place.node()}
            onChange={(place) => void props.place.choose(place)}
          />
        </span>
        <Show
          when={props.place.node() && props.place.lacksFolder()}
          fallback={
            <span class="draft-path dim" title={props.place.folder()}>
              {props.place.folder() || "空の作業フォルダを新しく作ります"}
            </span>
          }
        >
          <span class="draft-unset">
            <span class="dim">{props.hasOtherNodes ? `${props.place.node()} ではフォルダが未設定です` : "フォルダが未設定です"}</span>
            <button class="btn sm" onClick={() => void props.place.setProjectFolder()}>
              フォルダを選択
            </button>
          </span>
        </Show>
      </div>
    </div>
  );
}
