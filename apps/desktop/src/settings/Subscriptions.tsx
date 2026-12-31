import { For, Show, createSignal, onSettled, untrack } from "solid-js";
import { invoke } from "@tauri-apps/api/core";
import { Badge, ConfirmButton, Field, Kv, Note, Section, Select, TaskNote } from "../design/components";
import { createTask } from "../task";
import { Progress, versionRows, type ProgramStatus } from "./Installation";
import { callHost } from "./node-settings";

type Status = ProgramStatus & { running: boolean };
type Credential = {
  name: string;
  provider: string;
  email: string;
  status: string;
  status_message: string;
  disabled: boolean;
  runtime_only: boolean;
};
type Started = { url: string; state: string; user_code: string };
/** `known` are the accounts from before it; `sent` once the redirect URL is handed over. */
type Login = Started & { known: string[]; sent: boolean };

const PROVIDERS = [
  { value: "codex", label: "ChatGPT（Codex）" },
  { value: "claude", label: "Claude" },
  { value: "antigravity", label: "Google Antigravity" },
  { value: "kimi", label: "Kimi" },
  { value: "xai", label: "Grok（xAI）" },
  { value: "devin", label: "Devin" },
  { value: "meta", label: "Meta" },
];

const accountName = (credential: Credential) => credential.email || credential.name;

