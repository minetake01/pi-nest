import { createHash, timingSafeEqual } from "node:crypto";
import { AuthenticationError } from "./token-verifier.js";
import type { AuthPrincipal, TokenVerifier } from "./token-verifier.js";

export interface BearerTokenRecord {
  token: string;
  subject: string;
  scopes?: readonly string[];
  /** Binds this credential to one node identity. */
  node_id?: string;
}

interface StoredPrincipal {
  hash: Buffer;
  principal: AuthPrincipal;
}

function hashToken(token: string): Buffer {
  return createHash("sha256").update(token, "utf8").digest();
}

function validateRecord(record: BearerTokenRecord): void {
  if (record.token.length === 0) {
    throw new Error("Bearer token must not be empty");
  }
  if (/\s/.test(record.token)) {
    throw new Error("Bearer token must not contain whitespace");
  }
  if (record.subject.trim().length === 0) {
    throw new Error("Bearer token subject must not be empty");
  }
  if (record.node_id !== undefined && record.node_id.trim().length === 0) {
    throw new Error("Bearer token node_id must not be empty");
  }
}

function copyPrincipal(principal: AuthPrincipal): AuthPrincipal {
  return {
    subject: principal.subject,
    scopes: [...principal.scopes],
    ...(principal.nodeId === undefined ? {} : { nodeId: principal.nodeId }),
  };
}

/**
 * Static bearer tokens are the Phase 1 credential mechanism. Verification
 * hashes the presented token and compares every stored digest in constant time,
 * so lookup timing does not reveal which tokens exist.
 */
export class StaticBearerTokenVerifier implements TokenVerifier {
  private readonly principals: readonly StoredPrincipal[];

  constructor(records: readonly BearerTokenRecord[]) {
    if (records.length === 0) {
      throw new Error("At least one bearer token is required");
    }

    const seen = new Set<string>();
    const principals: StoredPrincipal[] = [];
    for (const record of records) {
      validateRecord(record);
      const digest = hashToken(record.token).toString("hex");
      if (seen.has(digest)) {
        throw new Error(`Duplicate bearer token for subject ${record.subject}`);
      }
      seen.add(digest);
      principals.push({
        hash: Buffer.from(digest, "hex"),
        principal: {
          subject: record.subject,
          scopes: [...(record.scopes ?? [])],
          ...(record.node_id === undefined ? {} : { nodeId: record.node_id }),
        },
      });
    }
    this.principals = principals;
  }

  async verify(token: string): Promise<AuthPrincipal> {
    if (token.length === 0) {
      throw new AuthenticationError("Bearer token is empty");
    }
    const presented = hashToken(token);
    let matched: AuthPrincipal | null = null;
    for (const candidate of this.principals) {
      if (
        candidate.hash.length === presented.length &&
        timingSafeEqual(candidate.hash, presented)
      ) {
        matched = candidate.principal;
      }
    }
    if (matched === null) {
      throw new AuthenticationError("Bearer token is not recognized");
    }
    return copyPrincipal(matched);
  }
}
