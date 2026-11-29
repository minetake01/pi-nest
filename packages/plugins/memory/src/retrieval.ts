import type { MemoryUnit } from "@pi-nest/shared";

export function normalizeMemoryText(value: string): string {
  return value.normalize("NFKC").toLowerCase();
}

function searchableText(unit: MemoryUnit): string {
  return normalizeMemoryText(
    [unit.content, ...unit.sources.map((source) => source.quote)].join("\n"),
  );
}

/**
 * Deterministic retrieval for the first provider: every whitespace-separated
 * term must occur in the content or a source quote, and an exact phrase match
 * ranks above scattered terms. NFKC + lowercasing keeps Japanese width and case
 * variants together without a tokenizer.
 */
export function memoryMatchScore(unit: MemoryUnit, query: string): number {
  const normalized = normalizeMemoryText(query).trim();
  if (normalized.length === 0) {
    return 0;
  }
  const haystack = searchableText(unit);
  const terms = normalized.split(/\s+/u).filter((term) => term.length > 0);
  if (terms.length === 0) {
    return 0;
  }
  if (!terms.every((term) => haystack.includes(term))) {
    return 0;
  }
  return haystack.includes(normalized) ? terms.length + 1 : terms.length;
}
