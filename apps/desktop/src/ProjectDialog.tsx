import { For, Show, createSignal, untrack } from "solid-js";
import { Badge, ConfirmButton, Dialog, Field, Note, Section, TaskNote } from "./design/components";
import { projectFolder, rpc, type NodeSummary, type ProjectSummary } from "./hub";
import { createTask } from "./task";

/** A project is one across every node; only its folder differs between them. */
export default function ProjectDialog(props: {
  project: ProjectSummary;
  nodes: NodeSummary[];
  hasOtherNodes: boolean;
  pickFolder: (nodeId: string) => Promise<string | null>;
  onClose: () => void;
}) {
  const projectId = untrack(() => props.project.project_id);
  const [name, setName] = createSignal(untrack(() => props.project.name));
  const naming = createTask();
  const placing = createTask();
  const unchanged = () => !name().trim() || name().trim() === props.project.name;

  const rename = () =>
    void naming.run(() => rpc("projects.set_name", { project_id: projectId, name: name().trim() }), "名前を変更しました");

  const place = (nodeId: string, path: string | null, done: string) =>
    void placing.run(() => rpc("nodes.set_project_folder", { node_id: nodeId, project_id: projectId, local_path: path }), done);

  async function choose(nodeId: string) {
    placing.clear();
    try {
      const path = await props.pickFolder(nodeId);
      if (path) place(nodeId, path, "フォルダを保存しました");
    } catch (cause) {
      void placing.run(() => Promise.reject(cause));
    }
  }

  return (
    <Dialog title="プロジェクトの設定" compact onClose={() => props.onClose()}>
      <div class="project-settings settings-content">
        <Field label="名前">
          <div class="inline-fields">
            <input
              class="input"
              aria-label="プロジェクトの名前"
              value={name()}
              onInput={(e) => setName(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.isComposing && !naming.busy() && !unchanged()) rename();
              }}
            />
            <button class="btn" disabled={naming.busy() || unchanged()} onClick={rename}>
              変更
            </button>
          </div>
        </Field>
        <Show when={props.project.aliases.length > 0}>
          <Field label="Git の URL" hint="この URL の clone は、どのノードでもこのプロジェクトになります">
            <For each={props.project.aliases}>{(alias) => <span class="project-alias mono">{alias}</span>}</For>
          </Field>
        </Show>
        <TaskNote task={naming} />
        <Section label={props.hasOtherNodes ? "ノードごとのフォルダ" : "フォルダ"} />
        <Note>新しいセッションを始める場所です。変更しても、いまあるセッションは元のフォルダのまま続きます。</Note>
        <div class="list">
          <For each={props.nodes} keyed={(node) => node.node_id} fallback={<div class="list-empty dim">ノードがありません</div>}>
            {(node) => (
              <div class="list-row">
                <div class="list-main">
                  <Show when={props.hasOtherNodes}>
                    <span class="list-name">{node().node_id}</span>
                  </Show>
                  <Show when={projectFolder(node(), projectId)} fallback={<span class="list-desc">未設定</span>}>
                    {(path) => <span class="list-desc mono">{path()}</span>}
                  </Show>
                </div>
                <Show when={node().online} fallback={<Badge>オフライン</Badge>}>
                  <button
                    class="btn sm"
                    aria-label={`${node().node_id} のフォルダを${projectFolder(node(), projectId) ? "変更" : "設定"}`}
                    disabled={placing.busy()}
                    onClick={() => void choose(node().node_id)}
                  >
                    {projectFolder(node(), projectId) ? "変更" : "設定"}
                  </button>
                  <Show when={projectFolder(node(), projectId)}>
                    <ConfirmButton
                      label="解除"
                      confirm="フォルダを解除する"
                      disabled={placing.busy()}
                      onConfirm={() => place(node().node_id, null, "解除しました。フォルダの中身はそのままです")}
                    />
                  </Show>
                </Show>
              </div>
            )}
          </For>
        </div>
        <TaskNote task={placing} />
      </div>
    </Dialog>
  );
}
