import {
  ValidationError,
  newUuidv7,
  nowRfc3339,
} from "@pi-nest/shared";
import {
  WriterLockConflictError,
  WriterLockOwnershipError,
} from "../errors.js";

export interface WriterLease {
  session_id: string;
  owner_id: string;
  token: string;
  acquired_at: string;
}

function requireIdentifier(value: string, label: string): string {
  if (typeof value !== "string" || value.trim().length === 0) {
    throw new ValidationError(label, "must not be blank");
  }
  return value;
}

/**
 * One active turn writer per session. Acquisition never replaces the current
 * lease: a second writer receives an immediate conflict error, which the relay
 * returns as a JSON-RPC error without disturbing the active turn.
 */
export class SessionWriterLock {
  private readonly leases = new Map<string, WriterLease>();

  acquire(sessionId: string, ownerId: string): WriterLease {
    requireIdentifier(sessionId, "session_id");
    requireIdentifier(ownerId, "owner_id");

    const current = this.leases.get(sessionId);
    if (current !== undefined) {
      throw new WriterLockConflictError(
        sessionId,
        current.owner_id,
        current.acquired_at,
      );
    }

    const lease: WriterLease = {
      session_id: sessionId,
      owner_id: ownerId,
      token: newUuidv7(),
      acquired_at: nowRfc3339(),
    };
    this.leases.set(sessionId, lease);
    return { ...lease };
  }

  release(sessionId: string, token: string): void {
    const current = this.leases.get(sessionId);
    if (current === undefined) {
      throw new WriterLockOwnershipError(
        sessionId,
        "no active writer lease exists",
      );
    }
    if (current.token !== token) {
      throw new WriterLockOwnershipError(
        sessionId,
        "the lease token does not match the active writer",
      );
    }
    this.leases.delete(sessionId);
  }

  releaseByOwner(ownerId: string): string[] {
    const released: string[] = [];
    for (const [sessionId, lease] of this.leases) {
      if (lease.owner_id === ownerId) {
        this.leases.delete(sessionId);
        released.push(sessionId);
      }
    }
    return released;
  }

  get(sessionId: string): WriterLease | null {
    const lease = this.leases.get(sessionId);
    return lease === undefined ? null : { ...lease };
  }

  isHeld(sessionId: string): boolean {
    return this.leases.has(sessionId);
  }

  get size(): number {
    return this.leases.size;
  }
}

/**
 * Serializes append and subscribe operations in one Hub process. The subscribe
 * path reads the catch-up page and installs the live sink inside the same
 * critical section, so an event can never slip between replay and live delivery.
 */
export class SerialQueue {
  private tail: Promise<unknown> = Promise.resolve();

  run<T>(task: () => Promise<T>): Promise<T> {
    const result = this.tail.then(task, task);
    this.tail = result.then(
      () => undefined,
      () => undefined,
    );
    return result;
  }
}
