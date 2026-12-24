# PiNest

[![CI](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

複数の PC でコーディングエージェントを動かし、1 つの GUI から操作するハーネスです。会話の記録、記憶、スキル、MCP サーバーの設定をすべての PC で共有します。

## 構成

| プログラム | 役割 |
|---|---|
| **Hub**（Go） | データの集約・共有・管理。会話の記録、プロジェクト、記憶、スキルと MCP の定義を保存し、GUI とノードを中継する。記憶の整理（Memory Runner）も行う |
| **ノード**（Go） | エージェントの実行。モデルの呼び出し、ファイルとシェルのツール、承認、Session Monitor を持つ。PC ごとに 1 つ動かす |
| **GUI**（Tauri + SolidJS） | 唯一の操作画面。Hub に接続し、どのノードのセッションも操作できる |

```text
backend/          # Hub とノード（1 つの Go モジュール）
  cmd/            # pi-nest-hub, pi-nest-node
  internal/       # モデル層とエージェントは両方が使う
apps/desktop/     # GUI
tools/            # 開発用の起動、ビルド、配布物の作成
```

- **モデル**: `backend:provider/model`（例: `direct:openai/gpt-5`、`sidecar:codex/gpt-5`）で指定します。API キーのモデルは公式 SDK で直接、サブスクリプションのモデルは任意で導入する CLIProxyAPI（サイドカー）経由で呼びます。
- **認証情報**: ノードと Hub は、自分が呼ぶモデルの認証情報をそれぞれ別に持ちます。ノードのものはセッションに、Hub のものは記憶の整理に使います。保存した値は GUI に返しません。
- **承認**: シェルと外部 MCP ツールの呼び出しは、承認モード（`supervised` / `auto_safe` / `allow_all`）に従って判断モデルか人が確認します。変更は実行中のターンにもすぐに反映され、`allow_all` にすると承認待ちの呼び出しも実行します。判断モデルには、文章を作らず選択肢から答える判断専用モデル（Jev、GPT-6 Luna など）を使います。
- **文脈の圧縮**: 使った量がモデルの文脈の長さの約 8 割に達すると、ターンの途中でも会話を要約して続けます。長さが不明なモデルでは `/compact` だけが圧縮します。1 ターンのモデル呼び出し回数に上限はありません。
- **不変の履歴**: 会話の記録は追記専用です。モデルに渡した内容と応答は SHA-256 の内容アドレスで保存し、上書きも削除もできません。
- **セッションの所属**: セッションは作成したノードに属し、別のノードへは移りません。アーカイブしたセッションは一覧の「アーカイブ」に移るだけで、検索でき、続きを送ると元の一覧に戻ります。
- **Memory Runner**: Hub の中で動き、前回以降のユーザーの発言から残すべきことを記憶にします。記憶は必ず元の発言を引用し、Hub が原文と照合します。既定はオフです。
- **Session Monitor**: ノードの中で動き、実行中のターンに役立つプロジェクトの記憶があれば、原文のまま補足します。補足はユーザーの発言とは別に記録し、新しい記憶の根拠にはしません。既定はオフです。

設計の理由は [docs/design-rationale.md](docs/design-rationale.md) にあります。

## 使い始める

配布物は [Releases](https://github.com/minetake01/pi-nest/releases) にあります。

| 配布物 | 対象 |
|---|---|
| `PiNest_<版>_x64-setup.exe` | GUI とノードのインストーラー（Windows x64） |
| `pi-nest-node-v<版>-…` | ノードだけ（Windows x64、Linux x64） |
| `pi-nest-hub-v<版>-…` | Hub だけ（Windows x64、Linux x64 / arm64） |

1. Hub を 1 台で起動します。最初の起動では、画面かログに登録コードが出ます。

   ```sh
   PI_NEST_HUB_HOST=0.0.0.0 ./pi-nest-hub
   ```

2. GUI を開き、Hub の場所（例: `192.168.1.10:8080`）と登録コードを入力します。バックアップコードが 10 個表示されるので、この PC とは別の場所に控えます。その PC のノードも一緒に登録され、起動します。
3. ほかの PC を加えます。
   - GUI のある PC では、同じ Hub に接続して「登録を申し込む」を押します。
   - GUI のない PC では、次のように登録してから起動します。

     ```sh
     ./pi-nest-node join 192.168.1.10:8080
     ./pi-nest-node
     ```

   どちらも、登録済みの GUI の「設定」→「機器」で番号が同じことを確かめて「登録する」を押します。
4. 設定の「モデル」か「サブスクリプション」で、使うモデルを用意します。

ウィンドウを閉じると PiNest はタスクトレイに入り、ノードは実行を続けます。ノードも止めるときは、トレイのアイコンのメニューから「終了」を選びます。GUI だけを使う PC では、`--no-node` を付けるか、環境変数 `PI_NEST_NO_NODE=1` を設定して起動します。

ノードの名前は、登録したときのコンピューター名です。登録後にコンピューター名を変えても、ノードの名前とセッションはそのまま続きます。

Hub は既定で同じ PC からの接続だけを受け付けます。ほかの PC から使うときは、上のように `PI_NEST_HUB_HOST` を指定します。通信は常に暗号化されます。TLS を終端するリバースプロキシは、機器の確認ができなくなるため間に置けません。

## GUI でできること

| 場所 | できること |
|---|---|
| サイドバー | セッションの一覧と検索、プロジェクトごとの新規セッション、プロジェクトの設定、セッションの改名とアーカイブ、接続先の変更 |
| 新規セッション | 作業場所の選択。PC が複数あれば実行する PC の選択 |
| 会話 | 送信・介入・停止、モデルと思考レベル、画像の添付、`/` コマンド、承認、改名。回答は Markdown で表示し、作業 PC にある画像も見せられる |
| モデルに渡した文脈 | モデル呼び出しごとに、文脈へ新しく加わった内容と応答。渡した内容の全体も表示できる |
| 設定 → モデル | API キー、OpenAI 互換と Anthropic 互換の接続先・ヘッダー、カタログにないモデル、既定のモデル（ノードごと、および Hub） |
| 設定 → 承認と監視 | 承認モード、判断モデル、Session Monitor |
| 設定 → サブスクリプション | サイドカーの導入・起動・更新、ログインとログアウト（ノードごと、および Hub） |
| 設定 → スキルと MCP | 全ノードに配るスキルと MCP サーバー |
| 設定 → 機器 | 機器の登録と取り消し、バックアップコードの作り直し |
| 設定 → 外部ツール | 読み取り専用のアクセストークンの発行と取り消し |
| 設定 → 記憶 | 自動の整理のオン・オフとモデル・間隔、記憶と出典、整理の記録 |

どのモデルの選択欄でも、一覧にないモデルは接続先とモデル ID を入力して使えます。能力と文脈の長さが分からないため、制限をかけずに呼び、会話の自動の圧縮はしません。「設定」→「モデル」で登録したモデルでは、選んだ能力がそのまま動作になります。ツールがオフならツールを渡さず、画像がオフなら画像の送信を断り、最大出力は応答の上限になります。

エージェントは PNG・JPEG・GIF・WebP の画像ファイルを読めます。モデルの上限を超える画像は縮小して渡します。回答には、これらと SVG の画像ファイル（1 つ 10MB まで）を表示できます。添付した画像、エージェントが読んだ画像、回答で見せた画像は、その時点の内容が Hub に残るため、元のファイルが変わっても、別の PC からも見られます。Web 上の画像は読み込まず、リンクとして表示します。

Anthropic の新しいモデルには思考を止められないものがあります。そのモデルでは「思考なし」を選べず、記憶の整理では最も浅い思考で呼びます。

## 開発

必要なもの: Go 1.26、Node.js 26、pnpm 11、Rust。

```sh
pnpm install
pnpm dev         # 使い捨ての Hub・ノード・GUI をビルドして起動
pnpm check       # Go の検査とテスト、GUI の型検査とビルド
pnpm build       # Hub とノードを backend/bin に作る
pnpm package     # Hub 単体とノード単体の配布物を dist に作る
pnpm installer   # GUI とノードのインストーラーを作る（Windows）
```

- `pnpm dev` のデータと機器の鍵は `data/dev/` に置き、通常の Hub や GUI の登録には触れません。最初の起動では、入力済みの登録コードでセットアップします。`--no-gui` で Hub だけ、`--no-build` でビルドなし、`--port` でポートを変えられます。
- 版は `package.json` の `version` が唯一の値です。`v<版>` のタグを push すると配布物が公開されます。
- `pwsh ./scripts/update-pi-nest.ps1 <SSH のホスト名> -Deploy` は、64 ビットの Raspberry Pi にサービスとして入れた Hub を更新します。`-Deploy` を付けなければ、ビルドと事前の確認だけをします。設定ファイル `/etc/pi-nest-hub/hub.env` は先に用意します。起動や確認に失敗すると、前の版に戻します。保存形式の変わる版では、データの変換が別に必要です。
- 実アカウントでのサブスクリプションのログインは、利用者の認証操作が必要なため自動では確認していません。

## 環境変数

### Hub

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_HOST` / `PI_NEST_HUB_PORT` | `127.0.0.1` / `8080` | 待ち受け |
| `PI_NEST_HUB_SETUP_CODE` | 起動ごとに生成 | 最初の GUI を登録するコード（英数字 16 文字）。セットアップ後は使わない |
| `PI_NEST_HUB_TOOLS_HOST` / `PI_NEST_HUB_TOOLS_PORT` | `127.0.0.1` / `8081` | 外部ツール用の待ち受け |
| `PI_NEST_HUB_TOOLS_TLS_CERT` / `_KEY` | なし | 外部ツール用の証明書と鍵のファイル。ほかの機器に公開するなら必須 |
| `PI_NEST_HUB_DATA_DIR` | `./data` | データ、Hub の鍵、機器の登録の置き場所 |
| `PI_NEST_HUB_DB_PATH` | `<DATA_DIR>/hub.sqlite` | データベース |
| `PI_NEST_HUB_MODEL_SETTINGS` | `<DATA_DIR>/models.json` | Hub が使うモデルの認証情報 |
| `PI_NEST_HUB_BLOB_DRIVER` | `local` | `local` または `s3` |
| `PI_NEST_HUB_BLOB_DIR` | `<DATA_DIR>/blobs` | `local` の保存先 |
| `PI_NEST_HUB_S3_BUCKET` / `_REGION` | `s3` では必須 | 認証は AWS SDK の標準の変数 |
| `PI_NEST_HUB_S3_ENDPOINT` / `_PREFIX` / `_FORCE_PATH_STYLE` | なし | R2 や MinIO など互換サービス用 |
| `PI_NEST_HUB_NODE_TIMEOUT_MS` | `30000` | ノードの応答を待つ時間 |
| `PI_NEST_HUB_HEARTBEAT_INTERVAL_MS` / `_TIMEOUT_MS` | `15000` / `45000` | ノードの生存確認 |
| `PI_NEST_MODELS_DEV_URL` | `https://models.dev/api.json` | モデルカタログ（ノードと共通） |

### GUI

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_NO_NODE` | なし | 空でなければノードを起動しない（起動引数 `--no-node` と同じ） |
| `PI_NEST_NODE_BIN` | GUI と同じ場所 | 起動するノードのプログラム |
| `PI_NEST_GUI_STATE_DIR` | アプリのデータフォルダ | GUI の鍵と登録の置き場所 |

GUI が起動するノードは、GUI の環境変数を引き継ぎます。

### ノード

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_NODE_ID` | コンピューター名 | 登録するときの名前。登録後は変わらない |
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | ノードの鍵と登録、セッション、設定、スナップショット |
| `PI_NEST_NODE_APPROVAL_MODE` | `auto_safe` | GUI で保存した値が優先 |
| `PI_NEST_MODEL_SETTINGS` | `<STATE_DIR>/models.json` | ノードが使うモデルの認証情報 |
| `PI_NEST_SESSION_MONITOR_TYPE` | なし（オフ） | `llm` または `decision`。GUI で保存した値が優先 |
| `PI_NEST_SESSION_MONITOR_MODEL` | オンなら必須 | モデル |
| `PI_NEST_SESSION_MONITOR_INTERVAL_MS` | `30000` | 1000 以上 |

ノードは `pi-nest-node auth` で API キーを、`pi-nest-node sidecar status|install|update` でサイドカーを、GUI なしでも設定できます。

## 機器の登録と信頼

GUI、ノード、Hub は機器ごとの鍵を自分で作り、互いの鍵を確認して暗号化した通信でつなぎます。トークンは使いません。

- 登録された機器の一覧は GUI が署名した記録で、各機器が自分で検証します。Hub は一覧に機器を加えられません。
- ノードは、登録済みの GUI が署名した指示だけを実行し、スキルと MCP も GUI が署名したものだけを取り込みます。同じ指示は二度実行しません。
- 指示には時刻が入ります。GUI とノードの時計が 5 分以上ずれていると、ノードは指示を断ります。
- API キーなどノードへの設定は、宛先のノードだけが読めます。Hub は中継するだけです。
- 記憶を書き換えられるのは、Hub の中の Memory Runner だけです。

GUI を失ったときは、新しい GUI で Hub に接続し、「バックアップコードを使う」を選びます。復旧したら「設定」→「機器」で、失った機器を取り消してください。バックアップコードも登録済みの GUI もないときは、Hub とすべてのノードで登録をやり直します。Hub では `<DATA_DIR>/devices.json` を、ノードでは状態フォルダの `devices.json` を消します。記録とセッションは残りますが、スキルと MCP の定義は `<DATA_DIR>/blobs/definitions` も消して登録し直します。

乗っ取られた Hub は、保存している記録や記憶、MCP のシークレットを読めます。守れるものと守れないものは [設計文書](docs/design-rationale.md) の 12 章にあります。

## 外部からの利用

外部ツールは、「設定」→「外部ツール」で発行したアクセストークンを Bearer 認証に使い、外部ツール用のポート（既定 `http://127.0.0.1:8081`）に接続します。できるのは読み取りだけです。

- `POST /mcp`: 記憶と会話を検索する、読み取り専用の MCP サーバー（Streamable HTTP）。
- `GET /api/events`、`/api/events/search`、`/api/sessions`、`/api/projects`、`/api/memory`、`/api/memory-runs`: 記録の読み取り。
