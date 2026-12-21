# PiNest desktop (Tauri + SolidJS)

The Tauri shell hosts the Hub client and the window; the UI is SolidJS 2.
The Rust side only owns the WebSocket, the pending JSON-RPC requests, and
authenticated Hub HTTP reads.

## Run

```sh
pnpm install
pnpm --dir apps/desktop dev      # Vite on http://localhost:1420
cargo run --manifest-path apps/desktop/src-tauri/Cargo.toml
```

or `pnpm --dir apps/desktop tauri dev` from the repository root after
`pnpm install`.

The window asks for the Hub URL and a `hub:ui` token, connects, and lists
nodes and sessions. Opening a session reads its canonical events over the
Hub HTTP API and subscribes to live updates. The composer sends prompts,
and a permission request from the node is shown with allow / reject
buttons.

The settings panel has four sections: connection (change the Hub URL or
UI token and reconnect), local node (start and stop the Go node binary on
this PC with a node token, node id, state directory and approval mode),
sidecar (status, install, update and Codex OAuth), and Hub-managed skills
and MCP servers (list, delete, add from JSON, upload a skill folder).

The local node is looked up at `packages/node/bin/pi-nest-node(.exe)`
from the executable's ancestors, or at `PI_NEST_NODE_BIN`. It is started
as a child with the node token in its environment and killed on quit.
The node id, state directory and approval mode are remembered in the
webview storage; the node token is asked for each time.

Stopping the local node also stops the sidecar it started: on Windows the
app ends the process tree, because a plain kill would leave the sidecar
running.

## Design

The screens follow the design the Rune GUI was drawn from, and
`src/design/` holds it:

- `tokens.css` — the palette (the drawings' #141414 page, #1b1b1b /
  #232323 layers, #2c2c2c rules, #e6e6e6 / #a3a3a3 / #6f6f6f ink, #4c8dff
  accent, the warning / danger / success / monitor roles), OpenCode's type
  scale (Inter 13/20 for the UI, 11/12 small, IBM Plex Mono 12/18, with
  Noto Sans JP for Japanese), the 2/4/8/12/16/24 spacing ladder, and the
  fixed metrics: 28pt rows, 26pt event rows, a 44pt title bar, a 30pt tab
  strip, a 272pt sidebar, a 760pt reading column and a 760×440 settings
  dialog with a 180pt section list.
- `components.tsx` / `components.css` — badges, chips, section labels,
  key/value grids, quotes, dots, the spinner, buttons, the search field,
  the title bar, tabs, banners, form rows and the dialog.
- `icons.tsx` — the design's marks as SVG paths that take the text colour.

The fonts are bundled under `src/assets/fonts/` with their licences
(Inter and Noto Sans JP: OFL; IBM Plex Mono: OFL). A view takes its
colours and sizes from the tokens rather than writing its own.

## Boundaries

- The token never enters a URL query; the Rust side attaches it to the
  WebSocket and to Hub HTTP requests.
- The frontend only calls three commands: `connect`, `rpc`, `http_get`.
- Model references (`backend:provider/model`) are displayed as the Hub
  sends them; the GUI never calls a provider directly.
