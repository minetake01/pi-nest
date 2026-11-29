export class HubError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = new.target.name;
    this.code = code;
  }
}

export class DuplicateEventError extends HubError {
  readonly eventId: string;

  constructor(eventId: string) {
    super("duplicate_event", `Event ${eventId} already exists; the canonical log is append-only`);
    this.eventId = eventId;
  }
}

export class InvalidCursorError extends HubError {
  readonly eventId: string;
  readonly sessionId: string;

  constructor(sessionId: string, eventId: string, reason: string) {
    super(
      "invalid_cursor",
      `Cannot resume session ${sessionId} after event ${eventId}: ${reason}`,
    );
    this.sessionId = sessionId;
    this.eventId = eventId;
  }
}

export class ProjectNotFoundError extends HubError {
  readonly projectId: string;

  constructor(projectId: string) {
    super("project_not_found", `Project ${projectId} does not exist`);
    this.projectId = projectId;
  }
}

export class ProjectAliasConflictError extends HubError {
  readonly alias: string;
  readonly existingProjectId: string;

  constructor(alias: string, existingProjectId: string) {
    super(
      "project_alias_conflict",
      `Alias ${alias} already belongs to project ${existingProjectId}`,
    );
    this.alias = alias;
    this.existingProjectId = existingProjectId;
  }
}

export class CursorRegressionError extends HubError {
  readonly cursorName: string;

  constructor(cursorName: string, current: string, next: string) {
    super(
      "cursor_regression",
      `Cursor ${cursorName} cannot move backwards from ${current} to ${next}`,
    );
    this.cursorName = cursorName;
  }
}

export class CursorEventNotFoundError extends HubError {
  readonly eventId: string;

  constructor(eventId: string) {
    super(
      "cursor_event_not_found",
      `Cursor cannot reference unknown event ${eventId}`,
    );
    this.eventId = eventId;
  }
}

export class CursorConflictError extends HubError {
  readonly cursorName: string;
  readonly expected: string | null;
  readonly actual: string | null;

  constructor(
    cursorName: string,
    expected: string | null,
    actual: string | null,
  ) {
    super(
      "cursor_conflict",
      `Cursor ${cursorName} compare-and-swap failed: expected ${String(expected)}, actual ${String(actual)}`,
    );
    this.cursorName = cursorName;
    this.expected = expected;
    this.actual = actual;
  }
}

export class SessionClosedError extends HubError {
  readonly sessionId: string;

  constructor(sessionId: string) {
    super("session_closed", `Session ${sessionId} has already ended`);
    this.sessionId = sessionId;
  }
}

export class InvalidBlobKeyError extends HubError {
  readonly key: string;

  constructor(key: string, reason: string) {
    super("invalid_blob_key", `Invalid blob key ${JSON.stringify(key)}: ${reason}`);
    this.key = key;
  }
}

export class BlobNotFoundError extends HubError {
  readonly key: string;

  constructor(key: string) {
    super("blob_not_found", `Blob ${key} does not exist`);
    this.key = key;
  }
}

export class NodeAlreadyRegisteredError extends HubError {
  readonly nodeId: string;

  constructor(nodeId: string) {
    super(
      "node_already_registered",
      `Node ${nodeId} is already registered on another connection`,
    );
    this.nodeId = nodeId;
  }
}

export class NodeNotFoundError extends HubError {
  readonly nodeId: string;

  constructor(nodeId: string) {
    super("node_not_found", `Node ${nodeId} is not connected`);
    this.nodeId = nodeId;
  }
}

export class SessionBindingConflictError extends HubError {
  readonly sessionId: string;
  readonly existingNodeId: string;
  readonly requestedNodeId: string;

  constructor(
    sessionId: string,
    existingNodeId: string,
    requestedNodeId: string,
  ) {
    super(
      "session_binding_conflict",
      `Session ${sessionId} is already owned by node ${existingNodeId}; node ${requestedNodeId} cannot claim it`,
    );
    this.sessionId = sessionId;
    this.existingNodeId = existingNodeId;
    this.requestedNodeId = requestedNodeId;
  }
}

