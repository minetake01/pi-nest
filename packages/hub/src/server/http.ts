import type { IncomingMessage, ServerResponse } from "node:http";
import { createHash } from "node:crypto";
import {
  SESSION_STATUSES,
  ValidationError,
  expectArray,
  expectInteger,
  expectRecord,
  expectString,
  isRecord,
  isRfc3339Timestamp,
  memoryStateBlobKey,
  parseActor,
  parseCreateProjectInput,
  parseEventKind,
  parseMemoryChanges,
  parseMemoryUnit,
  parseMemoryRunPayload,
  type Actor,
  type EventReadQuery,
  type MemoryScope,
  type MemoryChangeRecord,
  type SessionStatus,
} from "@pi-nest/shared";
import {
  authenticateBearer,
  requireAnyScope,
} from "../auth/index.js";
import type { AuthPrincipal, TokenVerifier } from "../auth/index.js";
import { EVENT_READ_SCOPES } from "@pi-nest/shared";
import { BlobNotFoundError } from "../errors.js";
import { HttpError, toHttpFailure } from "./errors.js";
import type { Hub } from "../hub.js";
import type { HubInfo } from "./info.js";
import { handleMcpRequest } from "../mcp/server.js";
import { executeHarnessReadTool } from "../mcp/server.js";
import { executeMemoryRunnerTool } from "../mcp/server.js";
import type { Logger } from "./logger.js";
import {
  DefinitionsStore,
  parseMcpServerInput,
  parseSkillInput,
} from "../definitions/store.js";

const MAX_BODY_BYTES = 10 * 1024 * 1024;
const MAX_BLOB_BYTES = 64 * 1024 * 1024;
const MAX_SESSION_LIMIT = 1000;

