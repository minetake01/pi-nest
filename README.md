# PiNest

Piベース自作コーディングエージェントハーネスのモノレポです。Phase 1 では
`@pi-nest/shared`（型・バリデータ・純粋ユーティリティ）と
`@pi-nest/hub`（Thin Hub）を実装しています。

## 要件

- Node.js 24（`v24.22.1` で検証）
- pnpm 11（`11.25.0` で検証）
- TypeScript strict / ESM / NodeNext

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース（packages/*）
pnpm hub         # ビルド済み Hub を起動
```

## 構成

```text
packages/
  shared/   # Event / Project / Memory / ACP 拡張 / Git URL 正規化
  hub/      # Event Store / Project Store / Cursor Store / Blob / Relay / Auth
```

`packages/shared` の外部依存は、ACP の JSON-RPC 型とメソッド定数を参照するための
`@agentclientprotocol/sdk` だけです。`packages/hub` はワークスペース内では
`@pi-nest/shared` にのみ依存し、外部依存として `ws` と
`@aws-sdk/client-s3` を持ちます。

## Thin Hub

### Canonical Event Store

- `appendEvent` と読み取り・検索クエリだけを公開します。更新・削除 API は型にも
  実装にも存在しません。
- SQLite 実装は `node:sqlite`（Node 24 標準）を使います。`canonical_events` には
  `UPDATE` / `DELETE` / 重複 `INSERT` を拒否するトリガーを設定し、ストア外からの
  改変も防ぎます。
- イベント順序は Hub の追記順（`seq`）です。`after_event_id` は同一セッション内の
  イベントに解決され、その直後から欠損なく再生します。他セッションのカーソルは
  即座にエラーです。
- Postgres 実装は `PostgresDriver`（`query` と `withTransaction`）を注入する
  アダプタです。`PostgresHubDatabase.initialize()` を呼んでから使用します。

### Project

- `project_id` を正とし、ワークスペース内に設定ファイルを作りません。
- `aliases` は Git リモート URL を `normalizeGitRemoteUrl` で
  `https://<host>[:port]/<lower-case path>` に正規化して保持します。
- 別プロジェクトが所有する alias の追加は `ProjectAliasConflictError` で失敗します。

### Blob

`BlobStore` は `put` / `get` / `head` / `delete` のみです。

- `LocalFsBlobStore`: ローカル FS。キーのパストラバーサルを拒否し、SHA-256 の
  etag とメタデータサイドカーを保持します。
- `S3BlobStore`: S3 互換 API。`endpoint` / `region` / `forcePathStyle` の設定だけで
  Cloudflare R2 と MinIO に切り替えられます。認証情報は AWS の既定プロバイダ
  チェーンを利用します。

### ACP WebSocket Relay

- エンドポイントは `ws://<host>:<port>/ws`。HTTP と WS の両方で
  `Authorization: Bearer <token>` を要求します。
- `pi-node` は `_hub/nodes.register` で `node_id` / `host_os` / `projects` /
  `sessions` を登録します。これは設計書の拡張一覧に加えた登録用メソッドです。
- UI は `_hub/sessions.create` でノードと `local_path` または `project_id` を指定し、
  ノードの ACP `session/new` 応答を受けてセッションを Hub にバインドします。
- `session/prompt` はセッション単位の単一 Writer ロックを取得してからノードへ
  中継します。競合時は上書きせず即座に JSON-RPC エラー `-32010` を返します。
- `_hub/sessions.subscribe` は `after_event_id` から全ページを再生してから
  ライブ購読へ切り替えます。複数 UI が同時購読できます。イベントは
  `_hub/event` 通知（`params.event`）として届きます。
- ノードからの `session/update` などは、そのセッションを購読している UI 群へ
  ファンアウトします。ノードからの要求（例: permission）は先頭の購読 UI へ
  中継し、応答をノードへ返します。

拡張メソッド・通知は `packages/shared/src/acp.ts` の
`ACP_EXTENSION_METHODS` に集約しています。

## Hub の起動

最低限、Bearer トークンが必要です（既定トークンはありません）。

```sh
$env:PI_NEST_HUB_BEARER_TOKENS='[{"token":"dev-token","subject":"local","scopes":["hub"]}]'
$env:PI_NEST_HUB_DB_PATH='./data/hub.sqlite'
pnpm build
pnpm hub
```

主な環境変数:

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_HOST` | `127.0.0.1` | 待受ホスト |
| `PI_NEST_HUB_PORT` | `8080` | 待受ポート（`0` で一時ポート） |
| `PI_NEST_HUB_DATA_DIR` | `./data` | 既定データディレクトリ |
| `PI_NEST_HUB_DB_PATH` | `<DATA_DIR>/hub.sqlite` | SQLite パス |
| `PI_NEST_HUB_BEARER_TOKENS` | 必須 | `[{ "token", "subject", "scopes?" }]` の JSON |
| `PI_NEST_HUB_BLOB_DRIVER` | `local` | `local` または `s3` |
| `PI_NEST_HUB_BLOB_DIR` | `<DATA_DIR>/blobs` | ローカル Blob ルート |
| `PI_NEST_HUB_S3_BUCKET` | - | S3/R2 バケット |
| `PI_NEST_HUB_S3_REGION` | - | S3/R2 リージョン |
| `PI_NEST_HUB_S3_ENDPOINT` | - | R2/MinIO のエンドポイント |
| `PI_NEST_HUB_S3_PREFIX` | - | オブジェクトキー接頭辞 |
| `PI_NEST_HUB_S3_FORCE_PATH_STYLE` | - | `true` / `false` |
| `PI_NEST_HUB_NODE_TIMEOUT_MS` | `30000` | ノード要求のタイムアウト |

`SIGINT` / `SIGTERM` で WS を閉じ、HTTP を停止し、DB を閉じて終了します。
インターネット公開用のトンネル・リバースプロキシ・TLS 終端は Hub の外側の責務です。

## HTTP API

すべて `/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| POST | `/api/events` | イベント追記 |
| GET | `/api/events?session_id=&project_id=&after_event_id=&limit=` | イベント読み取り |
| GET | `/api/events/search?q=&session_id=&project_id=&limit=` | payload 検索 |
| GET | `/api/sessions?project_id=&status=&needs_human=&limit=` | セッション一覧 |
| GET/POST | `/api/projects` | プロジェクト一覧 / 作成 |
| GET | `/api/projects/resolve?alias=` | alias 照合 |
| POST | `/api/projects/:project_id/aliases` | alias 追加 |
| GET/PUT | `/api/cursors/:name` | `last_processed_event_id` の取得 / 前進 |

## Phase 1 の境界

- `pi-node` の Pi SDK 統合、`hub-sync` / `memory` / `observer` プラグイン、
  `meta-runner` は Phase 2〜4 の対象です。
- Hub はセッションスコープの ACP 要求・通知を中継します。`initialize` や
  セッション作成前の `session/new` はまだ中継しません。UI は
  `_hub/sessions.create` を使ってください。
- OIDC は `OidcTokenVerifier` インターフェースのみを提供します。Bearer は
  `StaticBearerTokenVerifier` を実装済みです。
