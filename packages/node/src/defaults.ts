/**
 * Values no operator tunes. They live here, not in the environment, because a
 * wrong one is a bug to fix in code, not a knob to turn per deployment. Tests
 * override the few that change behavior through `SessionHostConfig` fields, not
 * through these names.
 */

/** How often the node tells the Hub it is alive. The Hub's expiry window is
 * what actually decides liveness; this only paces the reports. */
export const NODE_HEARTBEAT_INTERVAL_MS = 5_000;

/** An entry larger than this rides in the Blob store, with its digest. */
export const NODE_BLOB_THRESHOLD_BYTES = 256 * 1024;

/** Outbox retries for appending one event before the session aborts. */
export const NODE_OUTBOX_ATTEMPTS = 6;

/** Base delay for the outbox's exponential backoff. */
export const NODE_OUTBOX_DELAY_MS = 250;

/** Directories under the OS temp root resolve to no project. */
export const TREAT_TMP_AS_EPHEMERAL = true;

/** First connection epoch. The persisted store is the only source after that. */
export const INITIAL_EPOCH = 1;

/** Observer tuning. Belongs to the harness composition, not the host. */
export const OBSERVER_MAX_STEERS = 3;
export const OBSERVER_TIMEOUT_MS = 30_000;
export const OBSERVER_HISTORY_LIMIT = 20;
export const OBSERVER_MAX_UNITS = 10;
export const OBSERVER_MAX_EVENTS = 10;

/** Session Monitor prompt sizes. The monitor is an optional reference, not a transcript. */
export const SESSION_MONITOR_CANDIDATE_LIMIT = 6;
export const SESSION_MONITOR_MAX_QUOTES = 6;
export const SESSION_MONITOR_MAX_NOTE_CHARS = 1_800;
export const SESSION_MONITOR_THOUGHT_LIMIT = 8_000;
export const SESSION_MONITOR_RECENT_TOOL_LIMIT = 8;
export const SESSION_MONITOR_MODEL_TIMEOUT_MS = 60_000;
export const SESSION_MONITOR_WORKSPACE_ENTRY_LIMIT = 80;
export const SESSION_MONITOR_WORKSPACE_FILE_CHARS = 1_500;
