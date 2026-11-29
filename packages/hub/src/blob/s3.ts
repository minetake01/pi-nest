import {
  DeleteObjectCommand,
  GetObjectCommand,
  HeadObjectCommand,
  PutObjectCommand,
  S3Client,
  type S3ClientConfig,
} from "@aws-sdk/client-s3";
import { assertBlobKey } from "./local-fs.js";
import { BlobNotFoundError } from "../errors.js";
import type {
  BlobMetadata,
  BlobObject,
  BlobStore,
  PutBlobOptions,
} from "./interfaces.js";

export interface S3BlobStoreOptions {
  bucket: string;
  prefix?: string;
  client?: S3Client;
  region?: string;
  endpoint?: string;
  forcePathStyle?: boolean;
  credentials?: S3ClientConfig["credentials"];
}

function isNotFoundError(error: unknown): boolean {
  if (typeof error !== "object" || error === null) {
    return false;
  }
  const candidate = error as {
    name?: unknown;
    $metadata?: { httpStatusCode?: unknown };
  };
  return (
    candidate.$metadata?.httpStatusCode === 404 ||
    candidate.name === "NotFound" ||
    candidate.name === "NoSuchKey"
  );
}

function stripQuotes(value: string | undefined): string | null {
  if (value === undefined) {
    return null;
  }
  return value.replace(/^"|"$/g, "");
}

function lastModifiedOf(value: Date | undefined): string {
  if (!(value instanceof Date) || Number.isNaN(value.getTime())) {
    throw new Error("S3 response did not include LastModified");
  }
  return value.toISOString();
}

/**
 * S3-compatible BlobStore. Cloudflare R2 and MinIO are selected purely through
 * endpoint/region/credentials configuration; no vendor-specific code exists.
 */
export class S3BlobStore implements BlobStore {
  private readonly client: S3Client;
  private readonly bucket: string;
  private readonly prefix: string;

  constructor(options: S3BlobStoreOptions) {
    if (options.bucket.trim().length === 0) {
      throw new Error("S3 bucket must not be empty");
    }
    if (options.client === undefined && options.region === undefined) {
      throw new Error("S3 region is required when no client is injected");
    }

    this.bucket = options.bucket;
    this.prefix = (options.prefix ?? "").replace(/^\/+|\/+$/g, "");
    this.client =
      options.client ??
      new S3Client({
        ...(options.region === undefined ? {} : { region: options.region }),
        ...(options.endpoint === undefined
          ? {}
          : { endpoint: options.endpoint }),
        ...(options.forcePathStyle === undefined
          ? {}
          : { forcePathStyle: options.forcePathStyle }),
        ...(options.credentials === undefined
          ? {}
          : { credentials: options.credentials }),
      });
  }

  async put(
    key: string,
    data: Uint8Array,
    options: PutBlobOptions = {},
  ): Promise<BlobMetadata> {
    assertBlobKey(key);
    if (!(data instanceof Uint8Array)) {
      throw new TypeError("Blob data must be a Uint8Array");
    }

    await this.client.send(
      new PutObjectCommand({
        Bucket: this.bucket,
        Key: this.fullKey(key),
        Body: data,
        ContentType: options.contentType ?? "application/octet-stream",
      }),
    );

    const metadata = await this.head(key);
    if (metadata === null) {
      throw new BlobNotFoundError(key);
    }
    return metadata;
  }

  async get(key: string): Promise<BlobObject> {
    assertBlobKey(key);
    let response;
    try {
      response = await this.client.send(
        new GetObjectCommand({
          Bucket: this.bucket,
          Key: this.fullKey(key),
        }),
      );
    } catch (error) {
      if (isNotFoundError(error)) {
        throw new BlobNotFoundError(key);
      }
      throw error;
    }

    if (response.Body === undefined) {
      throw new BlobNotFoundError(key);
    }

    const data = await response.Body.transformToByteArray();
    if (response.ContentLength === undefined) {
      throw new Error("S3 GetObject response did not include ContentLength");
    }

    return {
      key,
      size: response.ContentLength,
      contentType: response.ContentType ?? null,
      etag: stripQuotes(response.ETag),
      lastModified: lastModifiedOf(response.LastModified),
      data,
    };
  }

  async head(key: string): Promise<BlobMetadata | null> {
    assertBlobKey(key);
    let response;
    try {
      response = await this.client.send(
        new HeadObjectCommand({
          Bucket: this.bucket,
          Key: this.fullKey(key),
        }),
      );
    } catch (error) {
      if (isNotFoundError(error)) {
        return null;
      }
      throw error;
    }

    if (response.ContentLength === undefined) {
      throw new Error("S3 HeadObject response did not include ContentLength");
    }

    return {
      key,
      size: response.ContentLength,
      contentType: response.ContentType ?? null,
      etag: stripQuotes(response.ETag),
      lastModified: lastModifiedOf(response.LastModified),
    };
  }

  async delete(key: string): Promise<void> {
    assertBlobKey(key);
    try {
      await this.client.send(
        new DeleteObjectCommand({
          Bucket: this.bucket,
          Key: this.fullKey(key),
        }),
      );
    } catch (error) {
      if (isNotFoundError(error)) {
        return;
      }
      throw error;
    }
  }

  private fullKey(key: string): string {
    return this.prefix.length === 0 ? key : `${this.prefix}/${key}`;
  }
}
