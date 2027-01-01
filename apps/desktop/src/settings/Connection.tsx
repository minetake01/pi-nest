import { Badge, Kv } from "../design/components";

export type HubConnection = { url: string; online: boolean; version: string };

/** Where the Hub is. Another one is chosen on the page that this GUI was set up with. */
export default function Connection(props: { hub: HubConnection; onChange: () => void }) {
  return (
    <>
      <Kv
        formKeys
        rows={[
          { key: "Hub の場所", value: props.hub.url, mono: true },
          {
            key: "状態",
            value: props.hub.online ? <Badge tone="ok">接続中</Badge> : <Badge tone="warn">未接続</Badge>,
          },
          ...(props.hub.online && props.hub.version ? [{ key: "バージョン", value: props.hub.version }] : []),
        ]}
      />
      <div class="actions start">
        <button class="btn" onClick={() => props.onChange()}>
          接続先を変更
        </button>
      </div>
    </>
  );
}
