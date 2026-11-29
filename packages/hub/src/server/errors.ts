import {
  HUB_ERROR_CODES,
  JsonRpcCallError,
  JSON_RPC_ERROR_CODES,
  ValidationError,
  type JsonRpcErrorObject,
} from "@pi-nest/shared";
import {
  AlreadySubscribedError,
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  HubError,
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

export function toJsonRpcError(error: unknown): JsonRpcErrorObject {
  if (error instanceof JsonRpcCallError) {
    return {
      code: error.code,
      message: error.message,
      ...(error.data === undefined ? {} : { data: error.data }),
    };
  }
  if (error instanceof ValidationError) {
    return {
      code: JSON_RPC_ERROR_CODES.invalidParams,
      message: error.message,
      data: { path: error.path },
    };
  }
  if (error instanceof WriterLockConflictError) {
    return {
      code: HUB_ERROR_CODES.writerLockConflict,
      message: error.message,
      data: {
        session_id: error.sessionId,
        locked_by: error.lockedBy,
        acquired_at: error.acquiredAt,
      },
    };
  }
  if (error instanceof WriterLockOwnershipError) {
    return {
      code: HUB_ERROR_CODES.writerLockConflict,
      message: error.message,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof NodeNotFoundError) {
    return {
      code: HUB_ERROR_CODES.nodeOffline,
      message: error.message,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeDisconnectedError) {
    return {
      code: HUB_ERROR_CODES.nodeOffline,
      message: error.message,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeAlreadyRegisteredError) {
    return {
      code: HUB_ERROR_CODES.nodeConflict,
      message: error.message,
      data: { node_id: error.nodeId },
    };
  }
  if (error instanceof NodeEpochConflictError) {
    return {
      code: HUB_ERROR_CODES.nodeConflict,
      message: error.message,
      data: { node_id: error.nodeId, epoch: error.epoch },
    };
  }
  if (error instanceof SessionGenerationConflictError) {
    return {
      code: HUB_ERROR_CODES.sessionGenerationConflict,
      message: error.message,
      data: {
        session_id: error.sessionId,
        expected_generation: error.expected,
        actual_generation: error.actual,
      },
    };
  }
  if (error instanceof SessionOwnerOnlineError) {
    return {
      code: HUB_ERROR_CODES.sessionOwnerOnline,
      message: error.message,
      data: { session_id: error.sessionId, node_id: error.nodeId },
    };
  }
  if (error instanceof StaleSessionGenerationError) {
    return {
      code: HUB_ERROR_CODES.staleSessionGeneration,
      message: error.message,
      data: {
        session_id: error.sessionId,
        generation: error.generation,
      },
    };
  }
  if (error instanceof StaleNodeEpochError) {
    return {
      code: HUB_ERROR_CODES.forbidden,
      message: error.message,
      data: { node_id: error.nodeId, epoch: error.epoch },
    };
  }
  if (error instanceof SessionBindingConflictError) {
    return {
      code: HUB_ERROR_CODES.nodeConflict,
      message: error.message,
      data: {
        session_id: error.sessionId,
        existing_node_id: error.existingNodeId,
        requested_node_id: error.requestedNodeId,
      },
    };
  }
  if (error instanceof InvalidCursorError) {
    return {
      code: HUB_ERROR_CODES.invalidCursor,
      message: error.message,
      data: {
        session_id: error.sessionId,
        event_id: error.eventId,
      },
    };
  }
  if (error instanceof SessionNotFoundError) {
    return {
      code: HUB_ERROR_CODES.sessionNotFound,
      message: error.message,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof NoSubscriberError) {
    return {
      code: HUB_ERROR_CODES.noSubscriber,
      message: error.message,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof AlreadySubscribedError) {
    return {
      code: HUB_ERROR_CODES.alreadySubscribed,
      message: error.message,
      data: { session_id: error.sessionId },
    };
  }
  if (error instanceof DuplicateEventError) {
    return {
      code: HUB_ERROR_CODES.duplicateEvent,
      message: error.message,
      data: { event_id: error.eventId },
    };
  }
  if (error instanceof ProjectAliasConflictError) {
    return {
      code: HUB_ERROR_CODES.projectAliasConflict,
      message: error.message,
      data: {
        alias: error.alias,
        existing_project_id: error.existingProjectId,
      },
    };
  }
  if (error instanceof ProjectNotFoundError) {
    return {
      code: JSON_RPC_ERROR_CODES.invalidParams,
      message: error.message,
      data: { project_id: error.projectId },
    };
  }
  if (error instanceof NodeProjectPathUnavailableError) {
    return {
      code: HUB_ERROR_CODES.projectPathUnavailable,
      message: error.message,
      data: {
        node_id: error.nodeId,
        project_id: error.projectId,
      },
    };
  }
  if (error instanceof CursorEventNotFoundError) {
    return {
      code: HUB_ERROR_CODES.invalidCursor,
      message: error.message,
      data: { event_id: error.eventId },
    };
  }
  if (error instanceof CursorRegressionError) {
    return {
      code: HUB_ERROR_CODES.invalidCursor,
      message: error.message,
      data: { cursor: error.cursorName },
    };
  }
  if (error instanceof AuthenticationError) {
    return {
      code: JSON_RPC_ERROR_CODES.invalidRequest,
      message: "Authentication required",
    };
  }
  if (error instanceof AuthorizationError) {
    return {
      code: HUB_ERROR_CODES.forbidden,
      message: error.message,
      data: { required_scopes: [...error.requiredScopes] },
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
