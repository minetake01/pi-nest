import { createHash, randomUUID } from "node:crypto";
import {
  mkdir,
  readFile,
  rename,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { dirname, isAbsolute, relative, resolve, sep } from "node:path";
import { InvalidBlobKeyError } from "../errors.js";
import type {
  BlobMetadata,
  BlobObject,
  BlobStore,
  PutBlobOptions,
} from "./interfaces.js";
import { BlobNotFoundError } from "../errors.js";

export const LOCAL_BLOB_METADATA_DIR = ".pi-nest-metadata";

interface StoredMetadata {
  contentType: string | null;
  etag: string;
  size: number;
  lastModified: string;
}

export function assertBlobKey(key: string): string {
  if (typeof key !== "string" || key.length === 0) {
    throw new InvalidBlobKeyError(key, "key is empty");
  }
  if (key.includes("\0")) {
    throw new InvalidBlobKeyError(key, "key contains NUL");
  }
  if (key.includes("\\")) {
    throw new InvalidBlobKeyError(key, "use forward slashes in keys");
  }
  if (key.startsWith("/") || key.endsWith("/")) {
    throw new InvalidBlobKeyError(key, "key must be a relative object path");
  }

  const segments = key.split("/");
  for (const segment of segments) {
    if (segment.length === 0 || segment === "." || segment === "..") {
      throw new InvalidBlobKeyError(key, "key contains an empty or dot segment");
    }
  }
  if (segments[0] === LOCAL_BLOB_METADATA_DIR) {
    throw new InvalidBlobKeyError(
      key,
      `${LOCAL_BLOB_METADATA_DIR} is reserved for blob metadata`,
    );
  }
  return key;
}

function metadataPath(root: string, key: string): string {
  const digest = createHash("sha256").update(key).digest("hex");
  return resolve(root, LOCAL_BLOB_METADATA_DIR, `${digest}.json`);
}

function targetPath(root: string, key: string): string {
  assertBlobKey(key);
  const target = resolve(root, ...key.split("/"));
  const relation = relative(root, target);
  if (
    relation.length === 0 ||
    relation === ".." ||
    relation.startsWith(`..${sep}`) ||
    isAbsolute(relation)
  ) {
    throw new InvalidBlobKeyError(key, "key escapes the blob root");
  }
  return target;
}

async function writeAtomically(path: string, data: Uint8Array | string): Promise<void> {
  await mkdir(dirname(path), { recursive: true });
  const temporary = `${path}.${randomUUID()}.tmp`;
  await writeFile(temporary, data);
  await rename(temporary, path);
}

async function readMetadata(
  root: string,
  key: string,
): Promise<StoredMetadata | null> {
  try {
    const raw = await readFile(metadataPath(root, key), "utf8");
    const parsed = JSON.parse(raw) as Partial<StoredMetadata>;
    if (
      typeof parsed.etag !== "string" ||
      typeof parsed.size !== "number" ||
      typeof parsed.lastModified !== "string" ||
      (parsed.contentType !== null && typeof parsed.contentType !== "string")
    ) {
      throw new Error("invalid stored blob metadata");
    }
    return {
      etag: parsed.etag,
      size: parsed.size,
      lastModified: parsed.lastModified,
      contentType: parsed.contentType ?? null,
    };
  } catch (error) {
    if (
      typeof error === "object" &&
      error !== null &&
      "code" in error &&
      (error as { code?: unknown }).code === "ENOENT"
    ) {
      return null;
    }
    throw error;
  }
}

export class LocalFsBlobStore implements BlobStore {
  private readonly root: string;

  constructor(rootDirectory: string) {
    if (rootDirectory.trim().length === 0) {
      throw new Error("Blob root directory must not be empty");
    }
    this.root = resolve(rootDirectory);
  }

  async put(
    key: string,
    data: Uint8Array,
    options: PutBlobOptions = {},
  ): Promise<BlobMetadata> {
    if (!(data instanceof Uint8Array)) {
      throw new TypeError("Blob data must be a Uint8Array");
    }
    const target = targetPath(this.root, key);
    const metadata: StoredMetadata = {
      contentType: options.contentType ?? "application/octet-stream",
      etag: createHash("sha256").update(data).digest("hex"),
      size: data.byteLength,
      lastModified: new Date().toISOString(),
    };

    try {
      await writeAtomically(target, data);
      await writeAtomically(
        metadataPath(this.root, key),
        `${JSON.stringify(metadata)}\n`,
      );
    } catch (error) {
      await rm(target, { force: true }).catch(() => undefined);
      await rm(metadataPath(this.root, key), { force: true }).catch(
        () => undefined,
      );
      throw error;
    }

    return {
      key,
      size: metadata.size,
      contentType: metadata.contentType,
      etag: metadata.etag,
      lastModified: metadata.lastModified,
    };
  }

  async get(key: string): Promise<BlobObject> {
    const target = targetPath(this.root, key);
    let data: Uint8Array;
    try {
      data = await readFile(target);
    } catch (error) {
      if (
        typeof error === "object" &&
        error !== null &&
        "code" in error &&
        (error as { code?: unknown }).code === "ENOENT"
      ) {
        throw new BlobNotFoundError(key);
      }
      throw error;
    }

    const metadata = await this.head(key);
    if (metadata === null) {
      throw new BlobNotFoundError(key);
    }
    return { ...metadata, data };
  }

  async head(key: string): Promise<BlobMetadata | null> {
    const target = targetPath(this.root, key);
    let information;
    try {
      information = await stat(target);
    } catch (error) {
      if (
        typeof error === "object" &&
        error !== null &&
        "code" in error &&
        (error as { code?: unknown }).code === "ENOENT"
      ) {
        return null;
      }
      throw error;
    }
    if (!information.isFile()) {
      throw new InvalidBlobKeyError(key, "target is not a regular file");
    }

    const stored = await readMetadata(this.root, key);
    return {
      key,
      size: information.size,
      contentType: stored?.contentType ?? null,
      etag: stored?.etag ?? null,
      lastModified: information.mtime.toISOString(),
    };
  }

  async delete(key: string): Promise<void> {
    const target = targetPath(this.root, key);
    await rm(target, { force: true });
    await rm(metadataPath(this.root, key), { force: true });
  }
}
