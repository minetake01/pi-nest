import { ValidationError } from "./errors.js";
import { isRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectRecord,
  expectString,
  expectStringArray,
} from "./validation.js";

export interface Project {
  project_id: string;
  name: string;
  aliases: string[];
  created_at: string;
}

export interface CreateProjectInput {
  name: string;
  aliases?: string[];
}

export function parseProject(value: unknown, path = "project"): Project {
  const record = expectRecord(value, path);
  const createdAt = expectString(record["created_at"], `${path}.created_at`);
  if (!isRfc3339Timestamp(createdAt)) {
    throw new ValidationError(
      `${path}.created_at`,
      "must be an RFC3339 timestamp",
    );
  }

  return {
    project_id: expectString(record["project_id"], `${path}.project_id`),
    name: expectString(record["name"], `${path}.name`),
    aliases: expectStringArray(record["aliases"], `${path}.aliases`),
    created_at: createdAt,
  };
}

export function parseCreateProjectInput(
  value: unknown,
  path = "project",
): CreateProjectInput {
  const record = expectRecord(value, path);
  const name = expectString(record["name"], `${path}.name`);
  const aliases = record["aliases"];
  if (aliases === undefined) {
    return { name };
  }

  const values = expectArray(aliases, `${path}.aliases`);
  return {
    name,
    aliases: values.map((alias, index) =>
      expectString(alias, `${path}.aliases[${index}]`),
    ),
  };
}
