# PiNest GUI (Rust / Rune)

Native Windows client for the PiNest Hub, built with
[anomalyco/rune](https://github.com/anomalyco/rune) at
`7e4730f0559b16639bad57ebc3eb5d2bf8b58217`.

The UI talks only to the ACP WebSocket (`/ws`) and the Hub HTTP API
(`/api/...`). It never opens the Hub SQLite database and never talks to a Pi
node directly.

## What it does

- Sidebar (272 pt): the inbox. 要対応, 実行中, then 最近 grouped by project
  (a project folds shut and then shows its count), one 28-point line per
  session, a search field that narrows the list as you type, and the 運用
  entry. The list is virtualised, so a thousand sessions cost the rows on
  screen. The footer's nodes open the ops screen's node list. A project row
  shows a `+` at its right edge on hover; it opens the composer with that
  project preselected. `＋ 新規` opens it unattached.
- Window: no native title bar. The 44-point headers are the title bar (they
  move the window), and Windows' caption buttons sit over their right end.
  Everything pressable shows the pointing hand.
- Session screens: `チャット` and `軌跡`. The header holds the title, the state and
  where the session runs; ⋯ copies the session id, opens its node on the ops
  screen, or closes the session. An idle session resumes on send; when the Hub
  cannot tell which node should run it, the composer offers the online nodes.
  - The chat is a 760-point reading column with a drag rail on each edge (it
    narrows with a window too small for it; the composer and the line under it
    share its edges): the
    transcript, runs of tool calls folded after six, a guard stop as a red rail
    under the call it stopped, compaction as a boundary, and one line of numbers
    (turns, steps, tokens, cache, cost) under the composer.
  - The trajectory lays the same record out by turn — health line with badges,
    lens chips (異常 / 介入 / 文脈 / すべて, counts included, すべて by
    default), a five-lane time ribbon, and an inspector that shows the selected
    row's record: the guard's reply, the judgments about the same step, the
    stage and latency of each, and the raw event. Time is working time: the
    ribbon's axis and every row's right column count only the time turns ran,
    so a session resumed a day later still fits one ribbon; the date and time
    of a record are in the inspector. Long blocks there open with すべて表示.
- 運用 (a place, not a tab): node epochs, revisions and start-up probes, the
  writer lock and fencing generation of running sessions, the Memory each scope
  holds with its units and retirements, and the meta runs with their cursor.
  Everything there is read-only, and the inspector follows the row you select.
- Composer: `session/prompt` while idle, `_session/steering` while a turn is
  running, `session/cancel` via the Stop button. Enter sends, Shift+Enter adds a
  newline, and IME composition is respected.
- Voice input: the microphone left of the send button records, a second press
  stops and transcribes, and the text is inserted at the caret.
  `設定 → 音声入力` chooses a local model, or one OpenAI-compatible cloud
  endpoint, and downloads a local model the first time it is prepared. The audio
  device is opened through cpal (WASAPI/CoreAudio), not Rune's macOS-only
  `Recorder`.
- Files: the `+` button left of the model picker or a drop adds files to the
  next prompt. Text files ride
  Pi's own `<file name="…">` block; png/jpeg/gif/webp images ride ACP image
  blocks, which the node's Pi session resizes before the provider call. A
  running turn refuses attachments because `_session/steering` carries text
  only. Chips under the input remove a file before it is sent.
- Slash commands: typing `/` on the first line opens the command list. The
  client answers Pi's editor commands it can perform itself (`/model`,
  `/thinking`, `/name`, `/session`, `/new`, `/settings`, `/copy`); the node
  supplies extension commands, prompt templates, and skills through ACP's
  `available_commands_update` and the session responses. Up/Down move, Tab or
  Enter completes, Esc dismisses, and the selected command is sent as an
  ordinary prompt, so Pi expands it exactly as it does in its terminal editor.
  Built-in terminal-only commands that have no client counterpart are not
  listed.
- Model picker: the model in the composer's bar opens a menu of the owning
  node's models over the box (it stays inside the window and scrolls a long
  list), fetched through `_hub/nodes.models`; a choice rides the standard
  `session/set_config_option` and applies to that session only. A running turn
  disables it — the node would refuse the switch. The node's default model is
  edited in the settings dialog's モデル page (`_hub/nodes.set_defaults`, no
  restart), and the 認証 page shows each provider's credential state and can
  add or remove a key on the local node: the key is typed into a dialog and
  passed to the node's `auth set` child on stdin, so it never lands in a file
  the GUI writes or a message the Hub sees.
- The trajectory shows a thinking-level switch as its own record, next to the
  model switches.
