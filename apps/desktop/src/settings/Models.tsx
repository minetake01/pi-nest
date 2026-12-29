import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { Badge, ConfirmButton, Field, Note, Section, Select, TaskNote } from "../design/components";
import { defaultModelRef, thinkingOptions, type NodeModels } from "../hub";
import { createTask } from "../task";
import ModelSelect from "../ModelSelect";
import { HUB, callHost, parsePairs, type ManualModel, type ModelSettings, type Provider } from "./node-settings";

const ENDPOINT_HINTS: Record<string, string> = {
  "openai-compatible": "例: http://127.0.0.1:11434/v1",
  "anthropic-compatible": "例: https://example.com/anthropic（/v1/messages の手前まで）",
};

function ProviderForm(props: { target: string; provider: Provider; onSaved: (settings: ModelSettings) => void; onCancel: () => void }) {
  const provider = untrack(() => props.provider);
  const custom = provider.custom_endpoint;
  const [apiKey, setApiKey] = createSignal("");
  const [baseUrl, setBaseUrl] = createSignal(provider.base_url);
  const [headers, setHeaders] = createSignal("");
  const [dropHeaders, setDropHeaders] = createSignal(false);
  const task = createTask();
  const save = () =>
    task.run(async () => {
      const settings = await callHost<ModelSettings>(props.target, "set_provider", {
        provider: provider.id,
        ...(apiKey().trim() ? { api_key: apiKey().trim() } : {}),
        ...(custom ? { base_url: baseUrl().trim() } : {}),
        ...(headers().trim() ? { headers: parsePairs(headers(), ":") } : dropHeaders() ? { headers: {} } : {}),
      });
      props.onSaved(settings);
    });
  return (
    <div class="form">
      <Field label="API キー" hint={provider.has_api_key ? "空のままなら保存済みのキーを使い続けます" : custom ? "不要なら空のまま" : undefined}>
        <input class="input" type="password" aria-label="API キー" value={apiKey()} onInput={(e) => setApiKey(e.currentTarget.value)} />
      </Field>
      <Show when={custom}>
        <Field label="接続先 URL" hint={ENDPOINT_HINTS[provider.id]}>
          <input class="input" aria-label="接続先 URL" value={baseUrl()} onInput={(e) => setBaseUrl(e.currentTarget.value)} />
        </Field>
        <Field
          label="追加ヘッダー"
          hint={provider.header_names.length > 0 ? `保存済み: ${provider.header_names.join(", ")}（入力すると置き換えます）` : "1 行に 1 つ、名前: 値"}
        >
          <textarea class="textarea short" aria-label="追加ヘッダー" value={headers()} onInput={(e) => setHeaders(e.currentTarget.value)} />
          <Show when={provider.header_names.length > 0}>
            <label class="check">
              <input type="checkbox" checked={dropHeaders()} onChange={(e) => setDropHeaders(e.currentTarget.checked)} />
              保存済みのヘッダーを消す
            </label>
          </Show>
        </Field>
      </Show>
      <TaskNote task={task} />
      <div class="actions">
        <button class="btn ghost muted" onClick={() => props.onCancel()}>
          キャンセル
        </button>
        <button class="btn primary" disabled={task.busy()} onClick={() => void save()}>
          保存
        </button>
      </div>
    </div>
  );
}

const NEW_MODEL: ManualModel = {
  provider: "openai-compatible",
  model: "",
  name: "",
  capabilities: { tools: true, images: false, thinking: false, context_window: 0, max_output_tokens: 0 },
};

