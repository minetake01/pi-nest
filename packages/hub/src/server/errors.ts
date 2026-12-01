import {
  HUB_ERROR_CODES,
  JsonRpcCallError,
  JSON_RPC_ERROR_CODES,
  ValidationError,
  type JsonRpcErrorObject,
} from "@pi-nest/shared";
import { InvalidGitRemoteUrlError } from "@pi-nest/shared";
import {
  AlreadySubscribedError,
  BlobNotFoundError,
  CursorConflictError,
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  HubError,
  InvalidBlobKeyError,
  InvalidCursorError,
  NodeAlreadyRegisteredError,
  NodeDisconnectedError,
  NodeEpochConflictError,
  NodeNotFoundError,
  NodeProjectPathUnavailableError,
  NoSubscriberError,
  ProjectAliasConflictError,
  ProjectNotFoundError,
  SessionBindingConflictError,
  SessionClosedError,
  SessionGenerationConflictError,
  SessionNotFoundError,
  SessionOwnerOnlineError,
  StaleNodeEpochError,
  StaleSessionGenerationError,
  WriterLockConflictError,
  WriterLockOwnershipError,
} from "../errors.js";
import {
  AuthenticationError,
  AuthorizationError,
} from "../auth/index.js";

/**
 * The single failure catalog. Every failure the Hub raises is classified once,
 * by what went wrong (the `code` string), and each transport projects that
 * classification onto its own wire format:
 *
 * - WebSocket (JSON-RPC): a numeric code inside ACP's server-error window plus
 *   the meaning code as `data.kind`.
 * - HTTP: a status code plus the meaning code in the error envelope.
 *
 * Adding a failure means adding it to this table; both transports pick it up.
 * A classification without an HTTP status defaults to 409 (a state conflict),
 * which is what most Hub failures are.
 */

export interface FailureClassification {
  /** The meaning code, shared by both transports (`data.kind` / envelope). */
  code: string;
  /** JSON-RPC numeric code for the WebSocket transport. */
  jsonRpcCode: number;
  /** HTTP status for the REST transport. */
  httpStatus: number;
  /** Structured data both transports echo back, when the failure carries it. */
  data?: Record<string, unknown>;
}

type Classified = FailureClassification | null;

/**
 * A failure a route states in HTTP terms directly (bad query parameter, an
 * oversized body, a route that does not exist, a corrupt projection source).
 * Its status is authoritative; the catalog only carries it through.
 */
export class HttpError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "HttpError";
    this.status = status;
    this.code = code;
  }
}

