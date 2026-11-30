import type { IncomingMessage, ServerResponse } from "node:http";
import {
  InvalidGitRemoteUrlError,
  SESSION_STATUSES,
  ValidationError,
  expectArray,
  expectInteger,
  expectRecord,
  expectString,
  isRfc3339Timestamp,
  memoryStateBlobKey,
  parseActor,
  parseCreateProjectInput,
  parseEventKind,
  parseMemoryUnit,
  type EventReadQuery,
  type MemoryScope,
  type SessionStatus,
} from "@pi-nest/shared";
import {
  AuthenticationError,
  AuthorizationError,
  authenticateBearer,
  requireAnyScope,
} from "../auth/index.js";
import type { AuthPrincipal, TokenVerifier } from "../auth/index.js";
import {
  BlobNotFoundError,
  CursorConflictError,
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  InvalidCursorError,
  NodeProjectPathUnavailableError,
  ProjectAliasConflictError,
  ProjectNotFoundError,
  SessionClosedError,
  SessionGenerationConflictError,
  SessionNotFoundError,
  SessionOwnerOnlineError,
  StaleNodeEpochError,
  StaleSessionGenerationError,
  WriterLockConflictError,
} from "../errors.js";
import type { Hub } from "../hub.js";
import type { HubInfo } from "./info.js";
import type { SessionListQuery } from "../db/interfaces.js";
import type { Logger } from "./logger.js";

const MAX_BODY_BYTES = 10 * 1024 * 1024;
const MAX_BLOB_BYTES = 64 * 1024 * 1024;
const MAX_SESSION_LIMIT = 1000;

export interface HttpHandlerOptions {
  hub: Hub;
  verifier: TokenVerifier;
  logger: Logger;
  info: HubInfo;
}

class HttpError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "HttpError";
    this.status = status;
    this.code = code;
  }
}

function methodNotAllowed(response: ServerResponse, allow: readonly string[]): void {
  response.setHeader("Allow", allow.join(", "));
  sendJson(response, 405, {
    error: { code: "method_not_allowed", message: "Method not allowed" },
  });
}

function sendJson(
  response: ServerResponse,
  status: number,
  body: unknown,
): void {
  if (response.writableEnded) {
    return;
  }
  const payload = JSON.stringify(body);
  response.statusCode = status;
  response.setHeader("Content-Type", "application/json; charset=utf-8");
  response.setHeader("Cache-Control", "no-store");
  response.setHeader("Content-Length", Buffer.byteLength(payload));
  response.end(payload);
}

function errorBody(
  code: string,
  message: string,
  data?: Record<string, unknown>,
): Record<string, unknown> {
  return {
    error: {
      code,
      message,
      ...(data === undefined ? {} : { data }),
    },
  };
}

async function readJsonBody(request: IncomingMessage): Promise<unknown> {
  const buffer = await readBody(request, MAX_BODY_BYTES);
  if (buffer.length === 0) {
    throw new HttpError(400, "invalid_request", "Request body is required");
  }
  try {
    return JSON.parse(buffer.toString("utf8")) as unknown;
  } catch {
    throw new HttpError(400, "invalid_json", "Request body is not valid JSON");
  }
}

async function readBody(
  request: IncomingMessage,
  maxBytes: number,
): Promise<Buffer> {
  const declared = request.headers["content-length"];
  if (declared !== undefined) {
    if (Array.isArray(declared)) {
      throw new HttpError(400, "invalid_request", "Malformed Content-Length");
    }
    const length = Number(declared);
    if (!Number.isSafeInteger(length) || length < 0) {
      throw new HttpError(400, "invalid_request", "Malformed Content-Length");
    }
    if (length > maxBytes) {
      throw new HttpError(413, "payload_too_large", "Request body is too large");
    }
  }

  const chunks: Buffer[] = [];
  let total = 0;
  for await (const chunk of request) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    total += buffer.byteLength;
    if (total > maxBytes) {
      throw new HttpError(
        413,
        "payload_too_large",
        "Request body is too large",
      );
    }
    chunks.push(buffer);
  }
  return Buffer.concat(chunks);
}

