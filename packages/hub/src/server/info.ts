import { readFileSync } from "node:fs";
import { expectRecord, expectString } from "@pi-nest/shared";

/**
 * The Hub's own version, from its package manifest. Both `src/server` and
 * `dist/server` sit two levels below the package root, so the same relative
 * path holds for the sources under test and the built server.
 */
export const HUB_VERSION: string = expectString(
  expectRecord(
    JSON.parse(
      readFileSync(new URL("../../package.json", import.meta.url), "utf8"),
    ) as unknown,
    "package.json",
  )["version"],
  "package.json.version",
);

/** What `GET /api/hub` says about the running process. */
export interface HubInfo {
  version: string;
  started_at: string;
}
