import { ValidationError } from "@pi-nest/shared";
import { createHash } from "node:crypto";
import type { BlobStore } from "../blob/interfaces.js";

export interface DefinitionFile {
  path: string;
  content_base64: string;
  sha256: string;
}

export interface SkillDefinition {
  id: string;
  name: string;
  description: string;
  source: "folder" | "command";
  install_command: string | null;
  files: DefinitionFile[];
  updated_at: string;
  version: number;
}

export interface McpServerDefinition {
  id: string;
  name: string;
  command: string[];
  env: Record<string, string>;
  url: string | null;
  headers: Record<string, string>;
  files: DefinitionFile[];
  updated_at: string;
  version: number;
}

export interface DefinitionsManifest {
  version: 1;
  updated_at: string;
  skills: SkillDefinition[];
  mcp_servers: McpServerDefinition[];
}

const INDEX_KEY = "definitions/index.json";
const MAX_FILE_BYTES = 4 * 1024 * 1024;
const ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

export function emptyManifest(): DefinitionsManifest {
  return { version: 1, updated_at: new Date(0).toISOString(), skills: [], mcp_servers: [] };
}

function expectRecord(value: unknown, path: string): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new ValidationError(path, "expected an object");
  }
  return value as Record<string, unknown>;
}

function expectString(value: unknown, path: string): string {
  if (typeof value !== "string") {
    throw new ValidationError(path, "expected a string");
  }
  return value;
}

function parseFiles(value: unknown): DefinitionFile[] {
  if (value === undefined) return [];
  if (!Array.isArray(value)) {
    throw new ValidationError("files", "expected an array");
  }
  const files: DefinitionFile[] = [];
  for (const [index, item] of value.entries()) {
    const record = expectRecord(item, `files[${index}]`);
    const path = expectString(record["path"], `files[${index}].path`);
    const normalized = path.replace(/\\/g, "/").replace(/^\/+/, "");
    if (normalized.length === 0 || normalized.split("/").some((part) => part === "" || part === ".." || part === ".")) {
      throw new ValidationError(`files[${index}].path`, "path must stay inside the definition folder");
    }
    const content = expectString(record["content_base64"], `files[${index}].content_base64`);
    const size = Buffer.from(content, "base64").byteLength;
    if (size > MAX_FILE_BYTES) {
      throw new ValidationError(`files[${index}].content_base64`, "file exceeds the 4MB limit");
    }
    files.push({
      path: normalized,
      content_base64: content,
      sha256: createHash("sha256").update(Buffer.from(content, "base64")).digest("hex"),
    });
  }
  return files;
}

function parseStringMap(value: unknown, path: string): Record<string, string> {
  if (value === undefined) return {};
  const record = expectRecord(value, path);
  const result: Record<string, string> = {};
  for (const [key, item] of Object.entries(record)) {
    result[key] = expectString(item, `${path}.${key}`);
  }
  return result;
}

export function parseSkillInput(id: string, value: unknown): SkillDefinition {
  if (!ID_PATTERN.test(id)) {
    throw new ValidationError("id", "id must be a short slug");
  }
  const record = expectRecord(value, "skill");
  const source = record["source"] === "command" ? "command" : "folder";
  const installCommand = record["install_command"];
  if (source === "command" && typeof installCommand !== "string") {
    throw new ValidationError("install_command", "a command-installed skill needs install_command");
  }
  return {
    id,
    name: expectString(record["name"], "name"),
    description: typeof record["description"] === "string" ? record["description"] : "",
    source,
    install_command: typeof installCommand === "string" ? installCommand : null,
    files: parseFiles(record["files"]),
    updated_at: new Date().toISOString(),
    version: 0,
  };
}