function optionalQueryString(
  url: URL,
  name: string,
): string | undefined {
  const value = url.searchParams.get(name);
  if (value === null) {
    return undefined;
  }
  if (value.length === 0) {
    throw new HttpError(400, "invalid_request", `${name} must not be empty`);
  }
  return value;
}

function parseLimit(url: URL, max = MAX_SESSION_LIMIT): number | undefined {
  const raw = url.searchParams.get("limit");
  if (raw === null) {
    return undefined;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 1 || value > max) {
    throw new HttpError(
      400,
      "invalid_request",
      `limit must be an integer between 1 and ${max}`,
    );
  }
  return value;
}

function parseBoolean(url: URL, name: string): boolean | undefined {
  const raw = url.searchParams.get(name);
  if (raw === null) {
    return undefined;
  }
  if (raw === "true") {
    return true;
  }
  if (raw === "false") {
    return false;
  }
  throw new HttpError(400, "invalid_request", `${name} must be true or false`);
}

function parseStatus(url: URL): SessionStatus | undefined {
  const raw = url.searchParams.get("status");
  if (raw === null) {
    return undefined;
  }
  if (!(SESSION_STATUSES as readonly string[]).includes(raw)) {
    throw new HttpError(
      400,
      "invalid_request",
      `status must be one of ${SESSION_STATUSES.join(", ")}`,
    );
  }
  return raw as SessionStatus;
}

function parseRepeated(url: URL, name: string): string[] {
  return url.searchParams
    .getAll(name)
    .flatMap((value) => value.split(","))
    .map((value) => value.trim())
    .filter((value) => value.length > 0);
}

function parseAfterSeq(url: URL): number | undefined {
  const raw = url.searchParams.get("after_seq");
  if (raw === null) {
    return undefined;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 0) {
    throw new HttpError(
      400,
      "invalid_request",
      "after_seq must be a non-negative integer",
    );
  }
  return value;
}

function authorize(
  request: IncomingMessage,
  verifier: TokenVerifier,
): Promise<AuthPrincipal> {
  const header = request.headers.authorization;
  return authenticateBearer(
    verifier,
    Array.isArray(header) ? null : header,
  );
}

function requireBlobScope(
  principal: AuthPrincipal,
  key: string,
  write: boolean,
): void {
  if (principal.scopes.includes("hub:meta")) {
    if (!key.startsWith("memory/")) {
      throw new HttpError(
        403,
        "forbidden",
        "hub:meta may only access memory blobs",
      );
    }
    return;
  }
  requireAnyScope(
    principal,
    write ? ["hub:write", "hub:node"] : ["hub:read", "hub:node", "hub:ui"],
  );
}

function decodePathSegment(value: string, label: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    throw new HttpError(400, "invalid_request", `${label} is not valid URL encoding`);
  }
}

interface MemoryUnitView {
  id: string;
  content: string;
  evidence_count: number;
  superseded_by: string | null;
  created_at: string;
  unit_time: string;
}

interface MemoryTombstoneView {
  id: string;
  reason: string;
  retired_at: string;
}

interface MemoryScopeView {
  scope: MemoryScope;
  revision: number;
  updated_at: string | null;
  units: MemoryUnitView[];
  tombstones: MemoryTombstoneView[];
  applied_patches: number;
}

function expectTimestamp(value: unknown, path: string): string {
  const timestamp = expectString(value, path, { trim: false });
  if (!isRfc3339Timestamp(timestamp)) {
    throw new ValidationError(path, "must be an RFC3339 timestamp");
  }
  return timestamp;
}

function projectMemoryUnit(
  value: unknown,
  path: string,
  scope: MemoryScope,
): MemoryUnitView {
  const record = expectRecord(value, path);
  const unit = parseMemoryUnit(record["unit"], `${path}.unit`);
  if (unit.scope !== scope) {
    throw new ValidationError(
      `${path}.unit.scope`,
      `unit ${unit.id} belongs to ${unit.scope}`,
    );
  }
  const supersededBy = record["superseded_by"];
  if (supersededBy !== null && typeof supersededBy !== "string") {
    throw new ValidationError(
      `${path}.superseded_by`,
      "expected a string or null",
    );
  }
  return {
    id: unit.id,
    content: unit.content,
    evidence_count: unit.sources.length,
    superseded_by: supersededBy,
    created_at: expectTimestamp(record["created_at"], `${path}.created_at`),
    unit_time: expectTimestamp(record["unit_time"], `${path}.unit_time`),
  };
}

