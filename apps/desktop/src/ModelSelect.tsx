import { Show, createSignal, untrack } from "solid-js";
import { Dialog, Field, Note, Select } from "./design/components";
import { modelOptions, modelRef, type ModelList } from "./hub";

const ENTER = "enter";

/** Splits "direct:openrouter/maker/model" after the connection; the model id may have slashes too. */
function splitRef(ref: string) {
  const slash = ref.indexOf("/");
  return slash < 0 ? { connection: "", id: "" } : { connection: ref.slice(0, slash), id: ref.slice(slash + 1) };
}

function ModelEntry(props: { list: ModelList | null; value: string; onDone: (ref: string | null) => void }) {
  const connections = untrack(() => props.list?.connections ?? []);
  const current = untrack(() => splitRef(props.value));
  const known = connections.some((item) => item.id === current.connection);
  const [connection, setConnection] = createSignal(known ? current.connection : (connections[0]?.id ?? ""));
  const [id, setId] = createSignal(known ? current.id : "");
  const ready = () => connection() !== "" && id().trim() !== "";
  const done = () => ready() && props.onDone(`${connection()}/${id().trim()}`);
  return (
    <Dialog title="モデル ID を入力" compact onClose={() => props.onDone(null)}>
      <div class="model-entry">
        <Show when={connections.length > 0} fallback={<Note>先に「設定」の「モデル」か「サブスクリプション」で、接続先を用意してください。</Note>}>
          <Field label="接続先">
            <Select
              label="接続先"
              value={connection()}
              options={connections.map((item) => ({ value: item.id, label: item.name }))}
              onChange={setConnection}
            />
          </Field>
          <Field label="モデル ID" hint="接続先が決めた ID をそのまま入力します">
            <input
              class="input"
              aria-label="モデル ID"
              // The dialog takes the focus first when it opens.
              ref={(element) => requestAnimationFrame(() => element.focus())}
              value={id()}
              onInput={(e) => setId(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.isComposing) done();
              }}
            />
          </Field>
        </Show>
        <div class="dialog-actions">
          <button class="btn ghost muted" onClick={() => props.onDone(null)}>
            キャンセル
          </button>
          <button class="btn primary" disabled={!ready()} onClick={done}>
            このモデルを使う
          </button>
        </div>
      </div>
    </Dialog>
  );
}

/** The one way to choose a model: from the list, or by its id when the list lacks it. */
export default function ModelSelect(props: {
  label: string;
  value: string;
  /** Null until it is read. */
  list: ModelList | null;
  /** Offers to use no model. */
  optional?: boolean;
  class?: string;
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  const [entering, setEntering] = createSignal(false);
  const options = () => {
    const models = props.list?.models ?? [];
    const { connection, id } = splitRef(props.value);
    return [
      ...(props.optional ? [{ value: "", label: "使わない" }] : []),
      { value: ENTER, label: "モデル ID を入力…", always: true },
      ...(id && !models.some((model) => modelRef(model) === props.value) ? [{ value: props.value, label: id, group: connection, also: props.value }] : []),
      ...modelOptions(models),
    ];
  };
  return (
    <>
      <Select
        class={props.class}
        label={props.label}
        placeholder="モデルを選択"
        search={{ placeholder: "モデルを検索…", nothing: "一致するモデルはありません" }}
        disabled={props.disabled}
        value={props.value}
        options={options()}
        onChange={(value) => (value === ENTER ? setEntering(true) : props.onChange(value))}
      />
      <Show when={entering()}>
        <ModelEntry
          list={props.list}
          value={props.value}
          onDone={(ref) => {
            setEntering(false);
            if (ref !== null) props.onChange(ref);
          }}
        />
      </Show>
    </>
  );
}

/** Leads to where a connection is set up, while there is none. */
export function ModelSetup(props: { list: ModelList | null; onOpen: (section: "models" | "subscriptions") => void }) {
  return (
    <Show when={props.list?.connections.length === 0}>
      <Field label="モデルの準備" hint="使える接続先がありません">
        <div class="inline-fields">
          <button class="btn sm" onClick={() => props.onOpen("models")}>
            API キーを設定
          </button>
          <button class="btn sm" onClick={() => props.onOpen("subscriptions")}>
            サブスクリプションでログイン
          </button>
        </div>
      </Field>
    </Show>
  );
}
