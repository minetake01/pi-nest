import { ValidationError } from "./errors.js";

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function expectRecord(
  value: unknown,
  path: string,
): Record<string, unknown> {
  if (!isRecord(value)) {
    throw new ValidationError(path, "expected an object");
  }
  return value;
}

export function expectArray(value: unknown, path: string): unknown[] {
  if (!Array.isArray(value)) {
    throw new ValidationError(path, "expected an array");
  }
  return value;
}

export interface StringOptions {
  readonly allowEmpty?: boolean;
  readonly trim?: boolean;
}

export function expectString(
  value: unknown,
  path: string,
  options: StringOptions = {},
): string {
  if (typeof value !== "string") {
    throw new ValidationError(path, "expected a string");
  }
  const result = options.trim === false ? value : value.trim();
  if (options.allowEmpty !== true && result.length === 0) {
    throw new ValidationError(path, "must not be empty");
  }
  return result;
}

export function expectNullableString(
  value: unknown,
  path: string,
): string | null {
  if (value === null) {
    return null;
  }
  return expectString(value, path);
}

export function expectOptionalString(
  value: unknown,
  path: string,
): string | undefined {
  if (value === undefined) {
    return undefined;
  }
  return expectString(value, path);
}

export function expectEnum<T extends string>(
  value: unknown,
  path: string,
  allowed: readonly T[],
): T {
  if (typeof value !== "string" || !allowed.includes(value as T)) {
    throw new ValidationError(
      path,
      `expected one of ${allowed.map((item) => JSON.stringify(item)).join(", ")}`,
    );
  }
  return value as T;
}

export function expectBoolean(value: unknown, path: string): boolean {
  if (typeof value !== "boolean") {
    throw new ValidationError(path, "expected a boolean");
  }
  return value;
}

export function expectOptionalBoolean(
  value: unknown,
  path: string,
): boolean | undefined {
  if (value === undefined) {
    return undefined;
  }
  return expectBoolean(value, path);
}

export interface IntegerOptions {
  readonly min?: number;
  readonly max?: number;
}

export function expectInteger(
  value: unknown,
  path: string,
  options: IntegerOptions = {},
): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value)) {
    throw new ValidationError(path, "expected a safe integer");
  }
  if (options.min !== undefined && value < options.min) {
    throw new ValidationError(path, `must be >= ${options.min}`);
  }
  if (options.max !== undefined && value > options.max) {
    throw new ValidationError(path, `must be <= ${options.max}`);
  }
  return value;
}

export function expectOptionalInteger(
  value: unknown,
  path: string,
  options: IntegerOptions = {},
): number | undefined {
  if (value === undefined) {
    return undefined;
  }
  return expectInteger(value, path, options);
}

export function expectStringArray(value: unknown, path: string): string[] {
  const values = expectArray(value, path);
  return values.map((item, index) =>
    expectString(item, `${path}[${index}]`),
  );
}

/**
 * A string that may carry surrounding whitespace but must not be blank.
 * Prose fields (quotes, content, summaries) are stored verbatim, so trimming
 * here would corrupt them; only an all-whitespace value is invalid.
 */
export function expectNonBlankText(value: unknown, path: string): string {
  const text = expectString(value, path, { trim: false });
  if (text.trim().length === 0) {
    throw new ValidationError(path, "must not be blank");
  }
  return text;
}

export function expectEnumArray<T extends string>(
  value: unknown,
  path: string,
  allowed: readonly T[],
): T[] {
  const values = expectArray(value, path);
  return values.map((item, index) =>
    expectEnum(item, `${path}[${index}]`, allowed),
  );
}

/**
 * Rejects values that cannot be represented losslessly in JSON. The Hub stores
 * payloads verbatim, so accepting undefined, bigint, functions, class instances,
 * or cyclic structures would corrupt the canonical stream.
 */
export function expectJsonValue(value: unknown, path: string): void {
  visitJsonValue(value, path, new Set<object>());
}

function visitJsonValue(
  value: unknown,
  path: string,
  ancestors: Set<object>,
): void {
  if (value === null) {
    return;
  }

  switch (typeof value) {
    case "string":
    case "boolean":
      return;
    case "number":
      if (!Number.isFinite(value)) {
        throw new ValidationError(path, "expected a finite JSON number");
      }
      return;
    case "object":
      break;
    default:
      throw new ValidationError(
        path,
        `expected a JSON value, received ${typeof value}`,
      );
  }

  if (ancestors.has(value)) {
    throw new ValidationError(path, "cyclic value cannot be stored as JSON");
  }

  if (Array.isArray(value)) {
    ancestors.add(value);
    for (let index = 0; index < value.length; index += 1) {
      visitJsonValue(value[index], `${path}[${index}]`, ancestors);
    }
    ancestors.delete(value);
    return;
  }

  const prototype = Object.getPrototypeOf(value);
  if (prototype !== Object.prototype && prototype !== null) {
    throw new ValidationError(
      path,
      "expected a plain JSON object (class instances are not canonical)",
    );
  }

  ancestors.add(value);
  for (const [key, item] of Object.entries(value)) {
    visitJsonValue(item, `${path}.${key}`, ancestors);
  }
  ancestors.delete(value);
}
