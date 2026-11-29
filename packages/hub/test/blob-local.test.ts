import { describe, expect, it } from "vitest";
import {
  BlobNotFoundError,
  InvalidBlobKeyError,
} from "../src/errors.js";
import { LocalFsBlobStore } from "../src/blob/local-fs.js";
import { withTempDir } from "./support/events.js";

describe("LocalFsBlobStore", () => {
  it("round-trips put/get/head/delete", async () => {
    await withTempDir(async (directory) => {
      const store = new LocalFsBlobStore(directory);
      const key = "memory/2026/unit.txt";
      const data = new TextEncoder().encode("hello blob");

      const put = await store.put(key, data, {
        contentType: "text/plain",
      });
      expect(put).toMatchObject({
        key,
        size: data.byteLength,
        contentType: "text/plain",
      });
      expect(put.etag).toMatch(/^[0-9a-f]{64}$/);

      const head = await store.head(key);
      expect(head).toMatchObject({
        key,
        size: data.byteLength,
        contentType: "text/plain",
      });

      const object = await store.get(key);
      expect(new TextDecoder().decode(object.data)).toBe("hello blob");
      expect(object.contentType).toBe("text/plain");

      await store.delete(key);
      expect(await store.head(key)).toBeNull();
      await expect(store.get(key)).rejects.toBeInstanceOf(BlobNotFoundError);
      await store.delete(key);
    });
  });

  it("updates both bytes and metadata on overwrite", async () => {
    await withTempDir(async (directory) => {
      const store = new LocalFsBlobStore(directory);
      const key = "a/object.bin";
      await store.put(key, new Uint8Array([1, 2, 3]), {
        contentType: "application/octet-stream",
      });
      const next = await store.put(key, new Uint8Array([9]), {
        contentType: "text/plain",
      });
      expect(next.size).toBe(1);
      expect(next.contentType).toBe("text/plain");
      const object = await store.get(key);
      expect([...object.data]).toEqual([9]);
    });
  });

  it("rejects keys that escape or collide with metadata", async () => {
    await withTempDir(async (directory) => {
      const store = new LocalFsBlobStore(directory);
      for (const key of [
        "../escape",
        "/absolute",
        "a//b",
        "a/./b",
        "a/../b",
        ".pi-nest-metadata/x",
        "a\\b",
      ]) {
        await expect(
          store.put(key, new Uint8Array([1])),
        ).rejects.toBeInstanceOf(InvalidBlobKeyError);
      }
    });
  });
});
