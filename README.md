# PiNest

[![CI](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml)
[![GUI](https://github.com/minetake01/pi-nest/actions/workflows/gui.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/gui.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

複数の ACP 対応コーディングエージェント（組み込み `pi`、`dsh`、`agy`、`claude`、任意の `custom` ACP エージェント）を束ね、共有メモリ・横断履歴検索・承認ゲート・複数 PC リモート操作を提供するメタハーネスです。

## アーキテクチャ

- **Node ↔ 外部エージェント**: 標準 **ACP**（stdio JSON-RPC 2.0、v2 preview ネゴシエーション＋v1 自動フォールバック）。組み込み `pi`（`@earendil-works/pi-coding-agent`）も 1 つのハーネスアダプタとして並列に扱います。
- **GUI ↔ Hub ↔ Node**: 単一の **内部 `snake_case` JSON-RPC 2.0 プロトコル**（WebSocket `/ws`）および HTTP API。
- **PiNest MCP Server**: Hub が `POST /mcp`（Streamable HTTP JSON-RPC 2.0）でホストし、全エージェントへ `memory_search` / `memory_get` / `session_list` / `session_search` / `session_read` を提供します。`hub:meta` トークンには加えて `events_after` / `memory_apply_patch` を公開します。
- **Global Memory 初期注入（`AGENTS.md`）**: ハーネスごとに `manage`（既定・PiNest が `AGENTS.md` を生成管理）/ `import_and_manage` / `append_ref` / `off` を設定可能です。
- **承認ゲート（`ApprovalGate`）**: 実行ハーネス側が安全とみなす操作はそのまま通し、ハーネスが ACP の `session/request_permission` で判断を求めた操作を `@pi-nest/guard` で評価します（`auto_safe` / `supervised` / `allow_all`）。判定できない操作は GUI へ通知し、人間が許可・拒否できます。
- **Observer（記憶想起補助）**: `@pi-nest/observer` がセッション途中のツール呼び出し・ステップに対して Global / Project Memory の関連知識を照合し、根拠検証（`verifyEvidence`）を通過した内容のみをステアリング対応ハーネスへは `steer` 注入、非対応ハーネスへは `ui_only` ノートとして提示します。
- **Meta Runner**: `@pi-nest/meta-runner` が Hub がアイドル状態のときにカーソル CAS で新規イベントを走査し、指定ハーネス（既定 `pi`、`agy` / `dsh` / `claude` に切替可能）＋ Hub `/mcp` 経由で Memory を冪等に更新します。

## 要件

- Node.js 26
- pnpm 11
- TypeScript 7 strict / ESM / NodeNext
- Git（プロジェクト解決用）
- Rust（`apps/gui` ビルド時）

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース
pnpm hub         # ビルド済み Hub を起動
pnpm node        # ビルド済み Node を起動
pnpm meta        # ビルド済み Meta Runner を起動
```

`apps/gui` の検証:

```sh
cargo fmt --manifest-path apps/gui/Cargo.toml -- --check
cargo clippy --manifest-path apps/gui/Cargo.toml --all-targets -- -D warnings
cargo test --manifest-path apps/gui/Cargo.toml
```

## 構成

```text
packages/
  shared/                 # 正規化イベント / 内部プロトコル / Memory / Project / Hub client 型
  hub/                    # Event Store / Project / Cursor / Blob / WS Relay / MCP Server (/mcp)
  node/                   # ACP Client / ハーネスアダプタ (pi, dsh, agy, claude, custom) / AGENTS.md 同期 / 承認ゲート
  plugins/
    memory/               # Blob-backed MemoryProvider / 日英 BM25 検索 / Global Markdown 生成
    observer/             # 記憶想起補助 Observer (MemoryRecallObserver)
    guard/                # コマンド分類・承認ポリシー評価
  meta-runner/            # 非同期 Memory 更新ランナー（ACP + Hub /mcp）
apps/
  gui/                    # Rust / Rune のネイティブ UI（Hub HTTP / WS のみ利用）
```

## Canonical Event Store

イベントストアは追記専用（append-only）です。すべてのハーネス出力は共通の正規化イベントへ変換して保存されます。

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

セッションのステータスは `idle` / `active` / `awaiting_approval` の 3 状態です。

## 内部 WebSocket プロトコル（`/ws`）

| Method | 方向 | 用途 |
|---|---|---|
| `hub.hello` | UI → Hub | ハンドシェイク |
| `node.register` / `node.heartbeat` / `node.status` | Node → Hub | ノード登録・生存確認・ハーネス/設定報告 |
| `nodes.list` / `nodes.harnesses` | UI → Hub | オンラインノード一覧・ハーネス詳細照会 |
| `nodes.auth_login` / `nodes.set_agents_md` | UI → Hub → Node | ハーネス認証ヘルパー・`AGENTS.md` モード変更 |
| `sessions.list` / `sessions.create` / `sessions.subscribe` | UI → Hub | セッション一覧・作成（`harness` 指定）・購読 |
| `sessions.prompt` / `sessions.steer` / `sessions.cancel` | UI → Hub → Node | プロンプト送信・ステアリング・キャンセル |
| `sessions.set_config` / `sessions.set_title` | UI → Hub → Node | モデル/設定変更・タイトル設定 |
| `permissions.respond` | UI → Hub → Node | 承認待ちコマンドへの許可/拒否応答 |
| `hub.event` / `hub.nodes_changed` | Hub → UI | 正規化イベント配信・ノード状態更新通知 |
| `session.stream` / `session.permission_requested` / `session.observer_note` | Node → Hub → UI | ライブ差分・承認要求・Observer ノート通知 |

## HTTP API & MCP

`/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| GET | `/api/hub` | Hub の `version`、`started_at`、`idle` |
| POST | `/mcp` | PiNest MCP Server（Streamable HTTP JSON-RPC 2.0） |
| GET | `/api/memory` | Memory の全スコープ読み取り |
| GET | `/api/nodes/identity` | 認証済みトークンの束縛 `node_id` |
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

### Node（`@pi-nest/node`）

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub HTTP URL |
| `PI_NEST_HUB_TOKEN` | 必須 | `hub:node` トークン |
| `PI_NEST_NODE_ID` | 必須 | 永続ノード ID |
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | epoch・プロジェクトマップ・設定保存先 |
| `PI_NEST_NODE_AGENT_DIR` | `~/.pi-nest/agent` | 組み込み Pi 用設定・認証ディレクトリ |
| `PI_NEST_NODE_APPROVAL_MODE` | `auto_safe` | `auto_safe` / `supervised` / `allow_all` |
| `PI_NEST_NODE_OBSERVER_MODE` | `shadow` | `shadow` または `active` |
| `PI_NEST_NODE_OBSERVER_MODEL` | - | Observer 用モデル（`provider/model`） |
| `PI_NEST_NODE_GUARD_ALLOW` | 空 | 許可する release アクション ID のカンマ区切り |

### Meta Runner（`@pi-nest/meta-runner`）

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub HTTP URL |
| `PI_NEST_META_TOKEN` | 必須 | `hub:meta` + `hub:read` トークン |
| `PI_NEST_META_HARNESS` | `pi` | 使用するハーネス（`pi` / `dsh` / `agy` / `claude` / `custom`） |
| `PI_NEST_META_MODEL` | - | モデル指定 |
| `PI_NEST_META_INTERVAL_MS` | `300000` | ポーリング間隔（ms） |
| `PI_NEST_META_ONLY_WHEN_IDLE` | `true` | Hub にアクティブセッションがないときだけ実行 |
