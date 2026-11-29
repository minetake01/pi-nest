# PiNest

Piベース自作コーディングエージェントハーネスのモノレポです。Phase 2 では
`@pi-nest/pi-node` と `@pi-nest/hub-sync` を追加し、Hub を ACP
エンドポイントとして成立させるための前提改修（scope、node epoch、session
generation、標準 ACP ライフサイクル）も行っています。

## 要件

- Node.js 24（`v24.22.1` で検証）
- pnpm 11（`11.25.0` で検証）
- TypeScript strict / ESM / NodeNext

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース
pnpm hub         # ビルド済み Hub を起動
```

## 構成

```text
packages/
  shared/                 # Event / Project / Memory / ACP 拡張 / 本文抽出 / Hub client 型
  hub/                    # Event Store / Project Store / Owner Store / Cursor / Blob / Relay / Auth
  pi-node/                # Pi SDK 統合 / ACP ブリッジ / Outbound WS / recorder / 復元
  plugins/
    hub-sync/             # 横断参照ツール / steer evidence 検証 / MemoryProvider DI 口
```

`packages/shared` は ACP の JSON-RPC 型とメソッド定数のために
`@agentclientprotocol/sdk` に依存します。`packages/hub` は
`@pi-nest/shared`、`ws`、`@aws-sdk/client-s3` に依存します。`packages/pi-node`
は `@pi-nest/shared`、`@pi-nest/hub-sync`、`@earendil-works/pi-coding-agent`、
`ws`、ACP SDK に依存します。`hub-sync` は Pi の extension API と TypeBox を
使います。

## Canonical Event Store

すべてのイベントは追記専用です。更新・削除 API は型にも実装にも存在しません。

```ts
export type EventKind =
  | "entry"          // Pi の永続化済み SessionEntry（復元の正本）
  | "steer"          // 配信された steer を 1 本の entry event に統合したもの
  | "session_meta"   // cwd / title / branch / generation
  | "proxy_decision"
  | "needs_human"
  | ...              // 意味イベント用の予約 kind
```

- `entry` / `steer` の payload は raw `SessionEntry`（id / parentId / timestamp
  を含む）です。大きい entry は Blob に退避し、`sha256` と `size` を参照します。
  復元時は必ず digest を検証します。
- `EventMeta.generation` は session ownership の世代です。Hub は現在の世代より
  古いイベントを拒否します。
- イベントの `ts` は Pi の entry timestamp（発話・永続化時点）です。Hub の
  `seq` が追記順の正本です。
- `extractEventText(event)` が、イベントから本文テキストを取り出す唯一の純粋
  関数です。Phase 3 の `MemoryEvidence.quote` 検証もこれを使います。

### SQLite / Postgres

- SQLite は `node:sqlite`。`canonical_events` の UPDATE / DELETE / 重複 INSERT
  をトリガーで拒否します。
- `session_owners` が session の node 所有権と世代を永続化します。
- Postgres は `PostgresDriver`（`query` と `withTransaction`）を注入する
  アダプタです。`PostgresHubDatabase.initialize()` を呼んでから使用します。

## Hub の認証・scope・node identity

Bearer は静的トークン（`StaticBearerTokenVerifier`）を実装済みです。OIDC は
`OidcTokenVerifier` インターフェースのみです。

| scope | 用途 |
|---|---|
| `hub:read` | イベント・セッション・プロジェクト・Blob の読み取り |
| `hub:write` | イベント追記（管理用）、プロジェクト作成、Blob 書き込み |
| `hub:node` | node 登録、heartbeat、session claim、node としての読み書き |
| `hub:ui` | initialize、session 作成/購読/load/prompt/steer |

トークンに `node_id` を付けると node に束縛されます。node 束縛トークンは
`event.meta.node_id` が一致しないイベントを追記できません。node は接続ごとに
単調増加する `epoch` を提示し、Hub は新しい epoch の接続で古い接続を置き換え
ます。イベント追記時の `X-PiNest-Node-Epoch` が現在の接続 epoch と一致しない
場合も拒否します。

## Project

`project_id` を正とし、ワークスペース内に設定ファイルを作りません。
`aliases` は Git リモート URL を `normalizeGitRemoteUrl` で正規化して保持します。

pi-node の解決順:

1. `origin` リモートがあれば alias で Hub の Project を照合し、なければ作成。
2. 非 Git / リモートなしは `<state>/projects.json` の `local_path -> project_id`
   マップを使い、なければ作成。
3. 後から `git remote add` された場合は、既存プロジェクトへ alias を追加する。
   別プロジェクトが所有する alias だった場合は Fail-Fast。

`local_path` は表示用に元のパスを保持し、照合キーは OS 非依存に正規化します。
OS の一時ディレクトリ配下は単発ワークスペースとして `project_id: null` になり
ます（`ProjectResolver` の `treatTmpAsEphemeral` で変更可能）。

## ACP Relay

エンドポイントは `ws://<host>:<port>/ws`。HTTP と WS の両方で
`Authorization: Bearer <token>` を要求します。

