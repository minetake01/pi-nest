import { For, Show, createMemo, createSignal, onCleanup, onSettled, untrack } from "solid-js";
import { Dialog, Field, Note, Section, Select, TaskNote } from "./design/components";
import { reasonOf } from "./format";
import { folderName, projectFolder, rpc, type NodeSummary, type ProjectSummary, type SessionSummary } from "./hub";
import { createTask } from "./task";

/** A folder that was picked; the node finds out which project it is. */
const PICKED_FOLDER = "folder";
/** Not a place but the way to one: choosing it opens the folder picker. */
const PICK = "pick";

/** How often to ask again while the Hub is not ready to move memories. */
const WAIT_MS = 2000;

/** Memories that can only move together, because they replaced each other. */
type Group = {
  scope: string;
  units: { id: string; content: string; deleted: boolean }[];
  /** Whether words from other sessions are among the sources. */
  shared: boolean;
};

const WAITING: Record<string, string> = {
  project: "移動先のプロジェクトが Hub に届くのを待っています",
  runner: "記憶の整理が終わるのを待っています",
};

const keyOf = (group: Group) => `${group.scope} ${group.units[0].id}`;
const scopeOf = (projectId: string | null) => (projectId ? `project:${projectId}` : "");

/** Gives a session another project and folder, and takes along what was remembered from it. */
export default function MoveDialog(props: {
  session: SessionSummary;
  node: NodeSummary | undefined;
  projects: ProjectSummary[];
  projectName: (projectId: string | null) => string;
  /** Whether the Hub, which keeps the memories, is there. */
  hub: boolean;
  pickFolder: (nodeId: string) => Promise<string | null>;
  onClose: () => void;
}) {
  const { session_id: sessionId, node_id: nodeId, project_id: origin } = untrack(() => props.session);
  /** Where the session is by now, known here before the lists are read anew. */
  const [current, setCurrent] = createSignal(origin);
  const [chosen, setChosen] = createSignal("");
  const [picked, setPicked] = createSignal("");
  const [groups, setGroups] = createSignal<Group[]>([]);
  const [taken, setTaken] = createSignal<ReadonlySet<string>>(new Set());
  const [waiting, setWaiting] = createSignal("");
  const reading = createTask();
  const moving = createTask();
  let closed = false;
  onCleanup(() => {
    closed = true;
  });

  onSettled(() => {
    if (!props.hub) return;
    void reading.run(async () => {
      const found = (await rpc<{ groups: Group[] }>("memory.movable", { session_id: sessionId })).groups;
      setGroups(found);
      // What others said too, or what was filed elsewhere on purpose, stays unless it is asked for.
      setTaken(new Set(found.filter((group) => !group.shared && group.scope === scopeOf(origin)).map(keyOf)));
    });
  });

  const running = () => props.session.status !== "idle";
  const folder = () => (chosen() === PICKED_FOLDER ? picked() : projectFolder(props.node, chosen()));
  const target = () => (chosen() === PICKED_FOLDER ? null : chosen());
  const offered = createMemo(() => groups().filter((group) => !target() || group.scope !== scopeOf(target())));
  const selected = () => offered().filter((group) => taken().has(keyOf(group)));
  /** The project it is in already is on offer too: memories may have been left behind. */
  const stays = () => target() !== null && target() === current();

  async function choose(place: string) {
    moving.clear();
    if (place !== PICK) {
      setChosen(place);
      return;
    }
    try {
      const path = await props.pickFolder(nodeId);
      if (!path) return;
      setPicked(path);
      setChosen(PICKED_FOLDER);
    } catch (cause) {
      void moving.run(() => Promise.reject(cause));
    }
  }

  const toggle = (group: Group) =>
    setTaken((current) => {
      const next = new Set(current);
      if (!next.delete(keyOf(group))) next.add(keyOf(group));
      return next;
    });

  async function moveMemories(scope: string, to: string, ids: string[]) {
    while (!closed) {
      const { wait } = await rpc<{ wait: string }>("memory.move", { scope, to, ids });
      setWaiting(wait);
      if (!wait) return;
      await new Promise((resolve) => setTimeout(resolve, WAIT_MS));
    }
  }

  const move = () =>
    void moving.run(async () => {
      const along = selected();
      let project = target();
      if (!stays()) {
        const place = project ? { project_id: project } : { local_path: picked() };
        project = (await rpc<{ project_id: string }>("sessions.move", { session_id: sessionId, ...place })).project_id;
        // A second try, after the memories failed, finds the session there already.
        setCurrent(project);
        setChosen(project);
      }
      const to = scopeOf(project);
      try {
        for (const scope of new Set(along.map((group) => group.scope))) {
          const ids = along.filter((group) => group.scope === scope).flatMap((group) => group.units.map((unit) => unit.id));
          if (scope !== to) await moveMemories(scope, to, ids);
        }
      } catch (cause) {
        setWaiting("");
        throw new Error(`セッションは移動しましたが、記憶を移動できませんでした。もう一度「移動する」を押すと続きから行います: ${reasonOf(cause)}`);
      }
      if (!closed) props.onClose();
    });

  return (
    <Dialog title="プロジェクトを移動" compact onClose={() => props.onClose()}>
      <div class="project-settings settings-content">
        <Field label="移動先">
          <Select
            label="移動先"
            placeholder="プロジェクトを選択"
            search={{ placeholder: "プロジェクトを検索…", nothing: "一致するプロジェクトはありません" }}
            value={chosen()}
            options={[
              ...props.projects
                .filter((project) => project.project_id === current() || projectFolder(props.node, project.project_id))
                .map((project) => ({
                  value: project.project_id,
                  label: project.project_id === current() ? `${project.name}（現在）` : project.name,
                  also: project.aliases.join(" "),
                })),
              ...(picked() ? [{ value: PICKED_FOLDER, label: folderName(picked()) }] : []),
              { value: PICK, label: "ほかのフォルダを選択…", always: true },
            ]}
            disabled={moving.busy()}
            onChange={(place) => void choose(place)}
          />
        </Field>
        <Show when={folder()}>
          <Field label="フォルダ">
            <span class="project-alias mono">{folder()}</span>
          </Field>
        </Show>
        <Note>
          会話はそのまま残り、次の発言から移動先のフォルダと AGENTS.md で続きます。これまでに変更したファイルは、元のフォルダに残ります。
        </Note>
        <Show when={!props.hub}>
          <Note>Hub に接続していないため、記憶は移動できません。接続した後に、ここから記憶だけを移動できます。</Note>
        </Show>
        <TaskNote task={reading} />
        <Show when={offered().length > 0}>
          <Section label="一緒に移動する記憶" count={selected().length} />
          <div class="list">
            <For each={offered()} keyed={keyOf}>
              {(group) => (
                <label class="list-row check move-memory">
                  <input
                    type="checkbox"
                    checked={taken().has(keyOf(group()))}
                    disabled={moving.busy()}
                    onChange={() => toggle(group())}
                  />
                  <span class="list-main">
                    <For each={group().units} keyed={(unit) => unit.id}>
                      {(unit) => (
                        <span>
                          {unit().content}
                          <Show when={unit().deleted}>
                            <span class="dim">（忘れた記憶）</span>
                          </Show>
                        </span>
                      )}
                    </For>
                    <Show when={group().scope !== scopeOf(origin)}>
                      <span class="list-desc">{props.projectName(group().scope.replace(/^project:/, ""))} の記憶です</span>
                    </Show>
                    <Show when={group().shared}>
                      <span class="list-desc">ほかの会話での発言も元になっています</span>
                    </Show>
                  </span>
                </label>
              )}
            </For>
          </div>
        </Show>
        <Show when={running()}>
          <Note>実行中は移動できません。終わるのを待つか、停止してください。</Note>
        </Show>
        <Show when={waiting()}>
          <Note>{WAITING[waiting()] ?? "Hub の準備を待っています"}</Note>
        </Show>
        <TaskNote task={moving} />
        <div class="dialog-actions">
          <button class="btn ghost muted" onClick={() => props.onClose()}>
            キャンセル
          </button>
          <button
            class="btn primary"
            disabled={moving.busy() || reading.busy() || running() || (stays() ? selected().length === 0 : !folder())}
            onClick={move}
          >
            移動する
          </button>
        </div>
      </div>
    </Dialog>
  );
}
