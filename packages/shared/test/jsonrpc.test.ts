import { describe, expect, it } from "vitest";
import {
  ValidationError,
  jsonRpcErrorResponse,
  jsonRpcNotification,
  jsonRpcRequest,
  jsonRpcResultResponse,
  parseJsonRpcMessage,
  parseJsonRpcNotification,
  parseJsonRpcRequest,
  parseJsonRpcResponse,
} from "../src/index.js";

describe("JSON-RPC validators", () => {
  it("parses requests and notifications", () => {
    const request = jsonRpcRequest(1, "_hub/nodes.list");
    expect(parseJsonRpcRequest(request)).toEqual(request);

    const notification = jsonRpcNotification("_proxy/event", { x: 1 });
    expect(parseJsonRpcNotification(notification)).toEqual(notification);
    expect(() => parseJsonRpcRequest(notification)).toThrow(ValidationError);
  });

  it("parses result and error responses", () => {
    const result = jsonRpcResultResponse("r1", { ok: true });
    expect(parseJsonRpcResponse(result)).toEqual(result);

    const error = jsonRpcErrorResponse(1, {
      code: -32010,
      message: "writer lock conflict",
      data: { session_id: "s1" },
    });
    expect(parseJsonRpcResponse(error)).toEqual(error);
  });

  it("rejects malformed envelopes", () => {
    for (const value of [
      null,
      {},
      { jsonrpc: "1.0", id: 1, method: "x" },
      { jsonrpc: "2.0", id: 1, method: "x", result: {} },
      { jsonrpc: "2.0", id: 1 },
      { jsonrpc: "2.0", id: 1, result: {}, error: {} },
      { jsonrpc: "2.0", method: "x", error: {} },
    ]) {
      expect(() => parseJsonRpcMessage(value)).toThrow(ValidationError);
    }
  });
});
