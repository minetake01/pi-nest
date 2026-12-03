# @pi-nest/paseo-plugin

PiNest Hub（共有 Memory・横断履歴・`/mcp`・Meta Runner）を **Paseo**（Desktop / Web / iOS / Android）へ統合する公式プラグインです。

## 機能

- **`agent.open.before`**: PiNest Hub の `POST /mcp` を `mcpServers["pi-nest"]` へ自動注入し、curated Global Memory を `appendSystemPrompt` へ注入します。
- **`agent.permission.before`**: `@pi-nest/guard` の承認ポリシー（`auto_safe` / `supervised` / `allow_all` / `off`）でツール権限要求を評価し、安全コマンドの自動許可・release 操作の自動拒否・要確認操作の人間（Paseo UI / モバイル）委譲を行います。
- **`agent.turn.after`**: ターン内のタイムラインを正規化イベントとして PiNest Hub の Canonical Event Store へ記録し、`@pi-nest/observer` で関連 Memory を検知した場合はタイムラインへ `observer_note` カードを表示します。
- **設定 UI (`Settings > Plugins > PiNest`)**: Hub URL / Node Token / Node ID / 承認モード / Observer モード / 接続テストを提供します。未入力時は環境変数または `~/.pi-nest/runtime-env.json` を自動参照します。

## 導入

```sh
pnpm build
paseo plugin link ./packages/paseo-plugin
```