- New sessions have no modal: with no session open the main pane is the
  composer screen itself. It picks the node, then the project — プロジェクトなし
  (the node mints a scratch workspace and the session may promote itself into a
  project later via `session_set_workspace`), an existing project, or a path —
  and the first message creates the session and goes out as its first turn.
- Closed sessions are read-only in this version.
- A guard or observer setting change restarts the local node; when sessions are
  running on it, the dialog says how many and asks before it kills them.
- `needs_human` is both said and delivered: an OS notification (Windows toast,
  macOS notification) when the window is not in front, and a click brings that
  session up. The notification carries the session id; the click reaches the app
  through `pinest://` when it is not running.
- `entry` events whose payload the node offloaded to a blob are fetched from
  `GET /api/blobs/<percent-encoded key>`. The recorded `payload.text` is shown
  while the fetch is in flight, then the canonical entry replaces it in place.
  Each blob is verified against the recorded `sha256`; a mismatch or a failed
  fetch removes the placeholder and shows a session error with 再読込.
## Connection sources

Precedence:

1. CLI: `--hub-url`, `--token`, `--session`, `--show-silent`,
   `--no-connect`, `--minimized`, `--no-local-node`, `--node-token`,
   `--node-id`, `--repo-root`, `--node-bin`
2. Environment: `PI_NEST_HUB_URL`, `PI_NEST_UI_TOKEN`,
   `PI_NEST_SHOW_SILENT`, `PI_NEST_NO_CONNECT`, `PI_NEST_NO_LOCAL_NODE`,
   `PI_NEST_NODE_TOKEN`,
   `PI_NEST_NODE_ID`, `PI_NEST_REPO_ROOT`, `PI_NEST_NODE_BIN`,
   `PI_NEST_NODE_STATE_DIR`, `PI_NEST_LOG_DIR`
3. `~/.pi-nest/runtime-env.json` (`hubUrl` / `hub_url` / `PI_NEST_HUB_URL`,
   `tokens.ui`, `tokens.node`, `token`, `session_id`, `nodeId`,
   `observerMode`, `observerGateModel`, `observerModel`, `guardMode`,
   `guardAllow`,
   `nodeStateDir`, `repoRoot`, `nodeBin`, `agentDir`).
   If no URL is present, a numeric `port` becomes
   `http://127.0.0.1:<port>`:

   ```json
   {
     "port": 8080,
     "hubUrl": "http://127.0.0.1:8080",
     "tokens": {
       "ui": "<hub:ui token>",
       "node": "<hub:node token>"
     },
     "nodeId": "<node_id bound to the node token>",
     "observerMode": "shadow"
   }
   ```
   `nodeId` is required when the node token carries a `node_id` binding and the
   Hub predates `GET /api/nodes/identity`. A current Hub reports the binding and
   the node adopts it before registration, so a matching config is still the
   safest default but is no longer the only source. A `ws_url` left by an older
   build is ignored: both endpoints derive from the Hub URL.
4. The settings dialog (⚙ in the sidebar footer): `%APPDATA%\PiNest\gui-config.json`
   holds the URL, the last session, whether to run the local node, the observer
   mode and model, step folding, the silent display, and notifications with or
   without sound; a field the file lacks takes its default. The token goes to the
   OS credential store (`rune::Credentials`, service `dev.pinest.gui`). The
   dialog says which source each connection value came from, since a higher
   source wins over what it saves. A file that is not that shape is ignored with
   a message on stderr; the defaults stand until the dialog saves.

The saved UI token is never written to the JSON file. In headless runs Rune's
credential store is in-memory, so snapshots cannot expose it.

The Hub UI token must have the `hub:ui` scope; the local node token
(`tokens.node` / `PI_NEST_NODE_TOKEN`) is kept separate
and is never substituted with the UI token. `PI_NEST_HUB_TOKEN` is not a
fallback for the node token — that name belongs to the Hub's server-side token
list, and reading it here once sent the wrong credential to the node. The WS
handshake uses `Authorization: Bearer <token>`; there is no query-string token.

## Voice input

The composer's microphone has four local engines and one cloud shape:

| Engine | Model | Notes |
| --- | --- | --- |
| Whisper | `whisper-large-v3-turbo` Q5_K_M | Japanese and other languages |
| Whisper | `whisper-small` Q8_0 | smaller and faster, same languages |
| Parakeet | `parakeet-tdt-0.6b-v3` Q8_0 | English and 25 European languages, no Japanese |
| Qwen3-ASR | `qwen3-asr-0.6b` Q8_0 | Japanese and other languages, fast |
| Phonon-2.5 | `phonon-2.5` | macOS on Apple silicon only; MLX through Fermion |
| Cloud | any OpenAI-compatible model | audio is sent to the Base URL |

