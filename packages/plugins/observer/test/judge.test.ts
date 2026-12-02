import { describe, expect, it } from "vitest";
import { createLlmObserverJudge } from "../src/judge.js";
import type {
  JudgeContext,
  PiModel,
  Stage1Request,
  Stage2Request,
} from "../src/types.js";

interface CompletionCall {
  model: unknown;
  options: Record<string, unknown> | undefined;
}

const GATE = { provider: "gate", id: "small" };
const OVERRIDE = { provider: "override", id: "strong" };
const SESSION_MODEL = { provider: "test", id: "session" } as unknown as PiModel;

function contextWith(
  reply: { text: string; stopReason?: string; errorMessage?: string },
  known: Array<{ provider: string; id: string }> = [GATE, OVERRIDE],
): { context: JudgeContext; calls: CompletionCall[] } {
  const calls: CompletionCall[] = [];
  const context = {
    modelRegistry: {
      find: (provider: string, id: string) =>
        known.find(
          (model) => model.provider === provider && model.id === id,
        ) ?? undefined,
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
    model: SESSION_MODEL,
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

const stage2Request: Stage2Request = {
  stage: 2,
  signal: "fork",
  observation: stage1Request.observation,
  grounding: { units: [], events: [], prior_events: [] },
};

const silentStage2 = '{"decision":"silent","reason":"","evidence":[]}';

describe("LLM observer judge transport", () => {
  it("routes every judge call with a session id", async () => {
    const { context, calls } = contextWith({
      text: '{"signal":"none","reason":""}',
    });
    await createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context);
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
      createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context),
    ).rejects.toThrow(/judge call failed \(error\): 400: MissingSessionID/);
  });

  it("reports an empty answer as empty, not as malformed JSON", async () => {
    const { context } = contextWith({ text: "   " });
    await expect(
      createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context),
    ).rejects.toThrow("observer judge returned no text");
  });

  it("still rejects a reply that carries no JSON object", async () => {
    const { context } = contextWith({ text: "I think everything is fine." });
    await expect(
      createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context),
    ).rejects.toThrow("observer judge returned no JSON object");
  });
});

describe("LLM observer judge model choice", () => {
  it("gates on the configured gate model", async () => {
    const { context, calls } = contextWith({
      text: '{"signal":"none","reason":""}',
    });
    await createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context);
    expect(calls[0]?.model).toBe(GATE);
  });

  it("grounds on the session model unless an override is given", async () => {
    const { context, calls } = contextWith({ text: silentStage2 });
    await createLlmObserverJudge({ gate: GATE }).stage2(stage2Request, context);
    expect(calls[0]?.model).toBe(SESSION_MODEL);
  });

  it("grounds on the override when one is configured", async () => {
    const { context, calls } = contextWith({ text: silentStage2 });
    await createLlmObserverJudge({
      gate: GATE,
      model: OVERRIDE,
    }).stage2(stage2Request, context);
    expect(calls[0]?.model).toBe(OVERRIDE);
  });

  it("fails when the gate model is not in the registry", async () => {
    const { context } = contextWith(
      { text: '{"signal":"none","reason":""}' },
      [],
    );
    await expect(
      createLlmObserverJudge({ gate: GATE }).stage1(stage1Request, context),
    ).rejects.toThrow("observer model gate/small is not available");
  });
});
