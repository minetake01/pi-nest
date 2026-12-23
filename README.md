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
- **承認**: シェルと外部 MCP ツールの呼び出しは、承認モード（`supervised` / `auto_safe` / `allow_all`）に従って判断モデルか人が確認します。
- **文脈の圧縮**: 使った量がモデルの文脈の長さの約 8 割に達すると、ターンの途中でも会話を要約して続けます。長さが不明なモデルでは `/compact` だけが圧縮します。1 ターンのモデル呼び出し回数に上限はありません。
- **不変の履歴**: 会話の記録は追記専用です。モデルに渡した内容と応答は SHA-256 の内容アドレスで保存し、上書きも削除もできません。
- **セッションの所属**: セッションは作成したノードに属し、別のノードへは移りません。
- **Memory Runner**: Hub の中で動き、前回以降のユーザーの発言から残すべきことを記憶にします。記憶は必ず元の発言を引用し、Hub が原文と照合します。既定はオフです。
- **Session Monitor**: ノードの中で動き、実行中のターンに役立つプロジェクトの記憶があれば、原文のまま補足します。既定はオフです。

設計の理由は [docs/design-rationale.md](docs/design-rationale.md) にあります。

## 使い始める

配布物は [Releases](https://github.com/minetake01/pi-nest/releases) にあります。

| 配布物 | 対象 |
|---|---|
| `PiNest_<版>_x64-setup.exe` | GUI とノードのインストーラー（Windows x64） |
| `pi-nest-node-v<版>-…` | ノードだけ（Windows x64、Linux x64） |
| `pi-nest-hub-v<版>-…` | Hub だけ（Windows x64、Linux x64 / arm64） |

1. Hub を 1 台で起動します。トークンは自分で決めた推測できない文字列にします。

   ```sh
   export PI_NEST_HUB_BEARER_TOKENS='[
     {"token":"<UI 用>","subject":"gui","scopes":["hub:ui"]},
     {"token":"<ノード用>","subject":"pc-1","scopes":["hub:node"],"node_id":"pc-1"}
   ]'
   ./pi-nest-hub
   ```

2. GUI を開き、Hub の URL と UI 用のトークンで接続します。
3. 設定の「この PC」で、ノード用のトークンとノード ID を入力して起動します。GUI のない PC では、ノードだけを次のように起動します。

   ```sh
   PI_NEST_HUB_URL=http://<Hub>:8080 PI_NEST_HUB_TOKEN=<ノード用> PI_NEST_NODE_ID=pc-1 ./pi-nest-node
   ```

4. 設定の「モデル」か「サブスクリプション」で、使うモデルを用意します。

Hub は既定で同じ PC からの接続だけを受け付けます。ほかの PC から使うときは `PI_NEST_HUB_HOST` を変え、通信の暗号化は VPN やリバースプロキシで行ってください。

## GUI でできること

| 場所 | できること |
|---|---|
| サイドバー | セッションの一覧と検索、プロジェクトごとの新規セッション、プロジェクトの設定、接続先の変更 |
| 新規セッション | ノードと作業場所の選択 |
| 会話 | 送信・介入・停止、モデルと思考レベル、画像の添付、`/` コマンド、承認、改名 |
| モデルに渡した文脈 | モデル呼び出しごとの入力と応答 |
| 設定 → モデル | API キー、OpenAI 互換と Anthropic 互換の接続先・ヘッダー、カタログにないモデル、既定のモデル（ノードごと、および Hub） |
| 設定 → 承認と監視 | 承認モード、判断モデル、Session Monitor |
| 設定 → サブスクリプション | サイドカーの導入・起動・更新、ログインとログアウト（ノードごと、および Hub） |
| 設定 → スキルと MCP | 全ノードに配るスキルと MCP サーバー |
| 設定 → 記憶 | 自動の整理のオン・オフとモデル・間隔、記憶と出典、整理の記録 |
| 設定 → この PC | ノードの起動・停止・ログ |

カタログにないモデルでは、選んだ能力がそのまま動作になります。ツールがオフならツールを渡さず、画像がオフなら画像の送信を断り、最大出力は応答の上限になります。

Anthropic の新しいモデルには思考を止められないものがあります。そのモデルでは「思考なし」を選べず、承認の判断や記憶の整理では最も浅い思考で呼びます。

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

- `pnpm dev` のデータは `data/dev/` に置き、通常の Hub や GUI の設定には触れません。トークンは起動ごとに作り、`data/dev/env.json` に書きます。`--no-gui` で Hub とノードだけ、`--no-build` でビルドなし、`--port` でポートを変えられます。
- 版は `package.json` の `version` が唯一の値です。`v<版>` のタグを push すると配布物が公開されます。
- 実アカウントでのサブスクリプションのログインは、利用者の認証操作が必要なため自動では確認していません。

## 環境変数

### Hub

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_BEARER_TOKENS` | 必須 | `[{ "token", "subject", "scopes", "node_id?" }]` |
| `PI_NEST_HUB_HOST` / `PI_NEST_HUB_PORT` | `127.0.0.1` / `8080` | 待ち受け |
| `PI_NEST_HUB_DATA_DIR` | `./data` | データの置き場所 |
| `PI_NEST_HUB_DB_PATH` | `<DATA_DIR>/hub.sqlite` | データベース |
| `PI_NEST_HUB_MODEL_SETTINGS` | `<DATA_DIR>/models.json` | Hub が使うモデルの認証情報 |
| `PI_NEST_HUB_BLOB_DRIVER` | `local` | `local` または `s3` |
| `PI_NEST_HUB_BLOB_DIR` | `<DATA_DIR>/blobs` | `local` の保存先 |
| `PI_NEST_HUB_S3_BUCKET` / `_REGION` | `s3` では必須 | 認証は AWS SDK の標準の変数 |
| `PI_NEST_HUB_S3_ENDPOINT` / `_PREFIX` / `_FORCE_PATH_STYLE` | なし | R2 や MinIO など互換サービス用 |
| `PI_NEST_HUB_NODE_TIMEOUT_MS` | `30000` | ノードの応答を待つ時間 |
| `PI_NEST_HUB_HEARTBEAT_INTERVAL_MS` / `_TIMEOUT_MS` | `15000` / `45000` | ノードの生存確認 |
| `PI_NEST_MODELS_DEV_URL` | `https://models.dev/api.json` | モデルカタログ（ノードと共通） |

### ノード

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub の URL |
| `PI_NEST_HUB_TOKEN` | 必須 | `hub:node` のトークン |
| `PI_NEST_NODE_ID` | 必須 | 変わらないノード ID |
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | セッション、設定、スナップショット |
| `PI_NEST_NODE_APPROVAL_MODE` | `auto_safe` | GUI で保存した値が優先 |
| `PI_NEST_MODEL_SETTINGS` | `<STATE_DIR>/models.json` | ノードが使うモデルの認証情報 |
| `PI_NEST_SESSION_MONITOR_TYPE` | なし（オフ） | `llm` または `decision`。GUI で保存した値が優先 |
| `PI_NEST_SESSION_MONITOR_MODEL` | オンなら必須 | モデル |
| `PI_NEST_SESSION_MONITOR_INTERVAL_MS` | `30000` | 1000 以上 |

ノードは `pi-nest-node auth` で API キーを、`pi-nest-node sidecar status|install|update` でサイドカーを、GUI なしでも設定できます。

## トークンの権限

| スコープ | できること |
|---|---|
| `hub:ui` | GUI のすべての操作 |
| `hub:node` | ノードとしての接続と記録。`node_id` を付けるとそのノードに限る |
| `hub:read` / `hub:write` | 外部ツール用の読み取り / 記録の追加 |

記憶を書き換えられるのは Hub の中の Memory Runner だけで、どのトークンでもできません。

## 外部からの利用

`/healthz` 以外は Bearer 認証が必要です。

- `POST /mcp`: 記憶と会話を検索する、読み取り専用の MCP サーバー（Streamable HTTP）。
- `GET /api/events`、`/api/events/search`、`/api/sessions`、`/api/projects`、`/api/memory`、`/api/memory-runs`: 記録の読み取り。
- `/ws`: GUI とノードが使う JSON-RPC 2.0。メソッドは `backend/internal/hub/relay.go` にあります。
