import type { JSX } from "@solidjs/web";

/** A fact under the composer that opens what is behind it. */
export default function Stat(props: {
  id: string;
  /** Stands before the label. */
  mark: JSX.Element;
  label: string;
  title: string;
  /** For a panel with a look of its own. */
  class?: string;
  children: JSX.Element;
}) {
  return (
    <>
      <button class="stat" popovertarget={props.id} title={props.title} aria-label={`${props.title} ${props.label}`}>
        {props.mark}
        {props.label}
      </button>
      <section id={props.id} class={`stat-panel${props.class ? ` ${props.class}` : ""}`} popover="auto" aria-label={props.title}>
        {props.children}
      </section>
    </>
  );
}
