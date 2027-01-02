import { For, Show, createEffect, createMemo, createSignal, createUniqueId, flush, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { matcher } from "../search";
import { Icon, type IconName } from "./icons";
import { isolate } from "./modal";

export type Tone = "plain" | "active" | "warn" | "error" | "ok";

export function Badge(props: { tone?: Tone; children: JSX.Element }) {
  return <span class={`badge ${props.tone ?? "plain"}`}>{props.children}</span>;
}

/** A session's state as the badge the design draws for it. */
export function StatusBadge(props: { status: string | undefined }) {
  return (
    <Show
      when={props.status === "awaiting_approval"}
      fallback={
        <Show when={props.status === "active"} fallback={<Badge>待機</Badge>}>
          <Badge tone="active">実行中</Badge>
        </Show>
      }
    >
      <Badge tone="warn">承認待ち</Badge>
    </Show>
  );
}

export function Dot(props: { tone?: "ok" | "warn" }) {
  return <span class={`dot ${props.tone ?? ""}`} />;
}

export function Spinner() {
  return <Icon name="spin" size={14} class="spin" />;
}

export function Section(props: { label: string; count?: number; warn?: boolean }) {
  return (
    <div class={`section${props.warn ? " warn" : ""}`}>
      <span>{props.label}</span>
      <Show when={props.count !== undefined}>
        <span class="count">{props.count}</span>
      </Show>
    </div>
  );
}

export type KvRow = { key: string; value: JSX.Element; mono?: boolean };

/** `formKeys` lines the keys up with those of the form around it. */
export function Kv(props: { rows: KvRow[]; formKeys?: boolean }) {
  return (
    <dl class={`kv${props.formKeys ? " form-keys" : ""}`}>
      <For each={props.rows}>
        {(row) => (
          <>
            <dt>{row.key}</dt>
            <dd class={row.mono ? "mono" : undefined}>{row.value}</dd>
          </>
        )}
      </For>
    </dl>
  );
}

export function Quote(props: { source?: string; children: JSX.Element }) {
  return (
    <div class="quote">
      <div>{props.children}</div>
      <Show when={props.source}>
        <div class="source">{props.source}</div>
      </Show>
    </div>
  );
}

export function SearchField(props: { value: string; placeholder: string; onInput: (value: string) => void }) {
  return (
    <label class="search">
      <Icon name="search" />
      <input value={props.value} placeholder={props.placeholder} onInput={(e) => props.onInput(e.currentTarget.value)} />
    </label>
  );
}

export function TitleBar(props: { title: JSX.Element; describe?: JSX.Element; actions?: JSX.Element }) {
  return (
    <header class="title-bar">
      <span class="title">{props.title}</span>
      <Show when={props.describe}>{props.describe}</Show>
      <div class="actions">{props.actions}</div>
    </header>
  );
}

/**
 * The arrow keys move between the tabs, and Tab enters at the selected one. A
 * webview that does not know the attributes leaves each tab a stop of its own.
 */
export const tabGroup = (axis: "inline" | "block") => ({ focusgroup: `tablist ${axis} nomemory` }) as object;
export const tabStart = (selected: boolean) => ({ focusgroupstart: selected ? "" : undefined }) as object;

export function TabStrip<T extends string>(props: {
  label: string;
  tabs: { id: T; label: string }[];
  selected: T;
  onSelect: (id: T) => void;
}) {
  return (
    <div class="tab-strip" role="tablist" aria-label={props.label} {...tabGroup("inline")}>
      <For each={props.tabs}>
        {(tab) => (
          <button
            class={`tab${tab.id === props.selected ? " on" : ""}`}
            role="tab"
            aria-selected={tab.id === props.selected ? "true" : "false"}
            onClick={() => props.onSelect(tab.id)}
            {...tabStart(tab.id === props.selected)}
          >
            <span>{tab.label}</span>
          </button>
        )}
      </For>
    </div>
  );
}

export function Banner(props: { tone: "error" | "warn"; action?: JSX.Element; children: JSX.Element }) {
  return (
    <div class={`banner ${props.tone}`} role="alert">
      <span class="message">{props.children}</span>
      {props.action}
    </div>
  );
}

export function Field(props: { label: string; hint?: string; children: JSX.Element }) {
  return (
    <div class="field">
      <span class="key" title={props.label}>
        {props.label}
      </span>
      <div class="control">
        {props.children}
        <Show when={props.hint}>
          <span class="hint">{props.hint}</span>
        </Show>
      </div>
    </div>
  );
}

export type Option = {
  value: string;
  label: string;
  group?: string;
  /** What a search finds it by, besides its label. */
  also?: string;
  /** No result of a search, but still on offer below what was found. */
  always?: boolean;
};

/** The options under their groups, each in the order it first appears. */
function grouped(options: Option[]) {
  const byGroup = new Map<string, Option[]>();
  for (const option of options) {
    const key = option.group ?? "";
    const group = byGroup.get(key);
    if (group) group.push(option);
    else byGroup.set(key, [option]);
  }
  return [...byGroup].map(([label, options]) => ({ label, options }));
}

/**
 * The one way to choose from a list. It shows `value` and nothing else: a choice
 * the owner does not take leaves no trace, and a value outside the options is
 * still shown. A list that can get long takes a `search`, which stands above it
 * while the list scrolls alone.
 */
export function Select(props: {
  label: string;
  value: string;
  options: Option[];
  /** Said while nothing is chosen, and when there is nothing to choose. */
  placeholder?: string;
  search?: { placeholder: string; nothing: string };
  /** Stands before the choice and names what is chosen. */
  icon?: IconName;
  class?: string;
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  const id = `choice-${createUniqueId()}`;
  let panel!: HTMLDivElement;
  let list!: HTMLDivElement;
  const [open, setOpen] = createSignal(false);
  const [query, setQuery] = createSignal("");
  /** The value of the row the keys are at, which stays when others come before it; null is the first. */
  const [cursor, setCursor] = createSignal<string | null>(null);

  const placeholder = () => props.placeholder ?? "選択してください";
  const current = () => props.options.find((option) => option.value === props.value)?.label ?? (props.value || placeholder());
  /** Rows exist only while they can be seen. `at` counts them across the groups. */
  const shown = createMemo(() => {
    if (!open()) return { groups: [], rows: [], found: 0 };
    const searching = query().trim() !== "";
    const matches = matcher(query());
    const found = searching
      ? props.options.filter((option) => !option.always && matches(`${option.label} ${option.also ?? ""}`))
      : props.options;
    const always = searching ? props.options.filter((option) => option.always) : [];
    let at = 0;
    const groups = [...grouped(found), ...grouped(always)].map((group, index) => ({
      key: `${index} ${group.label}`,
      label: group.label,
      options: group.options.map((option) => ({ ...option, at: at++ })),
    }));
    return { groups, rows: groups.flatMap((group) => group.options), found: found.length };
  });
  const active = createMemo(() => Math.max(0, shown().rows.findIndex((row) => row.value === cursor())));

  const reveal = (block: ScrollLogicalPosition) => list.querySelector(".choice.on")?.scrollIntoView({ block });

  function moveTo(at: number) {
    setCursor(shown().rows[at].value);
    flush();
    reveal("nearest");
  }

  function choose(value: string) {
    panel.hidePopover();
    props.onChange(value);
  }

  function search(text: string) {
    // The panel keeps its size, or the field would move while it is typed into.
    if (!panel.style.height) {
      const { width, height } = panel.getBoundingClientRect();
      panel.style.width = `${width}px`;
      panel.style.height = `${height}px`;
    }
    setQuery(text);
    setCursor(null);
    flush();
    list.scrollTop = 0;
  }

  function onKeyDown(e: KeyboardEvent) {
    if (e.isComposing) return;
    const { rows } = shown();
    if (e.key === "Escape") {
      // Only the list closes, not the dialog it was opened in.
      e.preventDefault();
      e.stopPropagation();
      panel.hidePopover();
    } else if (e.key === "Tab") {
      // The focus goes back to the button, and moves on from there.
      panel.hidePopover();
    } else if (e.key === "Enter" || (e.key === " " && !props.search)) {
      e.preventDefault();
      if (rows.length > 0) choose(rows[active()].value);
    } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && rows.length > 0) {
      e.preventDefault();
      moveTo((active() + (e.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length);
    } else if ((e.key === "Home" || e.key === "End") && !props.search && rows.length > 0) {
      e.preventDefault();
      moveTo(e.key === "Home" ? 0 : rows.length - 1);
    }
  }

  const activeId = () => (shown().rows.length > 0 ? `${id}-${active()}` : undefined);

  createEffect(
    () => props.disabled,
    (disabled) => {
      // Closing flushes, which an effect cannot do while it runs.
      if (disabled) queueMicrotask(() => panel.hidePopover());
    },
  );

  return (
    <>
      <button
        class={props.class ?? "select"}
        aria-label={`${props.label}: ${current()}`}
        aria-haspopup="listbox"
        title={props.label}
        disabled={props.disabled}
        popovertarget={id}
        onKeyDown={(e) => {
          if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
          e.preventDefault();
          panel.showPopover({ source: e.currentTarget });
        }}
      >
        <Show when={props.icon}>
          <Icon name={props.icon!} />
        </Show>
        <span class="chosen">{current()}</span>
        <Icon name="chevron-down" size={14} />
      </button>
      <div
        id={id}
        ref={panel}
        class="choices"
        popover="auto"
        onKeyDown={onKeyDown}
        onBeforeToggle={(e) => {
          const opening = e.newState === "open";
          if (opening) {
            panel.style.width = "";
            panel.style.height = "";
            setQuery("");
            setCursor(props.value);
          }
          setOpen(opening);
          // The rows have to be there when the panel is measured and placed.
          flush();
        }}
        onToggle={(e) => {
          if (e.newState === "open") reveal("center");
        }}
      >
        <Show when={props.search}>
          <label class="search">
            <input
              autofocus
              role="combobox"
              aria-label={props.search!.placeholder}
              aria-expanded="true"
              aria-controls={`${id}-list`}
              aria-activedescendant={activeId()}
              autocomplete="off"
              spellcheck={false}
              placeholder={props.search!.placeholder}
              value={query()}
              onInput={(e) => search(e.currentTarget.value)}
            />
          </label>
        </Show>
        <div
          id={`${id}-list`}
          ref={list}
          class="choice-list"
          role="listbox"
          aria-label={props.label}
          // The keys go to the search, or to the list where there is none.
          tabindex={-1}
          autofocus={!props.search}
          aria-activedescendant={props.search ? undefined : activeId()}
          // A press on a row leaves the focus there.
          onMouseDown={(e) => e.preventDefault()}
        >
          <Show when={open() && shown().found === 0}>
            <div class="choice-note">{query().trim() ? props.search?.nothing : placeholder()}</div>
          </Show>
          {/* Keyed, because lists are read anew while one is open, and a row must outlive that to be pressed. */}
          <For each={shown().groups} keyed={(group) => group.key}>
            {(group) => (
              <div role="group" aria-label={group().label || undefined}>
                <Show when={group().label}>
                  <div class="choice-note choice-group">{group().label}</div>
                </Show>
                <For each={group().options} keyed={(option) => option.value}>
                  {(option) => (
                    <div
                      id={`${id}-${option().at}`}
                      class={`choice${option().at === active() ? " on" : ""}`}
                      role="option"
                      aria-selected={option().value === props.value ? "true" : "false"}
                      // Not on enter: rows that scroll under a resting pointer are not pointed at.
                      onPointerMove={() => setCursor(option().value)}
                      onClick={() => choose(option().value)}
                    >
                      <span>{option().label}</span>
                      <Show when={option().value === props.value}>
                        <Icon name="check" size={14} />
                      </Show>
                    </div>
                  )}
                </For>
              </div>
            )}
          </For>
        </div>
      </div>
    </>
  );
}
/** Asks in place: the first press arms the button, the second does it. */
export function ConfirmButton(props: { label: string; confirm: string; disabled?: boolean; onConfirm: () => void }) {
  const [armed, setArmed] = createSignal(false);
  return (
    <button
      class={`btn sm danger${armed() ? "" : " ghost"}`}
      disabled={props.disabled}
      onBlur={() => setArmed(false)}
      onClick={() => {
        if (armed()) props.onConfirm();
        setArmed(!armed());
      }}
    >
      {armed() ? props.confirm : props.label}
    </button>
  );
}

export function TaskNote(props: { task: { error: () => string; notice: () => string } }) {
  return (
    <>
      <Show when={props.task.error()}>
        <div role="alert">
          <Note tone="error">{props.task.error()}</Note>
        </div>
      </Show>
      <Show when={props.task.notice()}>
        <div role="status">
          <Note tone="ok">{props.task.notice()}</Note>
        </div>
      </Show>
    </>
  );
}

export function Note(props: { tone?: "error" | "ok"; children: JSX.Element }) {
  return <div class={`note ${props.tone ?? ""}`}>{props.children}</div>;
}

export function Dialog(props: { title: string; compact?: boolean; onClose: () => void; children: JSX.Element }) {
  let scrim!: HTMLDivElement;
  const opener = document.activeElement;
  onSettled(() => {
    const release = isolate(scrim);
    return () => {
      release();
      // Once the dialog is gone, unless something else took the focus.
      requestAnimationFrame(() => {
        if (document.activeElement === document.body && opener instanceof HTMLElement) opener.focus({ preventScroll: true });
      });
    };
  });
  return (
    <div
      ref={scrim}
      class="scrim"
      onClick={(e) => {
        if (e.target === e.currentTarget) props.onClose();
      }}
      onKeyDown={(e) => {
        // While a word is being converted, Escape belongs to the input method.
        if (e.key !== "Escape" || e.isComposing) return;
        // A dialog can stand inside another one, which stays open.
        e.stopPropagation();
        props.onClose();
      }}
    >
      <section
        class={`dialog${props.compact ? " compact" : ""}`}
        role="dialog"
        aria-modal="true"
        aria-label={props.title}
        tabindex={-1}
        // Escape must reach this dialog, not the one or the page below it.
        ref={(element) => queueMicrotask(() => element.focus())}
      >
        <header>
          <span>{props.title}</span>
          <button class="icon-btn" aria-label="閉じる" onClick={() => props.onClose()}>
            <Icon name="close" />
          </button>
        </header>
        {props.children}
      </section>
    </div>
  );
}

/** "12分" — how long ago, in the unit that matters at that distance. */
export function relativeTime(ts: string | undefined, now: number): string {
  if (!ts) return "—";
  const when = Date.parse(ts);
  if (Number.isNaN(when)) return "—";
  const seconds = Math.floor((now - when) / 1000);
  if (seconds < 60) return "たった今";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}分`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}時間`;
  return `${Math.floor(seconds / 86_400)}日`;
}
