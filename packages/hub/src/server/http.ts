import type { IncomingMessage, ServerResponse } from "node:http";
import {
  InvalidGitRemoteUrlError,
  SESSION_STATUSES,
  ValidationError,
  expectRecord,
  expectString,
  parseCreateProjectInput,
  type EventReadQuery,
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
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  InvalidCursorError,
  NodeProjectPathUnavailableError,
  ProjectAliasConflictError,
  ProjectNotFoundError,
  SessionGenerationConflictError,
  SessionNotFoundError,
  SessionOwnerOnlineError,
  StaleNodeEpochError,
  StaleSessionGenerationError,
  WriterLockConflictError,
} from "../errors.js";
import type { Hub } from "../hub.js";
import type { SessionListQuery } from "../db/interfaces.js";
import type { Logger } from "./logger.js";

const MAX_BODY_BYTES = 10 * 1024 * 1024;
const MAX_BLOB_BYTES = 64 * 1024 * 1024;
const MAX_SESSION_LIMIT = 1000;

export interface HttpHandlerOptions {
  hub: Hub;
  verifier: TokenVerifier;
  logger: Logger;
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

function sendNoContent(response: ServerResponse): void {
  if (response.writableEnded) {
    return;
  }
  response.statusCode = 204;
  response.end();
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

function decodePathSegment(value: string, label: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    throw new HttpError(400, "invalid_request", `${label} is not valid URL encoding`);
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

  if (url.pathname === "/api/events") {
    if (method === "POST") {
      requireAnyScope(principal, ["hub:write", "hub:node"]);
      const body = await readJsonBody(request);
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
      requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
      const sessionId = optionalQueryString(url, "session_id");
      const projectId = optionalQueryString(url, "project_id");
      const afterEventId = optionalQueryString(url, "after_event_id");
      const limit = parseLimit(url, 5000);
      const query: EventReadQuery = {
        ...(sessionId === undefined ? {} : { session_id: sessionId }),
        ...(projectId === undefined ? {} : { project_id: projectId }),
        ...(afterEventId === undefined
          ? {}
          : { after_event_id: afterEventId }),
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
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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
      requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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
    requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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

  const blobMatch = /^\/api\/blobs\/([^/]+)$/.exec(url.pathname);
  if (blobMatch !== null) {
    const key = decodePathSegment(blobMatch[1]!, "blob key");
    if (method === "PUT") {
      requireAnyScope(principal, ["hub:write", "hub:node"]);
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
      requireAnyScope(principal, ["hub:read", "hub:node", "hub:ui"]);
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
      requireAnyScope(principal, ["hub:read", "hub:write", "hub:node"]);
      const value = await options.hub.getCursor(cursorName);
      if (value === null) {
        throw new HttpError(404, "cursor_not_found", "Cursor does not exist");
      }
      sendJson(response, 200, {
        name: cursorName,
        last_processed_event_id: value,
      });
      return;
    }
    if (method === "PUT") {
      requireAnyScope(principal, ["hub:write"]);
      const body = expectRecord(await readJsonBody(request), "body");
      const eventId = expectString(
        body["last_processed_event_id"],
        "body.last_processed_event_id",
      );
      await options.hub.setCursor(cursorName, eventId);
      sendNoContent(response);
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
    error instanceof ProjectNotFoundError ||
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
