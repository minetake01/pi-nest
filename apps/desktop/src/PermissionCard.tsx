import { Show } from "solid-js";
import { Badge } from "./design/components";
import type { PermissionRequest } from "./hub";

/** What the agent wants to do and a person has to allow. */
export default function PermissionCard(props: {
  request: PermissionRequest;
  onAnswer: (decision: "allow_once" | "reject_once") => void;
}) {
  return (
    <div class="approval">
      <div class="approval-head">
        <Badge tone="warn">承認待ち</Badge>
        <span class="mono">{props.request.tool_name}</span>
      </div>
      <Show when={![props.request.tool_name, props.request.command].includes(props.request.title)}>
        <div>{props.request.title}</div>
      </Show>
      <Show when={props.request.description}>
        <div class="muted">{props.request.description}</div>
      </Show>
      <Show when={props.request.command}>
        <pre class="approval-command">{props.request.command}</pre>
      </Show>
      <div class="approval-actions">
        <button class="btn primary sm" onClick={() => props.onAnswer("allow_once")}>
          許可
        </button>
        <button class="btn danger sm" onClick={() => props.onAnswer("reject_once")}>
          拒否
        </button>
      </div>
    </div>
  );
}