The GGUF engines run through `transcribe.cpp` `v0.5.2`, downloaded as a
pinned shared library for the platform. The archive and every model are
verified against a pinned SHA-256 before they get their final name. A failed or
interrupted download leaves only a `.part` file.

Phonon-2.5 is an MLX model. The app installs a private `uv` tool environment
under its data directory and runs `fermion serve`, keeping the loaded model alive
between utterances. The first preparation downloads `uv`, Python, the MLX
runtime and the 156 MB model, so it takes longer than the GGUF engines. macOS
needs the `NSMicrophoneUsageDescription` key, which is in
`packaging/macos/Info.plist`.

Settings (`⚙ → 音声入力`) shows the runtime, each model's size and installed
state, download progress, the language hint, and the cloud Base URL/model. The
cloud API key goes to the OS credential store under its own service
(`dev.pinest.gui.voice`), never to `gui-config.json` and never to the Hub.

Downloaded files live under:

- Windows: `%LOCALAPPDATA%\PiNest\voice`
- macOS: `~/Library/Application Support/PiNest/voice`
- other builds: `$XDG_DATA_HOME/PiNest/voice` (or `~/.local/share/PiNest/voice`)

`PI_NEST_DATA_DIR` overrides the whole data root. A recording is 16 kHz mono;
the device's native rate and channel count are resampled and downmixed before
any backend sees it. The microphone setting hides the button without deleting
any model.

The weights keep their own licences: Whisper is MIT, Parakeet and Phonon-2.5
are CC-BY-4.0, and Qwen3-ASR is Apache-2.0. The download does not relicense
them.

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

Or use the settings dialog and let it store the token in Windows Credential
Manager.

## Desktop lifecycle, tray and the local node

A normal launch claims the single-instance pipe `dev.pinest.gui` before opening
a window. That prevents two GUIs from starting two nodes with the same state
directory. A second launch (including one with `--minimized`) brings the first
window forward.

The window uses Rune's `keep_running()` and `release_gpu_when_closed()`:
closing it hides the window and releases the GPU while the Hub connection and
local node keep running. The tray menu is `開く / ローカル pi-node 状態 /
ローカル pi-node を再起動 / 完全終了`; left click reopens the window.

If the tray cannot be created, the window stays visible and close really quits;
`--minimized` also falls back to a visible window. This is deliberate: a
keep-running process without a tray would be unreachable.

A normal launch starts `node <repo>/packages/pi-node/dist/main.js` unless
`--no-local-node` / `PI_NEST_NO_LOCAL_NODE` is set or the settings dialog turned
it off. The GUI:

- Maps the UI and node tokens separately.
- Uses `PI_NEST_NODE_ID` → runtime-env `nodeId` / `node_id` →
  `gui-<sanitized hostname>`. The fallback only works for unbound node tokens.
  A bound token is resolved through `GET /api/nodes/identity`; a Hub without
  that endpoint still requires the config to name the bound `node_id`.
- Passes `PI_NEST_HUB_URL`, `PI_NEST_HUB_TOKEN`,
  `PI_NEST_NODE_ID`, optional `PI_NEST_NODE_STATE_DIR`, the observer mode and
  models (the settings dialog's, else runtime-env `observerMode` /
  `observerGateModel` / `observerModel`) as `PI_NEST_NODE_OBSERVER_MODE` /
  `PI_NEST_NODE_OBSERVER_GATE_MODEL` / `PI_NEST_NODE_OBSERVER_MODEL`, and the
  guard policy (runtime-env `guardMode` / `guardAllow`, editable in the settings
  dialog) as `PI_NEST_NODE_GUARD_MODE` / `PI_NEST_NODE_GUARD_ALLOW`. Other
  `PI_NEST_NODE_*` variables are inherited. An empty gate model turns the
  observer off, so the settings dialog shows it as required for the observer.
