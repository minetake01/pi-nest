import { createSignal } from "solid-js";
import { invoke } from "@tauri-apps/api/core";

export type NodeSummary = {
  node_id: string;
  host_os: string;
  /** Whether this GUI can use it, and whether it does so without the Hub. */
  online: boolean;
  direct: boolean;
  projects: { project_id: string; local_path: string | null }[];
};

export type SessionSummary = {
  session_id: string;
  node_id: string;
  project_id: string | null;
  title: string | null;
  status: "idle" | "active" | "awaiting_approval";
  updated_at: string;
  cwd: string | null;
  archived: boolean;
};

export type ProjectSummary = { project_id: string; name: string; aliases: string[] };

/** Where a project lives on a node; empty until someone sets it there. */
export const projectFolder = (node: NodeSummary | undefined, projectId: string) =>
  node?.projects.find((project) => project.project_id === projectId)?.local_path ?? "";

export const folderName = (path: string) => path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;

export type CanonicalEvent = {
  event_id: string;
  session_id: string;
  seq?: number;
  ts: string;
  actor: string;
  kind: string;
  payload: Record<string, any>;
};

export type PermissionRequest = {
  session_id: string;
  request_id: string;
  tool_name: string;
  title: string;
  description?: string;
  command?: string;
};

export type ModelInfo = { provider: string; id: string; name: string; images: boolean; thinking_levels: string[] };

/** `connections` are what a model id can be entered for when `models` lacks it. */
export type ModelList = { models: ModelInfo[]; connections: { id: string; name: string }[] };

export type NodeModels = ModelList & {
  defaults: { provider: string | null; model: string | null; thinking_level: string };
};

export type SlashCommand = { name: string; description: string; source?: string };

/** Where a jump from a search hit or a memory source should land. */
export type EventTarget = { sessionId: string; eventId: string };

export type HubEvent = { method: string; params: any };

/** Which connections there are: to the Hub, and to nodes by name. The number changes with the connection. */
export type Links = { hub: boolean; nodes: Record<string, number> };

/** Over what a node's sessions are told of; empty while nothing is. */
export const viaOf = (links: Links, nodeId: string) =>
  links.nodes[nodeId] ? `node ${links.nodes[nodeId]}` : links.hub ? "hub" : "";

/** What the node of this PC has not brought to the Hub yet, and what stands in the way. */
export type SyncState = { waiting: number; refused: string; problem: string };

export type Pairing = { key: string; name: string; role: "gui" | "node"; state: "new" | "comparing" | "elsewhere"; number: string };

/** Set while backup codes were made that nobody has confirmed to have kept. */
export const CODES_PENDING = "pinest.codesPending";

/** Asks the program that holds this GUI's key; it signs, and checks the answers. */
export async function link<T = unknown>(method: string, params: Record<string, unknown> = {}): Promise<T> {
  return (await invoke("link_call", { method, params })) as T;
}

export const rpc = <T>(method: string, params: Record<string, unknown> = {}) => link<T>("rpc", { method, params });

export const httpGet = <T>(path: string) => link<T>("http_get", { path });

/** An image of a session's history; the Hub keeps its bytes under the digest. */
export type StoredImage = { name?: string; mime_type: string; sha256: string };

/** Fills an <img>. Its alternative text stands there until then, and says why when it fails. */
export async function loadImage(element: HTMLImageElement, image: StoredImage) {
  try {
    element.src = `data:${image.mime_type};base64,${await link<string>("image", { sha256: image.sha256 })}`;
  } catch (cause) {
    element.alt = `${element.alt}（画像を読み込めません: ${cause instanceof Error ? cause.message : String(cause)}）`;
  }
}

export const modelRef = (model: ModelInfo) => `${model.provider}/${model.id}`;

export const defaultModelRef = (models: NodeModels) =>
  models.defaults.provider && models.defaults.model ? `${models.defaults.provider}/${models.defaults.model}` : "";

export const modelOptions = (models: ModelInfo[]) =>
  models.map((model) => ({ value: modelRef(model), label: model.name || model.id, group: model.provider }));

const THINKING_LABELS: Record<string, string> = {
  off: "思考なし",
  minimal: "思考 最小",
  low: "思考 低",
  medium: "思考 中",
  high: "思考 高",
  xhigh: "思考 特高",
  max: "思考 最大",
};

export function thinkingOptions(models: ModelInfo[], ref: string, current: string) {
  // What an unlisted model can do is unknown, so nothing is held back.
  const levels = models.find((model) => modelRef(model) === ref)?.thinking_levels ?? Object.keys(THINKING_LABELS);
  // A session keeps its level when it moves to a model that lists fewer.
  const shown = levels.includes(current) || !current ? levels : [current, ...levels];
  return shown.map((level) => ({ value: level, label: THINKING_LABELS[level] ?? level }));
}

export type Task = ReturnType<typeof createTask>;

/** One place on a page where work reports that it runs, failed, or finished. */
export function createTask() {
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const [notice, setNotice] = createSignal("");
  const clear = () => {
    setError("");
    setNotice("");
  };
  return {
    busy,
    error,
    notice,
    clear,
    async run<T>(work: () => Promise<T>, done: string | ((result: T) => string) = "") {
      setBusy(true);
      clear();
      try {
        const result = await work();
        setNotice(typeof done === "string" ? done : done(result));
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : String(cause));
      } finally {
        setBusy(false);
      }
    },
  };
}
