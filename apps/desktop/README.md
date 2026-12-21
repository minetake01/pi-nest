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

## Boundaries

- The token never enters a URL query; the Rust side attaches it to the
  WebSocket and to Hub HTTP requests.
- The frontend only calls three commands: `connect`, `rpc`, `http_get`.
- Model references (`backend:provider/model`) are displayed as the Hub
  sends them; the GUI never calls a provider directly.
