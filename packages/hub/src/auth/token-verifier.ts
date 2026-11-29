export interface AuthPrincipal {
  subject: string;
  scopes: readonly string[];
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
