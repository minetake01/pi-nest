import { createEffect, createSignal, type Accessor } from "solid-js";
import type { RunConfig } from "./Composer";
import { defaultModelRef, rpc, type ModelList, type NodeModels } from "./hub";

/** The model and thinking level of the open session, or for the one that begins next. */
export function createRunConfig(options: {
  /** Whether the node can be asked. */
  ready: Accessor<boolean>;
  nodeId: Accessor<string>;
  sessionId: Accessor<string | null>;
  fail: (cause: unknown) => void;
}) {
  const [models, setModels] = createSignal<ModelList | null>(null);
  const [config, setConfig] = createSignal<RunConfig>({ model: "", thinking: "" });
  /** How many changes the node has taken over. */
  const [changes, setChanges] = createSignal(0);

  createEffect(
    () => (options.ready() ? `${options.nodeId()}\n${options.sessionId() ?? ""}` : ""),
    (key) => {
      if (!key) return;
      const [nodeId, sessionId] = key.split("\n");
      const current = () => options.nodeId() === nodeId && (options.sessionId() ?? "") === sessionId;
      void (async () => {
        try {
          const available = await rpc<NodeModels>("nodes.models", { node_id: nodeId });
          if (!current()) return;
          setModels(available);
          if (!sessionId) {
            setConfig({ model: defaultModelRef(available), thinking: available.defaults.thinking_level });
            return;
          }
          const chosen = await rpc<{ model: string; thinking_level: string }>("sessions.get_config", { session_id: sessionId });
          if (!current()) return;
          setConfig({ model: chosen.model, thinking: chosen.thinking_level });
        } catch (cause) {
          if (current()) options.fail(cause);
        }
      })();
    },
  );

  async function change(next: RunConfig) {
    const before = config();
    const sessionId = options.sessionId();
    setConfig(next);
    if (!sessionId) return;
    try {
      await rpc("sessions.set_config", { session_id: sessionId, model: next.model, thinking_level: next.thinking });
      setChanges((count) => count + 1);
    } catch (cause) {
      setConfig(before);
      options.fail(cause);
    }
  }

  return { models, config, change, changes };
}
