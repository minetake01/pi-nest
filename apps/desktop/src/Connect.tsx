import { Match, Show, Switch, createSignal, onSettled, untrack } from "solid-js";
import { listen } from "@tauri-apps/api/event";
import BackupCodes from "./BackupCodes";
import { Field, Note, Spinner, TaskNote } from "./design/components";
import { CODES_PENDING, link } from "./hub";
import { createTask } from "./task";

export type Enrollment = { state: "set_up" | "join"; hubUrl: string; notice: string };

/** Where the Hub is, and how this GUI becomes one the Hub and the other PCs know. */
export default function Connect(props: {
  hubUrl: string;
  setupCode: string;
  connected: boolean;
  hubVersion: string;
  busy: boolean;
  error: string;
  enrollment: Enrollment | null;
  onConnect: (hubUrl: string) => void;
  onEnrolled: (recovered: boolean) => void;
  onCancel: () => void;
  onBack: () => void;
}) {
  const [url, setUrl] = createSignal(untrack(() => props.hubUrl));
  const [setupCode, setSetupCode] = createSignal(untrack(() => props.setupCode));
  const [backupCode, setBackupCode] = createSignal("");
  const [way, setWay] = createSignal<"choose" | "pair" | "recover">("choose");
  const [number, setNumber] = createSignal("");
  const [codes, setCodes] = createSignal<string[] | null>(null);
  const task = createTask();

  onSettled(() => {
    const listening = listen<string>("pairing-number", ({ payload }) => setNumber(payload));
    return () => {
      void listening.then((stop) => stop());
      void link("pair_cancel");
    };
  });

  const setUp = () =>
    task.run(async () => {
      const made = await link<{ codes: string[] }>("set_up", { url: props.enrollment!.hubUrl, code: setupCode() });
      localStorage.setItem(CODES_PENDING, "1");
      setCodes(made.codes);
    });
  const pair = () => {
    setWay("pair");
    setNumber("");
    void task.run(async () => {
      try {
        await link("pair", { url: props.enrollment!.hubUrl });
        props.onEnrolled(false);
      } catch (cause) {
        setWay("choose");
        throw cause;
      }
    });
  };
  const recover = () =>
    task.run(async () => {
      await link("recover", { url: props.enrollment!.hubUrl, code: backupCode() });
      props.onEnrolled(true);
    });
  const back = () => {
    task.clear();
    setWay("choose");
    props.onBack();
  };

  return (
    <div class="connect">
      <div class="connect-card">
        <Switch>
          <Match when={codes()}>
            {(made) => (
              <>
                <div class="connect-title">バックアップコード</div>
                <BackupCodes
                  codes={made()}
                  onKept={() => {
                    localStorage.removeItem(CODES_PENDING);
                    props.onEnrolled(false);
                  }}
                />
              </>
            )}
          </Match>
          <Match when={props.enrollment?.state === "set_up"}>
            <div class="connect-title">新しい Hub をセットアップ</div>
            <Show when={props.enrollment!.notice}>
              <Note tone="error">{props.enrollment!.notice}</Note>
            </Show>
            <Note>この GUI が最初の機器になります。Hub を起動した画面かログに表示されている登録コードを入力してください。</Note>
            <Field label="登録コード">
              <input
                class="input mono"
                aria-label="登録コード"
                placeholder="XXXX-XXXX-XXXX-XXXX"
                value={setupCode()}
                onInput={(e) => setSetupCode(e.currentTarget.value)}
              />
            </Field>
            <TaskNote task={task} />
            <div class="connect-actions">
              <button class="btn ghost muted" disabled={task.busy()} onClick={back}>
                戻る
              </button>
              <button class="btn primary" disabled={task.busy() || !setupCode().trim()} onClick={() => void setUp()}>
                セットアップ
              </button>
            </div>
          </Match>
          <Match when={props.enrollment?.state === "join"}>
            <div class="connect-title">この PC を登録</div>
            <Show when={props.enrollment!.notice}>
              <Note tone="error">{props.enrollment!.notice}</Note>
            </Show>
            <Switch>
              <Match when={way() === "choose"}>
                <Note>登録済みの GUI で許可すると、この PC から使えるようになります。</Note>
                <TaskNote task={task} />
                <div class="connect-actions">
                  <button class="btn ghost muted" onClick={back}>
                    戻る
                  </button>
                  <button
                    class="btn"
                    onClick={() => {
                      task.clear();
                      setWay("recover");
                    }}
                  >
                    バックアップコードを使う
                  </button>
                  <button class="btn primary" onClick={pair}>
                    登録を申し込む
                  </button>
                </div>
              </Match>
              <Match when={way() === "pair"}>
                <Show
                  when={number()}
                  fallback={
                    <div class="pair-wait">
                      <Spinner />
                      登録済みの GUI で「設定」→「機器」を開き、この PC の「確認する」を押してください
                    </div>
                  }
                >
                  <div class="pair-number mono" aria-label="確認番号">
                    {number()}
                  </div>
                  <Note>登録済みの GUI に同じ番号が出ていれば、そちらで「登録する」を押してください。違う番号なら、登録しないでください。</Note>
                </Show>
                <div class="connect-actions">
                  <button class="btn ghost muted" onClick={() => void link("pair_cancel")}>
                    取りやめる
                  </button>
                </div>
              </Match>
              <Match when={way() === "recover"}>
                <Note>セットアップのときに控えたコードのうち、まだ使っていないものを 1 個入力してください。</Note>
                <Field label="コード">
                  <input
                    class="input mono"
                    aria-label="バックアップコード"
                    placeholder="XXXX-XXXX-XXXX-XXXX"
                    value={backupCode()}
                    onInput={(e) => setBackupCode(e.currentTarget.value)}
                  />
                </Field>
                <TaskNote task={task} />
                <div class="connect-actions">
                  <button
                    class="btn ghost muted"
                    disabled={task.busy()}
                    onClick={() => {
                      task.clear();
                      setWay("choose");
                    }}
                  >
                    戻る
                  </button>
                  <button class="btn primary" disabled={task.busy() || !backupCode().trim()} onClick={() => void recover()}>
                    復旧
                  </button>
                </div>
              </Match>
            </Switch>
          </Match>
          <Match when={true}>
            <div class="connect-title">Hub に接続</div>
            <Show when={props.connected}>
              <Note>{props.hubVersion ? `いまは Pod Harness Hub ${props.hubVersion} に接続しています` : "いまは Hub に接続していません"}</Note>
            </Show>
            <Field label="Hub の場所" hint="例: 192.168.1.10:8080">
              <input class="input" aria-label="Hub の場所" value={url()} onInput={(e) => setUrl(e.currentTarget.value)} />
            </Field>
            <Show when={props.error}>
              <Note tone="error">{props.error}</Note>
            </Show>
            <div class="connect-actions">
              <Show when={props.connected}>
                <button class="btn ghost muted" onClick={() => props.onCancel()}>
                  キャンセル
                </button>
              </Show>
              <button class="btn primary" disabled={props.busy || !url().trim()} onClick={() => props.onConnect(url().trim())}>
                接続
              </button>
            </div>
          </Match>
        </Switch>
      </div>
    </div>
  );
}
