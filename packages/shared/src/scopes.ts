/**
 * Scopes are deliberately small and orthogonal. `hub:node` is bound to one
 * node identity by the bearer token record; `hub:ui` is what interactive
 * clients use. `hub:read` and `hub:write` are administrative grants.
 */
export const HUB_SCOPES = [
  "hub:read",
  "hub:write",
  "hub:node",
  "hub:ui",
  "hub:meta",
] as const;

export type HubScope = (typeof HUB_SCOPES)[number];

const HUB_SCOPE_SET: ReadonlySet<string> = new Set(HUB_SCOPES);

export function isHubScope(value: string): value is HubScope {
  return HUB_SCOPE_SET.has(value);
}

export function hasScope(
  scopes: readonly string[],
  scope: HubScope,
): boolean {
  return scopes.includes(scope);
}

export function hasAnyScope(
  scopes: readonly string[],
  required: readonly HubScope[],
): boolean {
  return required.some((scope) => scopes.includes(scope));
}
