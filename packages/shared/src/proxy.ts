import {
  PROXY_DECISIONS,
  PROXY_MODES,
  type ProxyDecision,
  type ProxyMode,
} from "./acp.js";
import { ValidationError } from "./errors.js";
import {
  parseSteeringEvidenceArray,
  type SteeringEvidence,
} from "./evidence.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
} from "./validation.js";

/**
 * Observer judgment vocabulary. Stage 1 only names a suspicion; Stage 2 turns
 * a suspicion into a decision with evidence or silence.
 */
export const STAGE1_SIGNALS = [
  "contradiction",
  "hesitation",
  "fork",
] as const;
export type Stage1Signal = (typeof STAGE1_SIGNALS)[number];

export const PROXY_STAGES = [1, 2] as const;
export type ProxyStage = (typeof PROXY_STAGES)[number];

export const PROXY_HOOKS = ["thinking_end", "text_end", "turn_end"] as const;
export type ProxyHook = (typeof PROXY_HOOKS)[number];

export const PROXY_SUPPRESSIONS = [
  "steer_limit",
  "duplicate_evidence",
  "no_evidence",
] as const;
export type ProxySuppression = (typeof PROXY_SUPPRESSIONS)[number];

/**
 * The canonical `proxy_decision` payload. `content` is the exact text handed to
 * the model when a steer is injected, so a replay can reconstruct the judgment
 * without calling the judge again.
 */
export interface ProxyDecisionPayload {
  mode: ProxyMode;
  stage: ProxyStage;
  decision: ProxyDecision;
  hook: ProxyHook;
  signal?: Stage1Signal;
  content?: string;
  evidence: SteeringEvidence[];
  unit_ids: string[];
  summary?: string;
  options?: string[];
  reason?: string;
  suppressed?: ProxySuppression;
  error?: string;
  /**
   * The canonical event the judgment was about: the newest event of the
   * session when the hook fired. It anchors the decision to a transcript row so
   * a trajectory can show it under the step it judged.
   */
  target_event_id?: string;
  /** Judge latency for this decision, so a slow or timed-out call is visible. */
  duration_ms?: number;
}

/**
 * The canonical `needs_human` payload. It is advisory: the Hub keeps the
 * session flagged until the next human prompt or steer.
 */
export interface ProxyNeedsHumanPayload {
  mode: ProxyMode;
  stage: ProxyStage;
  hook: ProxyHook;
  summary: string;
  options?: string[];
  evidence: SteeringEvidence[];
  unit_ids: string[];
}

function parseNonBlankText(value: unknown, path: string): string {
  const text = expectString(value, path, { trim: false });
  if (text.trim().length === 0) {
    throw new ValidationError(path, "must not be blank");
  }
  return text;
}

function parseProxyStage(value: unknown, path: string): ProxyStage {
  const stage = expectInteger(value, path, { min: 1, max: 2 });
  if (stage !== 1 && stage !== 2) {
    throw new ValidationError(path, "expected 1 or 2");
  }
  return stage;
}

function parseOptionalSignal(
  value: unknown,
  path: string,
): Stage1Signal | undefined {
  if (value === undefined) {
    return undefined;
  }
  return expectEnum(value, path, STAGE1_SIGNALS);
}

function parseUnitIds(value: unknown, path: string): string[] {
  const ids = expectStringArray(value, path);
  if (ids.length > 100) {
    throw new ValidationError(path, "must contain at most 100 entries");
  }
  return ids;
}

export function parseProxyDecisionPayload(
  value: unknown,
  path = "payload",
): ProxyDecisionPayload {
  const record = expectRecord(value, path);
  const decision = expectEnum(
    record["decision"],
    `${path}.decision`,
    PROXY_DECISIONS,
  );
  const content = expectOptionalString(
    record["content"],
    `${path}.content`,
  );
  const suppressed =
    record["suppressed"] === undefined
      ? undefined
      : expectEnum(
          record["suppressed"],
          `${path}.suppressed`,
          PROXY_SUPPRESSIONS,
        );
  const error = expectOptionalString(record["error"], `${path}.error`);
  const signal = parseOptionalSignal(record["signal"], `${path}.signal`);
  const summary = expectOptionalString(record["summary"], `${path}.summary`);
  const reason = expectOptionalString(record["reason"], `${path}.reason`);
  const options = record["options"] === undefined
    ? undefined
    : expectArray(record["options"], `${path}.options`).map(
        (item, index) =>
          expectString(item, `${path}.options[${index}]`),
      );
  const evidence = parseSteeringEvidenceArray(
    record["evidence"],
    `${path}.evidence`,
  );
  const targetEventId = expectOptionalString(
    record["target_event_id"],
    `${path}.target_event_id`,
  );
  const durationMs =
    record["duration_ms"] === undefined
      ? undefined
      : expectInteger(record["duration_ms"], `${path}.duration_ms`, {
          min: 0,
        });

  if (decision === "steer") {
    if (content === undefined || content.trim().length === 0) {
      throw new ValidationError(
        `${path}.content`,
        "a steer decision requires content",
      );
    }
    if (evidence.length === 0) {
      throw new ValidationError(
        `${path}.evidence`,
        "a steer decision requires evidence",
      );
    }
  }

  return {
    mode: expectEnum(record["mode"], `${path}.mode`, PROXY_MODES),
    stage: parseProxyStage(record["stage"], `${path}.stage`),
    decision,
    hook: expectEnum(record["hook"], `${path}.hook`, PROXY_HOOKS),
    ...(signal === undefined ? {} : { signal }),
    ...(content === undefined ? {} : { content }),
    evidence,
    unit_ids: parseUnitIds(record["unit_ids"], `${path}.unit_ids`),
    ...(summary === undefined ? {} : { summary }),
    ...(options === undefined ? {} : { options }),
    ...(reason === undefined ? {} : { reason }),
    ...(suppressed === undefined ? {} : { suppressed }),
    ...(error === undefined ? {} : { error }),
    ...(targetEventId === undefined ? {} : { target_event_id: targetEventId }),
    ...(durationMs === undefined ? {} : { duration_ms: durationMs }),
  };
}

export function parseProxyNeedsHumanPayload(
  value: unknown,
  path = "payload",
): ProxyNeedsHumanPayload {
  const record = expectRecord(value, path);
  const options = record["options"];
  const evidence = parseSteeringEvidenceArray(
    record["evidence"],
    `${path}.evidence`,
  );

  return {
    mode: expectEnum(record["mode"], `${path}.mode`, PROXY_MODES),
    stage: parseProxyStage(record["stage"], `${path}.stage`),
    hook: expectEnum(record["hook"], `${path}.hook`, PROXY_HOOKS),
    summary: parseNonBlankText(record["summary"], `${path}.summary`),
    ...(options === undefined
      ? {}
      : { options: expectArray(options, `${path}.options`).map(
          (item, index) =>
            expectString(item, `${path}.options[${index}]`),
        ) }),
    evidence,
    unit_ids: parseUnitIds(record["unit_ids"], `${path}.unit_ids`),
  };
}
