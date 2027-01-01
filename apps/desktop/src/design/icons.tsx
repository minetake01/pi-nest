import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

/*
 * Every mark is an SVG path in a 16-point box, stroked in `currentColor`, so an
 * icon wears the ink of where it sits. Font glyphs are not used: they change
 * weight and position with whichever family happens to supply them.
 */
const PATHS = {
  "chevron-right": () => <path d="M6.25 4.25L10 8L6.25 11.75" />,
  "chevron-down": () => <path d="M4.25 6.25L8 10L11.75 6.25" />,
  check: () => <path d="M3.25 8.35L6.4 11.4L12.75 4.9" stroke-width="1.6" />,
  "circle-x": () => (
    <>
      <circle cx="8" cy="8" r="5.75" />
      <path d="M5.9 5.9L10.1 10.1M10.1 5.9L5.9 10.1" />
    </>
  ),
  "circle-slash": () => (
    <>
      <circle cx="8" cy="8" r="5.75" />
      <path d="M4.25 11.75L11.75 4.25" />
    </>
  ),
  "arrow-up": () => <path d="M8 12.75V3.5M4 7.25L8 3.25L12 7.25" stroke-width="1.6" />,
  "arrow-right": () => <path d="M3 8H12.75M9 4.25L12.75 8L9 11.75" />,
  more: () => (
    <>
      <circle cx="3.5" cy="8" r="1.15" fill="currentColor" stroke="none" />
      <circle cx="8" cy="8" r="1.15" fill="currentColor" stroke="none" />
      <circle cx="12.5" cy="8" r="1.15" fill="currentColor" stroke="none" />
    </>
  ),
  plus: () => <path d="M8 3V13M3 8H13" />,
  close: () => <path d="M4 4L12 12M12 4L4 12" />,
  minimize: () => <path d="M3.5 8H12.5" />,
  maximize: () => <rect x="3.5" y="3.5" width="9" height="9" rx="1.5" />,
  restore: () => (
    <path d="M4.5 5.5H9.5C10.05 5.5 10.5 5.95 10.5 6.5V11.5C10.5 12.05 10.05 12.5 9.5 12.5H4.5C3.95 12.5 3.5 12.05 3.5 11.5V6.5C3.5 5.95 3.95 5.5 4.5 5.5ZM6 3.5H11C11.83 3.5 12.5 4.17 12.5 5V10" />
  ),
  stop: () => <rect x="4" y="4" width="8" height="8" rx="2" fill="currentColor" stroke="none" />,
  mic: () => (
    <>
      <rect x="5.75" y="1.75" width="4.5" height="8" rx="2.25" />
      <path d="M3.25 7.75A4.75 4.75 0 0 0 12.75 7.75M8 12.5V14.25" />
    </>
  ),
  search: () => (
    <>
      <circle cx="7" cy="7" r="4.5" />
      <path d="M10.4 10.4L13.5 13.5" />
    </>
  ),
  gear: () => (
    <>
      <path d="M6.86 3.54L6.97 1.99L9.03 1.99L9.14 3.54L10.35 4.04L11.52 3.02L12.98 4.48L11.96 5.65L12.46 6.86L14.01 6.97L14.01 9.03L12.46 9.14L11.96 10.35L12.98 11.52L11.52 12.98L10.35 11.96L9.14 12.46L9.03 14.01L6.97 14.01L6.86 12.46L5.65 11.96L4.48 12.98L3.02 11.52L4.04 10.35L3.54 9.14L1.99 9.03L1.99 6.97L3.54 6.86L4.04 5.65L3.02 4.48L4.48 3.02L5.65 4.04Z" />
      <circle cx="8" cy="8" r="2" />
    </>
  ),
  pencil: () => (
    <path d="M3 13L3.6 10.1L10.7 3C11.25 2.45 12.15 2.45 12.7 3L13 3.3C13.55 3.85 13.55 4.75 13 5.3L5.9 12.4L3 13ZM9.4 4.3L11.7 6.6" />
  ),
  folder: () => (
    <path d="M2 4.75C2 3.92 2.67 3.25 3.5 3.25H6.1L7.7 5H12.5C13.33 5 14 5.67 14 6.5V11.25C14 12.08 13.33 12.75 12.5 12.75H3.5C2.67 12.75 2 12.08 2 11.25V4.75Z" />
  ),
  "folder-open": () => (
    <path d="M3.25 12.75C2.56 12.75 2 12.19 2 11.5V4.75C2 3.92 2.67 3.25 3.5 3.25H6.1L7.7 5H11.5C12.33 5 13 5.67 13 6.5V7.25M3.25 12.75H11.9C12.35 12.75 12.75 12.45 12.87 12.01L13.9 8.26C14.04 7.75 13.66 7.25 13.13 7.25H5.35C4.9 7.25 4.5 7.55 4.38 7.99L3.25 12.75Z" />
  ),
  computer: () => (
    <>
      <rect x="2" y="2.75" width="12" height="8.25" rx="1.75" />
      <path d="M8 11V13.5M5.25 13.5H10.75" />
    </>
  ),
  cube: () => <path d="M8 2L13.25 5V11L8 14L2.75 11V5L8 2ZM2.75 5L8 8L13.25 5M8 8V14" />,
  shield: () => <path d="M8 2L13 3.9V7.75C13 10.7 11 12.95 8 14C5 12.95 3 10.7 3 7.75V3.9L8 2ZM5.9 7.9L7.4 9.4L10.2 6.6" />,
  key: () => (
    <>
      <circle cx="5.25" cy="10.75" r="2.75" />
      <path d="M7.2 8.8L13 3M10.75 5.25L12.75 7.25" />
    </>
  ),
  percent: () => (
    <>
      <circle cx="4.75" cy="4.75" r="1.75" />
      <circle cx="11.25" cy="11.25" r="1.75" />
      <path d="M12 4L4 12" />
    </>
  ),
  gauge: () => (
    <path d="M4.1 12.4A5.75 5.75 0 1 1 11.9 12.4M8 8.75L10.75 6M7.3 8.75A0.7 0.7 0 1 0 8.7 8.75A0.7 0.7 0 1 0 7.3 8.75" />
  ),
  card: () => (
    <>
      <rect x="2" y="3.5" width="12" height="9" rx="1.75" />
      <path d="M2 6.75H14M4.75 9.75H6.75" />
    </>
  ),
  blocks: () => (
    <>
      <rect x="2.5" y="2.5" width="4.25" height="4.25" rx="1.25" />
      <rect x="2.5" y="9.25" width="4.25" height="4.25" rx="1.25" />
      <rect x="9.25" y="9.25" width="4.25" height="4.25" rx="1.25" />
      <path d="M11.4 2.5V6.75M9.25 4.6H13.5" />
    </>
  ),
  memory: () => (
    <>
      <ellipse cx="8" cy="4" rx="5" ry="2" />
      <path d="M3 4V12C3 13.1 5.24 14 8 14C10.76 14 13 13.1 13 12V4M3 8C3 9.1 5.24 10 8 10C10.76 10 13 9.1 13 8" />
    </>
  ),
  "memory-off": () => (
    <path d="M5.2 2.35C6 2.13 6.95 2 8 2C10.76 2 13 2.9 13 4C13 4.75 11.96 5.4 10.42 5.75M3 4V12C3 13.1 5.24 14 8 14C9.9 14 11.55 13.58 12.4 12.95M13 4V10.3M3 8C3 9.1 5.24 10 8 10M2 2L14 14" />
  ),
  copy: () => (
    <>
      <rect x="2.5" y="5" width="8.5" height="8.5" rx="1.75" />
      <path d="M5.25 2.5H11.75C12.72 2.5 13.5 3.28 13.5 4.25V10.75" />
    </>
  ),
  link: () => (
    <path d="M6.6 9.4L9.4 6.6M7.4 4.6L8.7 3.3A2.83 2.83 0 0 1 12.7 7.3L11.4 8.6M8.6 11.4L7.3 12.7A2.83 2.83 0 0 1 3.3 8.7L4.6 7.4" />
  ),
  spin: () => <path d="M8 2.5A5.5 5.5 0 1 1 2.5 8" stroke-width="1.75" />,
} satisfies Record<string, () => JSX.Element>;

export type IconName = keyof typeof PATHS;

export function Icon(props: { name: IconName; size?: number; class?: string }) {
  return (
    <svg
      class={`icon ${props.class ?? ""}`}
      width={props.size ?? 16}
      height={props.size ?? 16}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      stroke-width="1.3"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <Show when={props.name} keyed>
        {(name: IconName) => PATHS[name]()}
      </Show>
    </svg>
  );
}

/** Points right when closed; components.css turns it down when its row is open. */
export function Disclosure() {
  return <Icon name="chevron-right" size={14} class="disclosure" />;
}

/** The app's own mark, the one its taskbar icon carries. */
export function BrandMark(props: { size: number }) {
  return (
    <svg class="icon" width={props.size} height={props.size} viewBox="9 9 28 29" aria-hidden="true">
      <rect x="10" y="9.5" width="6" height="28" rx="3" fill="var(--accent)" />
      <circle cx="26.6" cy="25" r="7.4" fill="none" stroke="var(--text-base)" stroke-width="4.8" />
    </svg>
  );
}
