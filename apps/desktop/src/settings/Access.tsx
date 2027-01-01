import { For, Show, createSignal, onSettled } from "solid-js";
import { ConfirmButton, Field, Note, Section, Select, TaskNote } from "../design/components";
import { rpc } from "../hub";
import { createTask } from "../task";

type Token = { id: string; name: string; created_at: string; expires_at: string; expired: boolean };

const day = (ts: string) => new Date(ts).toLocaleDateString("ja-JP");

/** Tokens for programs that are not Pod Harness. They can only read. */
export default function Access() {
  const [tokens, setTokens] = createSignal<Token[]>([]);
  const [name, setName] = createSignal("");
  const [days, setDays] = createSignal("90");
  const [made, setMade] = createSignal<{ id: string; token: string } | null>(null);
  const task = createTask();
  const load = async () => {
    setTokens((await rpc<{ tokens: Token[] }>("tokens.list")).tokens);
  };
  onSettled(() => void task.run(load));

  return (
    <>
      <Section label="アクセストークン" count={tokens().length} />
      <div class="list">
        <For each={tokens()} fallback={<div class="list-empty dim">ありません</div>}>
          {(token) => (
            <div class="list-row">
              <div class="list-main">
                <span class="list-name">{token.name}</span>
                <span class="list-desc">{token.expired ? "期限切れ" : `${day(token.expires_at)} まで`} · {day(token.created_at)} に発行</span>
              </div>
              <ConfirmButton
                label="取り消す"
                confirm="トークンを取り消す"
                disabled={task.busy()}
                onConfirm={() =>
                  void task.run(async () => {
                    await rpc("tokens.revoke", { id: token.id });
                    if (made()?.id === token.id) setMade(null);
                    await load();
                  }, "取り消しました")
                }
              />
            </div>
          )}
        </For>
      </div>
      <Show when={made()}>
        <Note tone="ok">発行しました。この値はもう表示できないので、いまコピーしてください。</Note>
        <Field label="トークン">
          <div class="inline-fields">
            <input class="input mono" aria-label="発行したトークン" readonly value={made()!.token} />
            <button class="btn" onClick={() => void task.run(() => navigator.clipboard.writeText(made()!.token), "コピーしました")}>
              コピー
            </button>
          </div>
        </Field>
      </Show>
      <Section label="新しく発行" />
      <Field label="名前" hint="使うツールの名前など、あとで見分けられるもの">
        <input class="input" aria-label="トークンの名前" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
      </Field>
      <Field label="有効期限">
        <Select
          label="有効期限"
          value={days()}
          options={[
            { value: "30", label: "30 日" },
            { value: "90", label: "90 日" },
            { value: "365", label: "1 年" },
          ]}
          onChange={setDays}
        />
      </Field>
      <TaskNote task={task} />
      <div class="actions">
        <button
          class="btn primary"
          disabled={task.busy() || !name().trim()}
          onClick={() =>
            void task.run(async () => {
              setMade(await rpc<{ id: string; token: string }>("tokens.create", { name: name().trim(), days: Number(days()) }));
              setName("");
              await load();
            })
          }
        >
          発行
        </button>
      </div>
    </>
  );
}
