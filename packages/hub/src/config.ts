import { join } from "node:path";
import {
  ValidationError,
  expectArray,
  expectRecord,
  expectString,
  expectStringArray,
} from "@pi-nest/shared";
import type { BearerTokenRecord } from "./auth/index.js";
import { StaticBearerTokenVerifier, type TokenVerifier } from "./auth/index.js";
import { LocalFsBlobStore } from "./blob/local-fs.js";
import { S3BlobStore } from "./blob/s3.js";
import type { BlobStore } from "./blob/interfaces.js";
import { SqliteHubDatabase } from "./db/sqlite.js";
import { Hub } from "./hub.js";

export class ConfigurationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ConfigurationError";
  }
}

export type BlobConfig =
  | { driver: "local"; root: string }
  | {
      driver: "s3";
      bucket: string;
      region: string;
      endpoint?: string;
      prefix?: string;
      forcePathStyle?: boolean;
    };

export interface HubConfig {
  host: string;
  port: number;
  databasePath: string;
  blob: BlobConfig;
  tokens: BearerTokenRecord[];
  nodeRequestTimeoutMs: number;
  heartbeatIntervalMs: number;
  heartbeatTimeoutMs: number;
}

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (value === undefined || value.trim().length === 0) {
    throw new ConfigurationError(`${name} is required`);
  }
  return value.trim();
}

function parsePort(env: NodeJS.ProcessEnv): number {
  const raw = env["PI_NEST_HUB_PORT"] ?? "8080";
  const port = Number(raw);
  if (!Number.isSafeInteger(port) || port < 0 || port > 65535) {
    throw new ConfigurationError(
      `PI_NEST_HUB_PORT must be an integer between 0 and 65535: ${raw}`,
    );
  }
  return port;
}

function parsePositiveInteger(
  env: NodeJS.ProcessEnv,
  name: string,
  fallback: number,
): number {
  const raw = env[name];
  if (raw === undefined) {
    return fallback;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 1) {
    throw new ConfigurationError(`${name} must be a positive integer: ${raw}`);
  }
  return value;
}

function parseBooleanFlag(
  env: NodeJS.ProcessEnv,
  name: string,
): boolean | undefined {
  const raw = env[name];
  if (raw === undefined) {
    return undefined;
  }
  if (raw === "true") {
    return true;
  }
  if (raw === "false") {
    return false;
  }
  throw new ConfigurationError(`${name} must be true or false: ${raw}`);
}

function parseTokens(env: NodeJS.ProcessEnv): BearerTokenRecord[] {
  const raw = required(env, "PI_NEST_HUB_BEARER_TOKENS");
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw) as unknown;
  } catch {
    throw new ConfigurationError(
      "PI_NEST_HUB_BEARER_TOKENS must be a JSON array",
    );
  }

  try {
    const values = expectArray(parsed, "PI_NEST_HUB_BEARER_TOKENS");
    if (values.length === 0) {
      throw new ConfigurationError(
        "PI_NEST_HUB_BEARER_TOKENS must contain at least one token",
      );
    }
    return values.map((value, index) => {
      const record = expectRecord(
        value,
        `PI_NEST_HUB_BEARER_TOKENS[${index}]`,
      );
      const scopes = record["scopes"];
      const nodeId = record["node_id"];
      return {
        token: expectString(
          record["token"],
          `PI_NEST_HUB_BEARER_TOKENS[${index}].token`,
        ),
        subject: expectString(
          record["subject"],
          `PI_NEST_HUB_BEARER_TOKENS[${index}].subject`,
        ),
        ...(scopes === undefined
          ? {}
          : {
              scopes: expectStringArray(
                scopes,
                `PI_NEST_HUB_BEARER_TOKENS[${index}].scopes`,
              ),
            }),
        ...(nodeId === undefined
          ? {}
          : {
              node_id: expectString(
                nodeId,
                `PI_NEST_HUB_BEARER_TOKENS[${index}].node_id`,
              ),
            }),
      };
    });
  } catch (error) {
    if (error instanceof ConfigurationError) {
      throw error;
    }
    if (error instanceof ValidationError) {
      throw new ConfigurationError(error.message);
    }
    throw error;
  }
}

function parseBlobConfig(env: NodeJS.ProcessEnv, dataDir: string): BlobConfig {
  const driver = env["PI_NEST_HUB_BLOB_DRIVER"] ?? "local";
  if (driver === "local") {
    return {
      driver: "local",
      root: env["PI_NEST_HUB_BLOB_DIR"] ?? join(dataDir, "blobs"),
    };
  }
  if (driver === "s3") {
    const endpoint = env["PI_NEST_HUB_S3_ENDPOINT"];
    const prefix = env["PI_NEST_HUB_S3_PREFIX"];
    const forcePathStyle = parseBooleanFlag(
      env,
      "PI_NEST_HUB_S3_FORCE_PATH_STYLE",
    );
    return {
      driver: "s3",
      bucket: required(env, "PI_NEST_HUB_S3_BUCKET"),
      region: required(env, "PI_NEST_HUB_S3_REGION"),
      ...(endpoint === undefined ? {} : { endpoint }),
      ...(prefix === undefined ? {} : { prefix }),
      ...(forcePathStyle === undefined ? {} : { forcePathStyle }),
    };
  }
  throw new ConfigurationError(
    `PI_NEST_HUB_BLOB_DRIVER must be local or s3: ${driver}`,
  );
}

export function loadHubConfig(
  env: NodeJS.ProcessEnv = process.env,
): HubConfig {
  const dataDir = env["PI_NEST_HUB_DATA_DIR"] ?? "./data";
  return {
    host: env["PI_NEST_HUB_HOST"] ?? "127.0.0.1",
    port: parsePort(env),
    databasePath:
      env["PI_NEST_HUB_DB_PATH"] ?? join(dataDir, "hub.sqlite"),
    blob: parseBlobConfig(env, dataDir),
    tokens: parseTokens(env),
    nodeRequestTimeoutMs: parsePositiveInteger(
      env,
      "PI_NEST_HUB_NODE_TIMEOUT_MS",
      30_000,
    ),
    heartbeatIntervalMs: parsePositiveInteger(
      env,
      "PI_NEST_HUB_HEARTBEAT_INTERVAL_MS",
      15_000,
    ),
    heartbeatTimeoutMs: parsePositiveInteger(
      env,
      "PI_NEST_HUB_HEARTBEAT_TIMEOUT_MS",
      45_000,
    ),
  };
}

export function createBlobStore(config: BlobConfig): BlobStore {
  if (config.driver === "local") {
    return new LocalFsBlobStore(config.root);
  }
  return new S3BlobStore({
    bucket: config.bucket,
    region: config.region,
    ...(config.endpoint === undefined ? {} : { endpoint: config.endpoint }),
    ...(config.prefix === undefined ? {} : { prefix: config.prefix }),
    ...(config.forcePathStyle === undefined
      ? {}
      : { forcePathStyle: config.forcePathStyle }),
  });
}

export interface HubRuntime {
  hub: Hub;
  verifier: TokenVerifier;
}

export async function createHubRuntime(config: HubConfig): Promise<HubRuntime> {
  const database = new SqliteHubDatabase(config.databasePath);
  const blobs = createBlobStore(config.blob);
  const hub = await Hub.open({ database, blobs });
  const verifier = new StaticBearerTokenVerifier(config.tokens);
  return { hub, verifier };
}
