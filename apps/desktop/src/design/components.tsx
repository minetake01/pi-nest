import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Icon } from "./icons";

export type Tone = "plain" | "active" | "warn" | "error" | "ok" | "monitor";

export function Badge(props: { tone?: Tone; small?: boolean; children: JSX.Element }) {
  return <span class={`badge ${props.tone ?? "plain"}${props.small ? " sm" : ""}`}>{props.children}</span>;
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

export function Dot(props: { tone?: "ok" | "warn" | "error" }) {
  return <span class={`dot ${props.tone ?? ""}`} />;
}

export function Spinner() {
  return <Icon name="spin" size={10} />;
}

export function Chip(props: { on?: boolean; tall?: boolean; onClick: () => void; children: JSX.Element }) {
  return (
    <button class={`chip${props.on ? " on" : ""}${props.tall ? " tall" : ""}`} onClick={() => props.onClick()}>
      {props.children}
    </button>
  );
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

/** Keys 88 wide in an inspector, 96 on the ops screen. */
export function Kv(props: { rows: KvRow[]; keyWidth?: number }) {
  return (
    <dl class="kv" style={props.keyWidth ? { "--kv-key-width": `${props.keyWidth}px` } : undefined}>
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

export function Quote(props: { source?: string; tint?: string; fill?: string; children: JSX.Element }) {
  return (
    <div class="quote" style={{ "--quote-tint": props.tint, "--quote-fill": props.fill }}>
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
      <Icon name="search" size={12} />
      <input value={props.value} placeholder={props.placeholder} onInput={(e) => props.onInput(e.currentTarget.value)} />
    </label>
  );
}

/** Every screen's header is this one, so their titles stand on the same line. */
export function TitleBar(props: { title: JSX.Element; describe?: JSX.Element; actions?: JSX.Element }) {
  return (
    <header class="title-bar">
      <span class="title">{props.title}</span>
      <Show when={props.describe}>{props.describe}</Show>
      <div class="actions">{props.actions}</div>
    </header>
  );
}

export function TabStrip<T extends string>(props: {
  tabs: { id: T; label: string }[];
  selected: T;
  onSelect: (id: T) => void;
}) {
  return (
    <nav class="tab-strip" role="tablist">
      <For each={props.tabs}>
        {(tab) => (
          <button
            class={`tab${tab.id === props.selected ? " on" : ""}`}
            role="tab"
            aria-selected={tab.id === props.selected ? "true" : "false"}
            onClick={() => props.onSelect(tab.id)}
          >
            <span>{tab.label}</span>
          </button>
        )}
      </For>
    </nav>
  );
}

export function Banner(props: { tone: "error" | "warn" | "ok" | "plain"; action?: JSX.Element; children: JSX.Element }) {
  return (
    <div class={`banner ${props.tone}`} role={props.tone === "error" ? "alert" : "status"}>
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

export type Option = { value: string; label: string; group?: string };

/** A value outside the options is still shown, so nothing looks chosen that is not. */
export function Select(props: {
  label: string;
  value: string;
  options: Option[];
  placeholder?: string;
  class?: string;
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  const missing = () => !props.options.some((option) => option.value === props.value);
  const groups = () => {
    const byGroup = new Map<string, Option[]>();
    for (const option of props.options) {
      const key = option.group ?? "";
      byGroup.set(key, [...(byGroup.get(key) ?? []), option]);
    }
    return [...byGroup].map(([label, options]) => ({ label, options }));
  };
  const items = (options: Option[]) => (
    <For each={options}>
      {(option) => (
        <option value={option.value} selected={option.value === props.value}>
          {option.label}
        </option>
      )}
    </For>
  );
  return (
    <select
      class={props.class ?? "select"}
      aria-label={props.label}
      title={props.label}
      disabled={props.disabled}
      onChange={(e) => props.onChange(e.currentTarget.value)}
    >
      <Show when={missing()}>
        <option value={props.value} selected>
          {props.value || (props.placeholder ?? "選択してください")}
        </option>
      </Show>
      <For each={groups()}>
        {(group) => (group.label ? <optgroup label={group.label}>{items(group.options)}</optgroup> : items(group.options))}
      </For>
    </select>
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
        <Note tone="error">{props.task.error()}</Note>
      </Show>
      <Show when={props.task.notice()}>
        <Note tone="ok">{props.task.notice()}</Note>
      </Show>
    </>
  );
}

export function Note(props: { tone?: "error" | "ok"; children: JSX.Element }) {
  return <div class={`note ${props.tone ?? ""}`}>{props.children}</div>;
}

export function Dialog(props: { title: string; onClose: () => void; children: JSX.Element }) {
  return (
    <div
      class="scrim"
      onClick={(e) => {
        if (e.target === e.currentTarget) props.onClose();
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") props.onClose();
      }}
    >
      <section class="dialog" role="dialog" aria-label={props.title}>
        <header>
          <span>{props.title}</span>
          <button class="icon-btn" aria-label="閉じる" onClick={() => props.onClose()}>
            <Icon name="close" size={12} />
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