Hub は次の標準 ACP メソッドを自身で処理します。

- `initialize`（`loadSession: true`, `session/list|resume|close` を広告）
- `session/list`
- `session/new`（ノード選択は `_meta["pi-nest/node_id"]`、cwd が一致する
  ノード、またはオンラインノードが 1 台の場合の自動選択）
- `session/load` / `session/resume`（所有ノードへ転送。owner が offline なら
  claim して世代を進める）
- `session/close`
- `session/prompt` / `session/cancel`

ハーネス固有の操作は `_` 接頭辞の拡張です。

| Request | 用途 |
|---|---|
| `_hub/nodes.register` | node_id / host_os / epoch / projects / sessions 登録 |
| `_hub/nodes.heartbeat` | 接続の生存通知 |
| `_hub/nodes.list` | 接続中ノード一覧 |
| `_hub/sessions.list` | 全ノード横断セッション一覧 |
| `_hub/sessions.create` | 指定ノード・パスでセッション開始 |
| `_hub/sessions.claim` | 別ノードへの所有権移譲（expected_generation 必須） |
| `_hub/sessions.subscribe` | `after_event_id` からのイベント購読 |
| `_session/steering` | 稼働中ターンへの steer（actor / evidence 付き） |

- `session/prompt` は汎用 node timeout の対象外です。長時間ターンでも Writer
  lease は解放されません。ノード側にも「同一セッションで実行中なら拒否」の
  ローカルロックがあります。
- node からの `session/update` などは購読 UI 群へファンアウトします。node から
  の要求（permission 等）は先頭の購読 UI へ中継します。
- 複数 UI の同時購読、`after_event_id` による欠損なしの途中合流に対応します。

### Phase 2 で非対応のもの

- MCP サーバー（`mcpServers` が非空なら明示エラー）
- `additionalDirectories`（非空なら明示エラー）
- ACP permission 要求（広告・送信しない）
- サブエージェント（`parent_session_id` は `null`）

## pi-node

`pi-node` は Outbound WebSocket で Hub へ接続し、ACP の agent 側を
インプロセスで実装します。

- Pi の `AgentSession.subscribe` の `entry_appended` から raw `SessionEntry` を
  記録します。ローカル JSONL は作らず、`SessionManager.inMemory(cwd, { id },
  entries)` で Hub のイベント列から復元します。
- harness 専用 `agentDir` と `noContextFiles: true` を使い、ユーザーの
  `~/.pi/agent` 拡張やプロジェクトの `AGENTS.md` を勝手に混ぜません。
- `hub-sync` は `extensionFactories` に DI して明示ロードします。
  `MemoryProvider` は Phase 2 では空実装を注入します。
- steer は注入前に evidence（`event_id` 実在 + `quote` 包含）を Hub で検証し、
  配信された user entry に来歴を統合して 1 本の `steer` event にします。
- 追記は outbox で再送し、409 は成功扱いです。恒久的な追記失敗では無言継続
  せず、セッションを abort してターンを失敗させます。大きい entry は Blob に
  退避します。
- 起動時に Hub 接続・プラグインロード・3 ツール登録をヘルスチェックし、
  harness revision の last-known-good があれば自動でロールバックして再試行
  します。

### 起動

```sh
$env:PI_NEST_HUB_BEARER_TOKENS='[{"token":"node-token","subject":"pc-a","scopes":["hub:node","hub:read","hub:write"],"node_id":"pc-a"},{"token":"ui-token","subject":"ui","scopes":["hub:ui"]}]'
$env:PI_NEST_HUB_DB_PATH='./data/hub.sqlite'
pnpm build
pnpm hub

$env:PI_NEST_HUB_URL='http://127.0.0.1:8080'
$env:PI_NEST_HUB_TOKEN='node-token'
$env:PI_NEST_NODE_ID='pc-a'
$env:PI_NEST_NODE_AGENT_DIR="$HOME/.pi-nest/agent"
node packages/pi-node/dist/main.js
```

