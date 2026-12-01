import { hasAnyScope, type HubScope } from "@pi-nest/shared";

export interface AuthPrincipal {
  subject: string;
  scopes: readonly string[];
  /** Present for node-bound tokens; the Hub refuses writes for another node. */
  nodeId?: string;
}

/**
 * Bearer and OIDC implementations both reduce to this one async verification
 * boundary. The Hub server never knows which credential system is behind it.
 */
export interface TokenVerifier {
  verify(token: string): Promise<AuthPrincipal>;
}

/**
 * OIDC verification adds the issuer/audience binding that a plain static
 * bearer token does not have. Implementations (JWKS-backed or otherwise) plug
 * into the same Hub server through TokenVerifier.
 */
export interface OidcTokenVerifier extends TokenVerifier {
  readonly issuer: string;
  readonly audience: string;
}

export class AuthenticationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "AuthenticationError";
  }
}

export class AuthorizationError extends Error {
  readonly requiredScopes: readonly string[];

  constructor(message: string, requiredScopes: readonly string[]) {
    super(message);
    this.name = "AuthorizationError";
    this.requiredScopes = requiredScopes;
  }
}

/**
 * The scope check both transports call. The vocabulary it matches lives in
 * shared/scopes.ts; only the error stays Hub-shaped.
 */
export function requireAnyScope(
  principal: AuthPrincipal,
  requiredScopes: readonly HubScope[],
): void {
  if (hasAnyScope(principal.scopes, requiredScopes)) {
    return;
  }
  throw new AuthorizationError(
    `This credential lacks one of the required scopes: ${requiredScopes.join(", ")}`,
    requiredScopes,
  );
}
