import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { Badge, ConfirmButton, Field, Kv, Note, Section, Select, TaskNote } from "../design/components";
import { rpc, type ModelList } from "../hub";
import { createTask } from "../task";
import ModelSelect from "../ModelSelect";

type Term = { text: string; reading?: string };
type VoiceSettings = { model: string; language: string; smart: boolean; terms: Term[] };
type LocalModel = { id: string; name: string; size: number; installed: boolean };
type VoiceView = Omit<ModelList, "connections"> & {
  /** Smart says that the models of the connection can tidy up what was said. */
  connections: { id: string; name: string; smart: boolean }[];
  settings: VoiceSettings;
  local: {
    supported: boolean;
    version: string;
    latest: string;
    update_available: boolean;
    models: LocalModel[];
    /** The download that runs. Its model is empty while it is only the program. */
    job: { model: string; done: number; total: number } | null;
    problem: string;
  };
};
type Draft = Omit<VoiceSettings, "terms"> & { terms: string };

const LANGUAGES = [
  { value: "ja", label: "日本語" },
  { value: "en", label: "英語" },
  { value: "zh", label: "中国語" },
  { value: "ko", label: "韓国語" },
  { value: "de", label: "ドイツ語" },
  { value: "fr", label: "フランス語" },
  { value: "es", label: "スペイン語" },
  { value: "pt", label: "ポルトガル語" },
  { value: "it", label: "イタリア語" },
  { value: "ru", label: "ロシア語" },
  { value: "", label: "自動で判別" },
];

const TRAITS: Record<string, string> = {
  "qwen3-asr-1.7b": "精度を優先",
  "qwen3-asr-0.6b": "軽さを優先。GPU のない PC 向け",
};

const size = (bytes: number) => (bytes >= 1e9 ? `${(bytes / 1e9).toFixed(1)}GB` : `${Math.round(bytes / 1e6)}MB`);

const draftOf = ({ terms, ...rest }: VoiceSettings): Draft => ({
  ...rest,
  terms: terms.map((term) => (term.reading ? `${term.text}=${term.reading}` : term.text)).join("\n"),
});

const termsOf = (text: string): Term[] =>
  text
    .split("\n")
    .map((line) => line.split(/[=＝]/, 2).map((part) => part.trim()))
    .filter(([term]) => term)
    .map(([term, reading]) => (reading ? { text: term, reading } : { text: term }));

