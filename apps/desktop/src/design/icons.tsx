import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

/*
 * The marks the design draws, as SVG paths in a 16-point box (the spinner in
 * a 10-point one). They take `currentColor`, so an icon wears the ink of where
 * it sits. Font glyphs are not used: the bundled families have no ▸ ▾ ◫ ⌕ ⚙.
 */
const PATHS = {
  "triangle-down": () => <path d="M4.5 6.25H11.5L8 10.5Z" fill="currentColor" />,
  "triangle-right": () => <path d="M6.25 4.5V11.5L10.5 8Z" fill="currentColor" />,
  panel: () => (
    <>
      <rect x="2.4" y="3.4" width="11.2" height="9.2" rx="1.6" fill="none" stroke="currentColor" stroke-width="1.2" />
      <path d="M6.2 3.7V12.3" stroke="currentColor" stroke-width="1.2" />
    </>
  ),
  search: () => (
    <>
      <circle cx="7" cy="7" r="4.1" fill="none" stroke="currentColor" stroke-width="1.3" />
      <path d="M10.3 10.3L13.4 13.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" />
    </>
  ),
  gear: () => (
    <>
      <circle cx="8" cy="8" r="2.1" fill="none" stroke="currentColor" stroke-width="1.2" />
      <circle cx="8" cy="8" r="4.5" fill="none" stroke="currentColor" stroke-width="2" stroke-dasharray="1.25 1.9" />
    </>
  ),
  "arrow-up": () => (
    <path
      d="M8 12.6V4.2M4.6 7.5L8 4.1L11.4 7.5"
      fill="none"
      stroke="currentColor"
      stroke-width="1.5"
      stroke-linecap="round"
      stroke-linejoin="round"
    />
  ),
  plus: () => <path d="M8 3.5V12.5M3.5 8H12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />,
  folder: () => (
    <path
      d="M2.4 4.8C2.4 4.03 3.03 3.4 3.8 3.4H6.5L7.8 4.8H12.2C12.97 4.8 13.6 5.43 13.6 6.2V11.2C13.6 11.97 12.97 12.6 12.2 12.6H3.8C3.03 12.6 2.4 11.97 2.4 11.2V4.8Z"
      fill="none"
      stroke="currentColor"
      stroke-width="1.25"
      stroke-linejoin="round"
    />
  ),
  "chevron-down": () => (
    <path
      d="M4.5 6.4L8 9.9L11.5 6.4"
      fill="none"
      stroke="currentColor"
      stroke-width="1.4"
      stroke-linecap="round"
      stroke-linejoin="round"
    />
  ),
  close: () => (
    <path d="M4.5 4.5L11.5 11.5M11.5 4.5L4.5 11.5" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
  ),
  pencil: () => (
    <path
      d="M3.4 12.6L4 9.8L10.6 3.2L12.8 5.4L6.2 12L3.4 12.6Z"
      fill="none"
      stroke="currentColor"
      stroke-width="1.25"
      stroke-linejoin="round"
    />
  ),
} satisfies Record<string, () => JSX.Element>;

export type IconName = keyof typeof PATHS | "spin";

export function Icon(props: { name: IconName; size?: number; class?: string }) {
  const size = () => props.size ?? 12;
  const path = () => (props.name === "spin" ? null : PATHS[props.name]);
  return (
    <Show
      when={path()}
      fallback={
        <svg class={`icon spin ${props.class ?? ""}`} width={size()} height={size()} viewBox="0 0 10 10" aria-hidden="true">
          <path d="M7.83 2.17A4 4 0 1 0 7.83 7.83" fill="none" stroke="currentColor" stroke-width="2" />
        </svg>
      }
    >
      <svg class={`icon ${props.class ?? ""}`} width={size()} height={size()} viewBox="0 0 16 16" aria-hidden="true">
        {path()!()}
      </svg>
    </Show>
  );
}
