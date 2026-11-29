import { describe, expect, it } from "vitest";
import {
  WriterLockConflictError,
  WriterLockOwnershipError,
} from "../src/errors.js";
import { SessionWriterLock } from "../src/relay/writer-lock.js";

describe("SessionWriterLock", () => {
  it("rejects a second writer without replacing the lease", () => {
    const lock = new SessionWriterLock();
    const first = lock.acquire("session-1", "ui-a");

    expect(() => lock.acquire("session-1", "ui-b")).toThrow(
      WriterLockConflictError,
    );
    expect(lock.get("session-1")).toMatchObject({
      owner_id: "ui-a",
      token: first.token,
    });
  });

  it("releases only with the matching lease token and can be reacquired", () => {
    const lock = new SessionWriterLock();
    const first = lock.acquire("session-1", "ui-a");

    expect(() => lock.release("session-1", "wrong")).toThrow(
      WriterLockOwnershipError,
    );
    expect(lock.isHeld("session-1")).toBe(true);

    lock.release("session-1", first.token);
    expect(lock.isHeld("session-1")).toBe(false);

    const second = lock.acquire("session-1", "ui-b");
    expect(second.owner_id).toBe("ui-b");
    expect(second.token).not.toBe(first.token);
  });

  it("releases all leases owned by a disconnected client", () => {
    const lock = new SessionWriterLock();
    lock.acquire("session-1", "ui-a");
    lock.acquire("session-2", "ui-a");
    lock.acquire("session-3", "ui-b");

    expect(lock.releaseByOwner("ui-a").sort()).toEqual([
      "session-1",
      "session-2",
    ]);
    expect(lock.isHeld("session-1")).toBe(false);
    expect(lock.isHeld("session-3")).toBe(true);
  });
});
