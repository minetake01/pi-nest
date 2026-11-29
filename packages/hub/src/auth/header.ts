import { AuthenticationError } from "./token-verifier.js";
import type { AuthPrincipal, TokenVerifier } from "./token-verifier.js";

const BEARER_PATTERN = /^Bearer[ \t]+(\S+)$/i;

/**
 * Extracts the credential from an HTTP Authorization header without performing
 * any network decision. Both the HTTP and WebSocket layers call this same
 * function, so credential parsing cannot drift between transports.
 */
export function extractBearerToken(
  authorization: string | undefined | null,
): string | null {
  if (authorization === undefined || authorization === null) {
    return null;
  }
  const match = BEARER_PATTERN.exec(authorization.trim());
  return match === null ? null : match[1]!;
}

export async function authenticateBearer(
  verifier: TokenVerifier,
  authorization: string | undefined | null,
): Promise<AuthPrincipal> {
  const token = extractBearerToken(authorization);
  if (token === null) {
    throw new AuthenticationError("Missing or malformed bearer token");
  }
  return verifier.verify(token);
}
