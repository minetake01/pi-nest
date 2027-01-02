import { createSignal } from "solid-js";
import { Icon } from "./design/icons";

/** Copies a text, and shows for a moment that it did. */
export default function CopyButton(props: { label: string; text: () => string; onError: (cause: unknown) => void }) {
  const [copied, setCopied] = createSignal(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  const label = () => (copied() ? "コピーしました" : props.label);
  async function copy() {
    try {
      await navigator.clipboard.writeText(props.text());
      setCopied(true);
      clearTimeout(timer);
      timer = setTimeout(() => setCopied(false), 2000);
    } catch (cause) {
      props.onError(cause);
    }
  }
  return (
    <button class="icon-btn" aria-label={label()} title={label()} onClick={() => void copy()}>
      <Icon name={copied() ? "check" : "copy"} />
    </button>
  );
}
