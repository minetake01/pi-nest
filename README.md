# PiNest

Piベース自作コーディングエージェントハーネスのモノレポです。Phase 3 では
`@pi-nest/memory` と `@pi-nest/observer` を追加し、`pi-node` をセッション単位の
プラグイン DI と proxy 判定の直列追記へ配線しています。Hub の Canonical Event
Store は記憶スキーマから独立したままで、記憶の派生状態だけを Blob に置きます。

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
  shared/                 # Event / Project / Memory / Proxy / ACP 拡張 / 本文抽出 / Hub client 型
  hub/                    # Event Store / Project Store / Owner Store / Cursor / Blob / Relay / Auth
  pi-node/                # Pi SDK 統合 / セッション単位 DI / ACP ブリッジ / recorder / 復元
  plugins/
    hub-sync/             # 横断参照ツール / steer evidence 検証
    memory/               # Blob-backed MemoryProvider / 読み取り専用ツール / global core 注入
    observer/             # Scale 2（2段構え判定、proxy_decision、needs_human、steer）
```

`packages/shared` は ACP の JSON-RPC 型とメソッド定数のために
`@agentclientprotocol/sdk` に依存します。`packages/hub` は
`@pi-nest/shared`、`ws`、`@aws-sdk/client-s3` に依存します。`packages/pi-node`
は `@pi-nest/shared`、`@pi-nest/hub-sync`、`@pi-nest/memory`、
`@pi-nest/observer`、`@earendil-works/pi-coding-agent`、`ws`、ACP SDK に依存します。
`memory` は Pi 拡張 API と TypeBox、`observer` は `memory` ではなく
`hub-sync` の evidence 検証と `shared` に依存します。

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
  `seq` が追記順の正本で、読み取り時だけ `CanonicalEvent.seq` として付きます。
  Memory のユニット時刻が同じ `stated_at` を持つ場合のタイブレークに使います。
- `extractEventText(event)` が、イベントから本文テキストを取り出す唯一の純粋
  関数です。Memory の `quote` 検証と steer の根拠検証はこれを使います。
- `proxy_decision` / `needs_human` の payload は `shared/proxy.ts` の
  `ProxyDecisionPayload` / `ProxyNeedsHumanPayload` で検証します。判定は
  `mode`（shadow / active）、`stage`、`hook`、`signal`、`evidence`、
  `unit_ids`、`suppressed`、`error` を持ちます。
- `needs_human` は advisory です。セッション一覧の `needs_human` は
  「最新の `needs_human` が最新の人間入力（`actor: "user"` の
  prompt / entry / steer）より新しい」間だけ立ち、実行自体は止めません。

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
- `pluginFactoryFor(context)` でセッションごとに harness を組み立てます。
  `context` は `session_id` / `project_id` / `generation` / `reader` /
  `memory` / `proxy` / `steer` / `notify` を持ち、`hub-sync`・`memory`・
  `observer` はこの口だけを使います。
- steer は注入前に evidence（`event_id` 実在 + `quote` 包含）を Hub で検証し、
  配信された user entry に来歴を統合して 1 本の `steer` event にします。
  observer の steer も `ProxySteerSink` 経由で同じ経路を通ります。
- proxy の判定は `EventRecorder` の同じ直列キューに積みます。`needs_human` が
  後続 entry に追い越されないためです。追記が成功した後に `_proxy/event`
  通知を送り、`event_id` / `unit_ids` / `stage` を載せます。
- 追記は outbox で再送し、409 は成功扱いです。恒久的な追記失敗では無言継続
  せず、セッションを abort してターンを失敗させます。大きい entry は Blob に
  退避します。
- 起動時に Hub 接続・プラグインロード・5 ツール登録・memory 接続・
  observer フック登録をヘルスチェックし、harness revision の
  last-known-good があれば自動でロールバックして再試行します。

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
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | project map / epoch / revision 状態 |
| `PI_NEST_NODE_AGENT_DIR` | `~/.pi-nest/agent` | harness 専用 Pi agent dir |
| `PI_NEST_NODE_HARNESS_DIR` | - | revision を置く harness ディレクトリ |
| `PI_NEST_NODE_HARNESS_REVISION` | - | 起動する revision（HARNESS_DIR 指定時は必須） |
| `PI_NEST_NODE_HEARTBEAT_MS` | `5000` | node heartbeat 間隔 |
| `PI_NEST_NODE_BLOB_THRESHOLD_BYTES` | `262144` | Blob 退避の閾値 |
| `PI_NEST_NODE_OUTBOX_ATTEMPTS` | `6` | outbox 最大試行回数 |
| `PI_NEST_NODE_OUTBOX_DELAY_MS` | `250` | outbox 初回バックオフ |
| `PI_NEST_NODE_MEMORY_PREFIX` | `memory/v1` | Memory 状態 Blob の接頭辞 |
| `PI_NEST_NODE_OBSERVER_MODE` | `shadow` | `shadow` または `active` |
| `PI_NEST_NODE_OBSERVER_MAX_STEERS` | `3` | 人間入力なしで連続注入できる上限 |
| `PI_NEST_NODE_OBSERVER_TIMEOUT_MS` | `8000` | Stage 1 / Stage 2 の判定タイムアウト |
| `PI_NEST_NODE_OBSERVER_HISTORY_LIMIT` | `20` | Stage 2 に渡す前半履歴の件数 |
| `PI_NEST_NODE_OBSERVER_MAX_UNITS` | `10` | Stage 2 に渡す Memory ユニット数 |
| `PI_NEST_NODE_OBSERVER_MAX_EVENTS` | `10` | Stage 2 に渡す他セッションイベント数 |
| `PI_NEST_NODE_OBSERVER_MODEL` | - | 判定に使う `provider/model-id`（未指定はセッションモデル） |

harness revision は次の配置を想定します。

```text
<PI_NEST_NODE_HARNESS_DIR>/revisions/<revision>/harness.js
```

`harness.js` は `createHarnessExtension(context)` を export し、`context` から
必要なプラグインを組み立てた `ExtensionFactory` を返します。revision は
プラグイン構成（observer の有無や mode を含む）を自分で所有します。

## Memory

`@pi-nest/memory` は `MemoryProvider` の第 1 実装です。Canonical Event Store に
記憶用の kind は追加せず、Hub の Blob Store だけに派生状態を置きます。

- スコープごとに 1 オブジェクト:
  `memory/v1/scopes/global/state.json` /
  `memory/v1/scopes/projects/<encoded project_id>/state.json`。
  中身は `units`、`tombstones`、`history`、`revision`、`updated_at` です。
- `applyPatch` は書き込み前に、全 source について `event_id` の実在、
  `stated_at` と `event.ts` の完全一致、`extractEventText(event)` への
  `quote` の完全包含を検証します。project スコープの根拠は同じ
  `project_id` のイベントでなければ拒否します。検証は全件先に行い、
  1 件でも失敗すれば Blob は変更しません（Fail-Fast）。
- `put` は id の再利用、存在しない `supersedes` 先、自己参照、同一 patch 内の
  参照、循環を拒否します。`retire` は内部 tombstone を残し、同じ id の
  再作成はできません。`supersedes` されたユニットは読み取りから外れます。
- ユニットの時刻は `max(sources[].stated_at)`、同時刻は Hub `seq`、最後に id で
  並びます。`getGlobalCore()` は `global` の全アクティブユニットです。
- 実行中エージェントには `memory_search` / `memory_get` の 2 つだけを公開し、
  スコープは `["global", "project:<session project>"]` に固定します。
  `applyPatch` はエージェントに渡しません。
- セッション開始時に global コアを `pi-nest/memory-core` の custom message と
  して 1 回だけ注入します。resume 時は復元済みの同 customType を見て
  再注入しません。
- 同一プロセス内の patch は直列化します。Blob API に conditional put が
  ないため、プロセスをまたぐ同時書き込みはまだ fence しません。複数スコープに
  またがる patch も Blob 単位でしか原子化されません（通常の patch は 1 スコープ）。

## Observer

`@pi-nest/observer` は Scale 2 の監視プラグインです。実行 Pi と同じ
プロセス・同じセッションに入り、root セッションだけを見ます。

- LLM 判定を呼ぶのは `thinking_end` / `text_end` / `turn_end` だけです。
  `tool_call` は引数を記録するだけで、ツール実行を判定で遅らせません。
  `message_update` はトークンごとに await されるため、delta では即座に戻ります。
- Stage 1 は直近の thinking・tool call・出力（＋極小 global コア）だけを見て
  `contradiction` / `hesitation` / `fork` / `none` を返します。Stage 2 は兆候が
  あるときだけ、Memory・同一プロジェクトの他セッション・当該セッションの
  前半履歴から根拠を照合します。
- Stage 2 が引用できるのは、既に確定したイベントと Memory の source だけです。
  現在ターンの未確定 entry や tool call 引数は引用できません。引用は Hub で
  `extractEventText` の完全部分一致を再検証し、失敗すれば steer しません。
- `mode: "shadow"` は判定と想定介入を `proxy_decision` に記録するだけで、
  steer も `needs_human` イベントも出しません。`active` は
  `ProxySteerSink` で steer し、`needs_human` を追記します。
- dedupe のキー（`unit:<id>` / `event:<id>`）と連続 steer 回数は canonical
  イベントからセッション開始時に復元します。人間の prompt / steer
  （`actor: "user"`）でリセットされます。
- 判定エラー・タイムアウト・不正な引用はメインターンを止めず、`silent` と
  `error` を `proxy_decision` に記録します（fail-open）。`applyPatch` は
  Fail-Fast のままです。
- `_proxy/event` は追記成功後に `event_id` / `unit_ids` / `stage` を載せて
  送ります。`needs_human` は同じ `_proxy/event` に加えて
  `_proxy/needs_human`（summary / options）を送ります。通知は best-effort で、
  正本はイベントログです。
- 判定器は `ObserverJudge` として注入できます。既定の LLM 判定は
  `PI_NEST_NODE_OBSERVER_MODEL`（未指定はセッションモデル）を使い、
  `PI_NEST_NODE_OBSERVER_TIMEOUT_MS` で打ち切ります。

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

- Phase 4: `meta-runner` のカーソル管理・クリーンプロファイル起動・Harness Git
  Repo の改修フロー・自動昇格。
- Phase 3 のうち、プロセスをまたぐ Memory 書き込みの fencing と、複数スコープ
  patch の原子性は未実装です。Blob API に conditional put が入るまで、
  memory の書き手は 1 プロセスに寄せてください。
- Phase 2 から継続して、ACP permission、MCP、`additionalDirectories`、
  サブエージェントは非対応です。