export interface HttpHandlerOptions {
  hub: Hub;
  verifier: TokenVerifier;
  logger: Logger;
  info: HubInfo;
  definitions: DefinitionsStore;
  onDefinitionsChanged?: () => void;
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

function parseSeqParameter(url: URL, name: string): number | undefined {
  const raw = url.searchParams.get(name);
  if (raw === null) {
    return undefined;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 0) {
    throw new HttpError(
      400,
      "invalid_request",
      `${name} must be a non-negative integer`,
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
  if (key.startsWith("snapshots/")) {
    throw new HttpError(
      403,
      "forbidden",
      "Snapshots are write-once and only available through /api/snapshots",
    );
  }
  if (principal.scopes.includes("hub:memory")) {
    if (!key.startsWith("memory/")) {
      throw new HttpError(
        403,
        "forbidden",
        "hub:memory may only access memory blobs",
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

interface MemorySourceView {
  event_id: string;
  session_id: string | null;
  actor: Actor | null;
  stated_at: string;
  quote: string;
}

interface MemoryUnitView {
  id: string;
  content: string;
  evidence_count: number;
  sources: MemorySourceView[];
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
    sources: unit.sources.map((source) => ({
      event_id: source.event_id,
      session_id: null,
      actor: null,
      stated_at: source.stated_at,
      quote: source.quote,
    })),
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

/**
 * The Memory Runner's own record does not copy what it changed. Its detail is
 * read from the applied-patch history that already owns memory mutations.
 */
async function readMemoryRunChanges(
  hub: Hub,
  runId: string,
): Promise<MemoryChangeRecord[]> {
  const projects = await hub.listProjects();
  const scopes: MemoryScope[] = [
    "global",
    ...projects.map((project): MemoryScope => `project:${project.project_id}`),
  ];
  const changes: MemoryChangeRecord[] = [];
  for (const scope of scopes) {
    let data: Uint8Array;
    try {
      data = (await hub.blobs.get(memoryStateBlobKey(scope))).data;
    } catch (error) {
      if (error instanceof BlobNotFoundError) continue;
      throw error;
    }
    let state: Record<string, unknown>;
    try {
      state = expectRecord(
        JSON.parse(Buffer.from(data).toString("utf8")),
        "memory state",
      );
    } catch (error) {
      throw new HttpError(
        500,
        "memory_state_corrupt",
        `Memory state for ${scope} is not readable: ${
          error instanceof Error ? error.message : String(error)
        }`,
      );
    }
    const history = expectArray(state["history"], "state.history");
    for (const [index, raw] of history.entries()) {
      if (!isRecord(raw) || raw["run_id"] !== runId) continue;
      changes.push({
        scope,
        patch_id: expectString(raw["patch_id"], `history[${index}].patch_id`),
        applied_at: expectString(
          raw["applied_at"],
          `history[${index}].applied_at`,
        ),
        run_id: runId,
        ops: expectArray(raw["ops"], `history[${index}].ops`),
      });
    }
  }
  return parseMemoryChanges(changes);
}

async function resolveMemorySources(
  hub: Hub,
  scopes: readonly MemoryScopeView[],
): Promise<void> {
  const eventIds = new Set<string>();
  for (const scope of scopes) {
    for (const unit of scope.units) {
      for (const source of unit.sources) {
        eventIds.add(source.event_id);
      }
    }
  }
  if (eventIds.size === 0) {
    return;
  }
  const origins = new Map<string, { session_id: string; actor: Actor }>();
  await Promise.all(
    [...eventIds].map(async (eventId) => {
      const event = await hub.getEvent(eventId);
      if (event !== null) {
        origins.set(eventId, {
          session_id: event.session_id,
          actor: event.actor,
        });
      }
    }),
  );
  for (const scope of scopes) {
    for (const unit of scope.units) {
      for (const source of unit.sources) {
        const origin = origins.get(source.event_id);
        if (origin !== undefined) {
          source.session_id = origin.session_id;
          source.actor = origin.actor;
        }
      }
    }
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
    requireAnyScope(principal, [
      "hub:read",
      "hub:write",
      "hub:node",
      "hub:memory",
      "hub:ui",
    ]);
    sendJson(response, 200, {
      ...options.info,
      idle: !options.hub.hasAnyActiveSession(),
    });
    return;
  }

  if (url.pathname === "/mcp") {
    if (method !== "POST") {
      methodNotAllowed(response, ["POST"]);
      return;
    }
    requireAnyScope(principal, EVENT_READ_SCOPES);
    const body = await readJsonBody(request);
    const defaultProjectId = optionalQueryString(url, "project_id") ?? null;
    const runId = optionalQueryString(url, "run_id") ?? null;
    const mcpResult = await handleMcpRequest(
      options.hub,
      principal,
      body,
      defaultProjectId,
      runId,
    );
    if (mcpResult.payload === null) {
      response.statusCode = mcpResult.status;
      response.end();
      return;
    }
    sendJson(response, mcpResult.status, mcpResult.payload);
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

  if (url.pathname === "/api/definitions") {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, ["hub:ui", "hub:read", "hub:node"]);
    sendJson(response, 200, await options.definitions.read());
    return;
  }

  if (url.pathname === "/api/harness-tools") {
    if (method !== "POST") {
      methodNotAllowed(response, ["POST"]);
      return;
    }
    requireAnyScope(principal, ["hub:node", "hub:ui", "hub:read"]);
    const body = expectRecord(await readJsonBody(request), "body");
    const name = expectString(body["name"], "body.name");
    const argsValue = body["args"];
    const args =
      argsValue === undefined ? {} : expectRecord(argsValue, "body.args");
    const projectIdValue = body["project_id"];
    const projectId =
      typeof projectIdValue === "string" && projectIdValue.length > 0
        ? projectIdValue
        : null;
    const result = await executeHarnessReadTool(
      options.hub,
      projectId,
      name,
      args,
    );
    sendJson(response, 200, { result });
    return;
  }

  if (url.pathname === "/api/memory-runner-tools") {
    if (method !== "POST") {
      methodNotAllowed(response, ["POST"]);
      return;
    }
    requireAnyScope(principal, ["hub:memory"]);
    const body = expectRecord(await readJsonBody(request), "body");
    const runId = expectString(body["run_id"], "body.run_id");
    const name = expectString(body["name"], "body.name");
    const argsValue = body["args"];
    const args =
      argsValue === undefined ? {} : expectRecord(argsValue, "body.args");
    const result = await executeMemoryRunnerTool(
      options.hub,
      runId,
      name,
      args,
    );
    sendJson(response, 200, { result });
    return;
  }

  if (url.pathname.startsWith("/api/definitions/skills/")) {
    requireAnyScope(principal, ["hub:ui"]);
    const id = decodeURIComponent(url.pathname.slice("/api/definitions/skills/".length));
    if (method === "PUT") {
      const body = await readJsonBody(request);
      const skill = parseSkillInput(id, body);
      await options.definitions.upsertSkill(skill);
      options.onDefinitionsChanged?.();
      sendJson(response, 200, { skill });
      return;
    }
    if (method === "DELETE") {
      const deleted = await options.definitions.deleteSkill(id);
      if (!deleted) {
        throw new HttpError(404, "not_found", `Skill ${id} does not exist`);
      }
      options.onDefinitionsChanged?.();
      sendJson(response, 200, { ok: true });
      return;
    }
    methodNotAllowed(response, ["PUT", "DELETE"]);
    return;
  }

  if (url.pathname.startsWith("/api/definitions/mcp-servers/")) {
    requireAnyScope(principal, ["hub:ui"]);
    const id = decodeURIComponent(
      url.pathname.slice("/api/definitions/mcp-servers/".length),
    );
    if (method === "PUT") {
      const body = await readJsonBody(request);
      const server = parseMcpServerInput(id, body);
      await options.definitions.upsertMcpServer(server);
      options.onDefinitionsChanged?.();
      sendJson(response, 200, { mcp_server: server });
      return;
    }
    if (method === "DELETE") {
      const deleted = await options.definitions.deleteMcpServer(id);
      if (!deleted) {
        throw new HttpError(404, "not_found", `MCP server ${id} does not exist`);
      }
      options.onDefinitionsChanged?.();
      sendJson(response, 200, { ok: true });
      return;
    }
    methodNotAllowed(response, ["PUT", "DELETE"]);
    return;
  }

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
      requireAnyScope(principal, EVENT_READ_SCOPES);
      const sessionId = optionalQueryString(url, "session_id");
      const projectId = optionalQueryString(url, "project_id");
      const afterEventId = optionalQueryString(url, "after_event_id");
      const afterSeq = parseSeqParameter(url, "after_seq");
      const beforeSeq = parseSeqParameter(url, "before_seq");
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
        ...(beforeSeq === undefined ? {} : { before_seq: beforeSeq }),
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
    requireAnyScope(principal, EVENT_READ_SCOPES);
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
    requireAnyScope(principal, EVENT_READ_SCOPES);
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
    requireAnyScope(principal, EVENT_READ_SCOPES);
    const projectId = optionalQueryString(url, "project_id");
    const status = parseStatus(url);
    const limit = parseLimit(url);
    const query: {
      project_id?: string;
      status?: SessionStatus;
      limit?: number;
    } = {
      ...(projectId === undefined ? {} : { project_id: projectId }),
      ...(status === undefined ? {} : { status }),
      ...(limit === undefined ? {} : { limit }),
    };
    const sessions = await options.hub.listSessions(query);
    sendJson(response, 200, { sessions });
    return;
  }

  if (url.pathname === "/api/projects") {
    if (method === "GET") {
      requireAnyScope(principal, EVENT_READ_SCOPES);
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
    requireAnyScope(principal, EVENT_READ_SCOPES);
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
    requireAnyScope(principal, EVENT_READ_SCOPES);
    const projects = await options.hub.listProjects();
    const projectIds = projects.map((project) => project.project_id).sort();
    const scopes: MemoryScope[] = [
      "global",
      ...projectIds.map((projectId): MemoryScope => `project:${projectId}`),
    ];
    const summaries = await Promise.all(
      scopes.map((scope) => readMemoryScope(options.hub, scope)),
    );
    await resolveMemorySources(options.hub, summaries);
    sendJson(response, 200, { scopes: summaries });
    return;
  }

  if (url.pathname === "/api/memory-runs") {
    if (method === "POST") {
      requireAnyScope(principal, ["hub:memory"]);
      const payload = parseMemoryRunPayload(await readJsonBody(request));
      const run = await options.hub.appendMemoryRun(payload);
      sendJson(response, 201, { run });
      return;
    }
    if (method === "GET") {
      requireAnyScope(principal, EVENT_READ_SCOPES);
      const limit = parseLimit(url, 500) ?? 100;
      const runs = await options.hub.listMemoryRuns(limit);
      sendJson(response, 200, { runs });
      return;
    }
    methodNotAllowed(response, ["GET", "POST"]);
    return;
  }

  const memoryRunChangesMatch =
    /^\/api\/memory-runs\/([^/]+)\/changes$/.exec(url.pathname);
  if (memoryRunChangesMatch !== null) {
    if (method !== "GET") {
      methodNotAllowed(response, ["GET"]);
      return;
    }
    requireAnyScope(principal, EVENT_READ_SCOPES);
    const runId = decodePathSegment(memoryRunChangesMatch[1]!, "run_id");
    if ((await options.hub.getMemoryRun(runId)) === null) {
      throw new HttpError(404, "run_not_found", "Memory run does not exist");
    }
    const changes = await readMemoryRunChanges(options.hub, runId);
    sendJson(response, 200, { changes });
    return;
  }

  // Context snapshots are content addressed and must never be replaced or
  // removed: the Hub's general blob store allows both. This route only
  // creates a digest once and verifies the bytes on every read.
  const snapshotMatch = /^\/api\/snapshots\/([0-9a-f]{64})$/.exec(url.pathname);
  if (snapshotMatch !== null) {
    const digest = snapshotMatch[1]!;
    const key = "snapshots/v1/" + digest;
    if (method === "GET") {
      requireAnyScope(principal, ["hub:read", "hub:write", "hub:node", "hub:ui"]);
      const object = await options.hub.blobs.get(key);
      const actual = createHash("sha256").update(object.data).digest("hex");
      if (actual !== digest) {
        throw new HttpError(500, "snapshot_corrupt", "Snapshot does not match its digest");
      }
      response.statusCode = 200;
      response.setHeader("Content-Type", "application/json");
      response.setHeader("Content-Length", object.data.byteLength);
      response.end(Buffer.from(object.data));
      return;
    }
    if (method === "PUT") {
      requireAnyScope(principal, ["hub:write", "hub:node"]);
      const data = await readBody(request, MAX_BLOB_BYTES);
      if (data.length === 0) {
        throw new HttpError(400, "invalid_request", "Snapshot body is required");
      }
      const actual = createHash("sha256").update(data).digest("hex");
      if (actual !== digest) {
        throw new HttpError(400, "digest_mismatch", "Snapshot body does not match its digest");
      }
      if ((await options.hub.blobs.head(key)) !== null) {
        const existing = await options.hub.blobs.get(key);
        const stored = createHash("sha256").update(existing.data).digest("hex");
        if (stored !== digest) {
          throw new HttpError(409, "snapshot_conflict", "A different snapshot already uses this digest");
        }
        sendJson(response, 200, { digest, existed: true });
        return;
      }
      await options.hub.blobs.put(key, data, { contentType: "application/json" });
      sendJson(response, 201, { digest, existed: false });
      return;
    }
    methodNotAllowed(response, ["GET", "PUT"]);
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
        "hub:memory",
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
      requireAnyScope(principal, ["hub:write", "hub:memory"]);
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
  // One catalog classifies the failure by what went wrong; this transport
  // only projects it (status + envelope). See server/errors.ts.
  const failure = toHttpFailure(error);
  if (failure !== null) {
    if (failure.code === "unauthorized") {
      response.setHeader("WWW-Authenticate", "Bearer");
    }
    sendJson(response, failure.status, errorBody(failure.code, failure.message, failure.data));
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
