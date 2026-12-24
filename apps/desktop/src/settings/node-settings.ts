import type { ModelList, NodeModels } from "../hub";
import { rpc } from "../hub";

export type Provider = {
  id: string;
  name: string;
  configured: boolean;
  has_api_key: boolean;
  /** The provider also takes a base URL and headers; every other one takes only a key. */
  custom_endpoint: boolean;
  base_url: string;
  header_names: string[];
};

export type ManualModel = {
  provider: string;
  model: string;
  name: string;
  capabilities: { tools: boolean; images: boolean; thinking: boolean; context_window: number; max_output_tokens: number };
};

/** What a program that calls models itself has stored: a node, or the Hub. */
export type ModelSettings = { providers: Provider[]; manual_models: ManualModel[] };

export type NodeSettings = ModelSettings & {
  approval_mode: string;
  judge_model: string;
  session_monitor: { type: string; model: string; interval_ms: number };
};

/** Stands for the Hub where a node could be chosen; no node id is empty. */
export const HUB = "";

/** The same model operations exist on every node and on the Hub. */
export const callHost = <T>(target: string, operation: string, params: Record<string, unknown> = {}) =>
  target === HUB ? rpc<T>(`hub.${operation}`, params) : rpc<T>(`nodes.${operation}`, { node_id: target, ...params });

export const readSettings = (nodeId: string) => rpc<NodeSettings>("nodes.settings", { node_id: nodeId });
export const readModels = (nodeId: string) => rpc<NodeModels>("nodes.models", { node_id: nodeId });

/** Models that answer typed questions instead of chatting; the node asks its providers for them. */
export const readDecisionModels = (nodeId: string) =>
  rpc<ModelList & { problem?: string }>("nodes.models", { node_id: nodeId, kind: "decision" });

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