function ManualModelForm(props: {
  target: string;
  providers: Provider[];
  model: ManualModel | null;
  onSaved: (settings: ModelSettings) => void;
  onCancel: () => void;
}) {
  const existing = untrack(() => props.model);
  const [draft, setDraft] = createSignal<ManualModel>(existing ?? NEW_MODEL);
  const task = createTask();
  const capability = (patch: Partial<ManualModel["capabilities"]>) =>
    setDraft((current) => ({ ...current, capabilities: { ...current.capabilities, ...patch } }));
  return (
    <div class="form">
      <Show when={!existing}>
        <Field label="プロバイダ">
          <Select
            label="プロバイダ"
            value={draft().provider}
            options={props.providers.map((provider) => ({ value: provider.id, label: provider.name }))}
            onChange={(provider) => setDraft((current) => ({ ...current, provider }))}
          />
        </Field>
        <Field label="モデル ID">
          <input
            class="input"
            aria-label="モデル ID"
            value={draft().model}
            onInput={(e) => {
              const model = e.currentTarget.value;
              setDraft((current) => ({ ...current, model }));
            }}
          />
        </Field>
      </Show>
      <Field label="表示名" hint="空ならモデル ID を使います">
        <input
          class="input"
          aria-label="表示名"
          value={draft().name}
          onInput={(e) => {
            const name = e.currentTarget.value;
            setDraft((current) => ({ ...current, name }));
          }}
        />
      </Field>
      <Field label="できること">
        <div class="checks">
          <label class="check">
            <input type="checkbox" checked={draft().capabilities.tools} onChange={(e) => capability({ tools: e.currentTarget.checked })} />
            ツール
          </label>
          <label class="check">
            <input type="checkbox" checked={draft().capabilities.images} onChange={(e) => capability({ images: e.currentTarget.checked })} />
            画像
          </label>
          <label class="check">
            <input
              type="checkbox"
              checked={draft().capabilities.thinking}
              onChange={(e) => capability({ thinking: e.currentTarget.checked })}
            />
            思考
          </label>
        </div>
      </Field>
      <Field label="文脈の長さ" hint="トークン数。残りが少なくなると（長さに応じて 1〜2 割）、自動で要約します。0 は不明で、自動では要約しません">
        <input
          class="input"
          type="number"
          min="0"
          aria-label="文脈の長さ"
          value={draft().capabilities.context_window}
          onInput={(e) => capability({ context_window: Math.max(0, Math.trunc(Number(e.currentTarget.value))) })}
        />
      </Field>
      <Field label="最大出力" hint="1 回の応答の上限のトークン数。文脈の残りが少ないときは、収まるように下げます。0 なら指定しません">
        <input
          class="input"
          type="number"
          min="0"
          aria-label="最大出力"
          value={draft().capabilities.max_output_tokens}
          onInput={(e) => capability({ max_output_tokens: Math.max(0, Math.trunc(Number(e.currentTarget.value))) })}
        />
      </Field>
      <TaskNote task={task} />
      <div class="actions">
        <button class="btn ghost muted" onClick={() => props.onCancel()}>
          キャンセル
        </button>
        <button
          class="btn primary"
          disabled={task.busy() || !draft().model.trim()}
          onClick={() =>
            void task.run(async () =>
              props.onSaved(await callHost<ModelSettings>(props.target, "set_manual_model", { ...draft() })),
            )
          }
        >
          保存
        </button>
      </div>
    </div>
  );
}

