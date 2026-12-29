/** Names write a version as "5.5" and ids as "5-5"; Japanese input may type either in full width. */
const fold = (text: string) => text.normalize("NFKC").toLowerCase().replace(/[._]/g, "-");

/** Tells whether a text has every word of the query, in any order. */
export function matcher(query: string): (text: string) => boolean {
  const words = fold(query).split(/\s+/).filter(Boolean);
  return (text) => {
    const folded = fold(text);
    return words.every((word) => folded.includes(word));
  };
}