export default function Voice(props: { nodeId: string; onOpenModels: () => void }) {
  const nodeId = untrack(() => props.nodeId);
  const [view, setView] = createSignal<VoiceView | null>(null);
  const [draft, setDraft] = createSignal<Draft | null>(null);
  const saving = createTask();
  const task = createTask();

  const call = (operation: string, params: Record<string, unknown> = {}) =>
    rpc<VoiceView>(`nodes.${operation}`, { node_id: nodeId, ...params });
  function show(next: VoiceView) {
    setView(next);
    // What is being edited stays, but the first downloaded model is chosen by
    // the node, and a removed one is no choice any more.
    setDraft((current) => {
      if (!current) return draftOf(next.settings);
      const gone = current.model.startsWith("local/") && !next.models.some((model) => `${model.provider}/${model.id}` === current.model);
      return !current.model || gone ? { ...current, model: next.settings.model } : current;
    });
  }
  const run = (operation: string, params: Record<string, unknown> = {}, done = "") =>
    task.run(async () => show(await call(operation, params)), done);
  const edit = (patch: Partial<Draft>) => setDraft((current) => current && { ...current, ...patch });
  const save = () =>
    saving.run(async () => {
      const next = await call("voice_save", { ...draft()!, terms: termsOf(draft()!.terms) });
      setView(next);
      setDraft(draftOf(next.settings));
    }, "保存しました");

  onSettled(() => {
    void run("voice");
    const watch = setInterval(() => {
      if (view()?.local.job && !task.busy()) call("voice").then(show).catch(() => undefined);
    }, 1000);
    return () => clearInterval(watch);
  });

  const local = () => view()!.local;
  const smartModel = () => view()!.connections.some((connection) => connection.smart && draft()!.model.startsWith(`${connection.id}/`));
  const progress = () => {
    const job = local().job!;
    return job.total > 0 ? `${size(job.done)} / ${size(job.total)}` : "準備しています";
  };

  return (
    <>
      <Show when={view() && draft()}>
        <Section label="文字起こし" />
        <Field
          label="モデル"
          hint={view()!.models.length > 0 ? undefined : "下のローカルモデルをダウンロードするか、Google か OpenAI の API キーを設定してください"}
        >
          <ModelSelect label="文字起こしのモデル" optional value={draft()!.model} list={view()} onChange={(model) => edit({ model })} />
        </Field>
        <Show when={view()!.models.length === 0}>
          <div class="actions start">
            <button class="btn sm" onClick={() => props.onOpenModels()}>
              API キーを設定
            </button>
          </div>
        </Show>
        <Field label="話す言語">
          <Select label="話す言語" value={draft()!.language} options={LANGUAGES} onChange={(language) => edit({ language })} />
        </Field>
        <Show when={smartModel()}>
          <Field
            label="Smart"
            hint="言いよどみや言い直しを除き、箇条書きなどに整えます。入力欄の文章を選択してから話すと、「敬語にして」のように声で直せます"
          >
            <label class="check">
              <input type="checkbox" checked={draft()!.smart} onChange={(e) => edit({ smart: e.currentTarget.checked })} />
              話した内容を読みやすく整える
            </label>
          </Field>
        </Show>
        <Field
          label="用語"
          hint="1 行に 1 つ。読みにくいものは「PiNest=パイネスト」のように読みを付けます。会話やプロジェクトに出てくる名前は、書かなくても自動で渡します"
        >
          <textarea class="textarea short" aria-label="用語" value={draft()!.terms} onInput={(e) => edit({ terms: e.currentTarget.value })} />
        </Field>
        <Show when={draft()!.model && !draft()!.model.startsWith("local/")}>
          <Note>録音した声と、会話やプロジェクトから選んだ用語が、選んだ接続先に送られます。</Note>
        </Show>
        <TaskNote task={saving} />
        <div class="actions">
          <button class="btn primary" disabled={saving.busy()} onClick={() => void save()}>
            保存
          </button>
        </div>
        <Section label="ローカルモデル" />
        <Show
          when={local().supported}
          fallback={<Note>このノードでは、ローカルモデルを使えません。</Note>}
        >
          <Note>声を外部のサービスに送らずに文字にします。最初のダウンロードで、実行に使うプログラム（llama.cpp）も入ります。</Note>
          <div class="list">
            <For each={local().models} keyed={(model) => model.id}>
              {(model) => (
                <div class="list-row">
                  <div class="list-main">
                    <span class="list-name">{model().name}</span>
                    <span class="list-desc">{[TRAITS[model().id], size(model().size)].filter(Boolean).join(" · ")}</span>
                  </div>
                  <Show
                    when={local().job?.model === model().id}
                    fallback={
                      <Show
                        when={model().installed}
                        fallback={
                          <button
                            class="btn sm"
                            aria-label={`${model().name} をダウンロード`}
                            disabled={task.busy() || local().job !== null}
                            onClick={() => void run("voice_install", { model: model().id })}
                          >
                            ダウンロード
                          </button>
                        }
                      >
                        <Badge tone="ok">ダウンロード済み</Badge>
                        <ConfirmButton
                          label="削除"
                          confirm="モデルを削除する"
                          disabled={task.busy()}
                          onConfirm={() => void run("voice_remove", { model: model().id }, "削除しました")}
                        />
                      </Show>
                    }
                  >
                    <span class="dim">{progress()}</span>
                    <button class="btn sm" disabled={task.busy()} onClick={() => void run("voice_cancel")}>
                      中止
                    </button>
                  </Show>
                </div>
              )}
            </For>
          </div>
          <Show when={local().problem}>
            <Note tone="error">ダウンロードできませんでした: {local().problem}</Note>
          </Show>
          <Show when={local().version}>
            <Kv
              formKeys
              rows={[
                { key: "llama.cpp", value: local().version },
                { key: "更新", value: local().update_available ? `${local().latest} があります` : local().latest ? "最新です" : "未確認" },
              ]}
            />
            <div class="actions start">
              <Show
                when={local().job?.model !== ""}
                fallback={
                  <>
                    <span class="dim">{progress()}</span>
                    <button class="btn sm" onClick={() => void run("voice_cancel")}>
                      中止
                    </button>
                  </>
                }
              >
                <Show
                  when={local().update_available}
                  fallback={
                    <button class="btn ghost muted" disabled={task.busy()} onClick={() => void run("voice_check_update", {}, "更新を確認しました")}>
                      更新を確認
                    </button>
                  }
                >
                  <button class="btn" disabled={task.busy() || local().job !== null} onClick={() => void run("voice_install", { model: "" })}>
                    更新を適用
                  </button>
                </Show>
              </Show>
            </div>
          </Show>
        </Show>
      </Show>
      <TaskNote task={task} />
    </>
  );
}