export default function Models(props: { target: string }) {
  const target = untrack(() => props.target);
  const [settings, setSettings] = createSignal<ModelSettings | null>(null);
  /** A node's models with its defaults; the Hub starts no sessions and has none. */
  const [models, setModels] = createSignal<NodeModels | null>(null);
  const [defaults, setDefaults] = createSignal<{ model: string; thinking: string } | null>(null);
  /** The one form that is open: a provider id, a manual model, or a new one. */
  const [editing, setEditing] = createSignal<string | null>(null);
  const task = createTask();
  const saving = createTask();

  async function applied(next: ModelSettings) {
    setSettings(next);
    setEditing(null);
    if (target === HUB) return;
    const available = await callHost<NodeModels>(target, "models");
    setModels(available);
    // What is being chosen outlives a change of the keys below it.
    setDefaults((current) => current ?? { model: defaultModelRef(available), thinking: available.defaults.thinking_level });
  }
  onSettled(() => {
    void task.run(async () => applied(await callHost<ModelSettings>(target, "settings")));
  });
  const saveDefaults = () =>
    saving.run(async () => {
      const { model, thinking } = defaults()!;
      await callHost(target, "set_defaults", { model, thinking_level: thinking });
    }, "保存しました");
  const modelKey = (model: ManualModel) => `model:${model.provider}/${model.model}`;
  const providerName = (id: string) => settings()?.providers.find((provider) => provider.id === id)?.name ?? id;

  return (
    <>
      <TaskNote task={task} />
      <Show when={models() && defaults()}>
        <Section label="新しいセッションの既定" />
        <Field label="モデル" hint={models()!.connections.length > 0 ? undefined : "先に API キーかサブスクリプションを設定してください"}>
          <ModelSelect
            label="既定のモデル"
            value={defaults()!.model}
            list={models()}
            onChange={(model) => setDefaults((current) => ({ ...current!, model }))}
          />
        </Field>
        <Show when={defaults()!.model}>
          <Field label="思考レベル">
            <Select
              label="既定の思考レベル"
              value={defaults()!.thinking}
              options={thinkingOptions(models()!.models, defaults()!.model, defaults()!.thinking)}
              onChange={(thinking) => setDefaults((current) => ({ ...current!, thinking }))}
            />
          </Field>
        </Show>
        <TaskNote task={saving} />
        <div class="actions">
          <button class="btn primary" disabled={saving.busy() || !defaults()!.model} onClick={() => void saveDefaults()}>
            保存
          </button>
        </div>
      </Show>
      <Show when={settings()}>
        <Section label="API キー" />
        <div class="list">
          <For each={settings()!.providers}>
            {(provider) => (
              <Show
                when={editing() === provider.id}
                fallback={
                  <div class="list-row">
                    <div class="list-main">
                      <span class="list-name">{provider.name}</span>
                      <Show when={provider.base_url}>
                        <span class="list-desc mono">{provider.base_url}</span>
                      </Show>
                    </div>
                    <Show when={provider.configured}>
                      <Badge tone="ok">設定済み</Badge>
                    </Show>
                    <button class="btn sm" aria-label={`${provider.name} を${provider.configured ? "変更" : "設定"}`} onClick={() => setEditing(provider.id)}>
                      {provider.configured ? "変更" : "設定"}
                    </button>
                    <Show when={provider.configured}>
                      <ConfirmButton
                        label="削除"
                        confirm="キーを削除する"
                        disabled={task.busy()}
                        onConfirm={() =>
                          void task.run(async () =>
                            applied(await callHost<ModelSettings>(target, "remove_provider", { provider: provider.id })),
                            "削除しました",
                          )
                        }
                      />
                    </Show>
                  </div>
                }
              >
                <div class="list-form">
                  <span class="list-name">{provider.name}</span>
                  <ProviderForm target={target} provider={provider} onSaved={(next) => void task.run(() => applied(next), "保存しました")} onCancel={() => setEditing(null)} />
                </div>
              </Show>
            )}
          </For>
        </div>
        <Section label="カタログにないモデル" count={settings()!.manual_models.length} />
        <Note>モデルの選択欄で ID を入力すれば、登録しなくても使えます。登録すると一覧に並び、できることや文脈の長さを指定できます。</Note>
        <div class="list">
          <For each={settings()!.manual_models} fallback={<div class="list-empty dim">ありません</div>}>
            {(model) => (
              <Show
                when={editing() === modelKey(model)}
                fallback={
                  <div class="list-row">
                    <div class="list-main">
                      <span class="list-name">{model.name}</span>
                      <span class="list-desc">
                        {providerName(model.provider)} · {model.model}
                      </span>
                    </div>
                    <button class="btn sm" aria-label={`${model.name} を変更`} onClick={() => setEditing(modelKey(model))}>
                      変更
                    </button>
                    <ConfirmButton
                      label="削除"
                      confirm="モデルを削除する"
                      disabled={task.busy()}
                      onConfirm={() =>
                        void task.run(async () =>
                          applied(
                            await callHost<ModelSettings>(target, "remove_manual_model", {
                              provider: model.provider,
                              model: model.model,
                            }),
                          ),
                          "削除しました",
                        )
                      }
                    />
                  </div>
                }
              >
                <div class="list-form">
                  <span class="list-name">{model.model}</span>
                  <ManualModelForm
                    target={target}
                    providers={settings()!.providers}
                    model={model}
                    onSaved={(next) => void task.run(() => applied(next), "保存しました")}
                    onCancel={() => setEditing(null)}
                  />
                </div>
              </Show>
            )}
          </For>
        </div>
        <Show
          when={editing() === "new-model"}
          fallback={
            <div class="actions start">
              <button class="btn" onClick={() => setEditing("new-model")}>
                モデルを追加
              </button>
            </div>
          }
        >
          <ManualModelForm
            target={target}
            providers={settings()!.providers}
            model={null}
            onSaved={(next) => void task.run(() => applied(next), "保存しました")}
            onCancel={() => setEditing(null)}
          />
        </Show>
      </Show>
    </>
  );
}
