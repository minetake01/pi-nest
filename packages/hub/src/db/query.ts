import type {
  EventReadQuery,
  EventSearchQuery,
  SessionSummary,
} from "@pi-nest/shared";
import { ValidationError } from "@pi-nest/shared";
import type { SessionListQuery } from "./interfaces.js";

/**
 * Query semantics both database drivers share. The drivers own only the SQL
 * dialect (placeholders, JSON access, array predicates) and the physical row
 * shapes; what a query means and how far a list may go is decided here.
 */

export const DEFAULT_READ_LIMIT = 500;
export const MAX_READ_LIMIT = 5000;
export const DEFAULT_SEARCH_LIMIT = 50;
export const MAX_SEARCH_LIMIT = 500;
export const DEFAULT_SESSION_LIMIT = 100;
export const MAX_SESSION_LIMIT = 1000;

export function readLimit(
  value: number | undefined,
  fallback: number,
  max: number,
): number {
  if (value === undefined) {
    return fallback;
  }
  if (!Number.isSafeInteger(value) || value < 1 || value > max) {
    throw new ValidationError(
      "limit",
      `must be an integer between 1 and ${max}`,
    );
  }
  return value;
}

export function escapeLike(value: string): string {
  return value.replace(/[\\%_]/g, (character) => `\\${character}`);
}

/**
 * The read query's meaning, checked once: which single-session or
 * cross-session scan is requested, with what kinds and actors. `afterEventSeq`
 * carries the resolved seq of `after_event_id`; the driver resolves it against
 * its own storage before calling this.
 */
export interface CheckedEventQuery {
  sessionId: string | null;
  projectId: string | null;
  afterSeq: number | null;
  beforeSeq: number | null;
  kinds: string[] | null;
  actors: string[] | null;
}

export function checkReadQuery(
  query: EventReadQuery,
): CheckedEventQuery {
  if (
    query.after_seq !== undefined &&
    query.after_event_id !== undefined
  ) {
    throw new ValidationError(
      "after_seq",
      "cannot be combined with after_event_id",
    );
  }
  if (
    (query.after_seq !== undefined || query.after_event_id !== undefined) &&
    query.before_seq !== undefined
  ) {
    throw new ValidationError(
      "before_seq",
      "cannot be combined with after_seq or after_event_id",
    );
  }
  if (query.after_seq !== undefined) {
    if (!Number.isSafeInteger(query.after_seq) || query.after_seq < 0) {
      throw new ValidationError(
        "after_seq",
        "must be a non-negative integer",
      );
    }
  }
  if (query.before_seq !== undefined) {
    if (!Number.isSafeInteger(query.before_seq) || query.before_seq < 0) {
      throw new ValidationError(
        "before_seq",
        "must be a non-negative integer",
      );
    }
  }
  if (query.session_id !== undefined) {
    if (typeof query.session_id !== "string" || query.session_id.length === 0) {
      throw new ValidationError(
        "session_id",
        "must be a non-empty string",
      );
    }
  }
  if (query.project_id !== undefined) {
    if (typeof query.project_id !== "string" || query.project_id.length === 0) {
      throw new ValidationError(
        "project_id",
        "must be a non-empty string",
      );
    }
  }
  if (query.kinds !== undefined && query.kinds.length === 0) {
    throw new ValidationError("kinds", "must not be empty");
  }
  if (query.actors !== undefined && query.actors.length === 0) {
    throw new ValidationError("actors", "must not be empty");
  }
  if (query.after_event_id !== undefined && query.session_id === undefined) {
    throw new ValidationError(
      "after_event_id",
      "requires session_id so the cursor is unambiguous",
    );
  }
  return {
    sessionId: query.session_id ?? null,
    projectId: query.project_id ?? null,
    afterSeq: query.after_seq ?? null,
    beforeSeq: query.before_seq ?? null,
    kinds: query.kinds ?? null,
    actors: query.actors ?? null,
  };
}

export function checkSearchQuery(
  query: EventSearchQuery,
): { query: string; sessionId: string | null; projectId: string | null } {
  if (typeof query.query !== "string" || query.query.trim().length === 0) {
    throw new ValidationError("query", "must not be blank");
  }
  if (query.session_id !== undefined && query.session_id.length === 0) {
    throw new ValidationError("session_id", "must be non-empty");
  }
  if (query.project_id !== undefined && query.project_id.length === 0) {
    throw new ValidationError("project_id", "must be non-empty");
  }
  return {
    query: query.query,
    sessionId: query.session_id ?? null,
    projectId: query.project_id ?? null,
  };
}

/**
 * Status derivation from the latest event, shared so both drivers classify a
 * session identically.
 */
export function filterSessionSummaries(
  summaries: SessionSummary[],
  query: SessionListQuery,
): SessionSummary[] {
  const filtered = summaries.filter((summary) => {
    if (
      query.project_id !== undefined &&
      summary.project_id !== query.project_id
    ) {
      return false;
    }
    if (query.status !== undefined && summary.status !== query.status) {
      return false;
    }
    return true;
  });
  if (query.limit === undefined) {
    return filtered;
  }
  return filtered.slice(
    0,
    readLimit(query.limit, DEFAULT_SESSION_LIMIT, MAX_SESSION_LIMIT),
  );
}
