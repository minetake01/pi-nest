import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import { Select } from "./design/components";
import { Icon } from "./design/icons";
import { modelRef, rpc, thinkingOptions, type ModelList, type SlashCommand } from "./hub";
import ModelSelect from "./ModelSelect";
import Thumbnail from "./Thumbnail";
import VoiceInput, { type HeardCall } from "./VoiceInput";
import { reasonOf } from "./format";
import { clearDraft, readDraft, writeDraft } from "./drafts";

export type Attachment = { name: string; mime_type: string; data: string; size: number };
export type RunConfig = { model: string; thinking: string };

/** Base64 adds a third, and the Hub closes a socket that sends over 16MB. */
const MAX_ATTACHMENT_BYTES = 10 * 1024 * 1024;

function readImage(file: File): Promise<Attachment> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error);
    reader.onload = () =>
      resolve({
        name: file.name,
        mime_type: file.type,
        data: String(reader.result).split(",", 2)[1],
        size: file.size,
      });
    reader.readAsDataURL(file);
  });
}

export default function Composer(props: {
  running: boolean;
  /** Why nothing can be sent now; empty when it can. */
  blocked: string;
  nodeId: string;
  /** Null until there is one. */
  sessionId: string | null;
  cwd: string;
  /** The nodes that may turn speech into text, the preferred one first. */
  voiceNodes: string[];
  onVoiceSetUp: (nodeId: string) => void;
  onHeard: (sessionId: string | null, call: HeardCall) => void;
  models: ModelList | null;
  config: RunConfig;
  onConfig: (config: RunConfig) => void;
  /** Resolves to false when the text was not taken and should stay. */
  onSend: (text: string, images: Attachment[]) => Promise<boolean>;
  onStop: () => void;
  onError: (message: string) => void;
}) {
  const [input, setInput] = createSignal("");
  const [images, setImages] = createSignal<Attachment[]>([]);
  const [sending, setSending] = createSignal(false);
  const [commands, setCommands] = createSignal<SlashCommand[]>([]);
  const [cursor, setCursor] = createSignal(0);
  const [dismissed, setDismissed] = createSignal(false);
  /** Speech is on its way into the field, so what is there is not all of it. */
  const [speaking, setSpeaking] = createSignal(false);
  let picker!: HTMLInputElement;
  let field!: HTMLTextAreaElement;

  /** The field and the attachments are one draft, kept under the session being written for. */
  function remember(text: string, attached: Attachment[]) {
    setInput(text);
    setImages(attached);
    writeDraft(props.sessionId, { text, images: attached });
  }
  const setText = (text: string) => remember(text, images());
  const setAttached = (attached: Attachment[]) => remember(input(), attached);

  // Switching sessions brings back what was left in the one now shown.
  createEffect(
    () => props.sessionId,
    (sessionId) => {
      const draft = readDraft(sessionId);
      setInput(draft.text);
      setImages(draft.images);
      setCursor(0);
      setDismissed(false);
      // The caret goes to the end of what was left, so writing goes on from there.
      queueMicrotask(() => {
        if (!field) return;
        const end = field.value.length;
        field.setSelectionRange(end, end);
        field.scrollTop = field.scrollHeight;
      });
    },
  );

  const typingCommand = createMemo(() => !props.running && !props.blocked && /^\/\S*$/.test(input()));
  const matches = createMemo(() => {
    if (!typingCommand() || dismissed()) return [];
    const typed = input().slice(1).toLowerCase();
    // A session that does not exist yet has nothing to compact.
    return commands().filter(
      (command) => command.name.toLowerCase().startsWith(typed) && !(props.sessionId === null && command.source === "builtin"),
    );
  });

  createEffect(
    () => (typingCommand() ? `${props.nodeId}\n${props.cwd}` : ""),
    (key) => {
      if (!key) return;
      const [nodeId, cwd] = key.split("\n");
      rpc<{ commands: SlashCommand[] }>("nodes.commands", { node_id: nodeId, local_path: cwd })
        .then((result) => setCommands(result.commands))
        .catch((cause) => props.onError(reasonOf(cause)));
    },
  );

  function complete(command: SlashCommand) {
    setText(`/${command.name} `);
    setCursor(0);
  }

  async function attach(files: Iterable<File>) {
    const picked = [...files].filter((file) => file.type.startsWith("image/"));
    if (picked.length === 0) return;
    if (props.running) {
      props.onError("実行中の介入には画像を付けられません");
      return;
    }
    const total = [...images(), ...picked].reduce((sum, file) => sum + file.size, 0);
    if (total > MAX_ATTACHMENT_BYTES) {
      props.onError("添付できる画像は合計 10MB までです");
      return;
    }
    const at = props.sessionId;
    try {
      const read = await Promise.all(picked.map(readImage));
      // Another session came up meanwhile, and these belong to none of it.
      if (props.sessionId !== at) return;
      setAttached([...images(), ...read]);
    } catch (cause) {
      props.onError(reasonOf(cause));
    }
  }

  const hasContent = () => input().trim() !== "" || images().length > 0;
  /** While the agent works, an untouched composer offers to stop it. */
  const stoppable = () => props.running && !hasContent();
  const sendable = () =>
    !sending() && !speaking() && !props.blocked && (input().trim() !== "" || (images().length > 0 && !props.running));

  async function send() {
    if (!sendable()) return;
    const at = props.sessionId;
    const text = input().trim();
    const attached = props.running ? [] : images();
    const model = props.models?.models.find((item) => modelRef(item) === props.config.model);
    if (attached.length > 0 && model && !model.images) {
      props.onError(`${model.name || model.id} は画像を扱えません。モデルを変えるか、画像を外してください`);
      return;
    }
    setSending(true);
    try {
      if (await props.onSend(text, attached)) {
        if (props.sessionId !== at) {
          // A new session took the text: what was typed for it leaves that place empty.
          clearDraft(at);
          return;
        }
        // What was not sent stays, like the pictures a steering turn does not carry.
        const kept = props.running ? images() : [];
        setInput("");
        setImages(kept);
        writeDraft(at, { text: "", images: kept });
      }
    } finally {
      setSending(false);
    }
  }

  function insert(text: string, replaced: string) {
    const from = field.value.slice(field.selectionStart, field.selectionEnd) === replaced ? field.selectionStart : field.value.indexOf(replaced);
    if (replaced && from >= 0) field.setSelectionRange(from, from + replaced.length);
    field.focus();
    const { value, selectionStart, selectionEnd } = field;
    // The browser's own command, because it is what Ctrl+Z can take back.
    if (document.execCommand(text ? "insertText" : "delete", false, text) && field.value !== value) return;
    setText(value.slice(0, selectionStart) + text + value.slice(selectionEnd));
  }

  function onKeyDown(e: KeyboardEvent) {
    if (e.isComposing) return;
    const list = matches();
    if (list.length > 0) {
      const at = Math.min(cursor(), list.length - 1);
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        setCursor((at + (e.key === "ArrowDown" ? 1 : list.length - 1)) % list.length);
        return;
      }
      if (e.key === "Escape") {
        setDismissed(true);
        return;
      }
      const typedWhole = input() === `/${list[at].name}`;
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !typedWhole)) {
        e.preventDefault();
        complete(list[at]);
        return;
      }
    }
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      void send();
    }
  }

  return (
    <div class="composer">
      <Show when={matches().length > 0}>
        <div class="command-menu" role="listbox" aria-label="コマンド">
          <For each={matches()}>
            {(command, index) => (
              <button
                class={`command-row row-btn${Math.min(cursor(), matches().length - 1) === index() ? " on" : ""}`}
                role="option"
                onClick={() => complete(command)}
              >
                <span class="mono">/{command.name}</span>
                <span class="tool-summary">{command.source === "builtin" ? "ここまでの会話を要約して文脈を縮める" : command.description}</span>
              </button>
            )}
          </For>
        </div>
      </Show>
      <Show when={images().length > 0}>
        <div class="attachments">
          <For each={images()}>
            {(image) => (
              <span class="attached">
                <Thumbnail image={image} />
                <button
                  class="icon-btn"
                  aria-label={`${image.name} を外す`}
                  title="外す"
                  onClick={() => setAttached(images().filter((item) => item !== image))}
                >
                  <Icon name="close" size={12} />
                </button>
              </span>
            )}
          </For>
        </div>
      </Show>
      <textarea
        ref={field}
        class="composer-input"
        aria-label="指示"
        rows={2}
        disabled={!!props.blocked}
        placeholder={
          props.blocked || (props.running ? "実行中です。追加の指示は介入として送られます" : "指示を入力… / でコマンド")
        }
        value={input()}
        onInput={(e) => {
          setText(e.currentTarget.value);
          setDismissed(false);
        }}
        onKeyDown={onKeyDown}
        onPaste={(e) => void attach(e.clipboardData?.files ?? [])}
      />
      <div class="composer-bar">
        <input
          ref={picker}
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp"
          multiple
          hidden
          onChange={(e) => {
            void attach(e.currentTarget.files ?? []);
            e.currentTarget.value = "";
          }}
        />
        <button
          class="icon-btn"
          aria-label="画像を添付"
          title="画像を添付"
          disabled={props.running || !!props.blocked}
          onClick={() => picker.click()}
        >
          <Icon name="plus" size={18} />
        </button>
        <ModelSelect
          class="picker"
          label="モデル"
          list={props.models}
          disabled={props.running || !!props.blocked}
          value={props.config.model}
          onChange={(model) => props.onConfig({ ...props.config, model })}
        />
        <Show when={props.config.model}>
          <Select
            class="picker"
            label="思考レベル"
            disabled={props.running || !!props.blocked}
            value={props.config.thinking}
            options={thinkingOptions(props.models?.models ?? [], props.config.model, props.config.thinking)}
            onChange={(thinking) => props.onConfig({ ...props.config, thinking })}
          />
        </Show>
        <span class="spacer" />
        <VoiceInput
          nodes={props.voiceNodes}
          context={{ nodeId: props.nodeId, sessionId: props.sessionId, cwd: props.cwd }}
          disabled={!!props.blocked}
          written={() => ({ text: field.value, selected: field.value.slice(field.selectionStart, field.selectionEnd) })}
          onText={insert}
          onHeard={props.onHeard}
          onBusy={setSpeaking}
          onSetUp={props.onVoiceSetUp}
          onError={props.onError}
        />
        <button
          class="send"
          aria-label={stoppable() ? "停止" : props.running ? "介入として送る" : "送信"}
          disabled={!stoppable() && !sendable()}
          onClick={() => (stoppable() ? props.onStop() : void send())}
        >
          <Icon name={stoppable() ? "stop" : "arrow-up"} size={18} />
        </button>
      </div>
    </div>
  );
}