function classify(error: unknown): Classified {
  if (error instanceof HttpError) {
    return {
      code: error.code,
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidRequest,
      httpStatus: error.status,
    };
  }
  if (error instanceof JsonRpcCallError) {
    return {
      code: "rpc_error",
      jsonRpcCode: error.code,
      httpStatus: 400,
      ...(error.data === undefined
        ? {}
        : { data: error.data as Record<string, unknown> }),
    };
  }
  if (error instanceof ValidationError) {
    return {
      code: "invalid_request",
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidParams,
      httpStatus: 400,
      data: { path: error.path },
    };
  }
  if (error instanceof InvalidGitRemoteUrlError) {
    return {
      code: "invalid_git_remote",
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidParams,
      httpStatus: 400,
    };
  }
  if (error instanceof AuthenticationError) {
    return {
      code: "unauthorized",
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidRequest,
      httpStatus: 401,
    };
  }
  if (error instanceof AuthorizationError) {
    return {
      code: "forbidden",
      jsonRpcCode: HUB_ERROR_CODES.forbidden,
      httpStatus: 403,
      data: { required_scopes: [...error.requiredScopes] },
    };
  }
  if (error instanceof WriterLockConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.writerLockConflict,
      httpStatus: 409,
      data: {
        session_id: error.sessionId,
        locked_by: error.lockedBy,
        acquired_at: error.acquiredAt,
      },
    };
  }
  if (error instanceof WriterLockOwnershipError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.writerLockConflict,
      httpStatus: 409,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof NodeNotFoundError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.nodeOffline,
      httpStatus: 409,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeDisconnectedError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.nodeOffline,
      httpStatus: 502,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeAlreadyRegisteredError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.nodeConflict,
      httpStatus: 409,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeEpochConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.nodeConflict,
      httpStatus: 409,
      data: { node_id: error.nodeId, epoch: error.epoch },
    };
  }
  if (error instanceof SessionGenerationConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.sessionGenerationConflict,
      httpStatus: 409,
      data: {
        session_id: error.sessionId,
        expected_generation: error.expected,
        actual_generation: error.actual,
      },
    };
  }
  if (error instanceof SessionOwnerOnlineError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.sessionOwnerOnline,
      httpStatus: 409,
      data: { session_id: error.sessionId, node_id: error.nodeId },
    };
  }
  if (error instanceof StaleSessionGenerationError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.staleSessionGeneration,
      httpStatus: 409,
      data: {
        session_id: error.sessionId,
        generation: error.generation,
      },
    };
  }
  if (error instanceof StaleNodeEpochError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.forbidden,
      httpStatus: 409,
      data: { node_id: error.nodeId, epoch: error.epoch },
    };
  }
  if (error instanceof SessionBindingConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.nodeConflict,
      httpStatus: 409,
      data: {
        session_id: error.sessionId,
        existing_node_id: error.existingNodeId,
        requested_node_id: error.requestedNodeId,
      },
    };
  }
  if (error instanceof InvalidCursorError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.invalidCursor,
      httpStatus: 409,
      data: {
        session_id: error.sessionId,
        event_id: error.eventId,
      },
    };
  }
  if (error instanceof SessionNotFoundError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.sessionNotFound,
      httpStatus: 404,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof NoSubscriberError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.noSubscriber,
      httpStatus: 409,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof AlreadySubscribedError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.alreadySubscribed,
      httpStatus: 409,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof DuplicateEventError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.duplicateEvent,
      httpStatus: 409,
      data: { event_id: error.eventId },
    };
  }
  if (error instanceof ProjectAliasConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.projectAliasConflict,
      httpStatus: 409,
      data: {
        alias: error.alias,
        existing_project_id: error.existingProjectId,
      },
    };
  }
  if (error instanceof ProjectNotFoundError) {
    return {
      code: error.code,
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidParams,
      httpStatus: 404,
      data: { project_id: error.projectId },
    };
  }
  if (error instanceof NodeProjectPathUnavailableError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.projectPathUnavailable,
      httpStatus: 409,
      data: {
        node_id: error.nodeId,
        project_id: error.projectId,
      },
    };
  }
  if (error instanceof CursorEventNotFoundError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.invalidCursor,
      httpStatus: 409,
      data: { event_id: error.eventId },
    };
  }
  if (error instanceof CursorRegressionError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.invalidCursor,
      httpStatus: 409,
      data: { cursor: error.cursorName },
    };
  }
  if (error instanceof CursorConflictError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.invalidCursor,
      httpStatus: 409,
      data: { cursor: error.cursorName },
    };
  }
  if (error instanceof SessionClosedError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.hubError,
      httpStatus: 409,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof InvalidBlobKeyError) {
    return {
      code: error.code,
      jsonRpcCode: JSON_RPC_ERROR_CODES.invalidParams,
      httpStatus: 400,
      data: { key: error.key },
    };
  }
  if (error instanceof BlobNotFoundError) {
    return {
      code: error.code,
      jsonRpcCode: HUB_ERROR_CODES.hubError,
      httpStatus: 404,
      data: { key: error.key },
    };
  }
  return null;
}

/** The WebSocket projection: a JSON-RPC error object. */
export function toJsonRpcError(error: unknown): JsonRpcErrorObject {
  const classified = classify(error);
  if (classified !== null) {
    return {
      code: classified.jsonRpcCode,
      message: error instanceof Error ? error.message : String(error),
      ...(classified.data === undefined
        ? {}
        : {
            data: {
              ...classified.data,
              kind: classified.code,
            },
          }),
    };
  }
  if (error instanceof HubError) {
    return {
      code: HUB_ERROR_CODES.hubError,
      message: error.message,
      data: { kind: error.code },
    };
  }
  return {
    code: JSON_RPC_ERROR_CODES.internalError,
    message: "Internal server error",
  };
}

/** The HTTP projection: a status and the envelope body the route sends. */
export function toHttpFailure(
  error: unknown,
): { status: number; code: string; message: string; data?: Record<string, unknown> } | null {
  const classified = classify(error);
  if (classified === null) {
    return null;
  }
  return {
    status: classified.httpStatus,
    code: classified.code,
    message: error instanceof Error ? error.message : String(error),
    ...(classified.data === undefined ? {} : { data: classified.data }),
  };
}