export default function Subscriptions(props: { target: string }) {
  const target = untrack(() => props.target);
  const [status, setStatus] = createSignal<Status | null>(null);
  const [credentials, setCredentials] = createSignal<Credential[]>([]);
  const [provider, setProvider] = createSignal("codex");
  const [login, setLogin] = createSignal<Login | null>(null);
  const [redirect, setRedirect] = createSignal("");
  const task = createTask();
  const signIn = createTask();

  async function show(next: Status) {
    const list = next.running ? (await callHost<{ credentials: Credential[] }>(target, "sidecar_credentials")).credentials : [];
    setStatus(next);
    setCredentials(list);
    // The program that was waiting for the login is gone, and the login with it.
    if (!next.running) setLogin(null);
    return list;
  }
  const refresh = async () => show(await callHost<Status>(target, "sidecar_status"));
  const applyStatus = (method: string, done = "") => task.run(async () => show(await callHost<Status>(target, method)), done);

  async function checkLogin() {
    const pending = login();
    if (!pending) return;
    const result = await callHost<{ status: string; error?: string }>(target, "sidecar_oauth_status", { state: pending.state });
    if (login()?.state !== pending.state || result.status === "wait") return;
    setLogin(null);
    setRedirect("");
    await signIn.run(
      async () => {
        if (result.status !== "ok") throw new Error(result.error || "ログインに失敗しました");
        return refresh();
      },
      (list) => {
        const added = list.filter((credential) => !pending.known.includes(credential.name));
        return added.length > 0 ? `${added.map(accountName).join("、")} を追加しました` : "ログインしました";
      },
    );
  }

  onSettled(() => {
    void applyStatus("sidecar_status");
    // Nothing announces a finished login, a program that exited, or what was
    // changed from another window.
    const watchStatus = setInterval(() => {
      if (status() && !task.busy() && !signIn.busy()) refresh().catch(() => undefined);
    }, 3000);
    const watchInstallation = setInterval(() => {
      if (status()?.installation && !task.busy()) refresh().catch(() => undefined);
    }, 1000);
    const watchLogin = setInterval(() => {
      if (login() && !signIn.busy()) checkLogin().catch((cause) => void signIn.run(() => Promise.reject(cause)));
    }, 1000);
    return () => {
      clearInterval(watchStatus);
      clearInterval(watchInstallation);
      clearInterval(watchLogin);
    };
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
                <Badge>{status()!.version ? "停止" : "未インストール"}</Badge>
              ),
            },
            ...versionRows("バージョン", status()!),
          ]}
        />
        <div class="actions start">
          <Show when={!status()!.version && status()!.supported && !status()!.installation}>
            <button class="btn primary" disabled={task.busy()} onClick={() => void applyStatus("sidecar_install")}>
              インストール
            </button>
          </Show>
          <Show when={status()!.version && !status()!.running && !status()!.installation}>
            <button class="btn primary" disabled={task.busy()} onClick={() => void applyStatus("sidecar_start", "起動しました")}>
              起動
            </button>
          </Show>
          <Show when={status()!.installation}>
            <Progress status={status()!} disabled={task.busy()} onCancel={() => void applyStatus("sidecar_cancel")} />
          </Show>
          <Show when={status()!.update_available && !status()!.installation}>
            <button class="btn" disabled={task.busy()} onClick={() => void applyStatus("sidecar_install")}>
              更新を適用
            </button>
          </Show>
          <Show when={status()!.version && !status()!.update_available && !status()!.installation}>
            <button class="btn ghost muted" disabled={task.busy()} onClick={() => void applyStatus("sidecar_check_update", "更新を確認しました")}>
              更新を確認
            </button>
          </Show>
        </div>
      </Show>
      <Show when={status() && !status()!.supported}>
        <Note>このノードの OS と CPU に対応するバージョンがありません。</Note>
      </Show>
      <Show when={status()?.problem}>
        <Note tone="error">インストールできませんでした: {status()!.problem}</Note>
      </Show>
      <Show when={task.busy()}>
        <Note>処理しています…</Note>
      </Show>
      <TaskNote task={task} />
      <Show when={status()?.running}>
        <Section label="ログイン済みのアカウント" count={credentials().length} />
        <div class="list">
          <For each={credentials()} keyed={(credential) => credential.name} fallback={<div class="list-empty dim">ありません</div>}>
            {(credential) => (
              <div class="list-row">
                <div class="list-main">
                  <span class="list-name">{accountName(credential())}</span>
                  <span class="list-desc">{[credential().provider, credential().status_message].filter(Boolean).join(" · ")}</span>
                </div>
                <Badge tone={credential().disabled || credential().status === "error" ? "error" : "ok"}>
                  {credential().disabled ? "無効" : credential().status}
                </Badge>
                <Show when={!credential().runtime_only}>
                  <ConfirmButton
                    label="ログアウト"
                    confirm="認証情報を削除する"
                    disabled={task.busy()}
                    onConfirm={() =>
                      void task.run(async () => {
                        const result = await callHost<{ credentials: Credential[] }>(target, "sidecar_delete_credential", {
                          name: credential().name,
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
                  disabled={signIn.busy()}
                  onClick={() =>
                    void signIn.run(async () => {
                      const known = credentials().map((credential) => credential.name);
                      const started = await callHost<Started>(target, "sidecar_oauth_start", { provider: provider() });
                      setLogin({ ...started, known, sent: false });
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
          <Note>
            {login()!.sent
              ? "ログインを確認しています…"
              : login()!.user_code
                ? "ブラウザでコードを入力して認証してください。完了すると自動で反映されます。"
                : "ブラウザで認証したあと、最後に開いたページの URL を貼り付けて送ってください。"}
          </Note>
          <Show when={!login()!.sent && !login()!.user_code}>
            <Field label="遷移先の URL" hint="ページを開けないと表示されても、アドレス欄の URL をそのまま使えます">
              <div class="inline-fields">
                <input class="input" aria-label="遷移先の URL" value={redirect()} onInput={(e) => setRedirect(e.currentTarget.value)} />
                <button
                  class="btn"
                  disabled={signIn.busy() || !redirect().trim()}
                  onClick={() =>
                    void signIn.run(async () => {
                      await callHost(target, "sidecar_oauth_callback", { redirect_url: redirect().trim() });
                      setLogin((current) => current && { ...current, sent: true });
                    })
                  }
                >
                  送る
                </button>
              </div>
            </Field>
          </Show>
          <Show when={login()!.user_code}>
            <Kv formKeys rows={[{ key: "入力するコード", value: login()!.user_code, mono: true }]} />
          </Show>
          <div class="actions">
            <button
              class="btn ghost muted"
              onClick={() =>
                void signIn.run(async () => {
                  const { state } = login()!;
                  setLogin(null);
                  setRedirect("");
                  await callHost(target, "sidecar_oauth_cancel", { state });
                }, "ログインをやめました")
              }
            >
              やめる
            </button>
            <Show when={!login()!.sent}>
              <button class="btn" onClick={() => void signIn.run(() => invoke("open_url", { url: login()!.url }))}>
                ブラウザで開き直す
              </button>
            </Show>
          </div>
        </Show>
        <TaskNote task={signIn} />
      </Show>
    </>
  );
}
