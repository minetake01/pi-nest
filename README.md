# PiNest

[![CI](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

組み込みのコーディングエージェント Pi（`@earendil-works/pi-coding-agent`）を実行バックエンドに据え、共有メモリ・横断履歴検索・承認ゲート・複数 PC リモート操作を提供する Pi ベースのハーネスです。

## アーキテクチャ

- **実行ノード**: `packages/node` の Go プロセスです。モデル参照 `backend:provider/model` を解決し、API キー系は公式 SDK で直接、サブスク系は任意で起動する CLIProxyAPI サイドカー経由で呼びます。セッション・Session Monitor・Memory Runner は同じモデル層とエージェント実行層を使います。
- **GUI ↔ Hub ↔ Node**: 単一の **内部 `snake_case` JSON-RPC 2.0 プロトコル**（WebSocket `/ws`）および HTTP API。
- **ハーネスツール**: メモリ検索・取得とセッション/イベント検索はノードのネイティブツールです。外部 MCP サーバーは公式 Go SDK で接続し、承認ゲートの対象になります。Hub の `POST /mcp` は外部クライアント向けに残しています。
- **Global Memory 初期注入**: Global Memory を Markdown に整形し、セッションのシステムプロンプトへ注入します。`AGENTS.md` や `CLAUDE.md` などのグローバル設定ファイルは書き換えません。
- **承認ゲート**: すべてのシェルと MCP ツール呼び出しの許可要求を、モデルがツール名・説明・引数から判断します（`supervised` / `auto_safe` / `allow_all`）。判断できない操作は GUI へ通知し、人間が許可・拒否できます。
- **不変コンテキスト履歴**: モデルに実際に渡したリクエストと応答を SHA-256 の内容アドレスで保存し、正規化イベントは追記専用です。`/compact` は要約を追記し、元の履歴は消しません。
- **Session Monitor**: ノード内で、実行中のターンのユーザー要求・思考・直近のツール呼び出しと Project Memory の候補から、補足する価値があるかを判断します。モデルには補足文を書かせず、完全一致で検証した記憶本文と出典だけを実行中のターンへ渡します。
- **Memory Runner**: Hub がアイドルのとき、未処理の `user_message` だけをクリーンプロファイルのエージェントへ渡し、メモリツールだけで Memory を更新します。成功時はカーソルを比較交換で進め、実行記録を残します。
- **セッションの所属**: セッションは作成時に割り当てたノードに永久に属します。別ノードへ引き継がず、同じノードの保存済み実行状態からだけ再開します。GUI はどの端末からでも所有ノード上のセッションを操作できます。

## 要件

- Node.js 26
- pnpm 11
- TypeScript 7 strict / ESM / NodeNext
- Git（プロジェクト解決用）
- Rust（`apps/desktop` ビルド時）

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース
pnpm hub         # ビルド済み Hub を起動
pnpm node        # ビルド済み Node を起動
pnpm memory      # ビルド済み Memory Runner を起動
```

### 再ビルドとテスト

変更した範囲に合わせて使い分けます。

| やりたいこと | コマンド | 内容 |
| --- | --- | --- |
| TypeScript 全体を検証 | `pnpm check` | `typecheck` → `build` → `test`（CI の typescript ジョブと同じ順） |
| TypeScript だけビルド | `pnpm build` | `tsc -b` の差分ビルド |
| デスクトップ GUI をビルド | `pnpm build:desktop` | `apps/desktop/dist` の画面を更新 |
| デスクトップ GUI を起動 | `pnpm desktop` | Tauri の開発モードで起動 |

- `pnpm test` はワークスペースのパッケージを `dist` 経由で import するため、実行するなら `pnpm build` の後。`pnpm check` はその順序を守る。
- デスクトップ GUI の検証は `pnpm --dir apps/desktop exec tsc --noEmit`、`pnpm build:desktop`、`cargo check --manifest-path apps/desktop/src-tauri/Cargo.toml`。

### ローカルだけで動かす

通常の Hub や GUI の設定に触れず、使い捨ての Hub + Node + GUI をこの PC に立てるには:

```sh
pnpm dev
```

- Hub は `http://127.0.0.1:8090`（データは `data/dev/hub/`）、Node は `dev-node`（状態は `data/dev/node/`）。トークン（UI・ノード・Memory Runner）は起動ごとに生成され、`data/dev/env.json` に書かれる。`data/` 以下は git に入らない。
- ビルドしてから起動するので、変更を反映したいときはそのまま `pnpm dev` でよい。`--no-build` でビルドを省略、`--port 8091` でポートを変更できる。
- GUI は Tauri + SolidJS 版（`apps/desktop`）を Vite と一緒に起動し、起動引数の Hub URL とトークンで自動接続する。GUI の設定は `data/dev/webview/` に隔離される。Node はスクリプトが管理し、GUI からは起動しない。
- GUI のウィンドウを閉じるか Ctrl+C で Hub・Node・Vite も止まる。
- GUI なしで Hub と Node だけ起動するには `pnpm dev --no-gui`。接続情報は `data/dev/env.json` にある。
- dev の GUI もローカルノードとして `dev-node` を見る（`--node-id dev-node`）。通常の `~/.pi-nest/runtime-env.json` にあるノード ID は使わない。
- 組み込み Pi の認証は通常どおり `~/.pi-nest/agent/` を使う（`PI_NEST_NODE_AGENT_DIR` で変更できる）。

## 構成

```text
packages/
  shared/                 # 正規化イベント / 内部プロトコル / Memory / Project / Hub client 型
  hub/                    # Event Store / Project / Cursor / Blob / WS Relay / MCP Server (/mcp)
  node/                   # Go 実行ノード（モデル層 / エージェント / 承認 / Session Monitor / Memory Runner）
  plugins/
    memory/               # Blob-backed MemoryProvider / 日英 BM25 検索 / Global Markdown 生成
apps/
  desktop/                # Tauri 2 + SolidJS 2 のデスクトップ GUI
tools/
  dev.mjs                 # 使い捨ての Hub + Node + GUI を立てる pnpm dev
```

## Go 実行ノード

実行ノードは `packages/node` の Go プロセスです。`pnpm dev` は Go ノードをビルドして起動します。

### Tauri + SolidJS のデスクトップ GUI

`apps/desktop` に Tauri 2 + SolidJS 2 の GUI があります。Rust 側は Hub との WebSocket、RPC の待ち合わせ、認証付き HTTP 取得だけを持ち、画面は SolidJS です。

```sh
pnpm install
pnpm --dir apps/desktop dev
cargo run --manifest-path apps/desktop/src-tauri/Cargo.toml
```

画面と機能の対応は次のとおりです。同じ操作は 1 か所にだけ置きます。

| 場所 | できること |
|---|---|
| サイドバー | セッションの一覧（要対応・実行中・最近）、プロジェクトを選んだ状態での新規セッション、プロジェクトの設定（名前、ノードごとのフォルダ）、名前と本文の検索、接続先の変更 |
| 新規セッション | ノードと作業場所（プロジェクトなし・プロジェクト・新規プロジェクト）の選択。新規プロジェクトを選ぶとフォルダの選択画面が開く。プロジェクトのフォルダがそのノードで未設定なら、ここで選んで設定する |
| 会話 | 送信・介入・停止、モデルと思考レベル、画像の添付、`/` コマンド、承認の許可・拒否、改名、過去の記録の読み込み |
| モデルに渡した文脈 | モデル呼び出しごとの入力と応答のスナップショット |
| 設定 → モデル | 既定のモデルと思考レベル、プロバイダの API キー・接続先・ヘッダー、カタログにないモデル |
| 設定 → 承認と監視 | 承認モード、判断モデル、Session Monitor |
| 設定 → サブスクリプション | サイドカーの導入・起動・更新、各サービスへのログインとログアウト |
| 設定 → スキルと MCP | Hub で管理するスキルと MCP サーバーの追加・変更・削除 |
| 設定 → 記憶 | 記憶と出典、廃止した記憶、Memory Runner の実行記録と変更内容 |
| 設定 → この PC | 実行ノードと Memory Runner の起動・停止・ログ |

### 未確認のこと

実アカウントでの OAuth の同意は、利用者の認証操作が必要なためこの環境では確認していません。それ以外のサイドカー操作（起動、状態、更新、旧版の保持）は実際のバイナリで確認済みです。

```sh
go -C packages/node test ./...
go -C packages/node build -o bin/pi-nest-node.exe ./cmd/pi-nest-node
```

- モデル参照は `backend:provider/model`（例: `direct:openai/gpt-5`、`sidecar:codex/gpt-5`）。API キー系はノードから公式 SDK で直接呼び、サブスク系は CLIProxyAPI サイドカー経由です。
- モデルの認証情報と手動モデル定義は `PI_NEST_MODEL_SETTINGS`（既定はノード状態ディレクトリの `models.json`）に置きます。GUI の設定と `pi-nest-node auth` が同じファイルを編集し、GUI からの変更は再起動なしで反映されます。保存済みのキーとヘッダーの値は GUI に返しません。
- サイドカーはオプトインです。`pi-nest-node sidecar status|install|update` で導入・状態確認を行い、ノード起動時に接続します。初回インストール時はリリースのチェックサムを検証します。
- コンテキストのスナップショットはノード状態ディレクトリの `snapshots/` と Hub の write-once ストア（`/api/snapshots/<sha256>`）に SHA-256 の内容アドレスで保存し、読み出し時に検証します。Hub では同じ内容の再送だけを許し、上書きと削除はできません。
- スキルは Hub 管理のものとプロジェクトの `.agents/skills` を読みます。外部 MCP サーバーの定義は Hub が配布し、ノードは `mcp-servers.json` として反映します。

### Memory Runner

Memory Runner も Go 製で、ノードと同じモデル層とエージェントループを使います。`pnpm memory`（`go -C packages/node run ./cmd/pi-nest-memory`）で起動します。

- 入力は未処理の `user_message` だけです。Hub がアイドルのとき、カーソル以降のユーザー発言をまとめて1回の実行で処理します。
- 使えるツールはメモリとセッションの読み取り、および `events_after`・`memory_apply_patch` の書き込みだけで、ファイルやシェルのツールは持ちません。
- 成功時はカーソルを比較交換で進め、実行記録（処理範囲・トークン数・ツール回数）を Hub に残します。失敗時はカーソルを進めず、失敗として記録します。
- 必要な環境変数は `PI_NEST_MEMORY_TOKEN`（`hub:memory` スコープ）と `PI_NEST_MEMORY_MODEL`（`backend:provider/model`）。モデルの認証情報は `PI_NEST_MODEL_SETTINGS` または状態ディレクトリの `models.json` です。

### Session Monitor

Session Monitor はノード内で動き、実行中のターンにプロジェクトメモリからの補足を届けるかどうかを判断します。

- GUI の「承認と監視」で設定します。GUI で保存するまでは環境変数の値を使います。`PI_NEST_SESSION_MONITOR_TYPE` を `llm` または `decision` にすると有効になります。無効時は何もしません。`PI_NEST_SESSION_MONITOR_MODEL` にモデル参照（`backend:provider/model`）を指定し、間隔は `PI_NEST_SESSION_MONITOR_INTERVAL_MS`（1000 以上、既定 30000）で変えられます。
- モデルはノードと同じ統一モデル層を通ります。`llm` はチャット補完で候補からの抜粋を JSON で選び、`decision` は同じ認証情報で OpenAI 互換の `/v1/decisions` を呼びます。
- 判断材料はそのターンのユーザー要求、思考、最近のツール呼び出し、プロジェクトメモリの候補だけです。モデルが選んだ引用が候補の本文と完全一致しない場合や、選択肢にない記憶を指した場合は破棄します。
- 届ける文は固定の見出しと検証済みの記憶本文だけで、モデルが書いた文は含めません。ターンが終わると監視も止まり、次のターンの候補は引き継ぎません。

## Canonical Event Store

イベントストアは追記専用（append-only）です。すべての Pi セッション出力は共通の正規化イベントへ変換して保存されます。

```ts
export type EventKind =
  | "user_message"
  | "thought"
  | "assistant_message"
  | "tool_call"
  | "tool_result"
  | "permission"
  | "session_monitor_note"
  | "turn_usage"
  | "compaction"
  | "session_meta";
```

セッションのステータスは `idle` / `active` / `awaiting_approval` の 3 状態です。

## 内部 WebSocket プロトコル（`/ws`）

| Method | 方向 | 用途 |
|---|---|---|
| `hub.hello` | UI → Hub | ハンドシェイク |
| `node.register` / `node.heartbeat` / `node.status` | Node → Hub | ノード登録・生存確認・設定報告 |
| `nodes.list` | UI → Hub | オンラインノード一覧 |
| `nodes.models` / `nodes.set_defaults` | UI → Hub → Node | ノードのモデル一覧・既定モデルの保存 |
| `nodes.settings` / `nodes.update_settings` | UI → Hub → Node | 承認モード・判断モデル・Session Monitor の読み取りと変更 |
| `nodes.set_provider` / `nodes.remove_provider` | UI → Hub → Node | プロバイダの認証情報の保存・削除 |
| `nodes.set_manual_model` / `nodes.remove_manual_model` | UI → Hub → Node | カタログにないモデルの登録・削除 |
| `nodes.commands` | UI → Hub → Node | 作業フォルダで使えるスラッシュコマンド |
| `nodes.list_folders` | UI → Hub → Node | ノード上のフォルダの一覧（`local_path` が null ならホーム）。別のノードのフォルダを選ぶときに使う |
| `nodes.set_project_folder` | UI → Hub → Node | プロジェクトのフォルダの設定（`local_path` が null なら解除）。1 ノードに 1 か所 |
| `projects.set_name` | UI → Hub | プロジェクト名の変更 |
| `nodes.sidecar_*` | UI → Hub → Node | サイドカーの導入・起動・更新・ログイン・資格情報 |
| `sessions.list` / `sessions.create` / `sessions.subscribe` / `sessions.unsubscribe` | UI → Hub | セッション一覧・作成・購読・購読解除 |
| `sessions.prompt` / `sessions.steer` / `sessions.cancel` | UI → Hub → Node | プロンプト送信・ステアリング・キャンセル |
| `sessions.get_config` / `sessions.set_config` | UI → Hub → Node | モデル・思考レベルの取得・変更 |
| `sessions.snapshots` | UI → Hub → Node | モデル呼び出しごとのスナップショットの一覧 |
| `sessions.set_title` | UI → Hub | セッション名の設定 |
| `permissions.list` | UI → Hub | 承認待ちの一覧 |
| `permissions.respond` | UI → Hub → Node | 承認待ちコマンドへの許可/拒否応答 |
| `hub.event` / `hub.nodes_changed` / `hub.sessions_changed` | Hub → UI | 正規化イベント配信・ノードとセッションの更新通知 |
| `session.stream` / `session.permission_requested` | Node → Hub → UI | ライブ差分・承認要求 |

## HTTP API & MCP

`/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| GET | `/api/hub` | Hub の `version`、`started_at`、`idle` |
| POST | `/mcp` | PiNest MCP Server（Streamable HTTP JSON-RPC 2.0） |
| GET | `/api/memory` | Memory の全スコープ読み取り |
| GET | `/api/nodes/identity` | 認証済みトークンの束縛 `node_id` |
| POST / GET | `/api/events` | イベント追記・読み取り（`session_id`, `project_id`, `after_event_id`, `after_seq`, `before_seq`, `kind`, `actor`） |
| GET | `/api/events/search` | テキスト検索 |
| GET | `/api/sessions` | セッション一覧 |
| GET / POST | `/api/memory-runs` | Memory Runner の実行履歴読み取り・記録 |
| GET | `/api/memory-runs/:run_id/changes` | その実行に対応する Memory 適用履歴 |
| GET / POST | `/api/projects` | プロジェクト一覧・作成・alias 解決 |
| GET / PUT | `/api/cursors/:name` | カーソル取得・CAS 更新 |
| PUT / GET | `/api/blobs/:key` | Blob 保存・取得 |

## 環境変数

### Hub

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_HOST` | `127.0.0.1` | 待受ホスト |
| `PI_NEST_HUB_PORT` | `8080` | 待受ポート |
| `PI_NEST_HUB_DATA_DIR` | `./data` | データディレクトリ |
| `PI_NEST_HUB_DB_PATH` | `<DATA_DIR>/hub.sqlite` | SQLite パス |
| `PI_NEST_HUB_BEARER_TOKENS` | 必須 | `[{ "token", "subject", "scopes?", "node_id?" }]` |
| `PI_NEST_HUB_BLOB_DRIVER` | `local` | `local` または `s3` |

### Node（Go: `packages/node`）

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub HTTP URL |
| `PI_NEST_HUB_TOKEN` | 必須 | `hub:node` トークン |
| `PI_NEST_NODE_ID` | 必須 | 永続ノード ID |
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | epoch・プロジェクトマップ・セッション・スナップショット・設定保存先 |
| `PI_NEST_NODE_APPROVAL_MODE` | `auto_safe` | `auto_safe` / `supervised` / `allow_all`。GUI で保存した値が優先 |
| `PI_NEST_MODEL_SETTINGS` | `<STATE_DIR>/models.json` | プロバイダの認証情報・手動モデル・判断モデルの保存先 |
| `PI_NEST_MODELS_DEV_URL` | `https://models.dev/api.json` | モデル能力カタログの取得先 |
| `PI_NEST_SESSION_MONITOR_TYPE` | 未設定（無効） | `llm`（チャット補完で抜粋を選択）または `decision`（`/v1/decisions` で候補を選択） |
| `PI_NEST_SESSION_MONITOR_MODEL` | 必須（有効時） | モデル参照（`backend:provider/model`） |
| `PI_NEST_SESSION_MONITOR_INTERVAL_MS` | `30000` | ターン中の定期監視間隔（ms、1000 以上） |

Session Monitor は `PI_NEST_SESSION_MONITOR_TYPE` と `PI_NEST_SESSION_MONITOR_MODEL` を設定すると有効になります。ノードと同じ統一モデル層の認証情報を使い、LLM はチャット補完、判断モデルは `{base_url}/decisions` を呼びます。

### Memory Runner（Go: `cmd/pi-nest-memory`）

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub HTTP URL |
| `PI_NEST_MEMORY_TOKEN` | 必須 | `hub:memory` + `hub:read` トークン |
| `PI_NEST_MEMORY_MODEL` | 必須 | モデル参照（`backend:provider/model`） |
| `PI_NEST_MEMORY_CURSOR` | `memory/global` | 処理済み `user_message` のカーソル名 |
| `PI_NEST_MEMORY_INTERVAL_MS` | `300000` | ポーリング間隔（ms） |
| `PI_NEST_MEMORY_ONLY_WHEN_IDLE` | `true` | Hub にアクティブセッションがないときだけ実行 |
| `PI_NEST_MEMORY_STATE_DIR` | `~/.pi-nest/memory-runner/state` | セッション・スナップショット・カタログの保存先 |
| `PI_NEST_MEMORY_WORKDIR` | `~/.pi-nest/memory-runner/workspace` | 実行時の作業ディレクトリ |
