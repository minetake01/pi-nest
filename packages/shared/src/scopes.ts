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
  "hub:memory",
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

/**
 * What any reader of the event log may present, on any transport. This is the
 * one place the reader set is named: a new reader credential (as `hub:memory`
 * was) joins every read route by editing this array, and a transport that
 * deliberately excludes one says so against this constant instead of
 * restating the list.
 */
export const EVENT_READ_SCOPES: readonly HubScope[] = [
  "hub:read",
  "hub:node",
  "hub:ui",
  "hub:memory",
];

/**
 * The scopes that may connect at all. `hub:memory` is absent on purpose: the
 * Memory Runner is an unattended HTTP-only host — it has no session to route
 * and no live session to join, so the WebSocket relay is closed to it. A
 * runner that one day needs the socket should arrive as a reason, not as an
 * edit to this list.
 */
export const WS_CONNECT_SCOPES: readonly HubScope[] = [
  "hub:read",
  "hub:write",
  "hub:node",
  "hub:ui",
];
