import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { Badge, ConfirmButton, Field, Kv, Note, Section, Select, TaskNote } from "../design/components";
import { createTask } from "../hub";
import { callHost } from "./node-settings";

type Status = { installed: boolean; version: string; running: boolean; latest: string; update_available: boolean };
type Credential = {
  name: string;
  provider: string;
  email: string;
  status: string;
  status_message: string;
  disabled: boolean;
  runtime_only: boolean;
};
type Login = { url: string; state: string; user_code: string };

const PROVIDERS = [
  { value: "codex", label: "ChatGPT（Codex）" },
  { value: "claude", label: "Claude" },
  { value: "antigravity", label: "Google Antigravity" },
  { value: "kimi", label: "Kimi" },
  { value: "xai", label: "Grok（xAI）" },
  { value: "devin", label: "Devin" },
  { value: "meta", label: "Meta" },
];

export default function Subscriptions(props: { target: string }) {
  const target = untrack(() => props.target);
  const [status, setStatus] = createSignal<Status | null>(null);
  const [credentials, setCredentials] = createSignal<Credential[]>([]);
  const [provider, setProvider] = createSignal("codex");
  const [login, setLogin] = createSignal<Login | null>(null);
  const [redirect, setRedirect] = createSignal("");
  const task = createTask();

  async function loadCredentials() {
    const result = await callHost<{ credentials: Credential[] }>(target, "sidecar_credentials");
    setCredentials(result.credentials);
  }
  const applyStatus = (method: string, done = "") =>
    task.run(async () => {
      const next = await callHost<Status>(target, method);
      setStatus(next);
      if (next.running) await loadCredentials();
    }, done);

  async function checkLogin() {
    const pending = login();
    if (!pending) return;
    const result = await callHost<{ status: string; error?: string }>(target, "sidecar_oauth_status", { state: pending.state });
    if (login()?.state !== pending.state || result.status === "wait") return;
    setLogin(null);
    setRedirect("");
    if (result.status !== "ok") throw new Error(result.error || "ログインに失敗しました");
    await loadCredentials();
  }

  onSettled(() => {
    void applyStatus("sidecar_status");
    // Neither a finished login nor a program that exited is announced.
    const timer = setInterval(() => {
      if (status() && !task.busy()) callHost<Status>(target, "sidecar_status").then(setStatus, () => undefined);
      if (login() && !task.busy()) checkLogin().catch((cause) => void task.run(() => Promise.reject(cause)));
    }, 3000);
    return () => clearInterval(timer);
  });

  return (
    <>
      <Show when={status()}>
        <Kv
          formKeys
          rows={[
            {
              key: "状態",
              value: status()!.running ? (
                <Badge tone="ok">稼働中</Badge>
              ) : (
                <Badge>{status()!.installed ? "停止" : "未インストール"}</Badge>
              ),
            },
            ...(status()!.installed
              ? [
                  { key: "バージョン", value: status()!.version },
                  {
                    key: "更新",
                    value: status()!.update_available ? `${status()!.latest} があります` : status()!.latest ? "最新です" : "未確認",
                  },
                ]
              : []),
          ]}
        />
        <div class="actions start">
          <Show when={!status()!.installed}>
            <button class="btn primary" disabled={task.busy()} onClick={() => void applyStatus("sidecar_install", "インストールしました")}>
              インストール
            </button>
          </Show>
          <Show when={status()!.installed && !status()!.running}>
            <button class="btn primary" disabled={task.busy()} onClick={() => void applyStatus("sidecar_start", "起動しました")}>
              起動
            </button>
          </Show>
          <Show when={status()!.running && status()!.update_available}>
            <button class="btn" disabled={task.busy()} onClick={() => void applyStatus("sidecar_update", "更新しました")}>
              更新を適用
            </button>
          </Show>
          <Show when={status()!.installed && !status()!.update_available}>
            <button class="btn ghost muted" disabled={task.busy()} onClick={() => void applyStatus("sidecar_check_update")}>
              更新を確認
            </button>
          </Show>
        </div>
      </Show>
      <Show when={task.busy()}>
        <Note>処理しています…</Note>
      </Show>
      <TaskNote task={task} />
      <Show when={status()?.running}>
        <Section label="ログイン済みのアカウント" count={credentials().length} />
        <div class="list">
          <For each={credentials()} fallback={<div class="list-empty dim">ありません</div>}>
            {(credential) => (
              <div class="list-row">
                <div class="list-main">
                  <span class="list-name">{credential.email || credential.name}</span>
                  <span class="list-desc">{[credential.provider, credential.status_message].filter(Boolean).join(" · ")}</span>
                </div>
                <Badge tone={credential.disabled || credential.status === "error" ? "error" : "ok"}>
                  {credential.disabled ? "無効" : credential.status}
                </Badge>
                <Show when={!credential.runtime_only}>
                  <ConfirmButton
                    label="ログアウト"
                    confirm="認証情報を削除する"
                    disabled={task.busy()}
                    onConfirm={() =>
                      void task.run(async () => {
                        const result = await callHost<{ credentials: Credential[] }>(target, "sidecar_delete_credential", { name: credential.name,
                        });
                        setCredentials(result.credentials);
                      }, "ログアウトしました")
                    }
                  />
                </Show>
              </div>
            )}
          </For>
        </div>
        <Section label="アカウントを追加" />
        <Show
          when={login()}
          fallback={
            <Field label="サービス">
              <div class="inline-fields">
                <Select label="サービス" value={provider()} options={PROVIDERS} onChange={setProvider} />
                <button
                  class="btn"
                  disabled={task.busy()}
                  onClick={() =>
                    void task.run(async () => {
                      const started = await callHost<Login>(target, "sidecar_oauth_start", { provider: provider() });
                      setLogin(started);
                      await invoke("open_url", { url: started.url });
                    })
                  }
                >
                  ログイン
                </button>
              </div>
            </Field>
          }
        >
          <Note>ブラウザで認証を完了してください。完了すると自動で反映されます。</Note>
          <Show
            when={login()!.user_code}
            fallback={
              <Field label="遷移先の URL" hint="別の PC のノードでは、認証後に表示されたページの URL をここに貼り付けます">
                <div class="inline-fields">
                  <input class="input" aria-label="遷移先の URL" value={redirect()} onInput={(e) => setRedirect(e.currentTarget.value)} />
                  <button
                    class="btn"
                    disabled={task.busy() || !redirect().trim()}
                    onClick={() =>
                      void task.run(async () => {
                        await callHost(target, "sidecar_oauth_callback", { redirect_url: redirect().trim() });
                        await checkLogin();
                      })
                    }
                  >
                    送る
                  </button>
                </div>
              </Field>
            }
          >
            <Kv formKeys rows={[{ key: "入力するコード", value: login()!.user_code, mono: true }]} />
          </Show>
          <div class="actions">
            <button
              class="btn ghost muted"
              onClick={() =>
                void task.run(async () => {
                  const { state } = login()!;
                  setLogin(null);
                  setRedirect("");
                  await callHost(target, "sidecar_oauth_cancel", { state });
                }, "ログインをやめました")
              }
            >
              やめる
            </button>
            <button class="btn" onClick={() => void task.run(() => invoke("open_url", { url: login()!.url }))}>
              ブラウザで開き直す
            </button>
          </div>
        </Show>
      </Show>
    </>
  );
}
