import { createSignal } from "solid-js";

export type Task = ReturnType<typeof createTask>;

/** One place on a page where work reports that it runs, failed, or finished. */
export function createTask() {
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const [notice, setNotice] = createSignal("");
  const clear = () => {
    setError("");
    setNotice("");
  };
  return {
    busy,
    error,
    notice,
    clear,
    async run<T>(work: () => Promise<T>, done: string | ((result: T) => string) = "") {
      setBusy(true);
      clear();
      try {
        const result = await work();
        setNotice(typeof done === "string" ? done : done(result));
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : String(cause));
      } finally {
        setBusy(false);
      }
    },
  };
}
