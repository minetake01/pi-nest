import { fileSize } from "../format";

/** A program that a person installs on a node when they want it. */
export type ProgramStatus = {
  supported: boolean;
  /** Empty while it is not installed. */
  version: string;
  latest: string;
  update_available: boolean;
  /** The one that runs. `item` is what comes besides the program; empty for the program alone. */
  installation: { item: string; done: number; total: number } | null;
  /** Why the last one failed. */
  problem: string;
};

/** Which version there is, and whether a newer one is out. */
export const versionRows = (name: string, status: ProgramStatus) =>
  status.version
    ? [
        { key: name, value: status.version },
        {
          key: "更新",
          value: status.update_available ? `${status.latest} があります` : status.latest ? "最新です" : "未確認",
        },
      ]
    : [];

/** How far the installation is, and the way to end it. */
export function Progress(props: { status: ProgramStatus; disabled: boolean; onCancel: () => void }) {
  const text = () => {
    const current = props.status.installation;
    if (!current || current.total === 0) return "準備しています";
    // What follows the download has no length of its own.
    if (current.done >= current.total) return "起動を確かめています";
    return `${fileSize(current.done)} / ${fileSize(current.total)}`;
  };
  return (
    <>
      <span class="dim">{text()}</span>
      <button class="btn sm" disabled={props.disabled} onClick={() => props.onCancel()}>
        中止
      </button>
    </>
  );
}
