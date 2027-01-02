/** How many open dialogs keep an element out of reach: one can close after the next has opened. */
const holds = new Map<HTMLElement, number>();

/**
 * Puts everything around an overlay out of reach, and returns what undoes it.
 * Not `showModal()`: that would also take away the window's own bar, which
 * moves and closes the window while a dialog is open.
 */
export function isolate(overlay: HTMLElement): () => void {
  const held: HTMLElement[] = [];
  for (let inner = overlay; inner.parentElement && !inner.matches(".app"); inner = inner.parentElement) {
    for (const other of inner.parentElement.children) {
      if (other === inner || !(other instanceof HTMLElement) || other.matches(".window-bar")) continue;
      holds.set(other, (holds.get(other) ?? 0) + 1);
      other.inert = true;
      held.push(other);
    }
  }
  return () => {
    for (const other of held) {
      const left = holds.get(other)! - 1;
      if (left > 0) {
        holds.set(other, left);
      } else {
        holds.delete(other);
        other.inert = false;
      }
    }
  };
}
