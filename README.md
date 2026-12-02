# PiNest

[![CI](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/ci.yml)
[![GUI](https://github.com/minetake01/pi-nest/actions/workflows/gui.yml/badge.svg)](https://github.com/minetake01/pi-nest/actions/workflows/gui.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Piベース自作コーディングエージェントハーネスのモノレポです。Phase 4 まで完了し、
`packages/meta-runner` による Scale 3（俯瞰 Pi）の非同期実行、カーソル CAS に
よる直列処理、冪等 Memory パッチ、Harness Git Repo の専用ブランチ改修と
検証レポート生成までを実装しています。

## 要件

- Node.js 26（`v26.13.1` で検証）
- pnpm 11（`11.25.0` で検証）
- TypeScript 7 strict / ESM / NodeNext
- Git（`meta-runner` の Harness ブランチ操作と `pi-node` のプロジェクト解決）

## コマンド

```sh
pnpm install
pnpm typecheck   # src と test の型検査（emit なし）
pnpm build       # packages/* を dist へビルド
pnpm test        # Vitest ワークスペース（決定論的 E2E を含む）
pnpm hub         # ビルド済み Hub を起動
pnpm meta        # ビルド済み meta-runner を起動
```

`pi-node` は `node packages/pi-node/dist/main.js` で起動します。

## CI / CD

| ワークフロー | トリガー | 内容 |
|---|---|---|
| `ci.yml` | `main` への push、すべての PR | Ubuntu / Windows の両方で `pnpm install --frozen-lockfile`、`typecheck`、`build`、`test` |
| `gui.yml` | `main` への push、すべての PR | Windows で `cargo fmt --check`、`clippy -D warnings`、`cargo test`（全シーンのヘッドレス描画を含む） |
| `release.yml` | `v*` タグの push | TypeScript の検証が通ってから `pinest-gui.exe` をリリースビルドし、zip と SHA256SUMS を GitHub Release に添付 |

テストは兄弟パッケージを `node_modules` 経由（`dist`）で import するため、CI では
`build` の後に実行します。GUI は Windows 専用なので Windows ランナーだけで動かし、
GPU のないランナーでは Rune が WARP にフォールバックします。

`main` は PR 経由のマージだけを受け付け、`typescript / ubuntu-latest`、
`typescript / windows-latest`、`windows / x64` の 3 つを必須チェックにしています。
GUI のワークフローをパスで絞っていないのは、必須チェックが PR によって現れたり
消えたりすると、無関係な PR のマージが止まるためです。依存更新は
`.github/dependabot.yml` が週次でまとめて PR にします。

リリースは次の手順です。

```sh
git tag v0.1.0
git push origin v0.1.0
```

同じタグで再実行すると、ビルドし直した exe を `--clobber` で差し替えます。

## 構成

```text
packages/
  shared/                 # Event / Project / Memory / Proxy / ACP / Hub client 型
  hub/                    # Event Store / Project / Owner / Cursor / Blob / Relay / Auth
  pi-node/                # Pi SDK 統合 / ACP / recorder / 復元 / revision health
  plugins/
    hub-sync/             # 横断参照ツール / steer evidence 検証
    memory/               # Blob-backed MemoryProvider / 読み取り専用ツール
    observer/             # Scale 2（2段構え判定、proxy_decision、needs_human、steer）
    guard/                # tool_call 前の release 操作ガード（fail-closed）
  meta-runner/            # Scale 3（クリーンプロファイル、cursor、Harness Git）
apps/
  gui/                    # Rust / Rune のネイティブ UI（ACP / HTTP のみ、README は apps/gui）
```

依存は単方向です。`shared` は型と純粋関数、`hub` は保存・中継、`pi-node` は
実行ノード、`meta-runner` は独立ホストです。`meta-runner` は
`@pi-nest/pi-node/host` のセッションホストだけを共有し、`pi-node` の
`harness.ts`（observer を含む既定 composition）は読み込みません。
`apps/gui` は Hub の HTTP / WebSocket だけを使い、DB にも node にも触れません。

## Canonical Event Store

すべてのイベントは追記専用です。更新・削除 API は型にも実装にも存在しません。
SQLite では UPDATE / DELETE / 重複 INSERT をトリガーで拒否します。

```ts
export type EventKind =
  | "entry"          // Pi の永続化済み SessionEntry（復元の正本）
  | "steer"          // 配信された steer を 1 本の entry event に統合したもの
  | "session_meta"   // cwd / title / branch / generation
  | "session_workspace" // ワークスペースの変更（昇格・同プロジェクト内移動）
  | "session_end"    // セッション終了（reason: closed / shutdown / offline / crashed）
  | "proxy_decision"
  | "needs_human"
  | "guard_decision"
  | "meta_run"
  | "turn_usage"
```

- `entry` / `steer` の payload は raw `SessionEntry`（id / parentId / timestamp
  を含む）です。大きい entry は Blob に退避し、`sha256` と `size` を参照します。
  復元時は必ず digest を検証します。
- Pi が `entry_appended` を出さない entry（compaction / branch_summary /
  model_change など）も、recorder がセッションの branch を辿り、親から順に
  未記録分を追記します。turn 終了時と close 時には branch 末尾も同期するため、
  compaction 境界と要約が canonical log から欠けません。
- 復元は構造不変条件（重複 `entry.id`、前方に存在しない `parentId`、
  `compaction.firstKeptEntryId` の不在）を検証し、破損したログは Fail-Fast で
  拒否します。親の欠落を許すと Pi が branch を途中で切り詰め、文脈が黙って
  失われるためです。
- `session/load` の replay は compaction / branch_summary の要約を
  `_meta["pi-nest/entry_type"]` 付きで送ります。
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

### セッション終了と generation

- graceful close では、所有ノードが `session_end` を追記してから Hub が
  ownership を解放します。ノードがオフラインの close では Hub が
  `reason: "offline"` の `session_end` を代行追記します。
- `session_owners` の行は削除しません。`active = false` にして generation を
  保持し、再開時の `claim` で単調増加させます。close 後に同じ generation で
  イベントを追記することはできません（`session_closed`）。
- セッション一覧の `status` は `idle` / `active` / `needs_human` / `closed` を
  返します。`closed` は最新イベントが `session_end` のときに立ちます。

### 全イベント前進走査

`GET /api/events` は `after_seq` と `kind` / `actor` フィルタを受け付けます。
`after_seq` は Hub の追記順 seq を排他的カーソルとして全セッション横断で
前進走査します。セッション内の `after_event_id` は従来どおり使えますが、
`after_seq` とは併用できません。

### SQLite / Postgres

- SQLite は `node:sqlite`。`canonical_events` の UPDATE / DELETE / 重複 INSERT
  をトリガーで拒否します。
- `session_owners` が session の node 所有権、host OS、世代、active 状態を
  永続化します。
- `cursors` は `last_processed_event_id` と更新時刻を持ち、`seq` は event との
  join で返します。更新は compare-and-swap です。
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
| `hub:meta` | meta-runner 用。イベント読み取り、cursor、`memory/` Blob のみ |

`hub:meta` はイベントを追記できません。Blob も `memory/` 接頭辞だけを読み書き
できます。meta-runner のトークンは node トークンと分離し、node の認証情報を
meta エージェントへ渡さないでください。

トークンに `node_id` を付けると node に束縛されます。node 束縛トークンは
`event.meta.node_id` が一致しないイベントを追記できません。node は接続ごとに
単調増加する `epoch` を提示し、Hub は新しい epoch の接続で古い接続を置き換え
ます。イベント追記時の `X-PiNest-Node-Epoch` が現在の接続 epoch と一致しない
場合も拒否します。node は起動時に `GET /api/nodes/identity` で資格情報の束縛を
解決し、設定された id より束縛を優先します。この API を持たない古い Hub では
応答が 404 になるため、GUI が起動するローカル node は
`~/.pi-nest/runtime-env.json` の `nodeId`（または `--node-id`）を束縛された
`node_id` に合わせる必要があります。`gui-<hostname>` の既定値は束縛のない
トークン専用です。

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
OS の一時ディレクトリ配下は常に単発ワークスペースとして `project_id: null` に
なります（無効化する設定はありません。例外が必要ならコードで変えるべき性質です）。

### 未所属セッションと昇格

`_hub/sessions.create` で `local_path` も `project_id` も指定しないと、ノードは
`<state>/workspaces` 配下にセッション専用の空ディレクトリを作り、
`project_id: null` で開始します。実行中のセッションは
`session_set_workspace` ツールで既存プロジェクトのディレクトリへ昇格できます。

- 遷移は「未所属 → プロジェクト」と「同一プロジェクト内の別ディレクトリ」のみ。
  別プロジェクトへの乗換え、一時ディレクトリへの逆遷移、実行中ターンの移動は
  Fail-Fast で拒否します。
- まだプロジェクトに属していないセッションの昇格は、通常のセッション開始と同じ
  解決（Git リモート → ローカル対応表 → 新規作成）を行います。すでに属している
  セッションは、副作用なしで移動先の帰属を照合し、同一プロジェクトと証明できた
  場合だけ移動を許します（新規プロジェクトは作りません）。
- 昇格は `session_workspace` イベントとして記録され、ノードから
  `_hub/sessions.bind` で Hub へ報告されます。旧一時ディレクトリにファイルが
  残っていれば、ツール応答の `leftover_files` に相対パス一覧を載せます
  （空なら出さず、ディレクトリも削除します）。
- `session_set_title` ツールは `session_meta` を追記してタイトルを更新します。
- `AgentSession.setCwd`（`@earendil-works/pi-coding-agent` への `pnpm patch` で
  追加）が組み込みツールのベースパス・拡張コンテキスト・システムプロンプトの
  `<cwd>` セクションを新しいディレクトリへ差し替えます。
- Memory のスコープと Observer の根拠範囲はセッションごとのバインディング
  ホルダーから毎回解決するため、昇格の直後から新しいプロジェクトの
  `memory_search` / `memory_get` とプロジェクト横断の根拠検索が効きます
  （プロジェクト Memory の自動注入はせず、従来どおり自律検索と Observer に
  委ねます）。
- プロジェクト単位のイベント読み取り・検索と Memory の根拠検証は、同一セッション
  内の紐づけ前（`project_id: null`）イベントもそのプロジェクトに属するものとして
  扱います。「1 セッション＝高々 1 プロジェクト」の不変条件のもと、セッションの
  最新の非 null `project_id` が一致するセッションの前段イベントまでを読みます。

## ACP Relay

エンドポイントは `ws://<host>:<port>/ws`。HTTP と WS の両方で
`Authorization: Bearer <token>` を要求します。

Hub は次の標準 ACP メソッドを自身で処理します。

- `initialize`（`loadSession: true`, `session/list|resume|close` を広告）
- `session/list`
- `session/new`（ノード選択は `_meta["pi-nest/node_id"]`、cwd が一致する
  ノード、またはオンラインノードが 1 台の場合の自動選択）
- `session/load` / `session/resume`（所有ノードへ転送。owner が offline または
  closed なら claim して世代を進める）
- `session/close`（所有ノードが `session_end` を追記してから解放）
- `session/prompt` / `session/cancel` / `_session/steering`

| Request | 用途 |
|---|---|
| `_hub/nodes.register` | node_id / host_os / epoch / projects / sessions 登録 |
| `_hub/nodes.heartbeat` | 接続の生存通知 |
| `_hub/nodes.list` | 接続中ノード一覧 |
| `_hub/sessions.list` | 全ノード横断セッション一覧 |
| `_hub/sessions.create` | 指定ノード・パスでセッション開始（`local_path` も `project_id` も省略すると未所属で開始し、ノードが専用の一時ディレクトリを作る） |
| `_hub/sessions.bind` | ノードが実行中セッションのプロジェクト昇格を報告（未所属 → プロジェクト、同一プロジェクト内の移動のみ。それ以外は拒否） |
| `_hub/sessions.claim` | 別ノードへの所有権移譲（expected_generation 必須） |
| `_hub/sessions.subscribe` | `after_event_id` からのイベント購読 |

- `session/prompt` は汎用 node timeout の対象外です。長時間ターンでも Writer
  lease は解放されません。ノード側にも「同一セッションで実行中なら拒否」の
  ローカルロックがあります。
- 複数 UI の同時購読、`after_event_id` による欠損なしの途中合流に対応します。

## pi-node

`pi-node` は Outbound WebSocket で Hub へ接続し、ACP の agent 側を
インプロセスで実装します。

- Pi の `AgentSession.subscribe`（`message_end` / `entry_appended`）を入口に raw
  `SessionEntry` を記録します。Pi が出さない entry は branch から親方向へ
  バックフィルし、turn 終了時と close 時に branch 末尾を同期します。復元済みの
  entry id は recorder に seed し、再追記しません。
- ローカル JSONL は作らず、`SessionManager.inMemory(cwd, { id }, entries)` で
  Hub のイベント列から復元します。
- harness 専用 `agentDir` と `noContextFiles: true` を使い、ユーザーの
  `~/.pi/agent` 拡張やプロジェクトの `AGENTS.md` を勝手に混ぜません。
- セッションの slash command は ACP の `available_commands_update` と
  セッション応答で通知します。対象は harness `agentDir` の prompt template と
  skill、および harness 拡張のコマンドです。プロジェクトの `.pi` リソースは
  trust しないため読みません。GUI からの添付は、テキストを Pi の
  `@file` と同じ `<file name="…">` ブロック、画像を ACP の image block と
  して `session/prompt` に載せます。
- `pluginFactoryFor(context)` でセッションごとに harness を組み立てます。
  `context` は `session_id` / `project_id` / `generation` / `git_head` /
  `reader` / `memory` / `proxy` / `steer` / `notify` を持ち、
  `hub-sync`・`memory`・`observer` はこの口だけを使います。
- steer は注入前に evidence（`event_id` 実在 + `quote` 包含）を Hub で検証し、
  配信された user entry に来歴を統合して 1 本の `steer` event にします。
- proxy の判定は `EventRecorder` の同じ直列キューに積みます。追記が成功した
  後に `_proxy/event` 通知を送り、`event_id` / `unit_ids` / `stage` を載せます。
- 追記は outbox で再送し、409 は成功扱いです。恒久的な追記失敗では無言継続
  せず、セッションを abort してターンを失敗させます。大きい entry は Blob に
  退避します。

### revision とヘルスチェック

`<PI_NEST_NODE_HARNESS_DIR>/revisions/<revision>/harness.js` を動的 import し、
`createHarnessExtension(context, hostOptions)` を組み立てます。revision は
プラグイン構成を自分で所有し、host は operator の方針（observer の mode /
model）を所有します。hostOptions は
`observerMode`・`observerGateModel`・`observerModel` を持ち、revision はそれを
自分の構成に適用する責任があります。ただしゲートモデルの有無だけは構成の
可否を決める host の方針です。`observerGateModel` が `null` なら observer を
登録してはならず、設定されていれば登録しなければなりません（起動 probe が
そのとおりに検証し、外れた revision はロールバックされます）。observer の
数値パラメータ（連続 steer 上限、判定タイムアウト、履歴・根拠の件数上限）は
host が渡さず、composition 側の定数です。この第二引数は破壊的な契約変更で、旧契約（第一引数のみ）の
revision は起動時に拒否されるため、再発行が必要です。

- `RevisionStore` は `<state>/harness-revisions.json` に `active`、
  `lastKnownGood`、`failed` を保存します。起動時に要求 revision が `failed`
  なら `lastKnownGood` を使います。失敗した revision は再起動をまたいで
  再試行されません（新しい immutable revision を使う）。
- 起動時は Hub 接続 → revision の import → `sessions.probe` の順で検証します。
  import 失敗・probe 失敗のどちらでも `lastKnownGood` へロールバックして
  再試行します。ロールバック先がない場合や再試行も失敗した場合は transport を
  停止して起動を失敗させます。
- `probe` はプロファイル別の期待 tools / hooks を引数で受け取ります。既定は
  Phase 3 composition の tools と、ゲートモデルの設定に応じた hooks です
  （未設定なら `session_start` / `tool_call`、設定時は observer の
  `input` / `message_update` / `turn_end` も要求します）。meta-runner は
  clean profile の期待値を渡します。
- revision 名は安全な slug に限定し、`harness.js` は ESM として解決します。
  revision ディレクトリに `package.json`（`"type": "module"`）を置くか、
  `.mjs` を使ってください。
- `probe` は起動用の捨てセッションで、プラグインロード、期待 tools、期待
  hooks、`MemoryProvider.getGlobalCore()` を確認します。proxy 書き込みと steer
  は無効化されています。guard が `active` のときは実際の `tool_call` フックに
  検証コマンドを通し、block と理由が返ることも確認します。
- guard は revision factory の外側で host が適用します。revision が構成から
  外しても無効化できず、probe でも検出されます。

### 起動

```sh
$env:PI_NEST_HUB_BEARER_TOKENS='[{"token":"node-token","subject":"pc-a","scopes":["hub:node","hub:read","hub:write"],"node_id":"pc-a"},{"token":"ui-token","subject":"ui","scopes":["hub:ui"]},{"token":"meta-token","subject":"meta","scopes":["hub:read","hub:meta"]}]'
$env:PI_NEST_HUB_DB_PATH='./data/hub.sqlite'
pnpm build
pnpm hub

$env:PI_NEST_HUB_URL='http://127.0.0.1:8080'
$env:PI_NEST_HUB_TOKEN='node-token'
$env:PI_NEST_NODE_ID='pc-a'
$env:PI_NEST_NODE_AGENT_DIR="$HOME/.pi-nest/agent"
node packages/pi-node/dist/main.js
```

## Memory

`@pi-nest/memory` は `MemoryProvider` の第 1 実装です。Canonical Event Store に
記憶用の kind は追加せず、Hub の Blob Store だけに派生状態を置きます。

- スコープごとに 1 オブジェクト:
  `memory/v1/scopes/global/state.json` /
  `memory/v1/scopes/projects/<encoded project_id>/state.json`。
  中身は `units`、`tombstones`、`history`、`revision`、`updated_at` です。
- `applyPatch({ patch_id, ops })` は書き込み前に、全 source について
  `event_id` の実在、`stated_at` と `event.ts` の完全一致、
  `extractEventText(event)` への `quote` の完全包含を検証します。project
  スコープの根拠は同じ `project_id` のイベントでなければ拒否します。検証は
  全件先に行い、1 件でも失敗すれば Blob は変更しません（Fail-Fast）。
- `patch_id` は冪等性の単位です。同じ `patch_id` と同じ ops の再適用は no-op、
  同じ `patch_id` で異なる ops は拒否します。cursor の at-least-once リプレイで
  Memory が壊れません。
- 1 つの patch は 1 スコープだけを対象にします。複数スコープにまたがる patch は
  Blob 単位の原子性を保証できないため、明示的に拒否します。
- `put` は id の再利用、存在しない `supersedes` 先、自己参照、同一 patch 内の
  参照、循環を拒否します。`retire` は内部 tombstone を残し、同じ id の
  再作成はできません。`supersedes` されたユニットは読み取りから外れます。
- ユニットの時刻は `max(sources[].stated_at)`、同時刻は Hub `seq`、最後に id で
  並びます。`getGlobalCore()` は `global` の全アクティブユニットです。
- 実行中エージェントには `memory_search` / `memory_get` の 2 つだけを公開し、
  スコープは `["global", "project:<session project>"]` に固定します。
  `applyPatch` は通常の pi-node セッションには公開しません。
- セッション開始時に global コアを `pi-nest/memory-core` の custom message と
  して 1 回だけ注入します。resume 時は復元済みの同 customType を見て
  再注入しません。
- `MEMORY_STATE_VERSION = 2`。v1 からの移行は実装していません（開発中のため、
  既存 Blob は削除して再構築してください）。同一プロセス内の patch は直列化
  しますが、複数プロセス間の fencing は cursor CAS と単一 meta-runner 運用に
  依存します。

## Observer

`@pi-nest/observer` は Scale 2 の監視プラグインです。実行 Pi と同じ
プロセス・同じセッションに入り、root セッションだけを見ます。

- LLM 判定を呼ぶのは `thinking_end` / `text_end` / `turn_end` だけです。
  `tool_call` は引数を記録するだけで、ツール実行を判定で遅らせません。
  判定そのものも非同期で、フックは観測をキューに積んで即座に戻ります。同じ
  セッションで同時に走る判定は 1 本だけで、新しい観測が来たら古い判定は
  破棄します。
- コストは Stage 1 の小型モデル（ゲート）で抑えます。ゲートモデルは
  `PI_NEST_NODE_OBSERVER_GATE_MODEL` で指定し、**未指定の node は observer を
  構成しません**（フックを登録せず、判定も `proxy_decision` も出しません）。
  Stage 2 は `PI_NEST_NODE_OBSERVER_MODEL`、未指定ならセッションモデルです。
  Stage 1 のゲートには `opencode-go/jev-1.14` などの decision model も指定
  できます。decision model はテキストを生成せず、`state` への型付き質問に
  答える System One エンドポイントを使います。Stage 2 は従来どおりチャット
  モデルです。ゲートモデルは起動時に検証し、decision model は既知の一覧と
  プロバイダ認証、チャットモデルはモデル一覧と認証で確認します。解決できなければ
  observer は `off`（判定を出さない）になります。設定画面も一覧に無い値や
  認証の無い値の適用を拒否します。
- Stage 1 は直近の thinking・tool call・出力（＋極小 global コア）だけを見て
  `contradiction` / `hesitation` / `fork` / `none` を返します。Stage 2 は兆候が
  あるときだけ、Memory・同一プロジェクトの他セッション・当該セッションの
  前半履歴から根拠を照合します。
- Stage 2 が引用できるのは、既に確定したイベントと Memory の source だけです。
  引用は Hub で `extractEventText` の完全部分一致を再検証し、失敗すれば
  steer しません。
- `mode: "shadow"` は判定と想定介入を `proxy_decision` に記録するだけで、
  steer も `needs_human` イベントも出しません。active と同じ dedupe・連続
  steer 上限を通すので、shadow の記録は active の想定挙動に近くなります。
  `active` は `ProxySteerSink` で steer し、`needs_human` を追記します。
- steer は判定が返った時点で同じターンが続いていれば注入します。Pi の steer は
  現在の assistant turn のツール実行が終わった後、次のモデル呼び出しの前に
  届きます。ターンが既に終わっていた場合や、判定したステップが進んでいた
  場合は注入せず、`silent` に `turn_ended` / `superseded` を記録します。
- dedupe のキーと連続 steer 回数は canonical イベントから復元します。人間の
  prompt / steer でリセットされます。同じ内容の `needs_human` は
  `duplicate_fork` として抑制します。
- 判定エラー・タイムアウト・不正な引用はメインターンを止めず、`silent` と
  `error` を `proxy_decision` に記録します（fail-open）。`applyPatch` は
  Fail-Fast のままです。

## Guard

`@pi-nest/guard` は `tool_call` の実行前に release 系の操作を止める直交
プラグインです。`harness.ts` の wrapper が in-process composition と revision
factory の両方の先頭に適用します。

- 対象は `git push` / `git send-pack`、`npm` / `pnpm` / `yarn` / `bun publish`、
  `gh pr create`、`gh release create` です。各ツールが対応する `--dry-run` は
  許可します（`gh release create` は対象外）。
- `sudo` / `env` / `xargs` / `npx` などのラッパー、`if` / `for` などの制御構文、
  `&&` / `;` で分割されたコマンドを解釈します。git の `-c alias.*` と
  `-C` も扱います。
- `sh -c` / `eval` / `$()` / heredoc / `npm exec` / `git rebase --exec` など
  静的に検証できない間接実行は、対象コマンド語を含む場合に fail-closed で
  block します。解釈不能な引用符も同様です。
- block は `{ block: true, reason }` を返します。Pi はエラー `toolResult` と
  して永続化するため、拒否理由は canonical log に残ります。
- `mode: "shadow"` は block せずログだけを出します。`active` が既定です。
- `PI_NEST_NODE_GUARD_ALLOW` に action id（`git.push` など）を列挙すると、
  その action だけを許可できます。`unverifiable` は allowlist できません。
- guard は sandbox ではありません。`write` でスクリプトを置いて実行する、
  `npm run` の lifecycle script 経由で publish する、認証情報を直接使う、
  といった経路は防げません。実境界は資格情報の分離、別ユーザー / コンテナ、
  PATH の shim で作ってください。

## Meta runner（Scale 3）

`@pi-nest/meta-runner` は独立ホストです。WS で node 登録せず、固定の clean
profile で Pi セッションを起動します。

### 実行モデル

- 1 本の named cursor（既定 `meta/global`）を `GET /api/cursors/:name` で読み、
  `after_seq = cursor.seq` からイベントを取得します。イベントがなければ何もし
  ません。
- runner 自身の記録（session `meta/runner` の `meta_run`）は処理範囲に含めず、
  「前回までの実行」として別枠でエージェントに渡します（Memory の根拠には
  なりません）。`meta/runner` は会話ではないため、Hub のセッション一覧には
  出ません。新しいイベントが自身の記録だけなら、実行せずにカーソルだけ
  その先へ進めます。
- 失敗した実行は `status: "failed"` の `meta_run` として 1 回だけ記録します。
  カーソルは進まず、次の tick で同じ範囲（同じ run id）を再処理します。
- バッチは in-process の直列キューで処理します。agent、Memory patch、
  Harness commit / test / Shadow report がすべて完了した後だけ、
  `PUT /api/cursors/:name` で CAS 更新します。
- CAS の `expected_event_id` が現在値と一致しない場合は 409
  `cursor_conflict`。別の runner が先に進めた場合は、そのバッチを再処理しません。
- run id は処理範囲の先頭・末尾 seq から決定論的に作ります
  （`meta-<first_seq>-<last_seq>`）。同じバッチをリプレイしても同じ Harness
  ブランチ・同じ report を使い、patch_id も同じになるため Memory は no-op に
  なります。
- `PI_NEST_META_EVENT_KINDS` で対象 kind を絞れます。未指定は全 kind です。
  `meta_run` を含めない場合、前回までの実行はエージェントに渡りません。
  セッション終了だけを軽量に処理したい場合は `session_end` を指定します。
- 定期的に `PI_NEST_META_INTERVAL_MS` で `runOnce` を呼びます。多重実行は
  直列化されます。
- 実行記録（`meta_run`）は、処理した範囲（両端の seq と event id、先頭の
  イベントのセッション、件数、セッション数）、Memory への操作（put はスコープ・置換対象・根拠の発言と
  そのセッション、retire は理由）、meta ターンのモデル・トークン・ツール別の
  呼び出し回数、Harness のブランチ・commit・diff の規模・テストのコマンドと
  所要時間・Shadow・昇格状態・report を持ちます。運用画面はこれをそのまま
  表示し、根拠の発言から元のセッションの軌跡に移れます。

### Clean profile と allowlist

meta セッションに公開するツールは次の allowlist だけです。Pi の built-in
`bash` / `read` / `write` / `edit` は `tools` allowlist により無効化されます。

- `session_list` / `session_search` / `session_read`（Read-Only Event Store）
- `events_after`（`after_seq` と kind / project フィルタ）
- `memory_search` / `memory_get`（読み取り）
- `memory_apply_patch`（`patch_id` 付きの冪等 patch）
- `harness_read_file` / `harness_write_file` / `harness_status` / `harness_diff`
  （この run の専用 Git worktree 内のみ）

observer は読み込みません。`probe` は `tools: META_TOOL_NAMES` と
`hooks: ["session_start"]` を期待値として渡します。

### Harness Git Repo のフロー

Phase 4 では次の範囲までを実装しています。ノードへの自動配布・自動昇格は
含みません。

1. `PI_NEST_META_HARNESS_REPO` の base branch から
   `meta/<first_seq>-<last_seq>` ブランチと専用 worktree を作る。
2. エージェントは allowlist ツールで worktree 内のファイルだけを編集する。
3. ターン終了後、ホストが変更を commit する。
4. `PI_NEST_META_TEST_COMMAND` を worktree で実行する。
5. `PI_NEST_META_SHADOW_COMMAND` を base worktree と candidate worktree の両方で
   実行し、stdout を比較する。未設定なら `skipped`。
6. テスト結果・Shadow 比較・commit・branch・worktree を
   `<report_dir>/<run_id>.json` と `.md` に書く。テスト成功時は
   `promotion: "pending"`、失敗時は `"rejected"`。
7. 人間が report を確認し、必要ならブランチをマージしてノードへ配備する。
   ノード同期は現時点では自動化していません。

### 起動

```sh
$env:PI_NEST_HUB_URL='http://127.0.0.1:8080'
$env:PI_NEST_META_TOKEN='meta-token'
$env:PI_NEST_META_HARNESS_REPO='C:\path\to\harness-repo'
$env:PI_NEST_META_BASE_BRANCH='main'
$env:PI_NEST_META_TEST_COMMAND='["pnpm","test"]'
$env:PI_NEST_META_SHADOW_COMMAND='["node","scripts/shadow.mjs"]'
pnpm build
pnpm meta
```

`PI_NEST_META_HARNESS_REPO` を設定しない場合、meta-runner は Memory 更新だけを
行い、Harness ツールは「未設定」エラーを返します。

### E2E

`packages/meta-runner/test/e2e.test.ts` は決定論的 fake agent で次を一気通貫に
検証します。

- ノードのセッション開始 → 人間 entry 追記 → `session_end` → Hub の closed 表示
- meta-runner の cursor 前進（CAS）
- `patch_id` 付き Memory patch の適用と、cursor 失敗後のリプレイ no-op
- Harness ブランチ作成 → commit → 固定テスト → Shadow 比較レポート
- 同じ run id のブランチ再利用と report 再利用

`packages/pi-node/test/revision-rollback.test.ts` は import 時失敗の自動
ロールバック、再起動をまたぐ `failed` / `lastKnownGood` の保持、ロールバック
不能時の transport 停止を検証します。実 LLM の meta ターンは CI では実行せず、
fake agent でオーケストレーションを検証します。

## HTTP API

`/healthz` 以外は Bearer 認証が必要です。

| メソッド | パス | 用途 |
|---|---|---|
| GET | `/healthz` | ヘルスチェック |
| GET | `/api/hub` | Hub の `version` と `started_at`（運用画面のヘッダー） |
| GET | `/api/memory` | Memory の全スコープ（ユニット・廃止・最終更新、読み取り専用） |
| GET | `/api/nodes/identity` | 認証済みトークンの束縛 `node_id`（`hub:node`） |
| POST | `/api/events` | イベント追記（`hub:write` / `hub:node`） |
| GET | `/api/events?session_id=&project_id=&after_event_id=&after_seq=&kind=&actor=&limit=` | イベント読み取り |
| GET | `/api/events/:event_id` | 単一イベント |
| GET | `/api/events/search?q=&session_id=&project_id=&limit=` | payload 検索 |
| GET | `/api/sessions?project_id=&status=&needs_human=&limit=` | セッション一覧 |
| GET/POST | `/api/projects` | プロジェクト一覧 / 作成 |
| GET | `/api/projects/resolve?alias=` | alias 照合 |
| POST | `/api/projects/:project_id/aliases` | alias 追加 |
| GET/PUT | `/api/cursors/:name` | cursor の取得 / CAS 前進 |
| PUT/GET | `/api/blobs/:key` | Blob の保存 / 取得 |

`kind` と `actor` は繰り返し、またはカンマ区切りで複数指定できます。
`/api/blobs/:key` の `:key` は 1 パスセグメントとして URL エンコードします
（`events/<session>/<sha256>.json` のようにスラッシュを含むため）。

### Cursor API

`GET /api/cursors/:name` は存在すれば次を返します。

```json
{
  "cursor": {
    "name": "meta/global",
    "last_processed_event_id": "01...",
    "seq": 42,
    "updated_at": "2026-01-01T00:00:00.000Z"
  }
}
```

`PUT /api/cursors/:name` は CAS です。`expected_event_id` は必須で、初回作成は
`null` を渡します。

```json
{
  "last_processed_event_id": "01...",
  "expected_event_id": "01..."
}
```

成功時は 200 で `{ "cursor": ... }`、CAS 不一致は 409 `cursor_conflict`、
戻り方向は 409 `cursor_regression` です。

### `hub:meta` の制約

- `GET /api/events*`、`GET /api/sessions`、`GET /api/projects*` は読み取り可。
- `GET/PUT /api/cursors/:name` は可。
- `GET/PUT /api/blobs/:key` は `memory/` 接頭辞のみ可。
- `POST /api/events`、プロジェクト作成、alias 追加は不可。

## 環境変数

### Hub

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

### pi-node

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub の HTTP URL（WS URL はこれから導出する。サブパスは保持される） |
| `PI_NEST_HUB_TOKEN` | 必須 | node 用 Bearer |
| `PI_NEST_NODE_ID` | 必須 | 永続的な node 識別子 |
| `PI_NEST_NODE_STATE_DIR` | `~/.pi-nest/node` | project map / epoch / revision 状態 |
| `PI_NEST_NODE_AGENT_DIR` | `~/.pi-nest/agent` | harness 専用 Pi agent dir（モデル既定・認証はここ） |
| `PI_NEST_NODE_HARNESS_DIR` | - | revision を置く harness ディレクトリ |
| `PI_NEST_NODE_HARNESS_REVISION` | - | 起動する revision（HARNESS_DIR 指定時は必須） |
| `PI_NEST_NODE_OBSERVER_MODE` | `shadow` | `shadow` または `active` |
| `PI_NEST_NODE_OBSERVER_GATE_MODEL` | - | Stage 1 のゲートに使う小型の `provider/model-id`。`opencode-go/jev-1.14` などの decision model も指定できる。**未指定なら observer 自体が動かない** |
| `PI_NEST_NODE_OBSERVER_MODEL` | - | Stage 2 の根拠照合に使う `provider/model-id`（未指定はセッションモデル） |
| `PI_NEST_NODE_GUARD_MODE` | `active` | `active` または `shadow`。shadow は block せずログのみ |
| `PI_NEST_NODE_GUARD_ALLOW` | 空 | 許可する action id のカンマ区切り（例 `git.push,gh.pr.create`） |

以前あった `PI_NEST_NODE_EPOCH`、`PI_NEST_NODE_HEARTBEAT_MS`、
`PI_NEST_NODE_BLOB_THRESHOLD_BYTES`、`PI_NEST_NODE_OUTBOX_ATTEMPTS`、
`PI_NEST_NODE_OUTBOX_DELAY_MS`、`PI_NEST_NODE_MEMORY_PREFIX`、
`PI_NEST_NODE_TREAT_TMP_AS_EPHEMERAL`、`PI_NEST_NODE_SCRATCH_DIR`、
`PI_NEST_HUB_WS_URL`、`PI_NEST_NODE_OBSERVER_MAX_STEERS`、
`PI_NEST_NODE_OBSERVER_TIMEOUT_MS`、`PI_NEST_NODE_OBSERVER_HISTORY_LIMIT`、
`PI_NEST_NODE_OBSERVER_MAX_UNITS`、`PI_NEST_NODE_OBSERVER_MAX_EVENTS` は
設定ではなく実装の詳細として、コード内の定数に移りました。epoch は
`<STATE_DIR>/node-identity.json` の永続状態だけが持ち、同一 node_id の
多重起動による `node_epoch_conflict` は Fail-Fast です（自動で epoch を
進めて再登録すると、二重起動が互いを追い出すため）。

## モデルとプロバイダ

セッションモデルの正本は、ノードの agent dir にある Pi の settings.json
（`defaultProvider` / `defaultModel` / `defaultThinkingLevel`）です。

- 新しいセッションは settings の既定で始まります。`_hub/sessions.create` に
  `model`（`provider/model-id`）を渡すと、作成時に 1 回だけ指定され、既定 →
  指定の 2 段階の変更能跡は残りません。
- 実行中セッションの変更は標準 ACP の `session/set_config_option` です
  （category `model` / `thought_level`）。node は `session/new` /
  `session/load` / `session/resume` の応答で使える選択肢を `configOptions`
  として広告します。ターン実行中の変更は Fail-Fast です。
- 変更は Pi が branch に `model_change` / `thinking_level_change` として
  記録し、node が直ちに canonical log へ追記します。履歴があるセッションの
  resume では transcript から復元されます。メッセージがまだないセッション
  でも、Pi が復元しない選択を node が明示的に復元します。
- 既定の変更は `_hub/nodes.set_defaults` で行います（GUI の設定画面 →
  ローカルノード、または ops 画面のノードパネル）。再起動は不要です。
- 使えるモデル、ノードが知る全プロバイダ（未認証も含む）の認証状態と
  ログイン方式（`api_key` / `oauth`）、現在の既定は `_hub/nodes.models` で
  読みます。応答に秘密情報は含まれません。GUI の設定画面は、この一覧から
  キーを登録するプロバイダと既定モデルを選びます。

### プロバイダ認証

API キーの登録・削除は、キーが保存されるノード（ローカル agent dir）でのみ
行います。Hub を経由してキーを流す経路はありません。

```sh
node packages/pi-node/dist/main.js auth list
node packages/pi-node/dist/main.js auth set opencode-go   # キーは stdin
node packages/pi-node/dist/main.js auth remove opencode-go
```

`auth set` はキーを標準入力から読み、Pi の `AuthStorage`（プロセス間ロック
付きの `auth.json`、0600）に書きます。argv や環境変数にキーを置けません。
稼働中の node は次回のモデル一覧読み取り時に認証状態を読み直すため、
再起動なしで反映されます。OAuth ログインは未対応です（pi 本体の auth
フローを agent dir に対して使ってください）。

### meta-runner

| 変数 | 既定値 | 説明 |
|---|---|---|
| `PI_NEST_HUB_URL` | `http://127.0.0.1:8080` | Hub の HTTP URL |
| `PI_NEST_META_TOKEN` | 必須 | `hub:read` + `hub:meta` の専用トークン |
| `PI_NEST_META_STATE_DIR` | `~/.pi-nest/meta` | state / worktree / report の親 |
| `PI_NEST_META_AGENT_DIR` | `<STATE_DIR>/agent` | meta 専用 Pi agent dir |
| `PI_NEST_META_CURSOR` | `meta/global` | 使用する cursor 名 |
| `PI_NEST_META_INTERVAL_MS` | `300000` | 定期実行間隔 |
| `PI_NEST_META_BATCH_SIZE` | `500` | 1 回に読むイベント数 |
| `PI_NEST_META_TURN_TIMEOUT_MS` | `600000` | meta ターンの上限。超過時は abort して cursor を進めない |
| `PI_NEST_META_EVENT_KINDS` | 全 kind | 対象 kind のカンマ区切り |
| `PI_NEST_META_HARNESS_REPO` | - | Harness Git Repo のパス |
| `PI_NEST_META_BASE_BRANCH` | `main` | 分岐元ブランチ |
| `PI_NEST_META_TEST_COMMAND` | REPO 指定時必須 | JSON 配列（例 `["pnpm","test"]`） |
| `PI_NEST_META_SHADOW_COMMAND` | - | JSON 配列。base と candidate で実行 |
| `PI_NEST_META_WORKTREE_DIR` | `<STATE_DIR>/worktrees` | 専用 worktree の親 |
| `PI_NEST_META_REPORT_DIR` | `<STATE_DIR>/reports` | 検証レポートの出力先 |
| `PI_NEST_META_COMMAND_TIMEOUT_MS` | `300000` | test / shadow コマンドの timeout |

`PI_NEST_META_MEMORY_PREFIX` は `memory/v1` 固定（コード内定数）になりました。

## セキュリティ境界

- `hub:meta` は Event Store を読み取れるだけで、追記・改変・削除はできません。
  Blob も `memory/` 配下だけです。meta-runner のトークンを node トークンと
  共用しないでください。
- meta エージェントに渡すツールは allowlist 済みで、shell や汎用ファイル
  ツールはありません。Harness の読み書きは run 専用 worktree 内に制限され、
  `..`・絶対パス・`.git` は拒否されます。
- Event Store の不変性は DB トリガーで守っていますが、同一 OS ユーザーの
  プロセスが DB ファイルへ直接触れる構成では構造的な保証になりません。
  本番運用では meta-runner を別ユーザー / コンテナで動かし、Hub へは HTTP
  だけを許可し、`PI_NEST_META_TOKEN` を agent の環境変数から外してください。
- Harness のテストは agent が編集できる worktree 内のコマンドです。信頼性を
  上げるには、pinned なテストランナーを別ディレクトリから実行するか、
  人間のマージゲートを必須にしてください。
- guard は `bash` / `powershell` の直接実行を対象にした事故防止の policy gate
  です。資格情報や OS 権限の境界ではありません。`PI_NEST_NODE_GUARD_ALLOW` を
  緩めるほど、この保証は弱くなります。

## 既知の制約

- Harness ブランチのノードへの自動配布・自動昇格は未実装です。Phase 4 は
  ブランチ、commit、テスト、Shadow レポート、人間の昇格待ちまでです。
- 実 LLM を使った meta ターンは CI では実行しません。E2E は決定論的 fake
  agent です。実運用では meta 用 agent dir にモデル認証を設定してください。
- OIDC はインターフェースのみです。ACP permission、MCP、
  `additionalDirectories`、サブエージェントは未対応です。
- プロバイダ認証の OAuth ログインは未対応です（API キー型のみ）。リモート
  ノードの認証は状態表示のみで、キーの登録はそのノードの PC で行います。
- harness revision の契約は `createHarnessExtension(context, hostOptions)`
  です。旧契約（第一引数のみ）の revision は起動時に拒否されるため、
  再発行してください。
- node と Hub は**必ず同時に更新してください**。`nodes.status` の payload
  （`NodeRuntimeConfig`）を片方だけが新しいと、もう片方が検証で拒否し、
  node はスーパーバイザに再起動されて起動を繰り返します（クラッシュ
  ループ）。失敗の理由は GUI のローカルノード状態と
  `~/.pi-nest/logs/pi-node.log` に出ます。開発中は Hub の SQLite や
  Blob を作り直す想定のため移行はなく、新旧混在はサポートしません。
- Memory の patch は 1 スコープ単位です。複数スコープの原子性はありません。
  cursor CAS は複数 runner の lost update を防ぎますが、同一 cursor を複数の
  meta-runner プロセスで同時に回す運用は避けてください。
- guard は built-in の `bash` / `powershell` の直接実行だけを見ます。独自ツール、
  `user_bash`、lifecycle script、資格情報を使う経路は対象外です。
- Memory state v1 からの移行は実装していません。開発中のため、既存の
  `memory/v1/scopes/*/state.json` は削除して再構築してください。
- `meta_run` の payload の形は変わりました（`promotion`、範囲の両端の
  event id・先頭のセッション・セッション数、スコープと根拠付きの `memory_ops`、meta ターンの
  モデル・トークン・ツール数、diff・テストのコマンドと所要・report）。Hub は
  読み出し時にもイベントを検証するため、以前の形の `meta_run` を含む
  `hub.sqlite` では `GET /api/events?kind=meta_run` が失敗します。移行は実装して
  いません。開発中のため、既存の `hub.sqlite` は作り直してください。

## ライセンス

MIT。詳細は [LICENSE](LICENSE) を参照してください。
