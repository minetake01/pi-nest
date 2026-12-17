import { ValidationError } from "./errors.js";
import {
  expectRecord,
  expectString,
  isRecord,
} from "./validation.js";

export type JsonRpcId = string | number | null;

export interface JsonRpcRequest {
  jsonrpc: "2.0";
  id: JsonRpcId;
  method: string;
  params?: unknown;
}

export interface JsonRpcNotification {
  jsonrpc: "2.0";
  method: string;
  params?: unknown;
}

export interface JsonRpcErrorResponse {
  jsonrpc: "2.0";
  id: JsonRpcId;
  error: JsonRpcErrorObject;
}

export interface JsonRpcSuccessResponse {
  jsonrpc: "2.0";
  id: JsonRpcId;
  result: unknown;
}

export type AnyRequest = JsonRpcRequest;
export type AnyNotification = JsonRpcNotification;
export type AnyResponse = JsonRpcSuccessResponse | JsonRpcErrorResponse;
export type AnyMessage = AnyRequest | AnyNotification | AnyResponse;

export interface JsonRpcErrorObject {
  code: number;
  message: string;
  data?: unknown;
}

export const JSON_RPC_ERROR_CODES = {
  parseError: -32700,
  invalidRequest: -32600,
  methodNotFound: -32601,
  invalidParams: -32602,
  internalError: -32603,
} as const;

/**
 * Implementation-defined server errors live inside JSON-RPC's reserved
 * -32000..-32099 window.
 */
export const HUB_ERROR_CODES = {
  forbidden: -32003,
  writerLockConflict: -32010,
  nodeOffline: -32011,
  sessionNotFound: -32002,
  invalidCursor: -32012,
  nodeConflict: -32013,
  projectAliasConflict: -32014,
  noSubscriber: -32015,
  notSubscribed: -32016,
  alreadySubscribed: -32017,
  duplicateEvent: -32018,
  projectPathUnavailable: -32019,
  sessionGenerationConflict: -32020,
  sessionOwnerOnline: -32021,
  staleSessionGeneration: -32022,
  hubError: -32000,
} as const;

export class JsonRpcCallError extends Error {
  readonly code: number;
  readonly data: unknown;

  constructor(code: number, message: string, data?: unknown) {
    super(message);
    this.name = "JsonRpcCallError";
    this.code = code;
    this.data = data;
  }

  static methodNotFound(method: string): JsonRpcCallError {
    return new JsonRpcCallError(
      JSON_RPC_ERROR_CODES.methodNotFound,
      `Method not found: ${method}`,
    );
  }

  static invalidParams(message: string): JsonRpcCallError {
    return new JsonRpcCallError(JSON_RPC_ERROR_CODES.invalidParams, message);
  }
}

function parseJsonRpcId(value: unknown, path: string): JsonRpcId {
  if (value === null || typeof value === "string") {
    return value;
  }
  if (typeof value === "number" && Number.isSafeInteger(value)) {
    return value;
  }
  throw new ValidationError(path, "expected a string, integer, or null");
}

function hasOwn(record: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(record, key);
}

export function parseJsonRpcRequest(
  value: unknown,
  path = "message",
): AnyRequest {
  const message = parseJsonRpcMessage(value, path);
  if (!isJsonRpcRequest(message)) {
    throw new ValidationError(path, "expected a JSON-RPC request");
  }
  return message;
}

export function parseJsonRpcNotification(
  value: unknown,
  path = "message",
): AnyNotification {
  const message = parseJsonRpcMessage(value, path);
  if (!isJsonRpcNotification(message)) {
    throw new ValidationError(path, "expected a JSON-RPC notification");
  }
  return message;
}

export function parseJsonRpcResponse(
  value: unknown,
  path = "message",
): AnyResponse {
  const message = parseJsonRpcMessage(value, path);
  if (!isResponse(message)) {
    throw new ValidationError(path, "expected a JSON-RPC response");
  }
  return message;
}

function isResponse(
  message: AnyMessage,
): message is AnyResponse {
  return !("method" in message);
}

export function isJsonRpcRequest(
  message: AnyMessage,
): message is AnyRequest {
  return "method" in message && hasOwn(message as unknown as Record<string, unknown>, "id");
}

export function isJsonRpcNotification(
  message: AnyMessage,
): message is AnyNotification {
  return "method" in message && !hasOwn(message as unknown as Record<string, unknown>, "id");
}

export function parseJsonRpcMessage(
  value: unknown,
  path = "message",
): AnyMessage {
  const record = expectRecord(value, path);
  if (record["jsonrpc"] !== "2.0") {
    throw new ValidationError(`${path}.jsonrpc`, 'expected "2.0"');
  }

  if (hasOwn(record, "method")) {
    if (hasOwn(record, "result") || hasOwn(record, "error")) {
      throw new ValidationError(
        path,
        "a message cannot contain both method and result/error",
      );
    }

    const method = expectString(record["method"], `${path}.method`);
    const params = record["params"];

    if (hasOwn(record, "id")) {
      return {
        jsonrpc: "2.0",
        id: parseJsonRpcId(record["id"], `${path}.id`),
        method,
        ...(params === undefined ? {} : { params }),
      };
    }

    return {
      jsonrpc: "2.0",
      method,
      ...(params === undefined ? {} : { params }),
    };
  }

  if (!hasOwn(record, "id")) {
    throw new ValidationError(path, "a response requires an id");
  }

  const id = parseJsonRpcId(record["id"], `${path}.id`);
  const hasResult = hasOwn(record, "result");
  const hasError = hasOwn(record, "error");
  if (hasResult === hasError) {
    throw new ValidationError(
      path,
      "a response requires exactly one of result or error",
    );
  }

  if (hasError) {
    const error = expectRecord(record["error"], `${path}.error`);
    const data = error["data"];
    return {
      jsonrpc: "2.0",
      id,
      error: {
        code: parseErrorCode(error["code"], `${path}.error.code`),
        message: expectString(error["message"], `${path}.error.message`),
        ...(data === undefined ? {} : { data }),
      },
    };
  }

  return {
    jsonrpc: "2.0",
    id,
    result: record["result"],
  };
}

function parseErrorCode(value: unknown, path: string): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value)) {
    throw new ValidationError(path, "expected an integer error code");
  }
  return value;
}

export function jsonRpcRequest(
  id: JsonRpcId,
  method: string,
  params?: unknown,
): AnyRequest {
  return {
    jsonrpc: "2.0",
    id,
    method,
    ...(params === undefined ? {} : { params }),
  };
}

export function jsonRpcNotification(
  method: string,
  params?: unknown,
): AnyNotification {
  return {
    jsonrpc: "2.0",
    method,
    ...(params === undefined ? {} : { params }),
  };
}

export function jsonRpcResultResponse(
  id: JsonRpcId,
  result: unknown,
): AnyResponse {
  return { jsonrpc: "2.0", id, result };
}

export function jsonRpcErrorResponse(
  id: JsonRpcId,
  error: JsonRpcErrorObject,
): AnyResponse {
  return {
    jsonrpc: "2.0",
    id,
    error: {
      code: error.code,
      message: error.message,
      ...(error.data === undefined ? {} : { data: error.data }),
    },
  };
}

export function isJsonRpcErrorObject(value: unknown): value is JsonRpcErrorObject {
  return (
    isRecord(value) &&
    typeof value["code"] === "number" &&
    Number.isSafeInteger(value["code"]) &&
    typeof value["message"] === "string"
  );
}