function projectMemoryTombstone(
  value: unknown,
  path: string,
): MemoryTombstoneView {
  const record = expectRecord(value, path);
  return {
    id: expectString(record["id"], `${path}.id`),
    reason: expectString(record["reason"], `${path}.reason`, { trim: false }),
    retired_at: expectTimestamp(record["retired_at"], `${path}.retired_at`),
  };
}

/**
 * Validates only the fields this read-only projection exposes: a state written
 * by a newer memory plugin version still renders as long as those fields are
 * unchanged, so an upgrade cannot silently blank the ops screen.
 */
function projectMemoryScope(
  scope: MemoryScope,
  value: unknown,
): MemoryScopeView {
  const record = expectRecord(value, "state");
  if (record["scope"] !== scope) {
    throw new ValidationError(
      "state.scope",
      `state was written for ${String(record["scope"])}`,
    );
  }
  return {
    scope,
    revision: expectInteger(record["revision"], "state.revision", { min: 0 }),
    updated_at: expectTimestamp(record["updated_at"], "state.updated_at"),
    units: expectArray(record["units"], "state.units").map((item, index) =>
      projectMemoryUnit(item, `state.units[${index}]`, scope),
    ),
    tombstones: expectArray(record["tombstones"], "state.tombstones").map(
      (item, index) => projectMemoryTombstone(item, `state.tombstones[${index}]`),
    ),
    applied_patches: expectArray(record["history"], "state.history").length,
  };
}

async function readMemoryScope(
  hub: Hub,
  scope: MemoryScope,
): Promise<MemoryScopeView> {
  let data: Uint8Array;
  try {
    data = (await hub.blobs.get(memoryStateBlobKey(scope))).data;
  } catch (error) {
    if (error instanceof BlobNotFoundError) {
      return {
        scope,
        revision: 0,
        updated_at: null,
        units: [],
        tombstones: [],
        applied_patches: 0,
      };
    }
    throw error;
  }

  try {
    const state: unknown = JSON.parse(Buffer.from(data).toString("utf8"));
    return projectMemoryScope(scope, state);
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error);
    throw new HttpError(
      500,
      "memory_state_corrupt",
      `Memory state for ${scope} is not readable: ${detail}`,
    );
  }
}

