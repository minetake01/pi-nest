# PiNest GUI (Rust / Rune)

Native Windows client for the PiNest Hub, built with
[anomalyco/rune](https://github.com/anomalyco/rune) at
`7e4730f0559b16639bad57ebc3eb5d2bf8b58217`.

The UI talks only to the ACP WebSocket (`/ws`) and the Hub HTTP API
(`/api/...`). It never opens the Hub SQLite database and never talks to a Pi
node directly.

## What it does

- Left pane: nodes (online/offline), sessions with `needs_human` / `active` /
  `idle` / `closed` chips, node filter, new-session dialog, unknown-node
  fallback.
- Main pane: virtualized transcript with streaming Markdown, collapsible
  thinking, tool cards, human steer, Proxy `shadow` / `steer` / `needs_human`
  cards, and inline evidence chips (`event_id` + `quote`).
- Composer: `session/prompt` while idle, `_session/steering` while a turn is
  running, `session/cancel` via the Stop button. Enter sends, Shift+Enter adds a
  newline, and IME composition is respected.
- Closed sessions are read-only in this version.
- Silent `_proxy/event` decisions are stored but hidden unless the sidebar's
  "silent ログ" switch (or `--show-silent`) is on.
- `needs_human` options insert text into the composer; they never send on their
  own.
- `entry` events whose payload the node offloaded to a blob are fetched from
  `GET /api/blobs/<percent-encoded key>`. The recorded `payload.text` is shown
  while the fetch is in flight, then the canonical entry replaces it in place,
  so thinking, tool arguments and tool results survive the 256 KiB threshold.
  Each blob is verified against the recorded `sha256`; a mismatch or a failed
  fetch removes the placeholder and shows a session error with 再読込 rather
  than rendering unverified bytes.

## Connection sources

Precedence:

1. CLI: `--hub-url`, `--ws-url`, `--token`, `--session`, `--show-silent`,
   `--no-connect`
2. Environment: `PI_NEST_HUB_URL`, `PI_NEST_HUB_WS_URL`, `PI_NEST_UI_TOKEN`,
   `PI_NEST_SHOW_SILENT`, `PI_NEST_NO_CONNECT`
3. `~/.pi-nest/runtime-env.json` (`hubUrl` / `hub_url` / `PI_NEST_HUB_URL`,
   `tokens.ui`, `ws_url`, `token`, `session_id`). If no URL is present, a
   numeric `port` becomes `http://127.0.0.1:<port>`:

   ```json
   {
     "port": 8080,
     "hubUrl": "http://127.0.0.1:8080",
     "tokens": { "ui": "<hub:ui token>" }
   }
   ```
4. Saved settings: `%APPDATA%\PiNest\gui-config.json` for the URL/session, and
   the token in the OS credential store (`rune::Credentials`, service
   `dev.pinest.gui`).

The saved token is never written to the JSON file. In headless runs Rune's
credential store is in-memory, so snapshots cannot expose it.

The Hub token must have the `hub:ui` scope. The WS handshake uses
`Authorization: Bearer <token>`; there is no query-string token.

## Requirements

- Rust `1.99.1` (pinned by `rust-toolchain.toml`), MSVC toolchain on Windows.
- Visual Studio C++ build tools.
- A D3D12 GPU adapter. Rune falls back to WARP when no hardware D3D12 adapter is
  available; `--snap` is GPU-bound and has no CPU-only PNG path.

Rune's workspace uses path patches under `vendor/`, but a downstream app must
carry the same eight `[patch.crates-io]` entries as **git** dependencies at the
same rev. They are already in `Cargo.toml`. Cargo can resolve those
workspace-excluded vendor packages by package name; no `path` key is needed.
Keep every Rune URL and `rev` identical, and commit `Cargo.lock`.

`rune` is built with `segmenter-dictionaries` so Japanese line breaking and
word segmentation do not depend on Windows 11's ICU DLL. The app bundles
Noto Sans JP (OFL, `assets/fonts/`) and calls
`rune::text::set_language(Some("ja"))` + `rune::labels::set_locale("ja")` at
startup.

## Run

```powershell
$env:PI_NEST_HUB_URL = "http://127.0.0.1:8080"
$env:PI_NEST_UI_TOKEN = "<hub:ui token>"
cargo run
```

Or use the settings screen and let it store the token in Windows Credential
Manager.

## Headless scenes and visual checks

Debug builds always parse Rune's tooling flags. Release builds need the app's
`visual-testing` feature:

```powershell
cargo run -- --snap out/conversation.png --tree out/conversation.json `
  --scene conversation --size 1280x820 --scale 2 --theme dark --settle

cargo run --release --features visual-testing -- `
  --snap out/conversation.png --tree out/conversation.json `
  --scene conversation --size 1280x820 --scale 2 --theme dark --settle
```

Scenes: `empty`, `settings`, `mixed`, `new-session`, `conversation`, `proxy`,
`needs-human`, `streaming`, `closed`, `long`. `--list-scenes` prints them.

`--tree` is a JSON element tree (keys, labels, text, rects, `warnings`,
`title`). The integration test asserts those strings and also checks that every
scene writes a PNG. PNGs are artifacts for human/agent review; the automated
check is the element tree because GPU/font rasterization is not byte-stable
across machines.

## Live Hub smoke test

`--realtime` makes headless runs run `on_ready` after the first frame.
`App::settle_ready` waits for the selected session's history to load. Pass
`--at N` together with `--settle`: without it a headless run stays on the first
frame, never polls again, and settle times out with an empty window.

```powershell
$env:PI_NEST_HUB_URL = "http://127.0.0.1:8080"
$env:PI_NEST_UI_TOKEN = "<hub:ui token>"
cargo run -- --snap out/live.png --tree out/live.json `
  --session <session_id> --realtime --settle --at 8 `
  --size 1280x820 --scale 2 --theme dark
```

The client first pages `GET /api/events?session_id=...`, then calls
`_hub/sessions.subscribe` with the last `event_id`, then polls
`_hub/sessions.list` every 3 seconds. Offloaded entries are fetched after the
last history page and for every live `_hub/event`, one blob per HTTP GET on the
single HTTP worker. Canonical `_hub/event`s are the
transcript; `session/update` is a transient streaming overlay. Live events do
not carry `seq`, so arrival order is authoritative and `ts` is never used to
sort.

## Tests

```powershell
cargo test
```

`tests/visual.rs` runs the real binary for every scene. Set
`PINEST_SKIP_VISUAL=1` only on a machine without a D3D12/WARP adapter. Unit
tests cover event parsing, tool-result merging, title derivation, live overlay
replacement, Proxy steer merging, offloaded-entry resolution, and endpoint
normalization.

## Known limits (frozen Hub contract)

- There is no tail/before cursor and no unsubscribe. History is read from the
  start in 500-event pages; the UI keeps subscriptions for visited sessions
  until the WebSocket closes. A very long session costs a full history read.
- There is no node/session/turn push. Nodes and sessions are polled (3 s / 10 s).
- `session/load` is not used because its replay is broadcast to every
  subscriber. `session/resume` is used lazily when a prompt fails with
  `session_not_found` / `node_offline`, or from the header's 再開 action, and
  never while a turn is active.
- Offloaded entry blobs are fetched one HTTP GET per entry after a session's
  last history page, so a long session still reads the whole history first.
- Images/attachments are not part of the v1 composer.
- `_hub/sessions.list` is limited to 1000 sessions and has no pagination.
- `SessionSummary.title` is normally null; the sidebar derives a title from the
  first user entry (or the cwd basename / session id).
