import type { Attachment } from "./Composer";

/** What was typed for a session and not sent yet. */
export type Draft = { text: string; images: Attachment[] };

/** `null` is the new session that does not exist yet, and it has one draft of its own. */
export type DraftKey = string | null;

/** Kept while the window runs: closing the app forgets every draft. */
const drafts = new Map<string, Draft>();

/** A null key and an empty one are one place: no session has this id. */
const slot = (key: DraftKey) => key ?? "";

export function readDraft(key: DraftKey): Draft {
  const found = drafts.get(slot(key));
  return found ? { text: found.text, images: [...found.images] } : { text: "", images: [] };
}

export function writeDraft(key: DraftKey, draft: Draft): void {
  if (draft.text === "" && draft.images.length === 0) drafts.delete(slot(key));
  else drafts.set(slot(key), { text: draft.text, images: [...draft.images] });
}

export function clearDraft(key: DraftKey): void {
  drafts.delete(slot(key));
}
