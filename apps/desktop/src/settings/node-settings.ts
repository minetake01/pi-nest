import type { NodeModels } from "../hub";
import { rpc } from "../hub";

export type Provider = {
  id: string;
  name: string;
  configured: boolean;
  has_api_key: boolean;
  base_url: string;
  header_names: string[];
};

export type ManualModel = {
  provider: string;
  model: string;
  name: string;
  capabilities: { tools: boolean; images: boolean; thinking: boolean; context_window: number; max_output_tokens: number };
};

export type NodeSettings = {
  approval_mode: string;
  judge_model: string;
  session_monitor: { type: string; model: string; interval_ms: number };
  providers: Provider[];
  manual_models: ManualModel[];
};

export const readSettings = (nodeId: string) => rpc<NodeSettings>("nodes.settings", { node_id: nodeId });
export const readModels = (nodeId: string) => rpc<NodeModels>("nodes.models", { node_id: nodeId });

/** "KEY=VALUE" lines, the way people paste environment variables. */
export function parsePairs(text: string, separator: "=" | ":"): Record<string, string> {
  const pairs: Record<string, string> = {};
  for (const line of text.split("\n")) {
    if (!line.trim()) continue;
    const at = line.indexOf(separator);
    if (at <= 0) throw new Error(`「名前${separator}値」の形で書いてください: ${line}`);
    pairs[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return pairs;
}
