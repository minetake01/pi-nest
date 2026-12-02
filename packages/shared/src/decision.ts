/**
 * Models that answer System One decision questions instead of generating chat
 * text. The Go catalog lists them separately from chat models, so a
 * `provider/model` reference cannot be validated with the chat registry.
 */
export const DECISION_MODELS = [
  { provider: "opencode-go", id: "jev-1.14" },
  { provider: "opencode-go", id: "jev-1.13" },
  { provider: "opencode-go", id: "jev-1.13-free" },
  { provider: "opencode-go", id: "gemini-decision-1" },
  { provider: "opencode-go", id: "gpt-6-luna-decision" },
  { provider: "opencode", id: "jev-1.14" },
  { provider: "opencode", id: "jev-1.13" },
  { provider: "opencode", id: "jev-1.13-free" },
] as const;

export function splitModelReference(
  reference: string,
): { provider: string; id: string } | null {
  const slash = reference.indexOf("/");
  if (slash <= 0 || slash === reference.length - 1) {
    return null;
  }
  return {
    provider: reference.slice(0, slash),
    id: reference.slice(slash + 1),
  };
}

export function isDecisionModelReference(reference: string): boolean {
  const split = splitModelReference(reference);
  if (split === null) {
    return false;
  }
  return DECISION_MODELS.some(
    (model) => model.provider === split.provider && model.id === split.id,
  );
}

/** The System One endpoint for a provider's decision models. */
export function decisionEndpoint(provider: string): string {
  switch (provider) {
    case "opencode-go":
      return "https://opencode.ai/inference/go/systemone/v1/systemone";
    case "opencode":
      return "https://opencode.ai/inference/systemone/v1/systemone";
    default:
      throw new Error(`provider ${provider} has no decision endpoint`);
  }
}
