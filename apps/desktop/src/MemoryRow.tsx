import { Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Badge, TaskNote } from "./design/components";
import { Disclosure } from "./design/icons";
import { rpc } from "./hub";
import { createTask } from "./task";

export type Memory = {
  id: string;
  scope: string;
  /** Null for one that was deleted before the Hub kept deleted memories. It cannot return. */
  content: string | null;
  edited_at?: string;
  superseded_by: string | null;
  deleted: boolean;
};

export const inUse = (memory: Memory) => !memory.deleted && !memory.superseded_by;

export const changeMemory = (operation: "edit" | "delete" | "restore" | "erase", memory: Memory, content?: string) =>
  rpc(`memory.${operation}`, { scope: memory.scope, id: memory.id, content });

/** One memory, which can be put right wherever it is seen. */
export function MemoryRow(props: {
  memory: Memory;
  /** What the memory has to do with where it stands. */
  label?: string;
  monitor?: boolean;
  /** Stands under the text. */
  children?: JSX.Element;
  /** With these the row opens. */
  details?: JSX.Element;
  open?: boolean;
  onToggle?: () => void;
  /** Reads anew what is shown. */
  onChanged: () => Promise<unknown>;
}) {
  const [draft, setDraft] = createSignal<string | null>(null);
  const task = createTask();
  const change = (operation: "edit" | "delete" | "restore", content?: string) =>
    void task.run(async () => {
      await changeMemory(operation, props.memory, content);
      setDraft(null);
      await props.onChanged();
    });
  const text = () => props.memory.content ?? "内容の残っていない記憶";
  return (
    <div class={`memory-row${inUse(props.memory) ? "" : " unused"}`}>
      <Show when={props.label !== undefined}>
        <span class={`memory-label${props.monitor ? " monitor" : ""}`}>{props.label}</span>
      </Show>
      <div class="memory-body">
        <Show
          when={draft() === null}
          fallback={
            <>
              <textarea
                class="textarea short prose"
                aria-label="記憶の内容"
                value={draft() ?? ""}
                onInput={(e) => setDraft(e.currentTarget.value)}
              />
              <div class="memory-edit">
                <button class="btn sm ghost muted" onClick={() => setDraft(null)}>
                  キャンセル
                </button>
                <button class="btn sm primary" disabled={task.busy() || !draft()?.trim()} onClick={() => change("edit", draft()!.trim())}>
                  保存
                </button>
              </div>
            </>
          }
        >
          <Show when={props.onToggle} fallback={<div class="memory-text">{text()}</div>}>
            <button class="memory-text row-btn" aria-expanded={props.open ? "true" : "false"} onClick={() => props.onToggle!()}>
              <Disclosure />
              <span>{text()}</span>
            </button>
          </Show>
        </Show>
        {props.children}
        <TaskNote task={task} />
        <Show when={props.open}>{props.details}</Show>
      </div>
      <Show when={draft() === null}>
        <Show when={props.memory.edited_at && inUse(props.memory)}>
          <Badge>編集済み</Badge>
        </Show>
        <Show when={props.memory.superseded_by && !props.memory.deleted}>
          <Badge>置き換え済み</Badge>
        </Show>
        <Show when={props.memory.deleted}>
          <Badge>忘れました</Badge>
          <Show when={props.memory.content !== null}>
            <button class="btn sm ghost" disabled={task.busy()} onClick={() => change("restore")}>
              元に戻す
            </button>
          </Show>
        </Show>
        <Show when={inUse(props.memory)}>
          <div class="memory-actions">
            <button class="btn sm ghost" disabled={task.busy()} onClick={() => setDraft(props.memory.content)}>
              直す
            </button>
            {/* Not asked about: it can be taken back in the same place. */}
            <button class="btn sm ghost danger" disabled={task.busy()} onClick={() => change("delete")}>
              忘れる
            </button>
          </div>
        </Show>
      </Show>
    </div>
  );
}