export class SessionNotFoundError extends HubError {
  readonly sessionId: string;

  constructor(sessionId: string) {
    super("session_not_found", `Session ${sessionId} is not known to the Hub`);
    this.sessionId = sessionId;
  }
}

export class WriterLockConflictError extends HubError {
  readonly sessionId: string;
  readonly lockedBy: string;
  readonly acquiredAt: string;

  constructor(sessionId: string, lockedBy: string, acquiredAt: string) {
    super(
      "writer_lock_conflict",
      `Session ${sessionId} already has an active writer (${lockedBy}) since ${acquiredAt}`,
    );
    this.sessionId = sessionId;
    this.lockedBy = lockedBy;
    this.acquiredAt = acquiredAt;
  }
}

export class WriterLockOwnershipError extends HubError {
  readonly sessionId: string;

  constructor(sessionId: string, reason: string) {
    super("writer_lock_ownership", `Cannot release session ${sessionId}: ${reason}`);
    this.sessionId = sessionId;
  }
}

export class NodeDisconnectedError extends HubError {
  readonly nodeId: string;

  constructor(nodeId: string) {
    super("node_disconnected", `Node ${nodeId} disconnected before responding`);
    this.nodeId = nodeId;
  }
}

export class NoSubscriberError extends HubError {
  readonly sessionId: string;

  constructor(sessionId: string) {
    super(
      "no_subscriber",
      `No UI client is subscribed to session ${sessionId}`,
    );
    this.sessionId = sessionId;
  }
}

export class AlreadySubscribedError extends HubError {
  readonly sessionId: string;

  constructor(sessionId: string) {
    super(
      "already_subscribed",
      `This connection is already subscribed to session ${sessionId}`,
    );
    this.sessionId = sessionId;
  }
}

export class NodeProjectPathUnavailableError extends HubError {
  readonly nodeId: string;
  readonly projectId: string;

  constructor(nodeId: string, projectId: string) {
    super(
      "project_path_unavailable",
      `Node ${nodeId} has no local path registered for project ${projectId}`,
    );
    this.nodeId = nodeId;
    this.projectId = projectId;
  }
}

export class SessionGenerationConflictError extends HubError {
  readonly sessionId: string;
  readonly expected: number;
  readonly actual: number;

  constructor(sessionId: string, expected: number, actual: number) {
    super(
      "session_generation_conflict",
      `Session ${sessionId} is at generation ${actual}, not ${expected}`,
    );
    this.sessionId = sessionId;
    this.expected = expected;
    this.actual = actual;
  }
}

export class SessionOwnerOnlineError extends HubError {
  readonly sessionId: string;
  readonly nodeId: string;

  constructor(sessionId: string, nodeId: string) {
    super(
      "session_owner_online",
      `Session ${sessionId} is still active on online node ${nodeId}`,
    );
    this.sessionId = sessionId;
    this.nodeId = nodeId;
  }
}

export class StaleSessionGenerationError extends HubError {
  readonly sessionId: string;
  readonly generation: number;

  constructor(sessionId: string, generation: number) {
    super(
      "stale_session_generation",
      `Event for session ${sessionId} carries stale generation ${generation}`,
    );
    this.sessionId = sessionId;
    this.generation = generation;
  }
}

export class NodeEpochConflictError extends HubError {
  readonly nodeId: string;
  readonly epoch: number;

  constructor(nodeId: string, epoch: number) {
    super(
      "node_epoch_conflict",
      `Node ${nodeId} is already registered with an epoch newer than ${epoch}`,
    );
    this.nodeId = nodeId;
    this.epoch = epoch;
  }
}

export class StaleNodeEpochError extends HubError {
  readonly nodeId: string;
  readonly epoch: number;

  constructor(nodeId: string, epoch: number) {
    super(
      "stale_node_epoch",
      `Node ${nodeId} connection epoch ${epoch} is no longer active`,
    );
    this.nodeId = nodeId;
    this.epoch = epoch;
  }
}

