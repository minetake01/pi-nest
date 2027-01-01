import { For, Show, createSignal, onSettled } from "solid-js";
import { listen } from "@tauri-apps/api/event";
import BackupCodes from "../BackupCodes";
import { Badge, ConfirmButton, Note, Section, TaskNote } from "../design/components";
import { CODES_PENDING, link, rpc, type HubEvent, type NodeSummary, type Pairing } from "../hub";
import { createTask } from "../task";

type Device = { key: string; role: "gui" | "node"; name: string; with?: string; added_at: string; revoked: boolean; recovered: boolean };
type View = { devices: Device[]; self: string; codes_left: number };

const day = (ts: string) => new Date(ts).toLocaleDateString("ja-JP");

/** Who belongs to this Pod Harness: letting devices in, putting them out, and the way back in. */
export default function Devices() {
  const [view, setView] = createSignal<View | null>(null);
  const [pairings, setPairings] = createSignal<Pairing[]>([]);
  const [nodes, setNodes] = createSignal<NodeSummary[]>([]);
  const [codes, setCodes] = createSignal<string[] | null>(null);
  const joining = createTask();
  const listing = createTask();
  const renewing = createTask();

  const load = async () => {
    setView(await link<View>("devices"));
    setNodes((await rpc<{ nodes: NodeSummary[] }>("nodes.list")).nodes);
    setPairings((await link<{ pairings: Pairing[] }>("pairings")).pairings);
  };
  onSettled(() => {
    void listing.run(load);
    const reload = () => void load().catch((cause) => void joining.run(() => Promise.reject(cause)));
    const listening = [
      listen<HubEvent>("hub-event", ({ payload }) => {
        if (payload.method === "pairings.changed" || payload.method === "devices.changed") reload();
      }),
      listen("links", reload),
    ];
    return () => listening.forEach((one) => void one.then((stop) => stop()));
  });

  const active = () => (view()?.devices ?? []).filter((device) => !device.revoked);
  /** The part that runs sessions came with the GUI on the same PC, so they are one row. */
  const rows = () => active().filter((device) => !device.with || !active().some((gui) => gui.key === device.with));
  const runs = (device: Device) => device.role === "node" || active().some((node) => node.with === device.key);
  /** How this GUI reaches the part of another PC that runs sessions. */
  const reached = (device: Device) => {
    if (device.key === view()?.self) return "";
    const part = device.role === "node" ? device : active().find((node) => node.with === device.key);
    const node = part && nodes().find((item) => item.node_id === part.name);
    if (!node?.online) return part ? "接続できません" : "";
    return node.direct ? "直接接続" : "Hub を経由して接続";
  };
  const describe = (device: Device) =>
    [
      device.role === "node" ? "実行のみ" : runs(device) ? "GUI と実行" : "GUI のみ",
      `${day(device.added_at)} に登録`,
      device.recovered ? "バックアップコードで登録" : "",
      reached(device),
    ]
      .filter(Boolean)
      .join(" · ");
  const revoke = (device: Device) =>
    void listing.run(async () => {
      setView(await link<View>("revoke", { keys: [device.key] }));
    }, `${device.name} の登録を取り消しました`);
  const act = (method: string, key: string, done = "") => void joining.run(() => link(method, { key }), done);

  return (
    <>
      <Show when={pairings().length > 0}>
        <Section label="登録を待っている機器" count={pairings().length} warn />
        <div class="list">
          <For each={pairings()} keyed={(item) => item.key}>
            {(item) => (
              <div class="list-row">
                <div class="list-main">
                  <span class="list-name">{item().name}</span>
                  <Show
                    when={item().state === "comparing"}
                    fallback={
                      <span class="list-desc">
                        {item().state === "elsewhere"
                          ? "別の GUI で確認しています"
                          : `${item().role === "node" ? "実行のみ" : "GUI"} · 自分で申し込んだ機器だけを確認してください`}
                      </span>
                    }
                  >
                    <Show when={item().number} fallback={<span class="list-desc">番号を用意しています</span>}>
                      <span class="pair-number mono">{item().number}</span>
                      <span class="list-desc">相手の画面に同じ番号が出ていれば登録してください</span>
                    </Show>
                  </Show>
                </div>
                <button class="btn sm ghost muted" disabled={joining.busy()} onClick={() => act("pair_reject", item().key)}>
                  断る
                </button>
                <Show when={item().state === "new"}>
                  <button class="btn sm" disabled={joining.busy()} onClick={() => act("pair_answer", item().key)}>
                    確認する
                  </button>
                </Show>
                <Show when={item().state === "comparing" && item().number}>
                  <button
                    class="btn sm primary"
                    disabled={joining.busy()}
                    onClick={() => act("pair_accept", item().key, `${item().name} を登録しました`)}
                  >
                    登録する
                  </button>
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>
      <TaskNote task={joining} />

      <Section label="登録済みの機器" count={rows().length} />
      <div class="list">
        <For each={rows()}>
          {(device) => (
            <div class="list-row">
              <div class="list-main">
                <span class="list-name">{device.name}</span>
                <span class="list-desc">{describe(device)}</span>
              </div>
              <Show
                when={device.key !== view()!.self}
                fallback={<Badge>この GUI</Badge>}
              >
                <ConfirmButton label="取り消す" confirm="登録を取り消す" disabled={listing.busy()} onConfirm={() => revoke(device)} />
              </Show>
            </div>
          )}
        </For>
      </div>
      <TaskNote task={listing} />
      <Note>別の PC を加えるには、その PC の Pod Harness で同じ Hub に接続し、「登録を申し込む」を押します。取り消した機器は、すぐに接続できなくなります。</Note>

      <Section label="バックアップコード" />
      <Show
        when={codes()}
        fallback={
          <div class="list">
            <div class="list-row">
              <div class="list-main">
                <span class="list-name">残り {view()?.codes_left ?? "—"} 個</span>
                <span class="list-desc">GUI をすべて失ったときに使います。作り直すと、以前のコードはすべて使えなくなります</span>
              </div>
              <ConfirmButton
                label="作り直す"
                confirm="以前のコードを無効にする"
                disabled={renewing.busy()}
                onConfirm={() =>
                  void renewing.run(async () => {
                    localStorage.setItem(CODES_PENDING, "1");
                    setCodes((await link<{ codes: string[] }>("new_codes")).codes);
                  })
                }
              />
            </div>
          </div>
        }
      >
        {(made) => (
          <BackupCodes
            codes={made()}
            onKept={() => {
              localStorage.removeItem(CODES_PENDING);
              setCodes(null);
              void listing.run(load);
            }}
          />
        )}
      </Show>
      <TaskNote task={renewing} />
    </>
  );
}