export function parseMcpServerInput(id: string, value: unknown): McpServerDefinition {
  if (!ID_PATTERN.test(id)) {
    throw new ValidationError("id", "id must be a short slug");
  }
  const record = expectRecord(value, "mcp_server");
  const rawCommand = record["command"];
  let command: string[] = [];
  if (Array.isArray(rawCommand)) {
    command = rawCommand.map((item, index) => expectString(item, `command[${index}]`));
  } else if (typeof rawCommand === "string" && rawCommand.trim().length > 0) {
    command = rawCommand.trim().split(/\s+/);
  }
  const url = typeof record["url"] === "string" && record["url"].length > 0 ? record["url"] : null;
  if (command.length === 0 && url === null) {
    throw new ValidationError("command", "an MCP server needs a command or URL");
  }
  return {
    id,
    name: typeof record["name"] === "string" && record["name"].length > 0 ? record["name"] : id,
    command,
    env: parseStringMap(record["env"], "env"),
    url,
    headers: parseStringMap(record["headers"], "headers"),
    files: parseFiles(record["files"]),
    updated_at: new Date().toISOString(),
    version: 0,
  };
}

/**
 * Hub-owned skill and MCP definitions. They live in the Hub blob store as one
 * manifest so every node can fetch the same definitions and the GUI can edit
 * them in one place. Writes are serialized so a concurrent edit cannot lose an
 * earlier update.
 */
export class DefinitionsStore {
  private tail: Promise<void> = Promise.resolve();

  constructor(private readonly blobs: BlobStore) {}

  async read(): Promise<DefinitionsManifest> {
    const meta = await this.blobs.head(INDEX_KEY);
    if (meta === null) {
      return emptyManifest();
    }
    const object = await this.blobs.get(INDEX_KEY);
    const parsed = JSON.parse(Buffer.from(object.data).toString("utf8")) as DefinitionsManifest;
    if (parsed.version !== 1) {
      return emptyManifest();
    }
    // Older manifests predate per-file digests and definition versions.
    for (const definition of [...parsed.skills, ...parsed.mcp_servers]) {
      definition.version ??= 0;
      for (const file of definition.files) {
        file.sha256 ??= createHash("sha256")
          .update(Buffer.from(file.content_base64, "base64"))
          .digest("hex");
      }
    }
    return parsed;
  }

  private async write(manifest: DefinitionsManifest): Promise<void> {
    const data = Buffer.from(JSON.stringify(manifest), "utf8");
    await this.blobs.put(INDEX_KEY, data, { contentType: "application/json; charset=utf-8" });
  }

  private mutate<T>(work: (manifest: DefinitionsManifest) => Promise<T>): Promise<T> {
    const run = this.tail.then(async () => {
      const manifest = await this.read();
      return await work(manifest);
    });
    this.tail = run.then(() => undefined, () => undefined);
    return run;
  }

  async upsertSkill(skill: SkillDefinition): Promise<SkillDefinition> {
    return this.mutate(async (manifest) => {
      const previous = manifest.skills.find((item) => item.id === skill.id);
      skill.version = (previous?.version ?? 0) + 1;
      manifest.skills = manifest.skills.filter((item) => item.id !== skill.id);
      manifest.skills.push(skill);
      manifest.updated_at = new Date().toISOString();
      await this.write(manifest);
      return skill;
    });
  }

  async deleteSkill(id: string): Promise<boolean> {
    return this.mutate(async (manifest) => {
      const before = manifest.skills.length;
      manifest.skills = manifest.skills.filter((item) => item.id !== id);
      if (manifest.skills.length === before) return false;
      manifest.updated_at = new Date().toISOString();
      await this.write(manifest);
      return true;
    });
  }

  async upsertMcpServer(server: McpServerDefinition): Promise<McpServerDefinition> {
    return this.mutate(async (manifest) => {
      const previous = manifest.mcp_servers.find((item) => item.id === server.id);
      server.version = (previous?.version ?? 0) + 1;
      manifest.mcp_servers = manifest.mcp_servers.filter((item) => item.id !== server.id);
      manifest.mcp_servers.push(server);
      manifest.updated_at = new Date().toISOString();
      await this.write(manifest);
      return server;
    });
  }

  async deleteMcpServer(id: string): Promise<boolean> {
    return this.mutate(async (manifest) => {
      const before = manifest.mcp_servers.length;
      manifest.mcp_servers = manifest.mcp_servers.filter((item) => item.id !== id);
      if (manifest.mcp_servers.length === before) return false;
      manifest.updated_at = new Date().toISOString();
      await this.write(manifest);
      return true;
    });
  }
}