async function route(
  request: IncomingMessage,
  response: ServerResponse,
  options: HttpHandlerOptions,
): Promise<void> {
  const url = new URL(request.url ?? "/", "http://hub.local");
  const method = request.method ?? "GET";

  if (url.pathname === "/healthz") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    sendJson(response, 200, { ok: true });
    return;
  }

  const principal = await authorize(request, options.verifier);

  if (url.pathname === "/api/hub") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    // Which Hub this is and since when: the ops screen's header.
    requireAnyScope(principal, [
      "hub:read",
      "hub:write",
      "hub:node",
      "hub:meta",
      "hub:ui",
    ]);
    sendJson(response, 200, options.info);
    return;
  }

  if (url.pathname === "/api/nodes/identity") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:node"]);
    sendJson(response, 200, {
      node_id: principal.nodeId ?? null,
    });
    return;
  }

  if (url.pathname === "/api/events") {
    if (method === "POST") {
      // `hub:meta` may only record a meta run. The canonical log stays
      // append-only for everyone, but a meta token must not be able to write a
      // conversation entry it never had.
      const isMetaPrincipal =
        principal.scopes.includes("hub:meta") &&
        !principal.scopes.includes("hub:write") &&
        !principal.scopes.includes("hub:node");
      requireAnyScope(principal, ["hub:write", "hub:node", "hub:meta"]);
      const body = await readJsonBody(request);
      if (isMetaPrincipal) {
        const kind = (body as { kind?: unknown }).kind;
        if (kind !== "meta_run") {
          throw new HttpError(
            403,
            "insufficient_scope",
            "A hub:meta credential may only append meta_run events",
          );
        }
      }
      const epochHeader = request.headers["x-pinest-node-epoch"];
      const rawEpoch = Array.isArray(epochHeader)
        ? epochHeader[0]
        : epochHeader;
      const nodeEpoch =
        rawEpoch === undefined ? null : Number(rawEpoch);
      if (
        nodeEpoch !== null &&
        (!Number.isSafeInteger(nodeEpoch) || nodeEpoch < 0)
      ) {
        throw new HttpError(
          400,
          "invalid_request",
          "X-PiNest-Node-Epoch must be a non-negative integer",
        );
      }
      const event = await options.hub.appendEvent(body, {
        ...(principal.nodeId === undefined
          ? {}
          : { nodeId: principal.nodeId }),
        ...(nodeEpoch === null ? {} : { nodeEpoch }),
      });
      sendJson(response, 201, { event_id: event.event_id });
      return;
    }
    if (method === "GET") {
      requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
      const sessionId = optionalQueryString(url, "session_id");
      const projectId = optionalQueryString(url, "project_id");
      const afterEventId = optionalQueryString(url, "after_event_id");
      const afterSeq = parseAfterSeq(url);
      const kinds = parseRepeated(url, "kind").map((kind) =>
        parseEventKind(kind, "kind"),
      );
      const actors = parseRepeated(url, "actor").map((actor) =>
        parseActor(actor, "actor"),
      );
      const limit = parseLimit(url, 5000);
      const query: EventReadQuery = {
        ...(sessionId === undefined ? {} : { session_id: sessionId }),
        ...(projectId === undefined ? {} : { project_id: projectId }),
        ...(afterSeq === undefined ? {} : { after_seq: afterSeq }),
        ...(afterEventId === undefined
          ? {}
          : { after_event_id: afterEventId }),
        ...(kinds.length === 0 ? {} : { kinds }),
        ...(actors.length === 0 ? {} : { actors }),
        ...(limit === undefined ? {} : { limit }),
      };
      const events = await options.hub.readEvents(query);
      sendJson(response, 200, { events });
      return;
    }
    methodNotAllowed(response, ["GET", "POST"]);
    return;
  }

  if (url.pathname === "/api/events/search") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
    const query = url.searchParams.get("q");
    if (query === null || query.trim().length === 0) {
      throw new HttpError(400, "invalid_request", "q is required");
    }
    const sessionId = optionalQueryString(url, "session_id");
    const projectId = optionalQueryString(url, "project_id");
    const limit = parseLimit(url, 500);
    const events = await options.hub.searchEvents({
      query,
      ...(sessionId === undefined ? {} : { session_id: sessionId }),
      ...(projectId === undefined ? {} : { project_id: projectId }),
      ...(limit === undefined ? {} : { limit }),
    });
    sendJson(response, 200, { events });
    return;
  }

  const eventMatch = /^\/api\/events\/([^/]+)$/.exec(url.pathname);
  if (eventMatch !== null) {
    if (method !== "GET") {
      throw new HttpError(404, "not_found", "Route not found");
    }
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
    const eventId = decodePathSegment(eventMatch[1]!, "event_id");
    const event = await options.hub.getEvent(eventId);
    if (event === null) {
      throw new HttpError(404, "event_not_found", "Event does not exist");
    }
    sendJson(response, 200, { event });
    return;
  }

  if (url.pathname === "/api/sessions") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
    const projectId = optionalQueryString(url, "project_id");
    const status = parseStatus(url);
    const needsHuman = parseBoolean(url, "needs_human");
    const limit = parseLimit(url);
    const query: SessionListQuery = {
      ...(projectId === undefined ? {} : { project_id: projectId }),
      ...(status === undefined ? {} : { status }),
      ...(needsHuman === undefined ? {} : { needs_human: needsHuman }),
      ...(limit === undefined ? {} : { limit }),
    };
    const sessions = await options.hub.listSessions(query);
    sendJson(response, 200, { sessions });
    return;
  }

  if (url.pathname === "/api/projects") {
    if (method === "GET") {
      requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
      const projects = await options.hub.listProjects();
      sendJson(response, 200, { projects });
      return;
    }
    if (method === "POST") {
      requireAnyScope(principal, ["hub:write", "hub:node"]);
      const body = await readJsonBody(request);
      const input = parseCreateProjectInput(body);
      const project = await options.hub.createProject(input);
      sendJson(response, 201, { project });
      return;
    }
    methodNotAllowed(response, ["GET", "POST"]);
    return;
  }

  if (url.pathname === "/api/projects/resolve") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
    const alias = url.searchParams.get("alias");
    if (alias === null || alias.trim().length === 0) {
      throw new HttpError(400, "invalid_request", "alias is required");
    }
    const project = await options.hub.findProjectByAlias(alias);
    if (project === null) {
      throw new HttpError(
        404,
        "project_not_found",
        "No project matches that alias",
      );
    }
    sendJson(response, 200, { project });
    return;
  }

  const aliasMatch = /^\/api\/projects\/([^/]+)\/aliases$/.exec(url.pathname);
  if (aliasMatch !== null) {
    if (method !== "POST") {
      methodNotAllowed(response, ["POST"]);
      return;
    }
    requireAnyScope(principal, ["hub:write", "hub:node"]);
    const projectId = decodePathSegment(aliasMatch[1]!, "project_id");
    const body = expectRecord(await readJsonBody(request), "body");
    const alias = expectString(body["alias"], "body.alias");
    const project = await options.hub.addProjectAlias(projectId, alias);
    sendJson(response, 200, { project });
    return;
  }

  if (url.pathname === "/api/memory") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui", "hub:meta"]);
    const projects = await options.hub.listProjects();
    const projectIds = projects.map((project) => project.project_id).sort();
    const scopes: MemoryScope[] = [
      "global",
      ...projectIds.map((projectId): MemoryScope => `project:${projectId}`),
    ];
    const summaries = await Promise.all(
      scopes.map((scope) => readMemoryScope(options.hub, scope)),
    );
    sendJson(response, 200, { scopes: summaries });
    return;
  }

  const blobMatch = /^\/api\/blobs\/([^/]+)$/.exec(url.pathname);
  if (blobMatch !== null) {
    const key = decodePathSegment(blobMatch[1]!, "blob key");
    if (method === "PUT") {
      requireBlobScope(principal, key, true);
      const data = await readBody(request, MAX_BLOB_BYTES);
      if (data.length === 0) {
        throw new HttpError(400, "invalid_request", "Blob body is required");
      }
      const contentType =
        request.headers["content-type"] ?? "application/octet-stream";
      const metadata = await options.hub.blobs.put(key, data, {
        contentType: Array.isArray(contentType)
          ? contentType[0]!
          : contentType,
      });
      sendJson(response, 201, { blob: metadata });
      return;
    }
    if (method === "GET" || method === "HEAD") {
      requireBlobScope(principal, key, false);
      const object = await options.hub.blobs.get(key);
      response.statusCode = 200;
      response.setHeader(
        "Content-Type",
        object.contentType ?? "application/octet-stream",
      );
      response.setHeader("Content-Length", object.data.byteLength);
      response.setHeader("Cache-Control", "no-store");
      if (object.etag !== null) {
        response.setHeader("ETag", object.etag);
      }
      if (method === "HEAD") {
        response.end();
        return;
      }
      response.end(Buffer.from(object.data));
      return;
    }
    methodNotAllowed(response, ["GET", "HEAD", "PUT"]);
    return;
  }

  const cursorMatch = /^\/api\/cursors\/([^/]+)$/.exec(url.pathname);
  if (cursorMatch !== null) {
    const cursorName = decodePathSegment(cursorMatch[1]!, "cursor name");
    if (method === "GET") {
      // A read client (the GUI's hub:ui token) has to see where the runner
      // stands; every other read route grants it, and this one did not.
      requireAnyScope(principal, [
        "hub:read",
        "hub:write",
        "hub:node",
        "hub:meta",
        "hub:ui",
      ]);
      const cursor = await options.hub.getCursor(cursorName);
      if (cursor === null) {
        throw new HttpError(404, "cursor_not_found", "Cursor does not exist");
      }
      sendJson(response, 200, { cursor });
      return;
    }
    if (method === "PUT") {
      requireAnyScope(principal, ["hub:write", "hub:meta"]);
      const body = expectRecord(await readJsonBody(request), "body");
      const eventId = expectString(
        body["last_processed_event_id"],
        "body.last_processed_event_id",
      );
      const expectedValue = body["expected_event_id"];
      if (expectedValue === undefined) {
        throw new ValidationError(
          "body.expected_event_id",
          "is required (use null to create a new cursor)",
        );
      }
      const expected =
        expectedValue === null
          ? null
          : expectString(expectedValue, "body.expected_event_id");
      const cursor = await options.hub.setCursor(
        cursorName,
        eventId,
        expected,
      );
      sendJson(response, 200, { cursor });
      return;
    }
    methodNotAllowed(response, ["GET", "PUT"]);
    return;
  }

  throw new HttpError(404, "not_found", "Route not found");
}

