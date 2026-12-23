# PiNest desktop (Tauri + SolidJS)

The Tauri shell hosts the Hub client and the window; the UI is SolidJS 2.
The Rust side only owns the WebSocket, the pending JSON-RPC requests, and
authenticated Hub HTTP requests, and the node it runs on this PC.

## Run

```sh
pnpm install
pnpm --dir apps/desktop dev      # Vite on http://localhost:1420
cargo run --manifest-path apps/desktop/src-tauri/Cargo.toml
```

or `pnpm --dir apps/desktop tauri dev` from the repository root after
`pnpm install`.

The window asks for the Hub URL and a `hub:ui` token and remembers them. The
repository README lists what each screen does. A function has one place: the
title bar names a session, the composer sets what it runs with, and the
settings dialog holds what outlives a session.

- `src/hub.ts` — the Hub calls and the types the screens share.
- `src/App.tsx` — the sidebar, a session, and the start of a new one.
- `src/ProjectDialog.tsx` — a project's name and its folder on each node.
- `src/FolderDialog.tsx` — picks a folder on another node; this PC's folders
  use the system's own picker.
- `src/Composer.tsx`, `src/Transcript.tsx`, `src/Context.tsx` — the parts of a
  session.
- `src/settings/` — one file per settings page.

The local node is the one installed beside the app, or, in a development build,
the one in `backend/bin/`; `PI_NEST_NODE_BIN` names another. It runs as a child
with its token in the environment and is stopped when the app closes. Its other
settings are remembered in the webview storage; the token is asked for each
time.

The model, subscription and memory pages also manage the Hub's own model
access, which only the Memory Runner uses.

Stopping the local node also stops the sidecar it started: on Windows the
app ends the process tree, because a plain kill would leave the sidecar
running.

## Design

The window has no system frame: `src/WindowBar.tsx` draws the top edge, which
drags the window and holds minimize, maximize and close. The sidebar and that
edge are one frame, and the page is a rounded sheet laid on it.

`src/design/` holds the design:

- `tokens.css` — palette, type scale (Inter 14/22 for the UI, 15/26 for the
  conversation, IBM Plex Mono 13/20, with Noto Sans JP for Japanese), the
  4/6/10/14/20/32 spacing ladder, metrics, radii and motion. A radius follows
  the height of what it rounds, about 0.3 of a control, and a row inside a
  rounded panel takes a smaller one than the panel.
- `components.tsx` / `components.css` — badges, section labels, key/value
  grids, quotes, dots, the spinner, buttons, the search field, choices,
  checkboxes, the title bar, tabs, banners, form rows and the dialog.
- `icons.tsx` — every icon as an SVG path that takes the text colour. No icon
  is a character in a label.

Motion follows <https://aiforui.dev/skills>: a press answers, a disclosure
turns, and the dialog, a banner and an approval request ease in. What is used
all day (lists, tabs, hovers, choices, the command menu) does not move, and
the reduced-motion setting leaves only the fades.

The fonts are bundled under `src/assets/fonts/` with their licences
(Inter and Noto Sans JP: OFL; IBM Plex Mono: OFL). A view takes its
colours and sizes from the tokens rather than writing its own.

## Boundaries

- The token never enters a URL query; the Rust side attaches it to the
  WebSocket and to Hub HTTP requests.
- The frontend reaches the Hub only through `connect`, `rpc`, `http_get` and
  `http_json`.
- An API key typed for a node passes through the Hub to that node, which stores
  it; the Hub keeps only the keys typed for itself. No screen can read one back.
- Model references (`backend:provider/model`) are displayed as the Hub
  sends them; the GUI never calls a provider directly.