- Starts the child with `CREATE_NO_WINDOW` and immediately assigns it to a
  Windows Job Object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`. If the job
  cannot be created or assigned, the child is killed and the local node does not
  start.
- Restarts a crashed child with 1, 2, 4, 8, 16, 30 second backoff. Five
  consecutive immediate failures stop automatic restart; the sidebar / tray
  action can retry.
- Writes stdout/stderr to `~/.pi-nest/logs/pi-node.log` (override the directory
  with `PI_NEST_LOG_DIR`), rotating at 5 MiB.

The child's working directory and script are resolved from `--repo-root` /
`PI_NEST_REPO_ROOT` / runtime-env `repoRoot`, falling back to the repository
this binary was built in. A packaged GUI outside the repo must pass
`--repo-root`; the node script is never built automatically.

`on_quit` stops the supervisor, terminates the Job Object tree, stops the
network workers, drops the tray and only then releases the single-instance
pipe. The supervisor's Job handle also guarantees child cleanup if the GUI is
killed from Task Manager.

## Headless verification mode

`--snap`, `--tree`, `--script`, `--video`, `--list-scenes`, `--scene` and
`--no-connect` are verification runs: no single-instance pipe, no tray and no
local `pi-node`. `--minimized` is ignored there so a verification window stays
visible. `--scene` / `--no-connect` also skip the Hub connection;
`--realtime --session` may still connect for the live smoke test.

The normal release build uses `windows_subsystem = "windows"` and has no
console. The release `visual-testing` build keeps the console so Rune's
`--list-scenes` output and warnings remain visible.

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

Scenes: `empty`, `settings`, `settings-models`, `settings-auth`,
`settings-voice`, `settings-voice-cloud`, `voice`, `mixed`, `new-session`,
`conversation`, `commands`, `proxy`, `needs-human`, `streaming`, `closed`,
`long`, `trajectory`, `ops`, `ops-memory`, `ops-meta`, `inbox-many`, `design`,
`stress`, `model-picker`. `stress` puts every string at the length that breaks a
layout (titles, names, a model id, errors, attachments, a guard reason);
`model-picker` opens the chat's model menu over a list longer than the window.
`design` reproduces the drawing's own content (two nodes, four sections, the
drawn transcript), which is what the layout verification measures. `--list-scenes` prints them.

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
replacement, Proxy steer merging, offloaded-entry resolution, endpoint
normalization, runtime-env token/node mapping, run-mode guards, node backoff,
the tray menu, and voice input (catalog, WAV, resampling, multipart, download
hashing). `tests/local_node_guard.rs` runs a headless scene with a
temporary node log and asserts the local supervisor never creates it.

## The design the screens follow

The three screens are drawn from one design (`chat.html`, `side.html`,
`traj-ideal.html`, `ops.html`), and the window uses that design's own scale:
2/4/8/12/16/24 spacing, 28-point list rows, 26-point event rows, 30-point turn
headers and section labels, a 44-point title bar, a 30-point tab strip, a
272-point sidebar, a 760-point conversation column, a 34-point health and lens
row, and 380/400-point inspectors. `src/tokens.rs` is that scale; no view
invents a number.

Icons are SVG paths (`src/view/icons.rs`, `rune::icon`): the bundled families
have no ▸ ▾ ◫ ⌕ or ⚙, and a missing glyph in a UI mark is a hole.

Three checks keep the screens on the design:

```powershell
pwsh -File scripts/verify-layout.ps1   # design numbers vs the app's element tree
cargo test --test visual               # every scene renders and says what it must
cargo test --test layout               # every scene, at three sizes, keeps its layout
```

`scripts/verify-layout.ps1` renders `design`, `trajectory` and `ops` and compares
24 landmarks' positions and sizes with the drawings' (within 1 pt). The window
draws no band above the content — the header is where it is dragged — so the
drawings' coordinates are the window's. The `design` scene
reproduces the drawing's own content — two nodes, four sections, the folded run,
the compaction boundary, the drawn transcript — so a screenshot of it can be
held beside the drawing.

`tests/layout.rs` holds what must be true whatever the content and the window:
it renders every scene, and the menus a press opens, at 980×640 (the smallest
window), 1440×900 and 2200×1300, and fails when two labels overlap, a label is
cut by a box that does not scroll, something sticks out of the box that holds
it, a one-line strip's text is off its middle, or a menu or dialog leaves the
window.

`scripts/diff-design.py <design.png> <app.png> <out-dir>` overlays the two
renders as edge maps (design red, app green, agreement yellow) and reports, per
30 pt band, the vertical shift that would align them. That is how the tab strip,
the palette, the font order and the title bar were found to differ. What it
cannot remove: the browser's text rasterization differs from Rune's by a pixel
here and there.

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
- The local node stop path is intentionally forceful (`TerminateJobObject`).
  `pi-node`'s SIGINT/SIGTERM handlers are not delivered by that call, so a GUI
  quit may not record a final `session_end`; the Job Object guarantee is the
  priority. A graceful IPC shutdown would need a `packages/pi-node` change.
- The macOS build is the same code with Rune's AppKit backend; a needs_human
  notification needs the `.app` bundle (macOS reads the identity from
  Info.plist), so notification permission and the `pinest://` click come from
  `scripts/make-macos-app.sh` rather than from a bare binary. macOS is verified
  by the `macos / arm64` CI job (fmt, clippy, tests, bundle); the scene renderer
  needs a GPU adapter, so the visual test stays Windows-only.
- The tray is Rune's `Tray` (Windows `Shell_NotifyIcon`). If the shell refuses
  the icon, the GUI keeps the normal window and disables keep-running rather
  than leaving an invisible process.