function handleError(
  response: ServerResponse,
  error: unknown,
  logger: Logger,
): void {
  if (error instanceof HttpError) {
    sendJson(response, error.status, errorBody(error.code, error.message));
    return;
  }
  if (error instanceof AuthenticationError) {
    response.setHeader("WWW-Authenticate", "Bearer");
    sendJson(response, 401, errorBody("unauthorized", error.message));
    return;
  }
  if (error instanceof AuthorizationError) {
    sendJson(
      response,
      403,
      errorBody("forbidden", error.message, {
        required_scopes: [...error.requiredScopes],
      }),
    );
    return;
  }
  if (error instanceof ValidationError) {
    sendJson(
      response,
      400,
      errorBody("invalid_request", error.message, { path: error.path }),
    );
    return;
  }
  if (error instanceof InvalidGitRemoteUrlError) {
    sendJson(response, 400, errorBody("invalid_git_remote", error.message));
    return;
  }
  if (
    error instanceof SessionNotFoundError ||
    error instanceof BlobNotFoundError
  ) {
    sendJson(response, 404, errorBody("not_found", error.message));
    return;
  }
  if (error instanceof ProjectNotFoundError) {
    sendJson(response, 404, errorBody("project_not_found", error.message));
    return;
  }
  if (error instanceof DuplicateEventError) {
    sendJson(response, 409, errorBody("duplicate_event", error.message));
    return;
  }
  if (error instanceof ProjectAliasConflictError) {
    sendJson(response, 409, errorBody("project_alias_conflict", error.message));
    return;
  }
  if (error instanceof WriterLockConflictError) {
    sendJson(response, 409, errorBody("writer_lock_conflict", error.message));
    return;
  }
  if (error instanceof InvalidCursorError) {
    sendJson(response, 409, errorBody("invalid_cursor", error.message));
    return;
  }
  if (error instanceof CursorConflictError) {
    sendJson(response, 409, errorBody("cursor_conflict", error.message));
    return;
  }
  if (error instanceof CursorRegressionError) {
    sendJson(response, 409, errorBody("cursor_regression", error.message));
    return;
  }
  if (error instanceof CursorEventNotFoundError) {
    sendJson(response, 409, errorBody("cursor_event_not_found", error.message));
    return;
  }
  if (error instanceof NodeProjectPathUnavailableError) {
    sendJson(response, 409, errorBody("project_path_unavailable", error.message));
    return;
  }
  if (error instanceof SessionGenerationConflictError) {
    sendJson(response, 409, errorBody("session_generation_conflict", error.message));
    return;
  }
  if (error instanceof SessionClosedError) {
    sendJson(response, 409, errorBody("session_closed", error.message));
    return;
  }
  if (error instanceof SessionOwnerOnlineError) {
    sendJson(response, 409, errorBody("session_owner_online", error.message));
    return;
  }
  if (error instanceof StaleSessionGenerationError) {
    sendJson(response, 409, errorBody("stale_session_generation", error.message));
    return;
  }
  if (error instanceof StaleNodeEpochError) {
    sendJson(response, 409, errorBody("stale_node_epoch", error.message));
    return;
  }

  logger.error("Unhandled HTTP error", error);
  sendJson(
    response,
    500,
    errorBody("internal_error", "Internal server error"),
  );
}

export function createHttpHandler(
  options: HttpHandlerOptions,
): (request: IncomingMessage, response: ServerResponse) => void {
  return (request, response) => {
    void route(request, response, options).catch((error: unknown) => {
      handleError(response, error, options.logger);
    });
  };
}
