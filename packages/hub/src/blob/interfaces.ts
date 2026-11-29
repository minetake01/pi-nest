export interface BlobMetadata {
  key: string;
  size: number;
  contentType: string | null;
  etag: string | null;
  lastModified: string;
}

export interface BlobObject extends BlobMetadata {
  data: Uint8Array;
}

export interface PutBlobOptions {
  contentType?: string;
}

/**
 * The only storage surface the Hub and its plugins depend on. S3, R2, MinIO,
 * and the local filesystem all implement exactly these four operations.
 */
export interface BlobStore {
  put(
    key: string,
    data: Uint8Array,
    options?: PutBlobOptions,
  ): Promise<BlobMetadata>;
  get(key: string): Promise<BlobObject>;
  head(key: string): Promise<BlobMetadata | null>;
  delete(key: string): Promise<void>;
}
