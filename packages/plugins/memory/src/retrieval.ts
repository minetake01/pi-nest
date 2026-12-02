import type { MemoryUnit } from "@pi-nest/shared";

export function normalizeMemoryText(value: string): string {
  return value.normalize("NFKC").toLowerCase();
}

function searchableText(unit: MemoryUnit): string {
  return normalizeMemoryText(
    [unit.id, unit.content, ...unit.sources.map((source) => source.quote)].join(
      "\n",
    ),
  );
}

/**
 * Bilingual tokenizer for deterministic retrieval without external models:
 * extracts ASCII words, katakana runs, kanji runs + 2-grams, and falls back to
 * whitespace terms so short Japanese/English queries match reliably.
 */
export function tokenizeMemoryText(value: string): string[] {
  const normalized = normalizeMemoryText(value);
  const tokens = new Set<string>();
  for (const match of normalized.matchAll(/[a-z0-9_.-]{2,}/gu)) {
    tokens.add(match[0]);
  }
  for (const match of normalized.matchAll(/[ァ-ヶー]{2,}/gu)) {
    tokens.add(match[0]);
  }
  for (const match of normalized.matchAll(/[一-龥]{1,}/gu)) {
    const word = match[0];
    if (word.length >= 2) {
      tokens.add(word);
    }
    for (let index = 0; index + 2 <= word.length; index += 1) {
      tokens.add(word.slice(index, index + 2));
    }
  }
  if (tokens.size === 0) {
    for (const term of normalized.split(/\s+/u)) {
      if (term.length > 0) {
        tokens.add(term);
      }
    }
  }
  return [...tokens];
}

/**
 * Single-unit overlap score (used when scoring one unit in isolation).
 * Counts matching tokens rather than requiring every whitespace term to match,
 * and rewards exact phrase matches.
 */
export function memoryMatchScore(unit: MemoryUnit, query: string): number {
  const normalized = normalizeMemoryText(query).trim();
  if (normalized.length === 0) {
    return 0;
  }
  const queryTokens = tokenizeMemoryText(normalized);
  if (queryTokens.length === 0) {
    return 0;
  }
  const haystack = searchableText(unit);
  const docTokens = new Set(tokenizeMemoryText(haystack));
  let matched = 0;
  for (const token of queryTokens) {
    if (docTokens.has(token) || haystack.includes(token)) {
      matched += 1;
    }
  }
  if (matched === 0) {
    return 0;
  }
  return haystack.includes(normalized) ? matched + 2 : matched;
}

/**
 * BM25-style ranking across a set of active memory units. Rewards rarer
 * matched tokens and exact phrase matches so multi-term bilingual queries
 * surface relevant units instead of returning empty sets.
 */
export function rankMemoryUnits<T extends { unit: MemoryUnit }>(
  records: readonly T[],
  query: string,
): Array<{ score: number; record: T }> {
  const normalized = normalizeMemoryText(query).trim();
  if (normalized.length === 0 || records.length === 0) {
    return [];
  }
  const queryTokens = tokenizeMemoryText(normalized);
  if (queryTokens.length === 0) {
    return [];
  }

  const docs = records.map((record) => {
    const haystack = searchableText(record.unit);
    const tokens = new Set(tokenizeMemoryText(haystack));
    return { record, haystack, tokens, length: Math.max(1, tokens.size) };
  });

  const n = docs.length;
  const df = new Map<string, number>();
  for (const doc of docs) {
    for (const token of doc.tokens) {
      df.set(token, (df.get(token) ?? 0) + 1);
    }
  }
  const avgLength =
    docs.reduce((sum, doc) => sum + doc.length, 0) / Math.max(1, n);
  const k1 = 1.2;
  const b = 0.75;

  const matches: Array<{ score: number; record: T }> = [];
  for (const doc of docs) {
    let score = 0;
    for (const token of queryTokens) {
      if (!doc.tokens.has(token) && !doc.haystack.includes(token)) {
        continue;
      }
      const freq = df.get(token) ?? 0;
      const idf = Math.log((n - freq + 0.5) / (freq + 0.5) + 1);
      const tf = (k1 + 1) / (1 + k1 * (1 - b + b * (doc.length / avgLength)));
      score += idf * tf;
    }
    if (score > 0) {
      if (doc.haystack.includes(normalized)) {
        score += 2;
      }
      matches.push({ score, record: doc.record });
    }
  }
  return matches;
}
