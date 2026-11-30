import { describe, expect, it } from "vitest";
import { createLlmObserverJudge } from "../src/judge.js";
import type { JudgeContext, PiModel, Stage1Request } from "../src/types.js";

interface CompletionCall {
  model: unknown;
  options: Record<string, unknown> | undefined;
}

function contextWith(
  reply: { text: string; stopReason?: string; errorMessage?: string },
): { context: JudgeContext; calls: CompletionCall[] } {
  const calls: CompletionCall[] = [];
  const context = {
    modelRegistry: {
      find: () => ({ provider: "test", id: "model" }),
      complete: (
        model: unknown,
        _request: unknown,
        options: Record<string, unknown> | undefined,
      ) => {
        calls.push({ model, options });
        return Promise.resolve({
          role: "assistant",
          content:
            reply.text.length === 0
              ? []
              : [{ type: "text", text: reply.text }],
          stopReason: reply.stopReason ?? "stop",
          errorMessage: reply.errorMessage,
        });
      },
    },
    model: { provider: "test", id: "model" } as unknown as PiModel,
    signal: new AbortController().signal,
    session_id: "session-1",
  } as unknown as JudgeContext;
  return { context, calls };
}

const stage1Request: Stage1Request = {
  stage: 1,
  core: "",
  observation: {
    hook: "turn_end",
    user_prompt: "do it",
    prior_output: "",
    thinking: "",
    output: "",
    tool_calls: [],
  },
};

describe("LLM observer judge transport", () => {
  it("routes every judge call with a session id", async () => {
    const { context, calls } = contextWith({
      text: '{"signal":"none","reason":""}',
    });
    await createLlmObserverJudge().stage1(stage1Request, context);
    expect(calls).toHaveLength(1);
    expect(calls[0]?.options?.["sessionId"]).toBe("session-1/observer");
  });

  it("reports the provider failure instead of a malformed answer", async () => {
    const { context } = contextWith({
      text: "",
      stopReason: "error",
      errorMessage: "400: MissingSessionID",
    });
    await expect(
      createLlmObserverJudge().stage1(stage1Request, context),
    ).rejects.toThrow(/judge call failed \(error\): 400: MissingSessionID/);
  });

  it("reports an empty answer as empty, not as malformed JSON", async () => {
    const { context } = contextWith({ text: "   " });
    await expect(
      createLlmObserverJudge().stage1(stage1Request, context),
    ).rejects.toThrow("observer judge returned no text");
  });

  it("still rejects a reply that carries no JSON object", async () => {
    const { context } = contextWith({ text: "I think everything is fine." });
    await expect(
      createLlmObserverJudge().stage1(stage1Request, context),
    ).rejects.toThrow("observer judge returned no JSON object");
  });
});
