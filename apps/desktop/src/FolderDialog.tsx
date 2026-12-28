import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { Dialog, TaskNote } from "./design/components";
import { Icon } from "./design/icons";
import { rpc } from "./hub";
import { createTask } from "./task";

/** `path` is empty above the drives of a Windows node, which is no folder to choose. */
type Listing = { path: string; parent: string | null; folders: { name: string; path: string }[] };

/** Walks the folders of a node that is not this PC, where the system's own picker cannot look. */
export default function FolderDialog(props: { nodeId: string; onClose: (path: string | null) => void }) {
  const nodeId = untrack(() => props.nodeId);
  const [listing, setListing] = createSignal<Listing | null>(null);
  const task = createTask();
  let list: HTMLDivElement | undefined;

  const enter = (path: string | null) =>
    void task.run(async () => {
      setListing(await rpc<Listing>("nodes.list_folders", { node_id: nodeId, local_path: path }));
      if (list) list.scrollTop = 0;
    });
  onSettled(() => enter(null));

  return (
    <Dialog title={`${nodeId} のフォルダを選択`} compact onClose={() => props.onClose(null)}>
      <div class="folder-picker">
        <div class="folder-path">
          <button
            class="icon-btn"
            aria-label="上のフォルダへ"
            title="上のフォルダへ"
            disabled={task.busy() || (listing()?.parent ?? null) === null}
            onClick={() => enter(listing()!.parent)}
          >
            <Icon name="arrow-up" />
          </button>
          <span class="mono">{listing() ? listing()!.path || "ドライブ" : ""}</span>
        </div>
        <div class="folder-list" ref={(element) => (list = element)}>
          <For each={listing()?.folders ?? []}>
            {(folder) => (
              <button class="folder-row row-btn" disabled={task.busy()} onClick={() => enter(folder.path)}>
                <Icon name="folder" />
                <span>{folder.name}</span>
              </button>
            )}
          </For>
          <Show when={listing()?.folders.length === 0}>
            <div class="folder-empty dim">この中にフォルダはありません</div>
          </Show>
        </div>
        <TaskNote task={task} />
        <div class="dialog-actions">
          <button class="btn ghost muted" onClick={() => props.onClose(null)}>
            キャンセル
          </button>
          <button class="btn primary" disabled={task.busy() || !listing()?.path} onClick={() => props.onClose(listing()!.path)}>
            このフォルダを選ぶ
          </button>
        </div>
      </div>
    </Dialog>
  );
}
