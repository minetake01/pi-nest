/** What a node tells of the output of a running command. */
export type OutputPiece = {
  tool_call_id: string;
  /** Counts the pieces of a call. */
  seq: number;
  /** The piece takes the place of everything so far. */
  reset?: boolean;
  /** The lines that were completed. */
  text: string;
  /** The last line as it stands; the next piece replaces it. */
  line: string;
  /** The command wrote its last. */
  ended?: boolean;
};

export type LiveOutput = { seq: number; text: string; line: string; ended: boolean };

/** By the id of the tool call. */
export type LiveOutputs = ReadonlyMap<string, LiveOutput>;

/** A command can write for hours, and only the end is of interest while it does. */
const KEPT = 32 * 1024;

function lastLines(text: string): string {
  if (text.length <= KEPT) return text;
  const end = text.slice(-KEPT);
  return end.slice(end.indexOf("\n") + 1);
}

export function withPiece(outputs: LiveOutputs, piece: OutputPiece): LiveOutputs {
  const known = outputs.get(piece.tool_call_id);
  // Without what came before it, a piece cannot be placed. The whole follows.
  if (!piece.reset && known?.seq !== piece.seq - 1) return outputs;
  const text = lastLines((piece.reset ? "" : known!.text) + piece.text);
  return new Map(outputs).set(piece.tool_call_id, { seq: piece.seq, text, line: piece.line, ended: piece.ended === true });
}

/** The result takes the place of the output, unless the command goes on as a job. */
export const shownOutput = (output: LiveOutput | undefined, answered: boolean) => (answered && output?.ended ? undefined : output);