主な Hub 環境変数:

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_HOST` | `127.0.0.1` | 待受ホスト |
| `PI_NEST_HUB_PORT` | `8080` | 待受ポート（`0` で一時ポート） |
| `PI_NEST_HUB_DATA_DIR` | `./data` | 既定データディレクトリ |
| `PI_NEST_HUB_DB_PATH` | `<DATA_DIR>/hub.sqlite` | SQLite パス |
| `PI_NEST_HUB_BEARER_TOKENS` | 必須 | `[{ "token", "subject", "scopes?", "node_id?" }]` |
| `PI_NEST_HUB_BLOB_DRIVER` | `local` | `local` または `s3` |
| `PI_NEST_HUB_BLOB_DIR` | `<DATA_DIR>/blobs` | ローカル Blob ルート |
| `PI_NEST_HUB_S3_BUCKET` | - | S3/R2 バケット |
| `PI_NEST_HUB_S3_REGION` | - | S3/R2 リージョン |
| `PI_NEST_HUB_S3_ENDPOINT` | - | R2/MinIO のエンドポイント |
| `PI_NEST_HUB_S3_PREFIX` | - | オブジェクトキー接頭辞 |
| `PI_NEST_HUB_S3_FORCE_PATH_STYLE` | - | `true` / `false` |
| `PI_NEST_HUB_NODE_TIMEOUT_MS` | `30000` | 通常の node 要求タイムアウト |
| `PI_NEST_HUB_HEARTBEAT_INTERVAL_MS` | `15000` | heartbeat 監視間隔 |
| `PI_NEST_HUB_HEARTBEAT_TIMEOUT_MS` | `45000` | 接続失効までの猶予 |

主な pi-node 環境変数:

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub の HTTP URL |
| `PI_NEST_HUB_WS_URL` | 自動導出 | Hub の WS URL |
| `PI_NEST_HUB_TOKEN` | 必須 | node 用 Bearer |
| `PI_NEST_NODE_ID` | 必須 | 永続的な node 識別子 |
| `PI_NEST_NODE_EPOCH` | `1` | 初期 epoch（永続状態が優先） |
| `PI_NEST_NODE_STATE_DIR` | `./.pi-nest-node` | project map / epoch / revision 状態 |
| `PI_NEST_NODE_AGENT_DIR` | `~/.pi-nest/agent` | harness 専用 Pi agent dir |
| `PI_NEST_NODE_HARNESS_DIR` | - | revision を置く harness ディレクトリ |
| `PI_NEST_NODE_HARNESS_REVISION` | - | 起動する revision（HARNESS_DIR 指定時は必須） |
| `PI_NEST_NODE_HEARTBEAT_MS` | `5000` | node heartbeat 間隔 |
| `PI_NEST_NODE_BLOB_THRESHOLD_BYTES` | `262144` | Blob 退避の閾値 |
| `PI_NEST_NODE_OUTBOX_ATTEMPTS` | `6` | outbox 最大試行回数 |
| `PI_NEST_NODE_OUTBOX_DELAY_MS` | `250` | outbox 初回バックオフ |

harness revision は次の配置を想定します。

```text
<PI_NEST_NODE_HARNESS_DIR>/revisions/<revision>/hub-sync.js
```

`hub-sync.js` は `createHubSyncExtension({ reader, memory })` を export します。

## HTTP API

すべて `/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| POST | `/api/events` | イベント追記（`hub:write` / `hub:node`） |
| GET | `/api/events?session_id=&project_id=&after_event_id=&limit=` | イベント読み取り |
| GET | `/api/events/:event_id` | 単一イベント |
| GET | `/api/events/search?q=&session_id=&project_id=&limit=` | payload 検索 |
| GET | `/api/sessions?project_id=&status=&needs_human=&limit=` | セッション一覧 |
| GET/POST | `/api/projects` | プロジェクト一覧 / 作成 |
| GET | `/api/projects/resolve?alias=` | alias 照合 |
| POST | `/api/projects/:project_id/aliases` | alias 追加 |
| GET/PUT | `/api/cursors/:name` | `last_processed_event_id` の取得 / 前進 |
| PUT/GET | `/api/blobs/:key` | Blob の保存 / 取得 |

## 残りの Phase

- Phase 3: `plugins/memory` の `MemoryProvider` 第 1 実装、`plugins/observer` の
  2 段構え監視・steer 注入・needs_human。
- Phase 4: `meta-runner` のカーソル管理・クリーンプロファイル起動・Harness Git
  Repo の改修フロー・自動昇格。
- Phase 2 では ACP permission、MCP、`additionalDirectories`、サブエージェントを
  非対応としています。
