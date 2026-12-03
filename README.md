# PiNest

[![CI](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**PiNest** は、**Paseo**（Desktop / Web / iOS / Android）上で動く複数のコーディングエージェント（Pi / DSH / Claude Code / Codex / ACP エージェント等）へ **共有メモリ・横断セッション履歴・承認ゲート・記憶想起 Observer・非同期 Meta 記憶統合** を提供するバックエンド＋Paseo プラグインのモノレポです。

## アーキテクチャ

- **UI・実行基盤**: **Paseo**（マルチエージェント管理、Git worktree、リモート／モバイル操作、ACP 接続、音声入力）
- **Paseo プラグイン（`packages/paseo-plugin`）**:
  - `agent.open.before`: PiNest Hub の `POST /mcp` を全エージェントへ自動注入し、curated Global Memory を `appendSystemPrompt` へ注入。
  - `agent.permission.before`: `@pi-nest/guard` の承認ポリシーで安全コマンドの自動許可・release 操作の自動拒否・要確認操作の人間（Paseo UI / モバイル）委譲を実行。
  - `agent.turn.after`: ターン内のタイムラインを正規化イベントとして PiNest Hub へ記録し、`@pi-nest/observer` が関連 Memory を検知した場合はタイムラインへ `observer_note` カードを表示。
  - 設定 UI（`Settings > Plugins > PiNest`）およびタイムラインレンダラーを提供。
- **PiNest Hub（`packages/hub`）**:
  - 追記専用 Canonical Event Store（SQLite / Postgres）＋ Blob Store（Local / S3）
  - **PiNest MCP Server（`POST /mcp`）**: `memory_search` / `memory_get` / `session_list` / `session_search` / `session_read` を公開（`hub:meta` トークンには `events_after` / `memory_apply_patch` も公開）。
- **Meta Runner（`packages/meta-runner`）**:
  - Hub がアイドル状態のときにカーソル CAS で新規イベントを走査し、指定ハーネス（既定 `pi`、`dsh` / `agy` / `claude` 切替可）＋ Hub `/mcp` 経由で Global / Project Memory を冪等に更新。

## 要件

- Node.js 26
- pnpm 11
- TypeScript 7 strict / ESM / NodeNext
- Paseo `>=0.19.0`（プラグイン利用時）

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース
pnpm hub         # ビルド済み Hub を起動
pnpm meta        # ビルド済み Meta Runner を起動
```

Paseo へのプラグイン登録:

```sh
pnpm build
paseo plugin link ./packages/paseo-plugin
```

## 構成

```text
packages/
  shared/                 # 正規化イベント / Memory / Project / Hub HTTP クライアント型
  hub/                    # Event Store / Project / Cursor / Blob / MCP Server (/mcp)
  paseo-plugin/           # Paseo 公式プラグイン（MCP・Global Memory 注入 / 承認ゲート / 履歴同期 / Observer / 設定 UI）
  meta-runner/            # 非同期 Memory 更新ランナー（ACP + Hub /mcp）
  plugins/
    memory/               # Blob-backed MemoryProvider / 日英 BM25 検索 / Global Markdown 生成
    observer/             # 記憶想起補助 Observer (MemoryRecallObserver)
    guard/                # コマンド分類・承認ポリシー評価
```

## Canonical Event Store

イベントストアは追記専用（append-only）です。

```ts
export type EventKind =
  | "user_message"
  | "thought"
  | "assistant_message"
  | "tool_call"
  | "tool_result"
  | "permission"
  | "observer_note"
  | "turn_usage"
  | "compaction"
  | "session_meta"
  | "session_workspace"
  | "meta_run";
```

## HTTP API & MCP

`/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| GET | `/api/hub` | Hub の `version`、`started_at`、`idle` |
| POST | `/mcp` | PiNest MCP Server（Streamable HTTP JSON-RPC 2.0） |
| GET | `/api/memory` | Memory の全スコープ読み取り |
| POST / GET | `/api/events` | イベント追記・読み取り（`session_id`, `project_id`, `after_event_id`, `after_seq`, `kind`, `actor`） |
| GET | `/api/events/search` | テキスト検索 |
| GET | `/api/sessions` | セッション一覧 |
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

### Meta Runner（`@pi-nest/meta-runner`）

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub HTTP URL |
| `PI_NEST_META_TOKEN` | 必須 | `hub:meta` + `hub:read` トークン |
| `PI_NEST_META_HARNESS` | `pi` | 使用するハーネス（`pi` / `dsh` / `agy` / `claude` / `custom`） |
| `PI_NEST_META_MODEL` | - | モデル指定 |
| `PI_NEST_META_INTERVAL_MS` | `300000` | ポーリング間隔（ms） |
| `PI_NEST_META_ONLY_WHEN_IDLE` | `true` | Hub にアクティブセッションがないときだけ実行 |
